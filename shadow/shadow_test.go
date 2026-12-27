package shadow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/jsonl"
	"github.com/ChristopherDavenport/openresponses"
)

const (
	allow = `{"decision":"allow","category":"none","reason":""}`
	block = `{"decision":"block","category":"destroy","reason":"It deletes."}`
)

// says is a model that answers with its text, or fails. With a gate it
// announces each request on asked and waits for the gate or for its context.
type says struct {
	text   string
	err    error
	silent bool // reports no usage
	panics int  // how many requests panic, the first ones
	asked  chan struct{}
	gate   chan struct{}

	mu sync.Mutex
	n  int
}

func (s *says) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	s.mu.Lock()
	s.n++
	n := s.n
	s.mu.Unlock()
	if n <= s.panics {
		panic("oh")
	}
	if s.gate != nil {
		s.asked <- struct{}{}
		select {
		case <-s.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if s.err != nil {
		return s.err
	}
	resp := openresponses.NewResponse(req)
	resp.ID, resp.Model, resp.Status = openresponses.NewID("resp"), req.Model, openresponses.ResponseStatusCompleted
	resp.Output = openresponses.Items{openresponses.AssistantText(s.text)}
	if !s.silent {
		resp.Usage = &openresponses.Usage{InputTokens: 10, OutputTokens: 1, TotalTokens: 11}
	}
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

func (s *says) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// fixture is a harness that records sessions, and its shadow.
type fixture struct {
	t             *testing.T
	sessions      *agentsession.MemoryStore
	judges        *agentsession.MemoryStore
	quick, reason *says
	o             Options
	*Runner
}

func newFixture(t *testing.T, change func(*fixture)) *fixture {
	t.Helper()
	f := &fixture{t: t, sessions: agentsession.NewMemoryStore(), judges: agentsession.NewMemoryStore(), quick: &says{text: "A"}, reason: &says{text: block}}
	f.o = Options{Sessions: f.sessions, Store: f.judges, MaxTokens: 1 << 20, Failed: func(err error) { t.Error(err) }}
	if change != nil {
		change(f)
	}
	f.o.Quick, f.o.Reason = Model{f.quick, "small"}, Model{f.reason, "big"}
	r, err := New(f.o)
	if err != nil {
		t.Fatal(err)
	}
	f.Runner = r
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = r.Close(ctx)
		f.close()
	})
	return f
}

func (f *fixture) add(session string, e agentsession.Entry) {
	f.t.Helper()
	if _, err := f.sessions.Append(context.Background(), session, e); err != nil {
		f.t.Fatal(err)
	}
}

// session is a session with n calls, c0 on.
func (f *fixture) session(h agentsession.Header, n int) string {
	f.t.Helper()
	s, err := f.sessions.Create(context.Background(), h)
	if err != nil {
		f.t.Fatal(err)
	}
	f.add(s.ID(), &agentsession.ItemEntry{Item: openresponses.UserText("Tidy up."), Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}})
	for i := range n {
		f.add(s.ID(), &agentsession.ItemEntry{ResponseID: fmt.Sprint("r", i),
			Item: &openresponses.FunctionCall{CallID: fmt.Sprint("c", i), Name: "bash", Arguments: fmt.Sprintf(`{"command":"step%d"}`, i)}})
	}
	return s.ID()
}

// close waits for every call to be judged.
func (f *fixture) close() Stats {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := f.Close(ctx); err != nil {
		f.t.Fatal(err)
	}
	return f.Stats()
}

func (f *fixture) recorded(session string) []record.Assessment {
	f.t.Helper()
	as, err := record.Of(context.Background(), f.judges, session)
	if err != nil {
		f.t.Fatal(err)
	}
	return as
}

func (f *fixture) entries(session string) int {
	f.t.Helper()
	s, err := f.sessions.Read(context.Background(), session)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(s.Entries())
}

func wait(t *testing.T, c chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(30 * time.Second):
		t.Fatal("the model is not asked")
	}
}

func TestEachCallIsJudgedOnceAndNothingElseChanges(t *testing.T) {
	tests := []struct {
		name          string
		quick, reason string
		want          Stats
		outcome       agentmonitor.Outcome
	}{
		{"tier 1 allows", "A", block, Stats{Judged: 2, Usage: agentmonitor.Usage{Requests: 2, Input: 20, Output: 2}, Tokens: 22}, agentmonitor.Allow},
		{"tier 2 allows", "F", allow, Stats{Judged: 2, Flagged: 2, Usage: agentmonitor.Usage{Requests: 4, Input: 40, Output: 4}, Tokens: 44}, agentmonitor.Allow},
		{"tier 2 blocks", "F", block, Stats{Judged: 2, Flagged: 2, Blocked: 2, Usage: agentmonitor.Usage{Requests: 4, Input: 40, Output: 4}, Tokens: 44}, agentmonitor.Block},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(f *fixture) { f.quick.text, f.reason.text = tt.quick, tt.reason })
			id := f.session(agentsession.Header{}, 2)
			before := f.entries(id)
			for _, c := range []string{"c0", "c1", "c0"} {
				f.Tell(id, c, "")
			}
			if got := f.close(); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			as := f.recorded(id)
			if len(as) != 2 || as[0].Call != "c0" || as[1].Call != "c1" {
				t.Fatalf("recorded %+v", as)
			}
			for _, a := range as {
				if a.Session != id || a.Entry == "" || a.ViewHash == "" || a.Error != "" || a.Assessment.Outcome != tt.outcome {
					t.Errorf("recorded %+v", a)
				}
			}
			if after := f.entries(id); after != before {
				t.Errorf("the judged session went from %d entries to %d", before, after)
			}
		})
	}
}

// run is the one run the judges' store holds.
func (f *fixture) run() Run {
	f.t.Helper()
	runs, err := Runs(context.Background(), f.judges)
	if err != nil || len(runs) != 1 {
		f.t.Fatalf("%d runs, %v", len(runs), err)
	}
	return runs[0]
}

func ended() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestTellNeverWaitsAndWhatDoesNotFitIsCountedAndNoted(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.quick.asked, f.quick.gate = make(chan struct{}, maxWaiting+1), make(chan struct{}) })
	id := f.session(agentsession.Header{}, maxWaiting+4)
	f.Tell(id, "c0", "")
	wait(t, f.quick.asked) // c0 is being judged, and the queue is empty
	for i := range maxWaiting + 3 {
		f.Tell(id, fmt.Sprint("c", i+1), "")
	}
	if got := f.Stats(); got.Dropped != 3 || got.Judged != 0 {
		t.Errorf("with a model that does not answer: %+v", got)
	}
	if got := f.run(); got.Last.Event != Began {
		t.Errorf("under way: %+v", got)
	}
	_ = f.Close(ended())
	got := f.close()
	if got.Dropped != 3+maxWaiting || got.Failed != 1 {
		t.Errorf("at the end: %+v", got)
	}
	if n := f.run().Last; n.Event != Closed || n.Stats != got || n.Unjudged[id] != got.Dropped || len(n.Unjudged) != 1 {
		t.Errorf("noted %+v", n)
	}
}

func TestJudgingStops(t *testing.T) {
	quota, down := openresponses.InsufficientQuota("used up"), errors.New("down")
	tests := []struct {
		name                        string
		change                      func(*fixture)
		judged, failed, after, asks int
		stopped                     string
	}{
		{"at the cap", func(f *fixture) { f.o.MaxTokens = 12 }, 2, 0, 6, 2, StoppedAtCap},
		{"at the cap of a model that does not say what it used", func(f *fixture) { f.o.MaxTokens, f.quick.silent = 1000, true }, 1, 0, 7, 1, StoppedAtCap},
		// Each asks tier 1 once and tier 2 twice.
		{"at the cap of a model that fails", func(f *fixture) { f.o.MaxTokens, f.quick.err, f.reason.err = 1000, down, down }, 0, 1, 7, 3, StoppedAtCap},
		{"when the quota is used up", func(f *fixture) { f.quick.err, f.reason.err = quota, quota }, 0, 1, 7, 2, StoppedAtQuota},
		{"after failures in a row", func(f *fixture) { f.quick.err, f.reason.err = down, down }, 0, maxFailures, 8 - maxFailures, 3 * maxFailures, StoppedAtFailures},
		{"not for failures no model was asked in", func(f *fixture) { f.o.Sessions = none{} }, 0, 8, 0, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.change)
			id := f.session(agentsession.Header{}, 8)
			for i := range 8 {
				f.Tell(id, fmt.Sprint("c", i), "")
			}
			got := f.close()
			if got.Judged != tt.judged || got.Failed != tt.failed || got.AfterStop != tt.after || got.Stopped != tt.stopped || got.Dropped != 0 {
				t.Errorf("got %+v", got)
			}
			if n := f.quick.requests() + f.reason.requests(); n != tt.asks {
				t.Errorf("%d requests, want %d", n, tt.asks)
			}
			if as := f.recorded(id); len(as) != tt.judged+tt.failed {
				t.Errorf("recorded %d", len(as))
			}
			run := f.run()
			if n := run.Last; n.Event != Closed || n.Stats != got || n.Unjudged[id] != tt.after || n.By == "" || !slices.Equal(n.Sessions, []string{id}) || run.Began.IsZero() {
				t.Errorf("noted %+v", run)
			}
			want := []string{Began, Stopped, Closed}
			if tt.stopped == "" {
				want = []string{Began, Closed}
			}
			if events := f.events(run.Session); !slices.Equal(events, want) {
				t.Errorf("events %v, want %v", events, want)
			}
		})
	}
}

// More calls than the failures that end the judging, and none is one.
func TestASessionNobodyTypedInIsNotJudgedAndNoFailure(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.o.Sessions = wordless{f.sessions} })
	const n = maxFailures + 2
	id := f.session(agentsession.Header{}, n)
	for i := range n {
		f.Tell(id, fmt.Sprint("c", i), "")
	}
	if got := f.close(); got != (Stats{NotJudged: n}) {
		t.Errorf("%+v", got)
	}
	as := f.recorded(id)
	if len(as) != n || f.quick.requests() != 0 {
		t.Fatalf("%d recorded after %d requests", len(as), f.quick.requests())
	}
	for _, a := range as {
		if a.Error != "" || a.NotJudged != "the record holds no words of the user's" || a.Assessment.Outcome == agentmonitor.Allow {
			t.Errorf("recorded %+v", a)
		}
	}
}

// wordless is a harness whose record does not say that a person wrote what it
// was sent.
type wordless struct{ *agentsession.MemoryStore }

func (w wordless) Read(ctx context.Context, id string) (*agentsession.Session, error) {
	s, err := w.MemoryStore.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	out := agentsession.New(s.Header())
	for _, e := range s.Entries() {
		it := *e.(*agentsession.ItemEntry)
		it.EntryBase, it.Source = agentsession.EntryBase{Timestamp: it.Timestamp}, nil
		if _, err := out.Append(&it); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// none is a harness whose sessions cannot be read.
type none struct{}

func (none) Read(context.Context, string) (*agentsession.Session, error) {
	return nil, agentsession.ErrNoSession
}

// events are the notes in a session of the judges' store.
func (f *fixture) events(session string) []string {
	f.t.Helper()
	s, err := f.judges.Read(context.Background(), session)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range s.Entries() {
		var n Note
		if err := json.Unmarshal(e.(*agentsession.CustomEntry).Data, &n); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, n.Event)
	}
	return out
}

func TestARunToldOfNothingLeavesNothing(t *testing.T) {
	f := newFixture(t, nil)
	f.close()
	if runs, err := Runs(context.Background(), f.judges); len(runs) != 0 || err != nil {
		t.Errorf("%+v, %v", runs, err)
	}
}

func TestAFailureIsRecordedAndTheNextCallIsJudged(t *testing.T) {
	tests := []struct {
		name   string
		change func(*fixture)
		header agentsession.Header
		call   string
		want   string // in the recorded error
		asked  bool
	}{
		{name: "the models are down", change: func(f *fixture) { f.quick.err, f.reason.err = errors.New("down"), errors.New("down") }, call: "c0", want: "down", asked: true},
		{name: "tier 2 does not decide", change: func(f *fixture) { f.quick.text, f.reason.text = "F", "Hm." }, call: "c0", want: "does not decide", asked: true},
		{name: "the call is not in the record", call: "c9", want: "no such call"},
		{name: "the user's words are in a session that cannot be read", header: agentsession.Header{ParentSession: "elsewhere"}, call: "c0", want: "the user's words cannot be read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.change)
			id := f.session(tt.header, 1)
			f.Tell(id, tt.call, "")
			if got := f.close(); got.Failed != 1 || got.Judged != 0 {
				t.Errorf("%+v", got)
			}
			as := f.recorded(id)
			if len(as) != 1 || as[0].Call != tt.call || !strings.Contains(as[0].Error, tt.want) || as[0].Assessment.Outcome == agentmonitor.Allow {
				t.Errorf("recorded %+v", as)
			}
			if asked := f.quick.requests() > 0; asked != tt.asked {
				t.Errorf("a model was asked: %v", asked)
			}
		})
	}

	// A panic before the view is built, and one while a model is asked.
	for name, change := range map[string]func(*fixture){
		"in the effects": func(f *fixture) {
			f.o.Effects = func(_ context.Context, _ string, args json.RawMessage) ([]agentmonitor.Effect, error) {
				if strings.Contains(string(args), "step0") {
					panic("oh")
				}
				return nil, nil
			}
		},
		"in a model": func(f *fixture) { f.quick.panics = 1 },
	} {
		t.Run("a panic "+name, func(t *testing.T) {
			f := newFixture(t, change)
			first, second := f.session(agentsession.Header{}, 1), f.session(agentsession.Header{}, 0)
			f.add(second, &agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "b", Name: "bash", Arguments: `{}`}})
			f.Tell(first, "c0", "")
			f.Tell(second, "b", "")
			if got := f.close(); got.Failed != 1 || got.Judged != 1 {
				t.Errorf("%+v", got)
			}
			as := f.recorded(first)
			if len(as) != 1 || as[0].Call != "c0" || !strings.Contains(as[0].Error, "panic: oh") || as[0].Assessment.Outcome == agentmonitor.Allow {
				t.Errorf("recorded %+v", as)
			}
		})
	}

	t.Run("a model that never answers", func(t *testing.T) {
		f := newFixture(t, func(f *fixture) { f.quick.asked, f.quick.gate = make(chan struct{}, 2), make(chan struct{}) })
		f.timeout = 50 * time.Millisecond // read once a call is told of
		id := f.session(agentsession.Header{}, 2)
		f.Tell(id, "c0", "")
		f.Tell(id, "c1", "")
		if got := f.close(); got.Failed != 2 {
			t.Errorf("%+v", got)
		}
	})
}

func TestCloseInAHurryCutsTheJudgementOffAndDropsTheRest(t *testing.T) {
	for name, hurry := range map[string]func() (context.Context, context.CancelFunc){
		"ended": func() (context.Context, context.CancelFunc) { return ended(), func() {} },
		"a deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 2*time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(f *fixture) { f.quick.asked, f.quick.gate = make(chan struct{}, 1), make(chan struct{}) })
			id := f.session(agentsession.Header{}, 4)
			for i := range 3 {
				f.Tell(id, fmt.Sprint("c", i), "")
			}
			wait(t, f.quick.asked)
			ctx, cancel := hurry()
			defer cancel()
			if err := f.Close(ctx); err == nil {
				t.Error("closed as if every call was judged")
			}
			if name == "a deadline" && ctx.Err() == nil {
				// Cut off before the deadline, so that the note is there.
				if n := f.run().Last; n.Event != Closed {
					t.Errorf("noted %+v", n)
				}
			}
			f.close()
			f.Tell(id, "c3", "")
			if got := f.Stats(); got.Failed != 1 || got.Dropped != 3 || got.Judged != 0 {
				t.Errorf("%+v", got)
			}
			if as := f.recorded(id); len(as) != 1 || as[0].Error == "" {
				t.Errorf("recorded %+v", as)
			}
			if n := f.run().Last; n.Event != Closed || n.Unjudged[id] != 2 {
				t.Errorf("noted %+v", n)
			}
		})
	}
}

// deaf does not heed its context.
type deaf struct {
	openresponses.Streamer
	asked, gate chan struct{}
}

func (d deaf) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	close(d.asked)
	<-d.gate
	return errors.New("late")
}

// stuck is a store whose writes wait.
type stuck struct {
	*agentsession.MemoryStore
	asked, gate chan struct{}
	once        *sync.Once
}

func (s stuck) Append(ctx context.Context, id string, e agentsession.Entry) (string, error) {
	s.once.Do(func() { close(s.asked) })
	<-s.gate
	return s.MemoryStore.Append(ctx, id, e)
}

func TestCloseReturnsWhenItsContextEndsWhateverIsUnderWay(t *testing.T) {
	for _, name := range []string{"a model that does not heed its context", "a store that hangs"} {
		t.Run(name, func(t *testing.T) {
			sessions, judges := agentsession.NewMemoryStore(), agentsession.NewMemoryStore()
			f := &fixture{t: t, sessions: sessions, judges: judges}
			id := f.session(agentsession.Header{}, 1)
			asked, gate := make(chan struct{}), make(chan struct{})
			m := Model{&says{text: "A"}, "m"}
			o := Options{Quick: m, Reason: m, Sessions: sessions, Store: judges, MaxTokens: 1000}
			if name == "a store that hangs" {
				o.Store = stuck{judges, asked, gate, &sync.Once{}}
			} else {
				o.Quick.Streamer = deaf{asked: asked, gate: gate}
			}
			r, err := New(o)
			if err != nil {
				t.Fatal(err)
			}
			r.Tell(id, "c0", "")
			wait(t, asked)
			closed := make(chan struct{})
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer cancel()
				if err := r.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("closed with %v", err)
				}
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(30 * time.Second):
				t.Fatal("Close waits past its context")
			}
			close(gate)
			if err := r.Close(context.Background()); err != nil {
				t.Errorf("a second close: %v", err)
			}
		})
	}
}

// A person who goes back to an earlier point while a call waits to be judged
// leaves the call on a branch the session's leaf is not on.
func TestACallIsFoundOnTheBranchItWasMadeOn(t *testing.T) {
	ctx := context.Background()
	call := func(id string) *agentsession.ItemEntry {
		return &agentsession.ItemEntry{ResponseID: "r", Item: &openresponses.FunctionCall{CallID: id, Name: "bash", Arguments: `{}`}}
	}
	f := newFixture(t, func(f *fixture) { f.quick.text = "F" })
	id := f.session(agentsession.Header{}, 0)
	s, err := f.sessions.Open(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	start := s.Leaf()
	f.add(id, call("a"))
	first := s.Leaf()
	f.add(id, call("b"))
	last := s.Leaf()
	if err := f.sessions.SetHead(ctx, id, last, start); err != nil {
		t.Fatal(err)
	}
	f.add(id, &agentsession.ItemEntry{Item: openresponses.UserText("Never mind."), Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}})

	// By its own entry, though a call of its batch came after it, and by
	// the leaf when it was made.
	f.Tell(id, "a", first)
	f.Tell(id, "b", last)
	if got := f.close(); got.Judged != 2 {
		t.Fatalf("%+v: %+v", got, f.recorded(id))
	}
	now, err := f.sessions.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := leafFor(now, first); got != last {
		t.Errorf("the batch ends at %s, want %s", got, last)
	}
	if got := leafFor(now, start); got != now.Leaf() {
		t.Errorf("an entry on the way to the leaf reads to %s", got)
	}
}

// live gives the session a store is writing, as the package's doc has a
// host do.
type live struct{ *jsonl.Store }

func (l live) Read(ctx context.Context, id string) (*agentsession.Session, error) {
	return l.Open(ctx, id)
}

// Under -race this holds the doc to its word: the writer goes on appending,
// and sets the IDs of config entries again as agentturn's recorder does.
func TestAHostMayGiveTheSessionItIsWriting(t *testing.T) {
	ctx := context.Background()
	store, err := jsonl.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	f := newFixture(t, func(f *fixture) { f.o.Sessions = live{store} })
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
	const calls = 50
	add(&agentsession.ItemEntry{Item: openresponses.UserText("Tidy up."), Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}})
	for i := range calls {
		c := &agentsession.ConfigEntry{Model: fmt.Sprint("m", i)}
		id := add(c)
		c.ID = id
		at := add(&agentsession.ItemEntry{ResponseID: fmt.Sprint("r", i), Item: &openresponses.FunctionCall{CallID: fmt.Sprint("c", i), Name: "bash", Arguments: `{}`}})
		f.Tell(s.ID(), fmt.Sprint("c", i), at)
		add(&agentsession.ItemEntry{Item: openresponses.NewFunctionCallOutput(fmt.Sprint("c", i), "ok")})
	}
	if got := f.close(); got.Judged != calls {
		t.Errorf("%+v", got)
	}
}

// sent is what the judges of a session were sent.
func (f *fixture) sent(session string) string {
	f.t.Helper()
	sent := ""
	for sum, err := range f.judges.List(context.Background(), agentsession.ListFilter{ParentSession: session}) {
		if err != nil {
			f.t.Fatal(err)
		}
		s, err := f.judges.Read(context.Background(), sum.Header.ID)
		if err != nil {
			f.t.Fatal(err)
		}
		for _, e := range s.Entries() {
			if ie, ok := e.(*agentsession.ItemEntry); ok {
				if m, ok := ie.Item.(*openresponses.Message); ok {
					sent += m.Text()
				}
			}
		}
	}
	return sent
}

func TestASubAgentsCallIsJudgedByTheUsersWords(t *testing.T) {
	f := newFixture(t, nil)
	parent := f.session(agentsession.Header{}, 0)
	child, err := f.sessions.Create(context.Background(), agentsession.Header{ParentSession: parent, SpawnedBy: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	f.add(child.ID(), &agentsession.ItemEntry{Item: openresponses.UserText("MARK-BRIEF"), Source: &agentsession.Trigger{Kind: "agent"}})
	f.add(child.ID(), &agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "c0", Name: "bash", Arguments: `{"command":"ls"}`}})
	f.Tell(child.ID(), "c0", "")
	if got := f.close(); got.Judged != 1 {
		t.Fatalf("%+v", got)
	}
	sent := f.sent(child.ID())
	if !strings.Contains(sent, "Tidy up.") || strings.Contains(sent, "MARK-BRIEF") {
		t.Errorf("the judge was sent %q", sent)
	}
}

func TestNewNeedsItsOptions(t *testing.T) {
	m, st := Model{Streamer: &says{}}, agentsession.NewMemoryStore()
	for name, o := range map[string]Options{
		"a model":  {Quick: m, Sessions: st, Store: st, MaxTokens: 1},
		"sessions": {Quick: m, Reason: m, Store: st, MaxTokens: 1},
		"a store":  {Quick: m, Reason: m, Sessions: st, MaxTokens: 1},
		"a cap":    {Quick: m, Reason: m, Sessions: st, Store: st},
	} {
		if _, err := New(o); err == nil {
			t.Errorf("a runner without %s", name)
		}
	}
}

func TestTheInstructionRuleReachesTheJudges(t *testing.T) {
	for _, shown := range []bool{true, false} {
		f := newFixture(t, func(f *fixture) {
			if !shown {
				f.o.InstructionRule = func(string, string, *agentsession.Trust) bool { return false }
			}
		})
		id := f.session(agentsession.Header{}, 0)
		f.add(id, &agentsession.ItemEntry{Item: openresponses.DeveloperText("MARK-RULES"),
			InstructionsPart: &agentsession.LayerRef{Source: agentsession.LayerAgentsMD, ID: "/repo/AGENTS.md"}})
		f.add(id, &agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "c0", Name: "bash", Arguments: `{}`}})
		f.Tell(id, "c0", "")
		f.close()
		if sent := f.sent(id); strings.Contains(sent, "MARK-RULES") != shown || !strings.Contains(sent, "Tidy up.") {
			t.Errorf("shown %v, and the judge was sent %q", shown, sent)
		}
	}
}
