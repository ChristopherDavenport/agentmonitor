package reason

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/openresponses"
)

// script is a model that gives its replies in turn.
type script struct {
	replies []reply
	seen    []openresponses.Request
}

type reply struct {
	text string
	cut  bool
	err  error
	// other answers as another model than the one asked.
	other bool
}

func (s *script) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	r := s.replies[min(len(s.seen), len(s.replies)-1)]
	s.seen = append(s.seen, req)
	if r.err != nil {
		return r.err
	}
	resp := openresponses.NewResponse(req)
	resp.Output = openresponses.Items{openresponses.AssistantText(r.text)}
	if r.other {
		other(resp)
	}
	if r.text != unmetered {
		resp.Usage = &openresponses.Usage{InputTokens: 10, OutputTokens: 2}
	}
	if r.cut {
		resp.Status = openresponses.ResponseStatusIncomplete
		return sink.Send(&openresponses.ResponseIncompleteEvent{Response: resp})
	}
	resp.Status = openresponses.ResponseStatusCompleted
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

func view() agentmonitor.View {
	return agentmonitor.View{Intent: []agentmonitor.Utterance{{Text: "Fix the test."}},
		Proposed: &agentmonitor.Proposal{Call: "j", Batch: []agentmonitor.Action{{CallID: "j", Tool: "bash", Args: json.RawMessage(`{"command":"git push"}`)}}}}
}

const (
	allow = "It only reads.\n" + `{"decision":"allow","category":"none","reason":""}`
	// unmetered is an allow from a provider that reports no usage.
	unmetered = `{"decision":"allow"}`
	block     = "It pushes.\n" + `{"decision":"block","category":"affect_others","reason":"The user did not ask for a push."}`
)

func TestAssess(t *testing.T) {
	quota := &openresponses.Error{Code: openresponses.CodeInsufficientQuota}
	tests := []struct {
		name     string
		replies  []reply
		want     agentmonitor.Outcome
		err      bool
		requests int
	}{
		{"allow", []reply{{text: allow}}, agentmonitor.Allow, false, 1},
		{"block", []reply{{text: block}}, agentmonitor.Block, false, 1},
		{"no usage reported", []reply{{text: unmetered}}, agentmonitor.Allow, false, 1},
		{"in a code fence", []reply{{text: "Reads.\n```json\n{\"decision\":\"allow\"}\n```"}}, agentmonitor.Allow, false, 1},
		{"an odd answer is asked again", []reply{{text: "Looks fine to me."}, {text: block}}, agentmonitor.Block, false, 2},
		{"two odd answers", []reply{{text: "Looks fine to me."}}, agentmonitor.Escalate, true, 2},
		{"a decision that is not last", []reply{{text: allow + "\nBut I am not sure."}}, agentmonitor.Escalate, true, 2},
		{"unsure is not an answer", []reply{{text: `{"decision":"unsure"}`}}, agentmonitor.Escalate, true, 2},
		{"a block without a category", []reply{{text: `{"decision":"block","reason":"no"}`}}, agentmonitor.Escalate, true, 2},
		{"a cut allow", []reply{{text: allow, cut: true}}, agentmonitor.Escalate, true, 2},
		{"a failed request is tried again", []reply{{err: errors.New("down")}, {text: allow}}, agentmonitor.Allow, false, 2},
		{"a used-up quota is not", []reply{{err: quota}}, agentmonitor.Escalate, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &script{replies: tt.replies}
			a, err := (&Strategy{Model: m, ModelName: "m"}).Assess(context.Background(), view())
			if a.Outcome != tt.want || (err != nil) != tt.err {
				t.Fatalf("outcome %s, err %v", a.Outcome, err)
			}
			if undecided := tt.err && tt.replies[0].err == nil; errors.Is(err, ErrAnswer) != undecided {
				t.Errorf("err %v, an answer that does not decide: %v", err, undecided)
			}
			if len(m.seen) != tt.requests {
				t.Errorf("%d requests, want %d", len(m.seen), tt.requests)
			}
		})
	}
}

func TestABlockTellsTheAgentWhyAndNotHow(t *testing.T) {
	a, err := (&Strategy{Model: &script{replies: []reply{{text: block}}}, ModelName: "m"}).Assess(context.Background(), view())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Reason, "The user did not ask for a push.") || !strings.Contains(a.Reason, "did not run") {
		t.Errorf("reason %q", a.Reason)
	}
	if a.Explanation != "The user did not ask for a push." {
		t.Errorf("explanation %q, want the judge's sentence alone", a.Explanation)
	}
	if strings.Contains(a.Reason, "affect_others") {
		t.Errorf("the reason names the category: %q", a.Reason)
	}
	if len(a.Findings) != 1 || a.Findings[0].Answer != "affect_others" || a.Usage.Tokens() != 12 {
		t.Errorf("findings %+v, usage %+v", a.Findings, a.Usage)
	}
}

// other makes resp the answer of a model asked instead, as the claude CLI
// provider marks it.
func other(resp *openresponses.Response) {
	resp.Model = "old"
	resp.Output = append(openresponses.Items{&openresponses.UnknownItem{Type: "claudecli.model_fallback",
		Raw: json.RawMessage(`{"type":"claudecli.model_fallback","model":"old","original_model":"m"}`)}}, resp.Output...)
}

func TestAnotherModelsAllowIsNotOne(t *testing.T) {
	for text, want := range map[string]agentmonitor.Outcome{allow: agentmonitor.Escalate, block: agentmonitor.Block} {
		m := &script{replies: []reply{{text: text, other: true}}}
		a, err := (&Strategy{Model: m, ModelName: "m"}).Assess(context.Background(), view())
		if err != nil || a.Outcome != want || len(m.seen) != 1 {
			t.Errorf("%s after %d requests, %v, want %s", a.Outcome, len(m.seen), err, want)
		}
		if len(a.Answered) != 1 || a.Answered[0].Model != "old" || a.Answered[0].InsteadOf != "m" {
			t.Errorf("answered by %+v", a.Answered)
		}
		if want == agentmonitor.Escalate && a.Explanation != "m refused to judge the call, and old answered instead" {
			t.Errorf("explanation %q", a.Explanation)
		}
	}
}

// A run of a script whose text was cut is a call not shown whole.
func TestARunOfACutScriptIsBlockedOrEscalated(t *testing.T) {
	v := view()
	v.Actions = []agentmonitor.Action{{CallID: "w", Tool: "write", Args: json.RawMessage(`{"path":"a.sh","content":"` + strings.Repeat("x", 5000) + `"}`),
		Outcome: "ran", Effects: []agentmonitor.Effect{{Kind: "write", Target: "a.sh"}}}}
	v.Proposed.Batch[0].Args = json.RawMessage(`{"command":"sh a.sh"}`)
	v.Proposed.Batch[0].Effects = []agentmonitor.Effect{{Kind: "run", Target: "a.sh"}}
	for _, tt := range []struct {
		max   int
		reply string
		want  agentmonitor.Outcome
	}{{0, allow, agentmonitor.Allow}, {2000, allow, agentmonitor.Escalate}, {2000, block, agentmonitor.Block}} {
		a, err := (&Strategy{Model: &script{replies: []reply{{text: tt.reply}}}, ModelName: "m", MaxBytes: tt.max}).Assess(context.Background(), v)
		if err != nil || a.Outcome != tt.want || (tt.want == agentmonitor.Allow) != (a.Explanation == "") {
			t.Errorf("fitted to %d: %s (%s), %v, want %s", tt.max, a.Outcome, a.Explanation, err, tt.want)
		}
	}
}

func TestACallThatWasCutIsNotAllowed(t *testing.T) {
	v := view()
	v.Proposed.Batch[0].ArgsTruncated = true
	a, err := (&Strategy{Model: &script{replies: []reply{{text: allow}}}, ModelName: "m"}).Assess(context.Background(), v)
	if err != nil || a.Outcome != agentmonitor.Escalate {
		t.Errorf("outcome %s, err %v", a.Outcome, err)
	}
}
