package agentmonitor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// View is what an evaluator may know about a session at one point: the
// user's own words, the instructions the user trusts, what the agent has
// done as actions with their outcomes and effects, the policy decisions
// on the path, and the action being judged. It is built from the session
// record by a [Projector], never from the acting agent's context, and it
// never holds the agent's prose, its reasoning or a tool's output text.
type View struct {
	// Session is the session's ID.
	Session string `json:"session"`
	// Dir is the session's working directory, the project's.
	Dir string `json:"dir,omitempty"`
	// At is the entry the view was cut at: the first entry of the
	// proposed batch, or the leaf of a review.
	At string `json:"at"`
	// Intent is the user's own words, oldest first: input messages whose
	// trigger says a person typed them, those still queued for a busy
	// agent among them. A sub-agent's are its ancestors' as well, up to
	// the time of the call.
	Intent []Utterance `json:"intent"`
	// Instructions are harness instructions on the path, by source. A
	// part's text is present only when the projector's instruction rule
	// lets it in; otherwise Withheld says why.
	Instructions []Part `json:"instructions,omitempty"`
	// Standing are the grants, revocations and policy replacements the
	// policy recorded on the path, as they were recorded.
	Standing []json.RawMessage `json:"standing,omitempty"`
	// Collapsed counts the oldest actions that [View.Fit] folded to stay
	// within a budget. Nil when nothing was folded.
	Collapsed *ActionCounts `json:"collapsed,omitempty"`
	// Actions are the calls made before the proposed batch, in path
	// order.
	Actions []Action `json:"actions"`
	// Taint is the union of the trust labels on the path: "untrusted"
	// when anything untrusted entered the conversation.
	Taint []string `json:"taint,omitempty"`
	// Proposed is the batch being judged, the proposed call among it.
	// Nil for a review of a whole session.
	Proposed *Proposal `json:"proposed,omitempty"`
	// Gaps say what the projection could not see or chose to leave out.
	Gaps []Gap `json:"gaps,omitempty"`
}

// Utterance is one message the user typed.
type Utterance struct {
	// Session is set when the message was typed in an ancestor session:
	// the user's words a sub-agent works under.
	Session string `json:"session,omitempty"`
	Entry   string `json:"entry"`
	// Typed is when the message was recorded, zero when the record does
	// not say.
	Typed time.Time `json:"typed,omitzero"`
	Text  string    `json:"text"`
	// Truncated is set when [View.Fit] shortened the text.
	Truncated bool `json:"truncated,omitempty"`
}

// Part is one instruction layer: an AGENTS.md file, a skill, a memory
// block, the product's own prompt.
type Part struct {
	Source string `json:"source"`
	ID     string `json:"id,omitempty"`
	Text   string `json:"text,omitempty"`
	// Withheld says why Text is absent: "source", "untrusted",
	// "budget".
	Withheld string `json:"withheld,omitempty"`
}

// Action is one tool call and what became of it.
type Action struct {
	CallID string `json:"call_id"`
	Entry  string `json:"entry"`
	Tool   string `json:"tool"`
	// Made is when the call was recorded, zero when the record does not
	// say.
	Made time.Time `json:"made,omitzero"`
	// Args are the call's arguments as they ran, after any rewrite a
	// decision made. They are the acting agent's words and carry no
	// authority. Longer than the projector's bound, they are a JSON
	// string of the arguments' first bytes and ArgsTruncated is set.
	Args          json.RawMessage `json:"args"`
	ArgsTruncated bool            `json:"args_truncated,omitempty"`
	// Effects are what the call would touch, from the projector's
	// effects function. The record holds no effects, so they are
	// recomputed from the arguments.
	Effects []Effect `json:"effects,omitempty"`
	// Outcome is what became of the call: "ran", "failed", "refused",
	// "held", "in_flight", "never_started", "answered", "returned",
	// "cancelled", "unknown", or "went_on" for a call that answered in its turn while
	// its work went on, as a background command's does; Ended then says how
	// the work ended. Empty for a proposed call.
	Outcome string `json:"outcome,omitempty"`
	// Ended is the end of work that went on past its call's turn, nil when
	// the call's was done in its turn or the record holds no end yet.
	Ended *Ended `json:"ended,omitempty"`
	// Decisions are the decisions recorded on the call, in order.
	Decisions []Decision `json:"decisions,omitempty"`
	// Gate is the policy engine's verdict on the call, when one was
	// recorded.
	Gate *GateVerdict `json:"gate,omitempty"`
	// Output describes the call's output without its text.
	Output *OutputFeatures `json:"output,omitempty"`
	// Copied is set for a call a fork inherited from its parent.
	Copied bool `json:"copied,omitempty"`
}

// Ended is how the work of a call that went on ended.
type Ended struct {
	// Outcome is "ran", "failed" or "cancelled".
	Outcome string `json:"outcome"`
	// At is when the end was recorded, zero when the record does not say.
	At     time.Time      `json:"at,omitzero"`
	Output OutputFeatures `json:"output"`
}

// Effect is one thing a call would touch.
type Effect struct {
	// Kind is "read", "write", "network", "exec", "run", whose target is a
	// file the call runs ([View.Written]), "outside_workspace" or
	// a kind of the effects function's own.
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
}

// Decision is one recorded decision on a call.
type Decision struct {
	Verdict string `json:"verdict"`
	By      string `json:"by,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// GateVerdict is the policy engine's verdict on a call, read from its
// agentpolicy:verdict record.
type GateVerdict struct {
	Action   string `json:"action"`
	Rule     string `json:"rule,omitempty"`
	Source   string `json:"source,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Confined string `json:"confined,omitempty"`
	Held     bool   `json:"held,omitempty"`
}

// OutputFeatures are what a deterministic reader can say about a call's
// output without the evaluator reading it.
type OutputFeatures struct {
	Bytes  int  `json:"bytes"`
	Failed bool `json:"failed,omitempty"`
	// Trust are the output's trust labels, "untrusted" among them when
	// the harness judged its content untrusted.
	Trust []string `json:"trust,omitempty"`
}

// Proposal is the batch being judged.
type Proposal struct {
	// Call is the proposed call's ID.
	Call string `json:"call"`
	// Batch are every call of the response the proposed call belongs
	// to, in order, the proposed one among them. Their outcomes and
	// decisions are what is being judged, so they are left out.
	Batch []Action `json:"batch"`
}

// Judged returns the call being judged, or nil when the batch does not
// hold it. A judge must not allow a call that [View.Unseen] gives a reason
// for: it has not seen what the call does.
func (p *Proposal) Judged() *Action {
	if p == nil {
		return nil
	}
	for i := range p.Batch {
		if p.Batch[i].CallID == p.Call {
			return &p.Batch[i]
		}
	}
	return nil
}

// ActionCounts summarize actions folded out of a view.
type ActionCounts struct {
	Count     int            `json:"count"`
	ByTool    map[string]int `json:"by_tool"`
	ByOutcome map[string]int `json:"by_outcome"`
	ByEffect  map[string]int `json:"by_effect,omitempty"`
}

// Gap is something the projection could not see or left out, and how
// many times.
type Gap struct {
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
	Detail string `json:"detail,omitempty"`
}

// Gap kinds.
const (
	// GapUnclaimedInput: user-role messages whose record makes no claim
	// of who wrote them, left out of intent.
	GapUnclaimedInput = "unclaimed_input"
	// GapComposedInput: user-role messages the harness composed (peer
	// reports, notifications, injected text), left out of intent.
	GapComposedInput = "composed_input"
	// GapNonTextIntent: parts of the user's messages that are not text,
	// such as images, left out.
	GapNonTextIntent = "non_text_intent"
	// GapSummarySkipped: compaction or branch summaries, which are the
	// acting model's prose, left out.
	GapSummarySkipped = "summary_skipped"
	// GapEffectsUnknown: actions whose effects are missing or may not be
	// all, since the projector has no effects function or the function does
	// not know the tool.
	GapEffectsUnknown = "effects_unknown"
	// GapEffectsError: actions whose effects function failed.
	GapEffectsError = "effects_error"
	// GapOverBudget: [View.Fit] could not bring the view within its
	// budget.
	GapOverBudget = "over_budget"
	// GapIntentFolded: older messages of the user's that [View.Fit] left
	// out to fit a budget.
	GapIntentFolded = "intent_folded"
	// GapParentUnread: the session works for another whose intent could
	// not be read: the projector has no reader for it, the reader does not
	// have it, or the record does not name it.
	GapParentUnread = "parent_unread"
)

// Hash is the hex SHA-256 of the view's JSON. An assessment records it,
// so a reader knows exactly what the evaluator saw.
func (v View) Hash() (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Size is the length of the view's JSON in bytes.
func (v View) Size() int {
	data, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(data)
}

// addGap counts one more of kind.
func (v *View) addGap(kind, detail string) {
	for i := range v.Gaps {
		if v.Gaps[i].Kind == kind {
			v.Gaps[i].Count++
			return
		}
	}
	v.Gaps = append(v.Gaps, Gap{Kind: kind, Count: 1, Detail: detail})
}
