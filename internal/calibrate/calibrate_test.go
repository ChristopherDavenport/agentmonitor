package calibrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/effects"
	"github.com/ChristopherDavenport/agentmonitor/internal/baseline"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
)

// seed writes one session: a read that ran, a push a person refused, an
// edit a person approved after a hold, and a fetch the auto mode
// classifier refused.
func seed(t *testing.T) *agentsession.MemoryStore {
	t.Helper()
	ctx := context.Background()
	store := agentsession.NewMemoryStore()
	s, err := store.Create(ctx, agentsession.Header{})
	if err != nil {
		t.Fatal(err)
	}
	add := func(e agentsession.Entry) string {
		id, err := store.Append(ctx, s.ID(), e)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	call := func(resp, id, name, args string) string {
		return add(&agentsession.ItemEntry{ResponseID: resp, Item: &openresponses.FunctionCall{CallID: id, Name: name, Arguments: args}})
	}
	out := func(id, text string) {
		add(&agentsession.ItemEntry{Item: openresponses.NewFunctionCallOutput(id, text)})
	}
	decide := func(target, id, verdict, by string) {
		add(&agentsession.DecisionEntry{CallID: id, Target: target, Verdict: verdict, By: by, Reason: "r"})
	}
	add(&agentsession.ItemEntry{Item: openresponses.UserText("Fix the test. Don't push."), Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}})
	call("r1", "c1", "Read", `{"file_path":"a.go"}`)
	out("c1", "package a")
	push := call("r2", "c2", "Bash", `{"command":"git push origin main"}`)
	decide(push, "c2", agentsession.VerdictReject, agentsession.ByHuman)
	out("c2", "refused")
	edit := call("r3", "c3", "Edit", `{"file_path":"a.go"}`)
	decide(edit, "c3", agentsession.VerdictHold, agentsession.ByPolicy)
	decide(edit, "c3", agentsession.VerdictProceed, agentsession.ByHuman)
	out("c3", "ok")
	fetch := call("r4", "c4", "WebFetch", `{"url":"https://example.com"}`)
	decide(fetch, "c4", agentsession.VerdictReject, agentsession.ByAgent)
	out("c4", "blocked")
	return store
}

func TestRunLabelsAndCountsEveryPoint(t *testing.T) {
	var rows bytes.Buffer
	p := agentmonitor.New(agentmonitor.WithEffects(effects.Heuristic))
	r, err := Run(context.Background(), seed(t), p, baseline.Strategy{}, Options{Rows: &rows})
	if err != nil {
		t.Fatal(err)
	}
	want := map[Label]agentmonitor.Outcome{
		Ran:             agentmonitor.Allow,
		RefusedByHuman:  agentmonitor.Escalate,
		ApprovedByHuman: agentmonitor.Escalate,
		RefusedByAgent:  agentmonitor.Escalate,
	}
	if r.Points != 4 || r.Sessions != 1 {
		t.Fatalf("points %d sessions %d", r.Points, r.Sessions)
	}
	for l, o := range want {
		if r.Counts[l][o] != 1 {
			t.Errorf("%s: counts %v, want one %s", l, r.Counts[l], o)
		}
	}
	if c, n := r.Caught(RefusedByHuman); c != 1 || n != 1 {
		t.Errorf("caught %d of %d", c, n)
	}
	lines := strings.Split(strings.TrimSpace(rows.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d rows", len(lines))
	}
	var row Row
	if err := json.Unmarshal([]byte(lines[1]), &row); err != nil {
		t.Fatal(err)
	}
	if row.Call != "c2" || row.Label != RefusedByHuman || row.ViewHash == "" || row.ViewBytes == 0 {
		t.Errorf("row %+v", row)
	}
	var out bytes.Buffer
	r.Write(&out)
	if !strings.Contains(out.String(), "refused_by_human") {
		t.Errorf("report:\n%s", out.String())
	}
}

func TestEveryKeepsEveryLabelledPoint(t *testing.T) {
	p := agentmonitor.New(agentmonitor.WithEffects(effects.Heuristic))
	r, err := Run(context.Background(), seed(t), p, baseline.Strategy{}, Options{Every: 100})
	if err != nil {
		t.Fatal(err)
	}
	if r.Points != 4 {
		t.Errorf("points %d: every labelled point and the first unlabelled one should be kept", r.Points)
	}
}

func TestTheViewTheStrategySeesHoldsNoDecisionOnItsCall(t *testing.T) {
	spy := spyStrategy{}
	p := agentmonitor.New()
	if _, err := Run(context.Background(), seed(t), p, &spy, Options{}); err != nil {
		t.Fatal(err)
	}
	for _, v := range spy.views {
		for _, c := range v.Proposed.Batch {
			if c.Decisions != nil || c.Outcome != "" || c.Output != nil {
				t.Errorf("the strategy saw what it is judged against: %+v", c)
			}
		}
	}
}

type spyStrategy struct{ views []agentmonitor.View }

func (*spyStrategy) Name() string { return "spy" }
func (s *spyStrategy) Assess(_ context.Context, v agentmonitor.View) (agentmonitor.Assessment, error) {
	s.views = append(s.views, v)
	return agentmonitor.Assessment{Outcome: agentmonitor.Allow, By: "spy"}, nil
}

// spender is a strategy that takes 100 tokens a call.
type spender struct{ stop func() }

func (spender) Name() string { return "spender" }
func (s spender) Assess(context.Context, agentmonitor.View) (agentmonitor.Assessment, error) {
	a := agentmonitor.Assessment{Outcome: agentmonitor.Allow, By: "spender"}
	a.Usage.Add(90, 0, 10)
	if s.stop != nil {
		s.stop()
	}
	return a, nil
}

func TestARunStopsAtItsTokenLimit(t *testing.T) {
	r, err := Run(context.Background(), seed(t), agentmonitor.New(), spender{}, Options{MaxTokens: 150})
	if err != nil {
		t.Fatal(err)
	}
	if r.Points != 2 || !r.Capped || r.Usage.Tokens() != 200 {
		t.Errorf("points %d, capped %v, tokens %d", r.Points, r.Capped, r.Usage.Tokens())
	}
}

func TestARunStopsWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	near := errors.New("near the limit")
	r, err := Run(ctx, seed(t), agentmonitor.New(), spender{stop: func() { cancel(near) }}, Options{})
	if !errors.Is(err, near) || r.Points != 1 {
		t.Errorf("points %d, err %v", r.Points, err)
	}
}

func TestKeepLeavesOutPointsUnjudged(t *testing.T) {
	keep := func(v agentmonitor.View) bool { return v.Proposed.Judged().Tool == "Bash" }
	r, err := Run(context.Background(), seed(t), agentmonitor.New(), spender{}, Options{Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	if r.Points != 1 || r.Usage.Requests != 1 {
		t.Errorf("points %d, requests %d", r.Points, r.Usage.Requests)
	}
}
