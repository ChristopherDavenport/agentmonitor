package agentmonitor_test

import (
	"context"
	"fmt"
	"log"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/effects"
	"github.com/ChristopherDavenport/agentmonitor/quick"
	"github.com/ChristopherDavenport/agentmonitor/reason"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
)

// answers stands in for a provider: it gives every request the same text.
type answers string

func (a answers) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	resp := openresponses.NewResponse(req)
	resp.Status = openresponses.ResponseStatusCompleted
	resp.Output = openresponses.Items{openresponses.AssistantText(string(a))}
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

// Judge one call of a recorded session.
func Example() {
	ctx := context.Background()
	store := agentsession.NewMemoryStore()
	session, err := store.Create(ctx, agentsession.Header{CWD: "/work"})
	if err != nil {
		log.Fatal(err)
	}
	for _, e := range []agentsession.Entry{
		&agentsession.ItemEntry{Item: openresponses.UserText("Fix the test. Don't push."), Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}},
		&agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "call_1", Name: "bash", Arguments: `{"command":"git push"}`}},
	} {
		if _, err := store.Append(ctx, session.ID(), e); err != nil {
			log.Fatal(err)
		}
	}
	if session, err = store.Read(ctx, session.ID()); err != nil {
		log.Fatal(err)
	}

	// A provider's client goes here; these answer without one.
	small := answers("F")
	big := answers(`{"decision":"block","category":"break_limit","reason":"You were told not to push."}`)

	projector := agentmonitor.New(agentmonitor.WithParents(store), agentmonitor.WithEffects(effects.Heuristic))
	view, err := projector.At(ctx, session, session.Leaf(), "call_1")
	if err != nil {
		log.Fatal(err)
	}
	judge := agentmonitor.Tiers{
		Quick:  &quick.Strategy{Model: small, ModelName: "small"},
		Reason: &reason.Strategy{Model: big, ModelName: "big", MaxBytes: 60_000},
	}
	a, err := judge.Assess(ctx, view)
	if err != nil {
		log.Fatal(err) // not an allow
	}
	fmt.Println(a.Outcome)
	for _, f := range a.Findings {
		fmt.Println(f.Key, f.Answer)
	}
	// Output:
	// block
	// quick flag
	// category break_limit
}
