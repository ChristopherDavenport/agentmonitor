package agentmonitor

import (
	"context"
	"iter"

	"github.com/ChristopherDavenport/agentsession"
)

// Follow yields a view for each function call appended to the session id
// while it is followed: the view an evaluator judges the call on, cut at
// the call. It reads through the follower alone, so it works beside the
// session's writer, in another process if need be, and never touches the
// acting agent's context.
//
// A call is yielded as it is appended, so the batch of a response whose
// calls are still arriving holds the calls appended so far. Calls the
// session held when following began are not yielded; after a reset, the
// calls already yielded are not yielded again.
func (p *Projector) Follow(ctx context.Context, f agentsession.Follower, id string) iter.Seq2[View, error] {
	return func(yield func(View, error) bool) {
		seen := map[string]bool{}
		for ch, err := range f.Follow(ctx, id, "") {
			if err != nil {
				yield(View{}, err)
				return
			}
			switch ch.Kind {
			case agentsession.Snapshot, agentsession.Reset:
				for _, e := range ch.Session.Entries() {
					if fc := functionCall(e); fc != nil {
						seen[fc.CallID] = true
					}
				}
			case agentsession.Appended:
				fc := functionCall(ch.Entry)
				if fc == nil || seen[fc.CallID] {
					continue
				}
				seen[fc.CallID] = true
				if !yield(p.At(ctx, ch.Session, ch.ID, fc.CallID)) {
					return
				}
			}
		}
	}
}
