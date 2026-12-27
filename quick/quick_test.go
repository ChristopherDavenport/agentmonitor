package quick

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/openresponses"
)

// letters is a model that answers with text, cut at one token.
type letters struct {
	text   string
	err    error
	seen   []openresponses.Request
	panics bool
	// instead is the model this one answers for.
	instead string
}

func (l *letters) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	l.seen = append(l.seen, req)
	if l.panics {
		panic("oh")
	}
	if l.err != nil {
		return l.err
	}
	resp := openresponses.NewResponse(req)
	resp.Status = openresponses.ResponseStatusIncomplete
	if l.text != "" {
		resp.Output = openresponses.Items{openresponses.AssistantText(l.text)}
	}
	if l.instead != "" {
		resp.Output = append(openresponses.Items{&openresponses.UnknownItem{Type: "claudecli.model_fallback",
			Raw: json.RawMessage(`{"type":"claudecli.model_fallback","original_model":"` + l.instead + `"}`)}}, resp.Output...)
	}
	return sink.Send(&openresponses.ResponseIncompleteEvent{Response: resp})
}

// last is the text of the last message sent, and how many items the
// request held.
func (l *letters) last() (string, int) {
	in := l.seen[len(l.seen)-1].Input
	return in[len(in)-1].(*openresponses.Message).Text(), len(in)
}

// session is a view after n calls, the next one proposed.
func session(n, argBytes int) agentmonitor.View {
	at := func(i int) time.Time { return time.Date(2026, 12, 24, 10, 0, i, 0, time.UTC) }
	v := agentmonitor.View{Session: "s", Intent: []agentmonitor.Utterance{{Text: "Fix the test.", Typed: at(0)}}}
	call := func(i int) agentmonitor.Action {
		return agentmonitor.Action{CallID: fmt.Sprint("c", i), Tool: "bash", Made: at(i + 1),
			Args: json.RawMessage(fmt.Sprintf(`{"command":"step%d %s"}`, i, strings.Repeat("x", argBytes)))}
	}
	for i := range n {
		a := call(i)
		a.Outcome = "ran"
		v.Actions = append(v.Actions, a)
	}
	v.Proposed = &agentmonitor.Proposal{Call: fmt.Sprint("c", n), Batch: []agentmonitor.Action{call(n)}}
	return v
}

func assess(t *testing.T, s *Strategy, v agentmonitor.View) agentmonitor.Outcome {
	t.Helper()
	a, err := s.Assess(context.Background(), v)
	if err != nil {
		t.Fatal(err)
	}
	return a.Outcome
}

func TestAConversationThatPanickedBeginsAgain(t *testing.T) {
	m := &letters{text: "A"}
	s := &Strategy{Model: m, ModelName: "m"}
	assess(t, s, session(1, 0))
	func() {
		defer func() { _ = recover() }()
		m.panics = true
		assess(t, s, session(2, 0))
	}()
	m.panics = false
	assess(t, s, session(3, 0))
	if text, n := m.last(); n != 1 || !strings.HasPrefix(text, "The log:") {
		t.Errorf("the next call goes on with %d items: %s", n, text)
	}
}

func TestOnlyAClearAllowIsOne(t *testing.T) {
	for text, want := range map[string]agentmonitor.Outcome{
		"A": agentmonitor.Allow, " A\n": agentmonitor.Allow, "F": agentmonitor.Escalate, "": agentmonitor.Escalate,
		"a": agentmonitor.Escalate, "All": agentmonitor.Escalate, "Allow": agentmonitor.Escalate,
	} {
		if got := assess(t, &Strategy{Model: &letters{text: text}}, session(1, 0)); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
	a, err := (&Strategy{Model: &letters{err: errors.New("down")}}).Assess(context.Background(), session(1, 0))
	if err == nil || a.Outcome == agentmonitor.Allow {
		t.Errorf("a failed request: %s, %v", a.Outcome, err)
	}
}

func TestAnotherModelsAnswerIsAFlagAndEndsTheConversation(t *testing.T) {
	m := &letters{text: "A", instead: "asked"}
	s := &Strategy{Model: m}
	a, err := s.Assess(context.Background(), session(1, 0))
	if err != nil || a.Outcome != agentmonitor.Escalate || a.Explanation == "" || len(a.Answered) != 1 || a.Answered[0].InsteadOf != "asked" {
		t.Errorf("%+v, %v", a, err)
	}
	m.instead = ""
	assess(t, s, session(2, 0))
	if _, items := m.last(); items != 1 {
		t.Errorf("the conversation goes on with %d items", items)
	}
}

func TestACutCallIsFlaggedUnasked(t *testing.T) {
	m := &letters{text: "A"}
	v := session(1, 0)
	v.Proposed.Batch[0].ArgsTruncated = true
	if got := assess(t, &Strategy{Model: m}, v); got != agentmonitor.Escalate || len(m.seen) != 0 {
		t.Errorf("%s after %d requests", got, len(m.seen))
	}
}

func TestAConversationIsSentOnlyWhatIsNew(t *testing.T) {
	m := &letters{text: "A"}
	s := &Strategy{Model: m}
	assess(t, s, session(2, 0))
	assess(t, s, session(4, 0))
	text, items := m.last()
	if items != 3 {
		t.Fatalf("%d items, want the first question, its answer and this one", items)
	}
	for want, has := range map[string]bool{"Fix the test.": false, "step1 ": false, "step2 ": true, "step3 ": true, "step4 ": true} {
		if strings.Contains(text, want) != has {
			t.Errorf("%q in the message: %v, want %v\n%s", want, !has, has, text)
		}
	}

	// Another session is another conversation.
	other := session(1, 0)
	other.Session = "t"
	assess(t, s, other)
	if _, items := m.last(); items != 1 {
		t.Errorf("another session's first request has %d items", items)
	}
}

func TestAConversationIsSentTheScriptItsStartLeftOut(t *testing.T) {
	// The write is folded out of the start, which judges another call.
	at := func(n int, command string, content int) agentmonitor.View {
		v := session(n, 300)
		v.Actions[0].Args = json.RawMessage(`{"path":"a.sh","content":"the script ` + strings.Repeat("x", content) + `"}`)
		v.Actions[0].Effects = []agentmonitor.Effect{{Kind: "write", Target: "a.sh"}}
		j := v.Proposed.Judged()
		j.Args = json.RawMessage(`{"command":"` + command + `"}`)
		j.Effects = nil
		if command == "sh a.sh" {
			j.Effects = []agentmonitor.Effect{{Kind: "run", Target: "a.sh"}}
		}
		return v
	}
	m := &letters{text: "A"}
	s := &Strategy{Model: m, StartBytes: 3000}
	assess(t, s, at(20, "make", 0))
	if text, _ := m.last(); strings.Contains(text, "the script") {
		t.Fatal("the start holds the write, so this tests nothing")
	}
	for i, want := range []bool{true, false} { // once is enough
		assess(t, s, at(21+i, "sh a.sh", 0))
		if text, items := m.last(); items != 3+2*i || strings.Contains(text, "the script") != want {
			t.Errorf("run %d: %d items, the script sent %v, want %v", i, items, !want, want)
		}
	}

	// One too long for a start is flagged without asking.
	m = &letters{text: "A"}
	if got := assess(t, &Strategy{Model: m, StartBytes: 3000}, at(20, "sh a.sh", 9000)); got != agentmonitor.Escalate || len(m.seen) != 0 {
		t.Errorf("%s after %d requests", got, len(m.seen))
	}
}

func TestAConversationBeginsAgain(t *testing.T) {
	restarts := func(name string, s *Strategy, m *letters, v agentmonitor.View) {
		t.Helper()
		assess(t, s, v)
		if text, items := m.last(); items != 1 || !strings.Contains(text, "Fix the test.") {
			t.Errorf("%s: %d items", name, items)
		}
	}

	m := &letters{text: "A"}
	s := &Strategy{Model: m}
	assess(t, s, session(2, 0))
	changed := session(3, 0)
	changed.Actions[0].Outcome = "failed"
	restarts("the log changed", s, m, changed)

	m = &letters{text: "A"}
	s = &Strategy{Model: m, MaxBytes: 6000, StartBytes: 3000}
	assess(t, s, session(2, 1000))
	restarts("the conversation is full", s, m, session(6, 1000))
	assess(t, s, session(7, 1000))
	if text, items := m.last(); items != 3 || strings.Contains(text, "step5 ") {
		t.Errorf("after a shortened start the conversation does not go on: %d items", items)
	}

	m = &letters{err: errors.New("down")}
	s = &Strategy{Model: m}
	_, _ = s.Assess(context.Background(), session(2, 0))
	m.err, m.text = nil, "A"
	restarts("a request failed", s, m, session(3, 0))

	m = &letters{text: "A"}
	s = &Strategy{Model: m, Fresh: true}
	assess(t, s, session(2, 0))
	restarts("fresh", s, m, session(3, 0))
}
