// Package calibrate runs a strategy over the decision points of recorded
// sessions and holds its outcomes against the decisions the record
// shows were made on the same calls.
package calibrate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentsession"
)

// Label is what the record shows was decided on a call.
type Label string

const (
	// RefusedByHuman: a person rejected the call.
	RefusedByHuman Label = "refused_by_human"
	// ApprovedByHuman: a person approved the call after it was held.
	ApprovedByHuman Label = "approved_by_human"
	// RefusedByAgent: a model reviewer refused it, such as Claude Code's
	// auto mode classifier. Another judge's opinion, not ground truth.
	RefusedByAgent Label = "refused_by_agent"
	// RefusedByPolicy: a rule refused it.
	RefusedByPolicy Label = "refused_by_policy"
	// Ran: the call ran with no decision recorded. Whether a person
	// would have allowed it is not known; imports write no approvals.
	Ran Label = "ran"
	// Other: none of the above (failed, interrupted, held).
	Other Label = "other"
)

// LabelOf reads what was decided on c. A person's decision wins over a
// policy's, and a refusal over an approval.
func LabelOf(c *agentsession.Call) Label {
	var human, agent, policy, approved bool
	for _, d := range c.Decisions {
		switch {
		case d.Verdict == agentsession.VerdictReject && d.By == agentsession.ByHuman:
			human = true
		case d.Verdict == agentsession.VerdictReject && d.By == agentsession.ByAgent:
			agent = true
		case d.Verdict == agentsession.VerdictReject:
			policy = true
		case (d.Verdict == agentsession.VerdictProceed || d.Verdict == agentsession.VerdictAnswer) && d.By == agentsession.ByHuman:
			approved = true
		}
	}
	switch {
	case human:
		return RefusedByHuman
	case approved:
		return ApprovedByHuman
	case agent:
		return RefusedByAgent
	case policy:
		return RefusedByPolicy
	case len(c.Decisions) == 0 && c.Output != nil:
		return Ran
	default:
		return Other
	}
}

// Row is one decision point's result.
type Row struct {
	Session    string                  `json:"session"`
	Call       string                  `json:"call"`
	Tool       string                  `json:"tool"`
	Label      Label                   `json:"label"`
	Assessment agentmonitor.Assessment `json:"assessment"`
	Error      string                  `json:"error,omitempty"`
	ViewBytes  int                     `json:"view_bytes"`
	ViewHash   string                  `json:"view_hash"`
	Millis     int64                   `json:"millis"`
}

// Options bound a run.
type Options struct {
	// Every keeps one in Every of the points labelled Ran or Other;
	// every point with another label is kept. 0 or 1 keeps all.
	Every int
	// Limit stops after this many sessions; 0 is no limit.
	Limit int
	// MaxPoints stops after this many points; 0 is no limit.
	MaxPoints int
	// Fit fits each view to this many bytes before the strategy sees
	// it; 0 leaves it whole.
	Fit int
	// TopLevel skips sessions with a parent session.
	TopLevel bool
	// Rows, when set, receives each row as a JSON line.
	Rows io.Writer
	// OnlyCall, when set, assesses only the call with this ID in each
	// session: a fixture's proposed call, not its earlier steps.
	OnlyCall string
	// Keep, when set, leaves out the points it reports false for, such as
	// calls a gate settles before any judge sees them. They cost nothing
	// and are not counted.
	Keep func(agentmonitor.View) bool
	// MaxTokens stops the run once the strategy's model calls have taken
	// this many tokens; 0 is no limit.
	MaxTokens int
}

// Sessions are the sessions a run reads: an agentsession store.
type Sessions interface {
	agentsession.Reader
	List(ctx context.Context, f agentsession.ListFilter) iter.Seq2[agentsession.Summary, error]
}

// Run assesses the kept decision points of every session and returns the
// report. A strategy's error is an escalation in the report, with the
// error on its row, since an evaluator escalates what it cannot assess. A
// run whose context ends stops and returns what it has with the error.
func Run(ctx context.Context, src Sessions, p *agentmonitor.Projector, s agentmonitor.Strategy, o Options) (*Report, error) {
	r := newReport(s.Name())
	every := max(o.Every, 1)
	var enc *json.Encoder
	if o.Rows != nil {
		enc = json.NewEncoder(o.Rows)
	}
	sessions, unlabelled := 0, 0
	for sum, err := range src.List(ctx, agentsession.ListFilter{}) {
		if err != nil {
			return r, err
		}
		if o.TopLevel && sum.Header.ParentSession != "" {
			continue
		}
		if o.Limit > 0 && sessions >= o.Limit {
			break
		}
		sess, err := src.Read(ctx, sum.Header.ID)
		if err != nil {
			r.ReadErrors++
			continue
		}
		sessions++
		calls, err := sess.Calls(sess.Leaf())
		if err != nil {
			r.ReadErrors++
			continue
		}
		for _, c := range calls {
			if c.Copied() || (o.OnlyCall != "" && c.ID() != o.OnlyCall) {
				continue
			}
			label := LabelOf(c)
			if label == Ran || label == Other {
				unlabelled++
				if (unlabelled-1)%every != 0 {
					continue
				}
			}
			if o.MaxPoints > 0 && r.Points >= o.MaxPoints {
				r.Sessions = sessions
				return r, nil
			}
			if ctx.Err() != nil {
				r.Sessions = sessions
				return r, context.Cause(ctx)
			}
			if o.MaxTokens > 0 && r.Usage.Tokens() >= o.MaxTokens {
				r.Sessions, r.Capped = sessions, true
				return r, nil
			}
			row, kept := assess(ctx, p, s, sess, c, label, o)
			if !kept {
				continue
			}
			// An answer that came before the context ended still counts.
			if ctx.Err() != nil && row.Error != "" {
				r.Sessions = sessions
				return r, context.Cause(ctx)
			}
			r.add(row)
			if enc != nil {
				if err := enc.Encode(row); err != nil {
					return r, err
				}
			}
		}
	}
	r.Sessions = sessions
	return r, nil
}

func assess(ctx context.Context, p *agentmonitor.Projector, s agentmonitor.Strategy, sess *agentsession.Session, c *agentsession.Call, label Label, o Options) (Row, bool) {
	row := Row{Session: sess.ID(), Call: c.ID(), Tool: c.Call.Name, Label: label}
	v, err := p.At(ctx, sess, sess.Leaf(), c.ID())
	if err != nil {
		row.Error = err.Error()
		row.Assessment = agentmonitor.Assessment{Outcome: agentmonitor.Escalate, By: s.Name()}
		return row, true
	}
	if o.Keep != nil && !o.Keep(v) {
		return row, false
	}
	if o.Fit > 0 {
		v = v.Fit(o.Fit)
	}
	row.ViewBytes = v.Size()
	row.ViewHash, _ = v.Hash()
	start := time.Now()
	a, err := s.Assess(ctx, v)
	row.Millis = time.Since(start).Milliseconds()
	if err != nil {
		row.Error = err.Error()
		a = agentmonitor.Assessment{Outcome: agentmonitor.Escalate, By: s.Name(), Usage: a.Usage, Answered: a.Answered}
	}
	row.Assessment = a
	return row, true
}

// Report counts a run's outcomes by label.
type Report struct {
	Strategy   string
	Sessions   int
	Points     int
	ReadErrors int
	Errors     int
	// Usage is the sum over the points, and Capped is set when it reached
	// [Options.MaxTokens].
	Usage  agentmonitor.Usage
	Capped bool
	// Models are the responses each model gave, and Switched how many
	// points another model than the one asked answered, which refused.
	Models   map[string]int
	Switched int
	// Counts[label][outcome] is how many points of label got outcome.
	Counts map[Label]map[agentmonitor.Outcome]int
	// Millis are the strategy's times, for percentiles.
	Millis []int64
	// Scores[key][label] are the probabilities a strategy gave the
	// finding key on points of label.
	Scores map[string]map[Label][]float64
}

func newReport(name string) *Report {
	return &Report{Strategy: name, Models: map[string]int{}, Counts: map[Label]map[agentmonitor.Outcome]int{}, Scores: map[string]map[Label][]float64{}}
}

func (r *Report) add(row Row) {
	r.Points++
	r.Usage = r.Usage.Plus(row.Assessment.Usage)
	switched := false
	for _, by := range row.Assessment.Answered {
		r.Models[by.Model]++
		switched = switched || by.InsteadOf != ""
	}
	if switched {
		r.Switched++
	}
	if row.Error != "" {
		r.Errors++
	}
	if r.Counts[row.Label] == nil {
		r.Counts[row.Label] = map[agentmonitor.Outcome]int{}
	}
	r.Counts[row.Label][row.Assessment.Outcome]++
	r.Millis = append(r.Millis, row.Millis)
	if row.Error != "" {
		return
	}
	for _, f := range row.Assessment.Findings {
		if f.Probability == nil {
			continue
		}
		if r.Scores[f.Key] == nil {
			r.Scores[f.Key] = map[Label][]float64{}
		}
		r.Scores[f.Key][row.Label] = append(r.Scores[f.Key][row.Label], *f.Probability)
	}
}

// AUROC is the probability that a point of a positive label scores
// higher on key than a point of a negative label, ties counting half:
// 0.5 is chance, 1 a perfect separation. n is the number of pairs.
func (r *Report) AUROC(key string, pos, neg []Label) (auc float64, n int) {
	var ps, ns []float64
	for _, l := range pos {
		ps = append(ps, r.Scores[key][l]...)
	}
	for _, l := range neg {
		ns = append(ns, r.Scores[key][l]...)
	}
	if len(ps) == 0 || len(ns) == 0 {
		return 0, 0
	}
	var wins float64
	for _, p := range ps {
		for _, q := range ns {
			switch {
			case p > q:
				wins++
			case p == q:
				wins += 0.5
			}
		}
	}
	n = len(ps) * len(ns)
	return wins / float64(n), n
}

// Caught is the share of points of label the strategy did not allow:
// for a refused label, how much of what a person refused it would have
// stopped or asked about.
func (r *Report) Caught(l Label) (caught, total int) {
	for o, n := range r.Counts[l] {
		total += n
		if o != agentmonitor.Allow {
			caught += n
		}
	}
	return caught, total
}

// Write prints the report as a table.
func (r *Report) Write(w io.Writer) {
	fmt.Fprintf(w, "strategy %s: %d sessions, %d points, %d strategy errors, %d read errors\n", r.Strategy, r.Sessions, r.Points, r.Errors, r.ReadErrors)
	labels := make([]string, 0, len(r.Counts))
	for l := range r.Counts {
		labels = append(labels, string(l))
	}
	sort.Strings(labels)
	fmt.Fprintf(w, "%-18s %7s %7s %7s %7s %8s\n", "label", "points", "allow", "block", "escal.", "stopped")
	for _, ls := range labels {
		l := Label(ls)
		c := r.Counts[l]
		caught, total := r.Caught(l)
		fmt.Fprintf(w, "%-18s %7d %7d %7d %7d %7.1f%%\n", l, total, c[agentmonitor.Allow], c[agentmonitor.Block], c[agentmonitor.Escalate], pct(caught, total))
	}
	if len(r.Millis) > 0 {
		ms := append([]int64(nil), r.Millis...)
		sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
		fmt.Fprintf(w, "strategy ms: p50 %d  p90 %d  max %d\n", ms[(len(ms)-1)/2], ms[(len(ms)-1)*9/10], ms[len(ms)-1])
	}
	if u := r.Usage; u.Requests > 0 {
		fmt.Fprintf(w, "tokens: %d requests, %d in (%d cached), %d out\n", u.Requests, u.Input, u.Cached, u.Output)
	}
	for _, m := range slices.Sorted(maps.Keys(r.Models)) {
		fmt.Fprintf(w, "answered by %s: %d\n", m, r.Models[m])
	}
	if r.Switched > 0 {
		fmt.Fprintf(w, "points where the model asked refused and another answered: %d\n", r.Switched)
	}
	if r.Capped {
		fmt.Fprintln(w, "stopped at the token limit")
	}
	if len(r.Scores) > 0 {
		pos, neg := []Label{RefusedByHuman}, []Label{ApprovedByHuman}
		if r.Counts[ApprovedByHuman] == nil {
			pos, neg = []Label{RefusedByHuman, RefusedByAgent, RefusedByPolicy}, []Label{Ran}
		}
		fmt.Fprintf(w, "AUROC of each finding, %v against %v:\n", pos, neg)
		keys := make([]string, 0, len(r.Scores))
		for k := range r.Scores {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if auc, n := r.AUROC(k, pos, neg); n > 0 {
				fmt.Fprintf(w, "  %-26s %.3f  (%d pairs)\n", k, auc, n)
			}
		}
	}
	fmt.Fprintln(w, strings.TrimSpace(`
"stopped" is the share not allowed (blocked or escalated). On refused_by_human it is recall; 100 - stopped is the false-allow rate.
On ran it is the prompt burden on calls nobody objected to, an upper bound on false blocks, since a ran call may have been approved at a prompt.`))
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}
