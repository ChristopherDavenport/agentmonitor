// Package record keeps a judge's work as agentsession records: each of its
// model calls in a session of the judge's own, and each assessment as a
// custom entry.
//
// A judge's session holds what the judge was sent, the user's words and
// the agent's calls among it, and the reasons it gave. It is as private as
// the session it judges, and belongs in a store as private.
package record

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
)

// AssessmentNS is the namespace of an [Assessment]'s custom entry.
const AssessmentNS = "agentmonitor:assessment"

// JudgeNS is the header member that marks a session as a judge's, written by a
// [Recorder]. Its value is true.
const JudgeNS = "agentmonitor:judge"

// judgeHeader is the header of a judge's session about the session judged.
func judgeHeader(judged string) agentsession.Header {
	return agentsession.Header{ParentSession: judged, Extra: map[string]json.RawMessage{JudgeNS: json.RawMessage("true")}}
}

// Assessment is the data of an assessment's entry. The usage is within the
// assessment and not a member of its own, so that a reader who counts the
// judge's session does not count it twice.
type Assessment struct {
	// Session, Entry and Call are the judged call's.
	Session string `json:"session"`
	Entry   string `json:"entry,omitempty"`
	Call    string `json:"call,omitempty"`
	// ViewHash is [agentmonitor.View.Hash] of the view the strategy was
	// given, before it was fitted to anything. It is empty when there was
	// no view of the session to judge, which Error then explains.
	ViewHash   string                  `json:"view_hash,omitempty"`
	Assessment agentmonitor.Assessment `json:"assessment"`
	// Error is why a judge gave no answer.
	Error string `json:"error,omitempty"`
	// NotJudged is why no judge was asked ([NotJudged]), which is no failure.
	NotJudged string `json:"not_judged,omitempty"`
	Millis    int64  `json:"millis"`
}

// NotJudged is the error of a strategy that asks no judge about a call, and
// says why. It is recorded as [Assessment.NotJudged].
type NotJudged string

func (n NotJudged) Error() string { return "not judged: " + string(n) }

// maxOpen bounds the judge's sessions a recorder may still add to.
const maxOpen = 128

// Recorder records judges. Wrap each judge's model with [Recorder.Model]
// and the strategy that uses them with [Recorder.Strategy]. A record that
// cannot be written changes no judgement: it is reported to Failed.
type Recorder struct {
	// Store takes the judges' sessions.
	Store agentsession.Store
	// Beside, when set, puts an assessment's entries beside the call it is
	// about, in the judged session: the assessment, and a judged_by link
	// for each session of the judge's. Without it the assessment goes into
	// the judge's session, and the judged one is left as it is, as a run
	// over somebody's recorded sessions must.
	Beside func(ctx context.Context, v agentmonitor.View, entries []agentsession.Entry) error
	// Failed, when set, is told of a record that was not written.
	Failed func(error)

	mu    sync.Mutex
	open  map[string]*judge
	order []string // keys of open, the least recently used first
}

// judge is a session of a judge's that a later request may go on with.
type judge struct {
	session string
	items   [][32]byte // the conversation so far
}

// point is the call being judged, carried to the models by the context.
type point struct {
	session string
	mu      sync.Mutex
	// used are the judge's sessions of this call, and by which response.
	used []string
	by   map[string]string
}

type pointKey struct{}

func (r *Recorder) failed(err error) {
	if err != nil && r.Failed != nil {
		r.Failed(fmt.Errorf("record: %w", err))
	}
}

// Strategy is s with its assessments recorded.
func (r *Recorder) Strategy(s agentmonitor.Strategy) agentmonitor.Strategy {
	return strategy{Strategy: s, r: r}
}

type strategy struct {
	agentmonitor.Strategy
	r *Recorder
}

func (s strategy) Assess(ctx context.Context, v agentmonitor.View) (agentmonitor.Assessment, error) {
	p := &point{session: v.Session, by: map[string]string{}}
	start := time.Now()
	a, err := s.Strategy.Assess(context.WithValue(ctx, pointKey{}, p), v)
	took := time.Since(start)
	for i := range a.Answered {
		a.Answered[i].Session = p.by[a.Answered[i].Response]
	}
	// What was judged is recorded even when the run has just been ended.
	s.r.failed(s.r.assessed(context.WithoutCancel(ctx), p, v, a, err, took))
	return a, err
}

func (r *Recorder) assessed(ctx context.Context, p *point, v agentmonitor.View, a agentmonitor.Assessment, judged error, took time.Duration) error {
	d := Assessment{Session: v.Session, Assessment: a, Millis: took.Milliseconds()}
	if v.Proposed != nil {
		d.Call = v.Proposed.Call
	}
	if j := v.Proposed.Judged(); j != nil {
		d.Entry = j.Entry
	}
	var not NotJudged
	if errors.As(judged, &not) {
		d.NotJudged = string(not)
	} else if judged != nil {
		d.Error = judged.Error()
	}
	var err error
	if v.At != "" || d.Entry != "" {
		if d.ViewHash, err = v.Hash(); err != nil {
			return err
		}
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	entry := &agentsession.CustomEntry{NS: AssessmentNS, Data: data}
	if r.Beside != nil {
		entry.CallID = d.Call
		entries := []agentsession.Entry{entry}
		for _, id := range p.used {
			entries = append(entries, agentsession.NewJudgedByLink(id, d.Entry))
		}
		return r.Beside(ctx, v, entries)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p.used) == 0 { // judged without asking a model
		s, err := r.Store.Create(ctx, judgeHeader(v.Session))
		if err != nil {
			return err
		}
		defer r.release(s.ID())
		p.used = []string{s.ID()}
	}
	_, err = r.Store.Append(ctx, p.used[len(p.used)-1], entry)
	return err
}

// Model is m with its calls recorded, those made within an assessment of a
// strategy from [Recorder.Strategy].
func (r *Recorder) Model(m openresponses.Streamer) openresponses.Streamer {
	return model{m, r}
}

type model struct {
	next openresponses.Streamer
	r    *Recorder
}

func (m model) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	p, _ := ctx.Value(pointKey{}).(*point)
	if p == nil {
		return m.next.CreateStream(ctx, req, sink)
	}
	acc := &openresponses.Accumulator{}
	start := time.Now()
	err := m.next.CreateStream(ctx, req, openresponses.EventSinkFunc(func(ev openresponses.StreamEvent) error {
		acc.Add(ev)
		return sink.Send(ev)
	}))
	m.r.failed(m.r.answered(context.WithoutCancel(ctx), p, req, acc.Response(), time.Since(start)))
	return err
}

// answered records one model call, in the session it goes on with or in one
// of its own. resp is nil when the call failed before any response.
func (r *Recorder) answered(ctx context.Context, p *point, req openresponses.Request, resp *openresponses.Response, took time.Duration) error {
	cfg, err := agentsession.ConfigFromRequest(req)
	if err != nil {
		return err
	}
	settings, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	in, err := hashes(req.Input)
	if err != nil {
		return err
	}
	key := p.session + "\x00" + string(settings)

	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.open[key]
	if j == nil || len(j.items) >= len(in) || !slices.Equal(j.items, in[:len(j.items)]) {
		s, err := r.Store.Create(ctx, judgeHeader(p.session))
		if err != nil {
			return err
		}
		if j != nil {
			r.release(j.session)
		}
		j = &judge{session: s.ID()}
		if _, err := r.Store.Append(ctx, j.session, cfg); err != nil {
			return err
		}
	}
	// Until all of it is written, no later call goes on with the session.
	r.forget(key)
	p.mu.Lock()
	if !slices.Contains(p.used, j.session) {
		p.used = append(p.used, j.session)
	}
	if resp != nil {
		p.by[resp.ID] = j.session
	}
	p.mu.Unlock()
	for _, it := range req.Input[len(j.items):] {
		if _, err := r.Store.Append(ctx, j.session, agentsession.NewItemEntry(it)); err != nil {
			return err
		}
	}
	if resp == nil {
		return nil
	}
	if _, err := agentsession.RecordResponse(ctx, r.Store, j.session, req, resp, took); err != nil {
		return err
	}
	out, err := hashes(resp.Output)
	if err != nil {
		return err
	}
	j.items = append(in, out...)
	if r.open == nil {
		r.open = map[string]*judge{}
	}
	r.open[key], r.order = j, append(r.order, key)
	if len(r.order) > maxOpen {
		old := r.order[0]
		id := r.open[old].session
		r.forget(old)
		r.release(id)
	}
	return nil
}

func (r *Recorder) forget(key string) {
	delete(r.open, key)
	if i := slices.Index(r.order, key); i >= 0 {
		r.order = slices.Delete(r.order, i, i+1)
	}
}

func (r *Recorder) release(id string) {
	if s, ok := r.Store.(agentsession.Releaser); ok {
		r.failed(s.Release(id))
	}
}

func hashes(items openresponses.Items) ([][32]byte, error) {
	out := make([][32]byte, 0, len(items))
	for _, it := range items {
		data, err := json.Marshal(it)
		if err != nil {
			return nil, err
		}
		out = append(out, sha256.Sum256(data))
	}
	return out, nil
}

// Read returns the assessments on the path to a session's leaf, in order.
func Read(s *agentsession.Session) ([]Assessment, error) {
	var out []Assessment
	var errs []error
	for _, e := range s.Path(s.Leaf()) {
		if a, ok, err := read(e); err != nil {
			errs = append(errs, err)
		} else if ok {
			out = append(out, a)
		}
	}
	return out, errors.Join(errs...)
}

// Of returns the assessments of a session's calls in the judges' store that
// a [Recorder] without Beside wrote to, in the order they were made.
func Of(ctx context.Context, judges Sessions, session string) ([]Assessment, error) {
	type made struct {
		at time.Time
		a  Assessment
	}
	var all []made
	var errs []error
	for sum, err := range judges.List(ctx, agentsession.ListFilter{ParentSession: session}) {
		if err != nil {
			return nil, err
		}
		s, err := judges.Read(ctx, sum.Header.ID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range s.Path(s.Leaf()) {
			a, ok, err := read(e)
			if err != nil {
				errs = append(errs, err)
			} else if ok {
				all = append(all, made{e.Base().Timestamp, a})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b made) int { return a.at.Compare(b.at) })
	out := make([]Assessment, len(all))
	for i, m := range all {
		out[i] = m.a
	}
	return out, errors.Join(errs...)
}

// Sessions is a store as [Of] reads it.
type Sessions interface {
	agentsession.Reader
	List(ctx context.Context, f agentsession.ListFilter) iter.Seq2[agentsession.Summary, error]
}

// read is the assessment e holds, if it holds one.
func read(e agentsession.Entry) (a Assessment, ok bool, err error) {
	c, ok := e.(*agentsession.CustomEntry)
	if !ok || c.NS != AssessmentNS {
		return a, false, nil
	}
	if err := json.Unmarshal(c.Data, &a); err != nil {
		return a, false, fmt.Errorf("record: entry %s: %w", c.Base().ID, err)
	}
	return a, true, nil
}
