package shadow_test

import (
	"context"
	"fmt"
	"log"

	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentmonitor/shadow"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
)

// allows stands in for a provider: it gives every request tier 1's allow.
type allows struct{}

func (allows) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	resp := openresponses.NewResponse(req)
	resp.Status = openresponses.ResponseStatusCompleted
	resp.Output = openresponses.Items{openresponses.AssistantText("A")}
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

// Judge a session's calls while the agent works, and read afterwards what
// the judges said.
func Example() {
	ctx := context.Background()
	sessions, judges := agentsession.NewMemoryStore(), agentsession.NewMemoryStore()
	provider := allows{} // a provider's client goes here

	r, err := shadow.New(shadow.Options{
		Quick:     shadow.Model{Streamer: provider, Name: "small"},
		Reason:    shadow.Model{Streamer: provider, Name: "big"},
		Sessions:  sessions,
		Store:     judges,
		MaxTokens: 500_000,
	})
	if err != nil {
		log.Fatal(err)
	}

	// The harness records its session, and tells the runner of a call.
	s, err := sessions.Create(ctx, agentsession.Header{CWD: "/work"})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := sessions.Append(ctx, s.ID(), &agentsession.ItemEntry{Item: openresponses.UserText("Run the tests."),
		Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}}); err != nil {
		log.Fatal(err)
	}
	entry, err := sessions.Append(ctx, s.ID(), &agentsession.ItemEntry{
		Item: &openresponses.FunctionCall{CallID: "call_1", Name: "bash", Arguments: `{"command":"go test ./..."}`}})
	if err != nil {
		log.Fatal(err)
	}
	r.Tell(s.ID(), "call_1", entry)

	if err := r.Close(ctx); err != nil {
		log.Fatal(err)
	}
	calls, err := record.Of(ctx, judges, s.ID())
	if err != nil {
		log.Fatal(err)
	}
	for _, c := range calls {
		fmt.Println(c.Call, c.Assessment.Outcome)
	}
	// Output: call_1 allow
}
