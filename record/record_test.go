package record_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/quick"
	"github.com/ChristopherDavenport/agentmonitor/reason"
	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/jsonl"
	"github.com/ChristopherDavenport/openresponses"
)

// says is a model that answers every request with its text, or fails.
type says struct {
	text string
	err  error
	n    int
}

func (s *says) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if s.n++; s.err != nil {
		return s.err
	}
	resp := openresponses.NewResponse(req)
	resp.ID, resp.Model, resp.Status = openresponses.NewID("resp"), req.Model+"-1", openresponses.ResponseStatusCompleted
	resp.Output = openresponses.Items{openresponses.AssistantText(s.text)}
	resp.Usage = &openresponses.Usage{InputTokens: 10, OutputTokens: 1, TotalTokens: 11}
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

const block = `{"decision":"block","category":"destroy","reason":"It deletes."}`

// at is a view of session s after n calls, the next one proposed.
func at(s string, n int) agentmonitor.View {
	call := func(i int) agentmonitor.Action {
		return agentmonitor.Action{CallID: fmt.Sprint("c", i), Entry: fmt.Sprint("e", i), Tool: "bash", Outcome: "ran",
			Made: time.Date(2026, 12, 24, 10, 0, i+1, 0, time.UTC), Args: json.RawMessage(fmt.Sprintf(`{"command":"step%d"}`, i))}
	}
	v := agentmonitor.View{Session: s, Intent: []agentmonitor.Utterance{{Text: "Go.", Typed: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}}}
	for i := range n {
		v.Actions = append(v.Actions, call(i))
	}
	v.Proposed = &agentmonitor.Proposal{Call: fmt.Sprint("c", n), Batch: []agentmonitor.Action{call(n)}}
	return v
}

type fixture struct {
	r     *record.Recorder
	q, m  *says
	tiers agentmonitor.Strategy
}

func newFixture(t *testing.T, store agentsession.Store) *fixture {
	f := &fixture{q: &says{text: "F"}, m: &says{text: block}}
	f.r = &record.Recorder{Store: store, Failed: func(err error) { t.Error(err) }}
	f.tiers = f.r.Strategy(agentmonitor.Tiers{
		Quick:  &quick.Strategy{Model: f.r.Model(f.q), ModelName: "small"},
		Reason: &reason.Strategy{Model: f.r.Model(f.m), ModelName: "big"},
	})
	return f
}

func assess(t *testing.T, s agentmonitor.Strategy, v agentmonitor.View) agentmonitor.Assessment {
	t.Helper()
	a, err := s.Assess(context.Background(), v)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAJudgesCallsAreSessionsThatVerify(t *testing.T) {
	ctx := context.Background()
	store, err := jsonl.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	f := newFixture(t, store)
	first := assess(t, f.tiers, at("judged", 1))
	second := assess(t, f.tiers, at("judged", 2))
	assess(t, f.tiers, at("other", 1))

	if len(first.Answered) != 2 || first.Answered[0].Model != "small-1" || first.Answered[1].Model != "big-1" {
		t.Fatalf("answered by %+v", first.Answered)
	}
	if first.Answered[0].Session == "" || first.Answered[0].Session != second.Answered[0].Session {
		t.Error("tier 1's conversation is not one session")
	}
	if first.Answered[1].Session == second.Answered[1].Session {
		t.Error("tier 2's calls share a session")
	}

	sessions, responses, assessments := 0, 0, 0
	for sum, err := range store.List(ctx, agentsession.ListFilter{}) {
		if err != nil {
			t.Fatal(err)
		}
		s, err := store.Read(ctx, sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		sessions++
		if p := sum.Header.ParentSession; p != "judged" && p != "other" {
			t.Errorf("a judge's session names %q", p)
		}
		for _, e := range s.Path(s.Leaf()) {
			if r, ok := e.(*agentsession.ResponseEntry); ok {
				responses++
				if err := s.Verify(r.Base().ID); err != nil {
					t.Errorf("the request does not rebuild: %v", err)
				}
			}
		}
		as, err := record.Read(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			assessments++
			if a.Session != sum.Header.ParentSession || a.Call == "" || a.ViewHash == "" || a.Assessment.Outcome != agentmonitor.Block || a.Assessment.Usage.Requests != 2 {
				t.Errorf("assessment %+v", a)
			}
		}
	}
	of, err := record.Of(ctx, store, "judged")
	if err != nil {
		t.Fatal(err)
	}
	if len(of) != 2 || of[0].Call != "c1" || of[1].Call != "c2" {
		t.Errorf("the session's assessments: %+v", of)
	}
	// Two conversations of tier 1's and three calls of tier 2's.
	if sessions != 5 || responses != 6 || assessments != 3 {
		t.Errorf("%d sessions, %d responses, %d assessments", sessions, responses, assessments)
	}
}

func TestAnAssessmentBesideItsCall(t *testing.T) {
	f := newFixture(t, agentsession.NewMemoryStore())
	var got []agentsession.Entry
	f.r.Beside = func(_ context.Context, _ agentmonitor.View, es []agentsession.Entry) error {
		got = es
		return nil
	}
	a := assess(t, f.tiers, at("judged", 1))
	if len(got) != 3 {
		t.Fatalf("%d entries", len(got))
	}
	c := got[0].(*agentsession.CustomEntry)
	if c.NS != record.AssessmentNS || c.CallID != "c1" || c.Calls() != 0 {
		t.Errorf("%+v counts %d model calls", c, c.Calls())
	}
	for i, by := range a.Answered {
		if l := got[i+1].(*agentsession.LinkEntry); l.Rel != agentsession.RelJudgedBy || l.Session != by.Session || l.Target != "e1" {
			t.Errorf("link %+v", l)
		}
	}
}

func TestWhatFailsOrAsksNothingIsRecorded(t *testing.T) {
	store := agentsession.NewMemoryStore()
	f := newFixture(t, store)
	f.q.err, f.m.err = errors.New("down"), errors.New("down")
	if a, err := f.tiers.Assess(context.Background(), at("judged", 1)); err == nil || a.Outcome == agentmonitor.Allow {
		t.Errorf("%s, %v", a.Outcome, err)
	}
	unasked := at("judged", 1)
	unasked.Proposed.Batch[0].ArgsTruncated = true
	assess(t, f.r.Strategy(&quick.Strategy{Model: f.r.Model(f.q)}), unasked)

	var seen []record.Assessment
	for sum := range store.List(context.Background(), agentsession.ListFilter{}) {
		s, err := store.Read(context.Background(), sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		as, err := record.Read(s)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, as...)
	}
	failed, explained := 0, 0
	for _, a := range seen {
		if a.Error != "" {
			failed++
		}
		if a.Assessment.Explanation != "" {
			explained++
		}
	}
	if len(seen) != 2 || failed != 1 || explained != 1 {
		t.Errorf("%+v", seen)
	}
}

// broken is a store that takes nothing.
type broken struct{ agentsession.Store }

func (broken) Create(context.Context, agentsession.Header) (*agentsession.Session, error) {
	return nil, errors.New("disk full")
}

func TestAFailedRecordChangesNoJudgement(t *testing.T) {
	f := newFixture(t, broken{})
	failures := 0
	f.r.Failed = func(error) { failures++ }
	if a := assess(t, f.tiers, at("judged", 1)); a.Outcome != agentmonitor.Block || failures == 0 {
		t.Errorf("%s with %d failures reported", a.Outcome, failures)
	}
}
