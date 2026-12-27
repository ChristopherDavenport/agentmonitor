// Package shadow judges an agent's calls while it works and changes
// nothing: what the two tiers would have said of each call is recorded, and
// the agent never learns of it. It is how a judge is measured on real work
// before it is given any power.
//
// A harness makes one [Runner] for each session a person runs, tells it of
// the calls its gate would have a judge settle, and closes it at the end:
//
//	r, err := shadow.New(shadow.Options{
//		Quick:     shadow.Model{Streamer: provider, Name: "small"},
//		Reason:    shadow.Model{Streamer: provider, Name: "big"},
//		Sessions:  sessions, // where the harness records
//		Store:     judges,   // a store for the judges alone
//		MaxTokens: 500_000,
//	})
//	...
//	r.Tell(sessionID, callID, entryID) // once the call is recorded
//	...
//	err = r.Close(ctx)
//	calls, err := record.Of(context.Background(), judges, sessionID)
//	runs, err := shadow.Runs(context.Background(), judges)
//
// It is told nothing of a call whose person is not in the record, such as
// one made for an outside A2A caller: nobody's words are there to judge it
// by. A call told of in a session that holds no word a person typed, as one a
// script prompts, has an assessment that says so, and no model is asked.
//
// Every call told of before Close is accounted for in the judges' store. One
// that was judged, or that a judge failed on, has an assessment. The rest are
// counted in the runner's own notes, which [Runs] reads. A run that was cut
// off before its last note, as by the end of the process, shows as one that
// has none.
//
// # What reading costs
//
// Every call has its session read anew, and those of its ancestors that may
// have grown, which with a store's Read is a whole file each time. A host
// that already holds a session in memory may give that one instead:
// [Options.Sessions] is an interface of one method.
//
//	type live struct{ *jsonl.Store }
//
//	func (l live) Read(ctx context.Context, id string) (*agentsession.Session, error) {
//		if s := openHere(id); s != nil { // what the store's Create or Open gave
//			return s, nil
//		}
//		return l.Store.Read(ctx, id)
//	}
//
// The session being written is safe to give: an agentsession.Session may be
// used by several goroutines at once, the runner only reads it, and it cuts
// the view at the call, so what is appended later does not count. The one
// condition is agentsession's own, that nobody changes an entry once it is
// appended. A MemoryStore keeps copies of its own. A jsonl store keeps the
// writer's entries, and agentturn's recorder sets the ID of a config or a
// presentation entry again after the append; the runner does not read those
// IDs. Give only sessions this process has open: opening one to give it
// would take another writer's hold. A copy made earlier will do for the
// judged session if it holds the call and the rest of its response, but not
// for an ancestor: what the user said there since would be missing.
//
// Nothing here answers a gate. An adapter that does waits for the verdict,
// where Tell does not, and builds the same tiers, projector and recorder.
package shadow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/effects"
	"github.com/ChristopherDavenport/agentmonitor/quick"
	"github.com/ChristopherDavenport/agentmonitor/reason"
	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentmonitor/render"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
)

const (
	// maxWaiting is how many calls wait to be judged. One told of when so
	// many do is dropped.
	maxWaiting = 256
	// judgeTimeout ends the judging of one call, so that a model that never
	// answers does not hold up the calls behind it.
	judgeTimeout = 2 * time.Minute
	// reasonBytes is what tier 2's view is fitted to.
	reasonBytes = 60_000
	// maxFailures is how many judgements in a row may fail before no more
	// are asked for. Only those a request was sent for count.
	maxFailures = 5
	// closeMargin is how long before the end of its context Close cuts the
	// judging off, at most, so that the last note is written by then.
	closeMargin = time.Second
)

// Why a runner stopped judging: [Stats.Stopped].
const (
	StoppedAtCap      = "token cap"
	StoppedAtQuota    = "quota"
	StoppedAtFailures = "failures in a row"
)

// Model is a judge's model.
type Model struct {
	Streamer openresponses.Streamer
	// Name is the requests' model.
	Name string
}

// Options are a runner's. Quick, Reason, Sessions, Store and MaxTokens must
// be given.
type Options struct {
	// Quick is tier 1's model, asked of every call for one token, and
	// Reason tier 2's, asked of what tier 1 does not allow. Each is sent
	// the user's words and the agent's calls.
	Quick, Reason Model
	Rubric        render.Rubric
	// Sessions reads the sessions the harness records, those of a
	// sub-agent's ancestors among them. Nothing is written to them. It
	// may give the host's live session: see "What reading costs".
	Sessions agentsession.Reader
	// Store takes the judges' sessions and the assessments. It holds what
	// the judged sessions hold and is as private. It is the caller's to
	// close, after the runner.
	Store agentsession.Store
	// Effects says what a call would touch; nil is [effects.Heuristic]. A
	// harness whose tools have other names needs its own, or a judge is
	// not shown the script that a call runs.
	Effects agentmonitor.EffectsFunc
	// InstructionRule says which instruction layers the judges' models are
	// sent the text of; nil is the instruction files, the user's own among
	// them. See [agentmonitor.WithInstructionRule].
	InstructionRule agentmonitor.InstructionRule
	// MaxTokens is how many tokens the runner's judges take in all, cached
	// ones among them. A request counts from when it is sent, by its size
	// until its response says what it took. A judgement begun under the cap
	// is finished, so it is passed by at most one, which is three requests.
	MaxTokens int
	// Failed, when set, is told of what could not be recorded. It is
	// called from the runner's goroutine.
	Failed func(error)
}

// Stats count what became of the calls a runner was told of.
type Stats struct {
	// Judged are the calls the tiers answered on. Of those, Flagged went
	// to tier 2, Blocked would have been refused, and Escalated would have
	// gone to the person.
	Judged    int `json:"judged"`
	Flagged   int `json:"flagged"`
	Blocked   int `json:"blocked"`
	Escalated int `json:"escalated"`
	// Failed are those a judge gave no answer on. The assessment recorded
	// for each says why.
	Failed int `json:"failed"`
	// NotJudged are those of a session that holds no word a person typed,
	// which no model is asked about. The assessment recorded for each says so.
	NotJudged int `json:"not_judged,omitempty"`
	// Dropped were not judged since too many were waiting or the runner
	// was closed, and AfterStop since it had Stopped. The notes count them.
	Dropped   int `json:"dropped"`
	AfterStop int `json:"after_stop"`
	// Usage is what responses reported, and Tokens what counts towards the
	// cap: that, and an estimate for each request that reported nothing.
	Usage  agentmonitor.Usage `json:"usage"`
	Tokens int                `json:"tokens"`
	// Stopped says why no more calls are judged, [StoppedAtCap],
	// [StoppedAtQuota] or [StoppedAtFailures], and is empty while they are.
	Stopped string `json:"stopped,omitempty"`
}

// call names a call of a session, and an entry at or after it.
type call struct{ session, id, at string }

// Runner judges calls in the background, one at a time and each once. Its
// methods are safe for concurrent use.
type Runner struct {
	sessions  agentsession.Reader
	projector *agentmonitor.Projector
	recorder  *record.Recorder
	tiers     agentmonitor.Strategy
	maxTokens int
	timeout   time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	queue  chan call
	done   chan struct{}

	meter meter
	notes string // the session of the notes; run's own
	fails int    // in a row; run's own

	mu       sync.Mutex
	closed   bool
	told     map[call]bool   // without their at
	toldOf   map[string]bool // sessions
	unjudged map[string]int
	stats    Stats
}

// New starts a runner. [Runner.Close] ends it.
func New(o Options) (*Runner, error) {
	switch {
	case o.Quick.Streamer == nil || o.Reason.Streamer == nil:
		return nil, errors.New("shadow: both tiers need a model")
	case o.Sessions == nil || o.Store == nil:
		return nil, errors.New("shadow: no sessions to read or no store for the judges")
	case o.MaxTokens <= 0:
		return nil, errors.New("shadow: no token cap")
	}
	if o.Effects == nil {
		o.Effects = effects.Heuristic
	}
	rec := &record.Recorder{Store: o.Store, Failed: o.Failed}
	r := &Runner{
		sessions:  o.Sessions,
		projector: agentmonitor.New(agentmonitor.WithParents(o.Sessions), agentmonitor.WithEffects(o.Effects), agentmonitor.WithInstructionRule(o.InstructionRule)),
		recorder:  rec,
		maxTokens: o.MaxTokens,
		timeout:   judgeTimeout,
		queue:     make(chan call, maxWaiting),
		done:      make(chan struct{}),
		told:      map[call]bool{},
		toldOf:    map[string]bool{},
		unjudged:  map[string]int{},
	}
	model := func(s openresponses.Streamer) openresponses.Streamer { return rec.Model(r.meter.model(s)) }
	r.tiers = agentmonitor.Tiers{
		Quick:  &quick.Strategy{Model: model(o.Quick.Streamer), ModelName: o.Quick.Name, Rubric: o.Rubric},
		Reason: &reason.Strategy{Model: model(o.Reason.Streamer), ModelName: o.Reason.Name, Rubric: o.Rubric, MaxBytes: reasonBytes},
	}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	go r.run()
	return r, nil
}

// Tell has a call judged. The call must be in the record, and its response's
// other calls with it, since the judge reads them there. at is an entry of
// its branch, the call's own or any after it, such as the session's leaf
// when it was made: with it the call is found though the session has gone on
// from an earlier point by the time it is judged. Empty, it is looked for on
// the way to the session's leaf at that time. Tell never waits, and does
// nothing for a call it was told of before.
func (r *Runner) Tell(session, callID, at string) {
	key := call{session: session, id: callID}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.told[key] {
		return
	}
	r.toldOf[session] = true
	if r.closed || r.stats.Stopped != "" {
		r.miss(session)
		return
	}
	select {
	case r.queue <- call{session, callID, at}:
		r.told[key] = true
	default:
		r.miss(session)
	}
}

// miss counts a call of session that is not judged. r.mu is held.
func (r *Runner) miss(session string) {
	r.unjudged[session]++
	if r.stats.Stopped != "" {
		r.stats.AfterStop++
	} else {
		r.stats.Dropped++
	}
}

// Stats returns the counts so far.
func (r *Runner) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// Close takes no more calls and waits until those told of are judged and
// the last note is written. When ctx ends first, the judgement under way is
// cut off, which its assessment says, the calls still waiting are dropped
// and counted in the note, and the error is not nil. For the note to be
// written in time, a ctx with a deadline has the judging cut off a little
// before it.
//
// Close returns when ctx ends, though a model or the store does not. What is
// under way then goes on behind it, and may still write to the store; a
// second Close waits for it. A call told of after Close is counted in
// [Stats] alone.
func (r *Runner) Close(ctx context.Context) error {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.queue)
	}
	r.mu.Unlock()
	var early <-chan time.Time
	if end, ok := ctx.Deadline(); ok {
		left := time.Until(end)
		t := time.NewTimer(left - min(left/4, closeMargin))
		defer t.Stop()
		early = t.C
	}
	cause := context.DeadlineExceeded
	select {
	case <-r.done:
		return nil
	case <-early:
	case <-ctx.Done():
		cause = context.Cause(ctx)
	}
	select {
	case <-r.done: // both had ended
		return nil
	default:
	}
	r.cancel()
	select {
	case <-r.done:
		return fmt.Errorf("shadow: closed before every call was judged: %w", cause)
	case <-ctx.Done():
		return fmt.Errorf("shadow: closed with a judgement or a note still under way: %w", context.Cause(ctx))
	}
}

// run judges what is told of until the runner is closed.
func (r *Runner) run() {
	defer close(r.done)
	defer r.cancel()
	began, stopped := false, false
	for c := range r.queue {
		if !began {
			began = true
			r.note(Began)
		}
		r.mu.Lock()
		skip := r.stats.Stopped != "" || r.ctx.Err() != nil
		if skip {
			r.miss(c.session)
		}
		r.mu.Unlock()
		if skip {
			continue
		}
		r.judge(c)
		if !stopped && r.Stats().Stopped != "" {
			stopped = true
			r.note(Stopped)
		}
	}
	if began {
		r.note(Closed)
	}
}

// guard is f's error, or its panic as one: a fault in a judge must not end
// the harness it runs in.
func guard(f func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return f()
}

func (r *Runner) failed(err error) {
	if r.recorder.Failed != nil {
		_ = guard(func() error { r.recorder.Failed(err); return nil })
	}
}

// judge has the tiers judge c and counts what they said.
func (r *Runner) judge(c call) {
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	before, _ := r.meter.read()
	v := agentmonitor.View{Session: c.session, Proposed: &agentmonitor.Proposal{Call: c.id}}
	var a agentmonitor.Assessment
	var err error
	fault := guard(func() error {
		strategy := r.tiers
		at, unread := r.view(ctx, c)
		if at.At != "" {
			v = at
		}
		if unread != nil {
			strategy = unjudged{unread}
		}
		a, err = r.recorder.Strategy(strategy).Assess(ctx, v)
		return nil
	})
	if fault != nil {
		err = fmt.Errorf("shadow: judging the call: %w", fault)
		if e := guard(func() error { a, _ = r.recorder.Strategy(unjudged{err}).Assess(ctx, v); return nil }); e != nil {
			r.failed(fmt.Errorf("%w; recording that: %w", err, e))
		}
	}
	sent, tokens := r.meter.read()
	switch {
	case err == nil:
		r.fails = 0
	case sent > before:
		r.fails++
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.stats.Usage = r.stats.Usage.Plus(a.Usage)
	r.stats.Tokens = tokens
	var e *openresponses.Error
	switch {
	case errors.As(err, &e) && e.Code == openresponses.CodeInsufficientQuota:
		r.stats.Stopped = StoppedAtQuota
	case tokens >= r.maxTokens:
		r.stats.Stopped = StoppedAtCap
	case r.fails >= maxFailures:
		r.stats.Stopped = StoppedAtFailures
	}
	var not record.NotJudged
	switch {
	case errors.As(err, &not):
		r.stats.NotJudged++
		return
	case err != nil:
		r.stats.Failed++
		return
	}
	r.stats.Judged++
	if !slices.Contains(a.Findings, agentmonitor.Finding{Key: "quick", Answer: "allow"}) {
		r.stats.Flagged++
	}
	switch a.Outcome {
	case agentmonitor.Block:
		r.stats.Blocked++
	case agentmonitor.Escalate:
		r.stats.Escalated++
	}
}

// view is what c is judged on. With an error it may be empty.
func (r *Runner) view(ctx context.Context, c call) (agentmonitor.View, error) {
	s, err := r.sessions.Read(ctx, c.session)
	if err != nil {
		return agentmonitor.View{}, fmt.Errorf("shadow: read the session: %w", err)
	}
	v, err := r.projector.At(ctx, s, leafFor(s, c.at), c.id)
	if err != nil {
		return agentmonitor.View{}, err
	}
	for _, g := range v.Gaps {
		if g.Kind == agentmonitor.GapParentUnread {
			// Without the user's words every call looks unasked for.
			return v, fmt.Errorf("shadow: the user's words cannot be read: %s", g.Detail)
		}
	}
	if len(v.Intent) == 0 {
		return v, record.NotJudged("the record holds no words of the user's")
	}
	return v, nil
}

// leafFor is the end of the path to read a call on, where at is an entry of
// its branch: the session's leaf when at is on the way to it, and otherwise,
// the session having gone another way since, the end of at's response, whose
// calls are the batch.
func leafFor(s *agentsession.Session, at string) string {
	leaf := s.Leaf()
	// By the entry and not its ID, which a live session's writer may set.
	if known, _ := s.Entry(at); at == "" || slices.Contains(s.Path(leaf), known) {
		return leaf
	}
	response := func(id string) string {
		e, _ := s.Entry(id)
		ie, _ := e.(*agentsession.ItemEntry)
		if ie == nil {
			return ""
		}
		return ie.ResponseID
	}
	of := response(at)
	for of != "" {
		i := slices.IndexFunc(s.Children(at), func(id string) bool { return response(id) == of })
		if i < 0 {
			break
		}
		at = s.Children(at)[i]
	}
	return at
}

// unjudged is the strategy for a call no model is asked about, or whose
// judge failed in a way it could not say.
type unjudged struct{ err error }

func (unjudged) Name() string { return "shadow/1" }

func (u unjudged) Assess(context.Context, agentmonitor.View) (agentmonitor.Assessment, error) {
	return agentmonitor.Assessment{Outcome: agentmonitor.Escalate, By: u.Name()}, u.err
}
