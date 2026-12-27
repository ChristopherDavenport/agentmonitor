package shadow

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/ChristopherDavenport/openresponses"
)

// tokenBytes is about how many bytes of a request a token is.
const tokenBytes = 4

// meter counts the tokens of the requests sent through its models: an
// estimate by the request's size from the moment it is sent, and what the
// response reports in its place once it does. So a request that fails, or
// whose answer does not say what it took, still counts.
type meter struct {
	mu           sync.Mutex
	sent, tokens int
}

// read returns how many requests were sent and what they took.
func (m *meter) read() (sent, tokens int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sent, m.tokens
}

// model is s with its requests counted.
func (m *meter) model(s openresponses.Streamer) openresponses.Streamer { return metered{s, m} }

type metered struct {
	next openresponses.Streamer
	m    *meter
}

func (s metered) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	estimate := 1
	if data, err := json.Marshal(req); err == nil {
		estimate += len(data) / tokenBytes
	}
	s.m.mu.Lock()
	s.m.sent++
	s.m.tokens += estimate
	s.m.mu.Unlock()
	acc := &openresponses.Accumulator{}
	err := s.next.CreateStream(ctx, req, openresponses.EventSinkFunc(func(ev openresponses.StreamEvent) error {
		acc.Add(ev)
		return sink.Send(ev)
	}))
	if resp := acc.Response(); resp != nil && resp.Usage != nil {
		if used := resp.Usage.InputTokens + resp.Usage.OutputTokens; used > 0 {
			s.m.mu.Lock()
			s.m.tokens += used - estimate
			s.m.mu.Unlock()
		}
	}
	return err
}
