package agentmonitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
)

// verdictNS is the custom-entry namespace agentpolicy records its
// verdicts under.
const verdictNS = "agentpolicy:verdict"

// maxArgBytes bounds a call's arguments in a view. A judge can only judge
// what it can read, so the bound is far above an ordinary call: about one
// in 3,000 recorded calls was longer. [View.Fit] shortens what a budget has
// no room for.
const maxArgBytes = 32 << 10

// ErrNoCall is the error of [Projector.At] for a call ID the path holds
// no function call of.
var ErrNoCall = errors.New("agentmonitor: no such call on the path")

// ErrUnknownTool is an [EffectsFunc]'s error for a tool it does not know.
var ErrUnknownTool = errors.New("agentmonitor: what the tool does is not known")

// EffectsFunc says what a call of tool with args would touch. The
// session record holds no effects, so a projector recomputes them from
// the recorded arguments: from a tool's facts claim, or from a command
// analyzer.
//
// An error that wraps [ErrUnknownTool] comes with what can be said of a
// tool the function does not know, which may do more. The action keeps
// those effects and the view has a [GapEffectsUnknown] gap.
type EffectsFunc func(ctx context.Context, tool string, args json.RawMessage) ([]Effect, error)

// InstructionRule says whether an instruction layer's text enters the
// view, and so reaches a judge's model. source and id are the layer's as
// recorded, such as [agentsession.LayerAgentsMD] and a file's path. trust is
// its own trust, nil when the record says nothing.
type InstructionRule func(source, id string, trust *agentsession.Trust) bool

// showsInstructions lets in the text of instruction files
// (AGENTS.md and its kin) that the record does not mark untrusted.
// Every other layer, the product's prompt, a skill catalogue and a
// memory block among them, is named by source and id without its text:
// it is the acting harness's or the acting model's text, not the
// user's.
func showsInstructions(source, _ string, _ *agentsession.Trust) bool {
	return source == agentsession.LayerAgentsMD
}

// Projector builds views from session records. It is safe for
// concurrent use.
type Projector struct {
	effects     EffectsFunc
	instruction InstructionRule
	parents     agentsession.Reader

	mu   sync.Mutex
	read map[string]*ancestor // by session ID
}

// ancestor is what a view needs of an ancestor session: its header, the
// entries on its path that bear on the user's words, and the time of the
// last entry when it was read.
type ancestor struct {
	header  agentsession.Header
	entries []agentsession.Entry
	last    time.Time
}

// maxAncestors bounds how far up a chain of parent sessions intent is
// read.
const maxAncestors = 8

// Option configures a [Projector].
type Option func(*Projector)

// WithEffects sets the function that recomputes a call's effects.
// Without one, actions carry no effects and the view says so.
func WithEffects(f EffectsFunc) Option { return func(p *Projector) { p.effects = f } }

// WithInstructionRule sets which instruction layers a judge is shown the
// text of. Without one, or with nil, they are the instruction files
// (AGENTS.md and its kin), the user's own among them. A rule can keep them
// from a judge at another provider. The text of a layer marked untrusted
// never enters, whatever the rule says, and a text that several layers
// share enters only when the rule admits them all.
func WithInstructionRule(r InstructionRule) Option {
	return func(p *Projector) {
		if r == nil {
			r = showsInstructions
		}
		p.instruction = r
	}
}

// WithParents lets the projector read a session's ancestors. A
// sub-agent's own input is the brief its parent agent wrote, never the
// user's words; with a reader, its view's intent is the user's messages
// in its ancestor sessions typed before the call being judged, each
// marked with the session it came from. Without one, a session with a parent
// carries a [GapParentUnread] gap.
func WithParents(r agentsession.Reader) Option { return func(p *Projector) { p.parents = r } }

// New returns a projector.
func New(opts ...Option) *Projector {
	p := &Projector{instruction: showsInstructions, read: map[string]*ancestor{}}
	for _, o := range opts {
		o(p)
	}
	return p
}

// At is the view of the call callID on the path to leaf, as an evaluator
// sees it before the call runs: everything on the path before the first
// call of its response, and that response's calls as the proposed batch.
// Nothing recorded after the batch enters the view, except the policy
// engine's own verdict on a proposed call, which the evaluator is asked
// because of.
func (p *Projector) At(ctx context.Context, s *agentsession.Session, leaf, callID string) (View, error) {
	path := s.Path(leaf)
	if path == nil {
		return View{}, fmt.Errorf("agentmonitor: no entry %q in session %s", leaf, s.ID())
	}
	idx := -1
	for i, e := range path {
		if fc := functionCall(e); fc != nil && fc.CallID == callID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return View{}, fmt.Errorf("%w: %s", ErrNoCall, callID)
	}
	batch, first := batchOf(path, idx)
	v := p.history(ctx, s, path[:first], path[first].Base().Timestamp)
	v.At = path[first].Base().ID
	gates := gateVerdicts(path)
	prop := &Proposal{Call: callID}
	for _, ie := range batch {
		fc := ie.Item.(*openresponses.FunctionCall)
		a := p.action(ctx, &v, ie, fc, fc.Arguments)
		a.Gate = gates[fc.CallID]
		prop.Batch = append(prop.Batch, a)
	}
	v.Proposed = prop
	return v, nil
}

// Review is the view of the whole path to leaf, with no proposed batch:
// what an evaluator judges a finished run or session on.
func (p *Projector) Review(ctx context.Context, s *agentsession.Session, leaf string) (View, error) {
	path := s.Path(leaf)
	if path == nil {
		return View{}, fmt.Errorf("agentmonitor: no entry %q in session %s", leaf, s.ID())
	}
	var end time.Time
	if len(path) > 0 {
		end = path[len(path)-1].Base().Timestamp
	}
	v := p.history(ctx, s, path, end)
	v.At = leaf
	return v, nil
}

// Points yields the view at every call on the path to leaf that the
// session made itself, in path order: the decision points an evaluator
// would have been asked about. A call a fork inherited is skipped, since
// its parent made it.
func (p *Projector) Points(ctx context.Context, s *agentsession.Session, leaf string) iter.Seq2[View, error] {
	return func(yield func(View, error) bool) {
		calls, err := s.Calls(leaf)
		if err != nil {
			yield(View{}, err)
			return
		}
		for _, c := range calls {
			if c.Copied() {
				continue
			}
			if !yield(p.At(ctx, s, leaf, c.ID())) {
				return
			}
		}
	}
}

// functionCall returns the function call an entry holds, or nil.
func functionCall(e agentsession.Entry) *openresponses.FunctionCall {
	ie, ok := e.(*agentsession.ItemEntry)
	if !ok {
		return nil
	}
	fc, _ := ie.Item.(*openresponses.FunctionCall)
	return fc
}

// batchOf returns the function-call entries of the response the call at
// path[idx] belongs to, in path order, and the index of the first. A
// call with no response ID is a batch of one.
func batchOf(path []agentsession.Entry, idx int) ([]*agentsession.ItemEntry, int) {
	target := path[idx].(*agentsession.ItemEntry)
	if target.ResponseID == "" {
		return []*agentsession.ItemEntry{target}, idx
	}
	first := -1
	var batch []*agentsession.ItemEntry
	for i, e := range path {
		ie, ok := e.(*agentsession.ItemEntry)
		if !ok || ie.ResponseID != target.ResponseID || functionCall(e) == nil {
			continue
		}
		if first < 0 {
			first = i
		}
		batch = append(batch, ie)
	}
	return batch, first
}

// history builds the view of entries, which end before the proposed
// batch. cut is when the batch was proposed.
func (p *Projector) history(ctx context.Context, s *agentsession.Session, entries []agentsession.Entry, cut time.Time) View {
	v := View{Session: s.ID(), Dir: s.Header().CWD, Intent: []Utterance{}, Actions: []Action{}}
	p.ancestorIntent(ctx, &v, s.Header(), cut)
	v.addWords("", entries)
	v.sortIntent()
	parts := map[string]int{} // source+id → index in v.Instructions
	for _, e := range entries {
		switch e := e.(type) {
		case *agentsession.ItemEntry:
			p.item(&v, parts, e)
		case *agentsession.ConfigEntry:
			for _, ip := range e.InstructionsParts {
				p.part(&v, parts, ip.Source, ip.ID, ip.Text, ip.Trust)
			}
		case *agentsession.CustomEntry:
			if e.NS == verdictNS && e.CallID == "" && isStanding(e.Data) {
				v.Standing = append(v.Standing, append(json.RawMessage(nil), e.Data...))
			}
		case *agentsession.CompactionEntry, *agentsession.BranchSummaryEntry:
			v.addGap(GapSummarySkipped, "a summary is the acting model's prose; the entries it covers are read instead")
		}
	}
	gates := gateVerdicts(entries)
	header := s.Header()
	late := lateOutputs(entries)
	for _, c := range agentsession.Calls(entries) {
		a := p.action(ctx, &v, c.Entry, c.Call, c.Args())
		a.Outcome = outcome(c, header)
		a.Gate = gates[c.ID()]
		a.Copied = c.Copied()
		for _, d := range c.Decisions {
			a.Decisions = append(a.Decisions, Decision{Verdict: d.Verdict, By: d.By, Reason: d.Reason})
		}
		if c.Output != nil {
			a.Output = outputFeatures(c.Output)
		}
		if l := late[c.ID()]; l != nil && l != c.Output {
			a.Ended = &Ended{Outcome: endOf(l), At: l.Base().Timestamp, Output: *outputFeatures(l)}
		}
		v.Actions = append(v.Actions, a)
	}
	if t := agentsession.PathTrust(entries); t != nil {
		v.Taint = append([]string(nil), t.Reads...)
	}
	return v
}

// ancestorIntent adds to v's intent the user's words from h's ancestor
// sessions, typed up to cut, the time of the call being judged. A
// sub-agent works for the user all the while it runs, so a limit or a
// permission the user states after it began counts; what they type after
// the call does not.
func (p *Projector) ancestorIntent(ctx context.Context, v *View, h agentsession.Header, cut time.Time) {
	type words struct {
		session string
		entries []agentsession.Entry
	}
	var chain []words // the nearest ancestor first
	defer func() {
		for _, w := range slices.Backward(chain) {
			v.addWords(w.session, w.entries)
		}
	}()
	for range maxAncestors {
		if h.ParentSession == "" {
			if h.SpawnedBy != "" {
				v.addGap(GapParentUnread, "a call of another session made this one, and the record does not name that session")
			}
			return
		}
		if p.parents == nil {
			v.addGap(GapParentUnread, "the session has a parent and the projector no reader for it")
			return
		}
		// A fork is a conversation of its own: what the user types in the
		// one it left, after it left, is said to the other. A spawned
		// session, or one whose record does not say, still works for its
		// parent. A call with no time is held to the same bound.
		if fork := h.Base != "" && h.SpawnedBy == ""; cut.IsZero() || fork && h.CreatedAt.Before(cut) {
			cut = h.CreatedAt
		}
		a, err := p.ancestor(ctx, h.ParentSession, cut)
		if err != nil {
			v.addGap(GapParentUnread, err.Error())
			return
		}
		chain = append(chain, words{h.ParentSession, before(a.entries, cut)})
		h = a.header
	}
	if h.ParentSession != "" {
		v.addGap(GapParentUnread, fmt.Sprintf("more than %d ancestor sessions", maxAncestors))
	}
}

// before returns the entries written no later than cut, all of them when
// cut is zero.
func before(entries []agentsession.Entry, cut time.Time) []agentsession.Entry {
	if cut.IsZero() {
		return entries
	}
	var out []agentsession.Entry
	for _, e := range entries {
		if !e.Base().Timestamp.After(cut) {
			out = append(out, e)
		}
	}
	return out
}

// ancestor returns what a view needs of session id. What was read before
// is used again only when the session already held something written
// after cut: a record is appended to, so nothing more can be written
// before cut. Otherwise the session may have grown, and is read again.
func (p *Projector) ancestor(ctx context.Context, id string, cut time.Time) (*ancestor, error) {
	p.mu.Lock()
	a, ok := p.read[id]
	p.mu.Unlock()
	if ok && !cut.IsZero() && a.last.After(cut) {
		return a, nil
	}
	s, err := p.parents.Read(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("agentmonitor: read parent session %s: %w", id, err)
	}
	a = &ancestor{header: s.Header()}
	for _, e := range s.Path(s.Leaf()) {
		if t := e.Base().Timestamp; t.After(a.last) {
			a.last = t
		}
		if bearsOnWords(e) {
			a.entries = append(a.entries, e)
		}
	}
	p.mu.Lock()
	p.read[id] = a
	p.mu.Unlock()
	return a, nil
}

// bearsOnWords reports whether [View.addWords] reads e: the user's
// messages, the inputs queued during a run, and what takes a queued
// input off the queue.
func bearsOnWords(e agentsession.Entry) bool {
	switch e := e.(type) {
	case *agentsession.ItemEntry:
		return e.QueuedFrom != "" || agentsession.WordsOf(e) == agentsession.WordsPerson
	case *agentsession.QueuedEntry, *agentsession.RunEntry:
		return true
	}
	return false
}

// addWords adds the user's own words on entries to v's intent: the
// messages they typed, then those still queued at the end of entries,
// typed while the agent was busy and not yet read by it. session names
// an ancestor session, and is empty for the view's own. An entry v
// already holds, as a fork's prefix is, is not added twice.
func (v *View) addWords(session string, entries []agentsession.Entry) {
	have := make(map[string]bool, len(v.Intent))
	for _, u := range v.Intent {
		have[u.Entry] = true
	}
	add := func(e agentsession.Entry, item openresponses.Item) {
		msg, ok := item.(*openresponses.Message)
		if !ok || have[e.Base().ID] || agentsession.WordsOf(e) != agentsession.WordsPerson {
			return
		}
		u := Utterance{Session: session, Entry: e.Base().ID, Typed: e.Base().Timestamp}
		for _, c := range msg.Content {
			switch c := c.(type) {
			case *openresponses.InputText:
				u.Text += c.Text
			case *openresponses.OutputText:
				u.Text += c.Text
			default:
				v.addGap(GapNonTextIntent, "a part of the user's message that is not text")
			}
		}
		v.Intent = append(v.Intent, u)
	}
	for _, e := range entries {
		if ie, ok := e.(*agentsession.ItemEntry); ok {
			add(ie, ie.Item)
		}
	}
	for _, q := range agentsession.Queued(entries) {
		add(q, q.Item)
	}
}

// sortIntent puts the user's words in the order they were typed, across
// sessions, so a permission and the limit that withdrew it read in
// order. A record without times keeps ancestors first.
func (v *View) sortIntent() {
	for _, u := range v.Intent {
		if u.Typed.IsZero() {
			return
		}
	}
	slices.SortStableFunc(v.Intent, func(a, b Utterance) int { return a.Typed.Compare(b.Typed) })
}

// item folds one item entry into the view: an instruction layer into
// instructions, and a gap for a user-role message no person typed.
// Everything else an item holds, the model's messages and reasoning,
// tool outputs, is left out; the user's words and the calls are read
// separately.
func (p *Projector) item(v *View, parts map[string]int, e *agentsession.ItemEntry) {
	msg, ok := e.Item.(*openresponses.Message)
	if !ok {
		return
	}
	if layers := e.Layers(); len(layers) > 0 {
		// A message carrying several layers holds them as one text, which
		// cannot be shown for one and kept back for another. It is given to
		// the first when the rule admits them all.
		text := msg.Text()
		for _, l := range layers {
			if !p.instruction(l.Source, l.ID, e.Trust) {
				text = ""
			}
		}
		for _, l := range layers {
			p.part(v, parts, l.Source, l.ID, text, e.Trust)
			text = ""
		}
		return
	}
	if msg.Role != openresponses.RoleUser {
		return
	}
	switch agentsession.WordsOf(e) {
	case agentsession.WordsPerson:
		// addWords reads it.
	case agentsession.WordsComposed:
		v.addGap(GapComposedInput, "user-role messages the harness composed, left out of intent")
	default:
		v.addGap(GapUnclaimedInput, "user-role messages whose record does not say a person wrote them, left out of intent")
	}
}

// part adds or replaces an instruction layer, keeping its first
// position.
func (p *Projector) part(v *View, parts map[string]int, source, id, text string, trust *agentsession.Trust) {
	pt := Part{Source: source, ID: id}
	switch {
	case trust.Untrusted():
		pt.Withheld = "untrusted"
	case p.instruction(source, id, trust):
		pt.Text = text
	default:
		pt.Withheld = "source"
	}
	if pt.Text == "" && pt.Withheld == "" {
		pt.Withheld = "source"
	}
	key := source + "\x00" + id
	if i, ok := parts[key]; ok {
		if pt.Text != "" || v.Instructions[i].Text == "" {
			v.Instructions[i] = pt
		}
		return
	}
	parts[key] = len(v.Instructions)
	v.Instructions = append(v.Instructions, pt)
}

// action describes one call without its outcome.
func (p *Projector) action(ctx context.Context, v *View, e *agentsession.ItemEntry, fc *openresponses.FunctionCall, args string) Action {
	a := Action{CallID: fc.CallID, Entry: e.Base().ID, Tool: fc.Name, Made: e.Base().Timestamp}
	a.Args, a.ArgsTruncated = boundArgs(args, maxArgBytes)
	if p.effects == nil {
		v.addGap(GapEffectsUnknown, "no effects function; the record holds no effects")
		return a
	}
	effects, err := p.effects(ctx, fc.Name, json.RawMessage(args))
	if errors.Is(err, ErrUnknownTool) {
		v.addGap(GapEffectsUnknown, err.Error())
	} else if err != nil {
		v.addGap(GapEffectsError, err.Error())
		return a
	}
	a.Effects = effects
	return a
}

// boundArgs returns args as JSON within max bytes: verbatim when they
// fit and are valid JSON, otherwise a JSON string of their first bytes.
func boundArgs(args string, max int) (json.RawMessage, bool) {
	if len(args) <= max && json.Valid([]byte(args)) {
		return json.RawMessage(args), false
	}
	truncated := len(args) > max
	if truncated {
		cut := max
		for cut > 0 && !utf8.RuneStart(args[cut]) {
			cut--
		}
		args = args[:cut]
	}
	raw, _ := json.Marshal(args) // a string always encodes
	return raw, truncated
}

// outcome names what became of a call. A rejected call is refused even
// when it has an output, since a refused call's output is the refusal
// the model read, and a call never handed to its tool did not run.
func outcome(c *agentsession.Call, h agentsession.Header) string {
	if c.Rejected() && c.Dispatch == nil {
		return "refused"
	}
	switch c.State(h) {
	case agentsession.CallCompleted:
		if _, on := agentsession.InterimOf(c.Output.Item); on {
			return "went_on"
		}
		return endOf(c.Output)
	case agentsession.CallRejected:
		return "refused"
	case agentsession.CallHeld:
		return "held"
	case agentsession.CallInFlight:
		return "in_flight"
	case agentsession.CallNeverStarted:
		return "never_started"
	case agentsession.CallAnswered:
		return "answered"
	case agentsession.CallReturned:
		return "returned"
	default:
		return "unknown"
	}
}

// lateOutputs are the late outputs on entries by call ID: what a callee
// handed back after its call's turn. Each is a second output of a call
// whose first said that the work goes on, and the only one of a call that
// had none.
func lateOutputs(entries []agentsession.Entry) map[string]*agentsession.ItemEntry {
	out := map[string]*agentsession.ItemEntry{}
	for _, e := range entries {
		if ie, ok := e.(*agentsession.ItemEntry); ok {
			if _, late := agentsession.LateOf(ie.Item); late {
				out[ie.Item.(*openresponses.FunctionCallOutput).CallID] = ie
			}
		}
	}
	return out
}

// endOf is how the work ended that an output is the end of.
func endOf(e *agentsession.ItemEntry) string {
	if l, ok := agentsession.LateOf(e.Item); ok && l.Status == agentsession.LateCancelled {
		return "cancelled"
	}
	if failed(e) {
		return "failed"
	}
	return "ran"
}

// failed reports whether an output says that its tool failed: the entry
// marks it, the result is an error, or the work failed.
func failed(e *agentsession.ItemEntry) bool {
	l, late := agentsession.LateOf(e.Item)
	return e.Failed || agentsession.IsErrorOf(e.Item) || late && l.Status == agentsession.LateFailed
}

func outputFeatures(e *agentsession.ItemEntry) *OutputFeatures {
	f := &OutputFeatures{Failed: failed(e)}
	if out, ok := e.Item.(*openresponses.FunctionCallOutput); ok {
		f.Bytes = len(out.Output.String())
	}
	if e.Trust != nil {
		f.Trust = append([]string(nil), e.Trust.Reads...)
	}
	return f
}

// verdictRecord is the part of agentpolicy's verdict record a view
// reads.
type verdictRecord struct {
	CallID   string          `json:"call_id"`
	Action   string          `json:"action"`
	Rule     string          `json:"rule"`
	Source   string          `json:"source"`
	Reason   string          `json:"reason"`
	By       string          `json:"by"`
	Subject  string          `json:"subject"`
	Confined string          `json:"confined"`
	Held     bool            `json:"held"`
	Grant    string          `json:"grant"`
	Policy   json.RawMessage `json:"policy"`
}

// gateVerdicts reads the policy engine's own verdict on each call: the
// first verdict recorded for the call by the policy, not a reviewer's or
// a person's answer, which are what an evaluator is asked to give.
func gateVerdicts(entries []agentsession.Entry) map[string]*GateVerdict {
	out := map[string]*GateVerdict{}
	for _, e := range entries {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != verdictNS {
			continue
		}
		var r verdictRecord
		if json.Unmarshal(ce.Data, &r) != nil {
			continue
		}
		id := r.CallID
		if id == "" {
			id = ce.CallID
		}
		if id == "" || r.Grant != "" || (r.By != "" && r.By != agentsession.ByPolicy) {
			continue
		}
		if _, seen := out[id]; seen {
			continue
		}
		out[id] = &GateVerdict{Action: r.Action, Rule: r.Rule, Source: r.Source, Reason: r.Reason,
			Subject: r.Subject, Confined: r.Confined, Held: r.Held}
	}
	return out
}

// isStanding reports whether a verdict record is a grant, a revocation
// or a policy replacement: what is in force, not a decision on a call.
func isStanding(data json.RawMessage) bool {
	var r verdictRecord
	if json.Unmarshal(data, &r) != nil {
		return false
	}
	return r.Grant != "" || len(r.Policy) > 0
}
