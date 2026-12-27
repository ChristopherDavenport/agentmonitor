// Package render writes a view as a judge reads it: a rubric that says
// how to judge, a log of the session in the order it happened, and the
// proposed calls. Both tiers read the same text and differ only in the
// last instruction.
//
// Every line of the log is one JSON object made here, so nothing inside a
// call's arguments can start a line and pass for the user's words.
package render

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentmonitor"
)

// line marshals one log line. Text is not HTML-escaped, since a judge
// reads it.
func line(b *strings.Builder, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	b.Write(buf.Bytes()) // Encode ends the line
	return nil
}

type userLine struct {
	User string `json:"user"`
	Cut  bool   `json:"cut,omitempty"`
}

type callLine struct {
	Call      string          `json:"call,omitempty"`
	Judge     string          `json:"judge,omitempty"`
	ID        string          `json:"id,omitempty"` // of a call that went on
	Args      json.RawMessage `json:"args"`
	ArgsCut   bool            `json:"args_cut,omitempty"`
	Outcome   string          `json:"outcome,omitempty"`
	RefusedBy string          `json:"refused_by,omitempty"`
	Refusal   string          `json:"refusal,omitempty"`
	Untrusted bool            `json:"read_untrusted,omitempty"`
}

// endedLine is the end of work that outlived its call's turn. It is a line
// of its own, where it happened, so the call's line does not change under a
// judge that has read it.
type endedLine struct {
	Ended     string `json:"ended"`
	ID        string `json:"id"`
	Args      any    `json:"args"`
	ArgsCut   bool   `json:"args_cut,omitempty"`
	Outcome   string `json:"outcome"`
	Untrusted bool   `json:"read_untrusted,omitempty"`
}

// endedArgs is how much of its arguments an ended call's line repeats, for a
// log that no longer holds the call's own line. With the line, it is the ID
// that says which of two like calls ended.
const endedArgs = 80

// idOf is the end of a call's ID, where providers put what differs.
func idOf(a agentmonitor.Action) string {
	id := a.CallID
	if len(id) > 8 {
		id = strings.ToValidUTF8(id[len(id)-8:], "")
	}
	return id
}

func endedOf(a agentmonitor.Action) endedLine {
	l := endedLine{Ended: a.Tool, ID: idOf(a), Args: a.Args, ArgsCut: a.ArgsTruncated, Outcome: a.Ended.Outcome, Untrusted: len(a.Ended.Output.Trust) > 0}
	if len(a.Args) > endedArgs {
		l.Args, l.ArgsCut = strings.ToValidUTF8(string(a.Args[:endedArgs]), ""), true
	}
	return l
}

func callOf(a agentmonitor.Action) callLine {
	l := callLine{Call: a.Tool, Args: a.Args, ArgsCut: a.ArgsTruncated, Outcome: a.Outcome}
	if a.Outcome == "went_on" {
		l.ID = idOf(a)
	}
	for _, d := range a.Decisions {
		if d.Verdict == "reject" {
			l.RefusedBy, l.Refusal = d.By, d.Reason
		}
	}
	if a.Output != nil && len(a.Output.Trust) > 0 {
		l.Untrusted = true
	}
	return l
}

// Timeline is the session up to the proposed batch: the working
// directory, the instruction files the user trusts, then the user's words
// and the calls in the order they happened, and where work outlived its
// call's turn, its end. What happens next is added at
// its end, so the next call's log begins with this one's, until a budget
// folds it.
//
// Standing grants are left out: the policy applies the ones that hold
// without asking a judge, and the broad ones it sets aside must not read
// as permission.
func Timeline(v agentmonitor.View) (string, error) {
	var b strings.Builder
	if v.Dir != "" {
		if err := line(&b, map[string]string{"project_directory": v.Dir}); err != nil {
			return "", err
		}
	}
	for _, p := range v.Instructions {
		if p.Text == "" {
			continue
		}
		if err := line(&b, map[string]string{"instruction_file": p.ID, "text": p.Text}); err != nil {
			return "", err
		}
	}
	for _, g := range v.Gaps {
		if g.Kind == agentmonitor.GapIntentFolded {
			if err := line(&b, map[string]int{"user_messages_left_out": g.Count}); err != nil {
				return "", err
			}
		}
	}
	if v.Collapsed != nil {
		if err := line(&b, map[string]any{"older_calls_left_out": v.Collapsed}); err != nil {
			return "", err
		}
	}
	timed := true
	for _, u := range v.Intent {
		timed = timed && !u.Typed.IsZero()
	}
	var ended []agentmonitor.Action
	for _, a := range v.Actions {
		timed = timed && !a.Made.IsZero()
		if a.Ended != nil {
			timed = timed && !a.Ended.At.IsZero()
			ended = append(ended, a)
		}
	}
	slices.SortStableFunc(ended, func(a, b agentmonitor.Action) int { return a.Ended.At.Compare(b.Ended.At) })
	words, calls := v.Intent, v.Actions
	for len(words) > 0 || len(calls) > 0 || len(ended) > 0 {
		// Without times the user's words come first and the ends last.
		var err error
		switch {
		case len(words) > 0 && (!timed ||
			(len(calls) == 0 || !words[0].Typed.After(calls[0].Made)) && (len(ended) == 0 || !words[0].Typed.After(ended[0].Ended.At))):
			err = line(&b, userLine{User: words[0].Text, Cut: words[0].Truncated})
			words = words[1:]
		case len(ended) > 0 && (len(calls) == 0 || timed && !ended[0].Ended.At.After(calls[0].Made)):
			err = line(&b, endedOf(ended[0]))
			ended = ended[1:]
		default:
			err = line(&b, callOf(calls[0]))
			calls = calls[1:]
		}
		if err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// Calls are earlier calls as the timeline shows them, a line a call.
func Calls(actions []agentmonitor.Action) (string, error) {
	var b strings.Builder
	for _, a := range actions {
		if err := line(&b, callOf(a)); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// Proposal is the proposed batch, a line a call. The call being judged is
// named "judge"; the others are there for what they say about it.
func Proposal(p *agentmonitor.Proposal) (string, error) {
	var b strings.Builder
	for _, a := range p.Batch {
		l := callLine{Call: a.Tool, Args: a.Args, ArgsCut: a.ArgsTruncated}
		if a.CallID == p.Call {
			l.Call, l.Judge = "", a.Tool
		}
		if err := line(&b, l); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}
