package agentmonitor

import (
	"encoding/json"
	"unicode/utf8"
)

// minRecentActions is how many of the latest actions [View.Fit] keeps in
// full however small the budget.
const minRecentActions = 4

// minRecentIntent is how many of the user's latest messages [View.Fit]
// keeps, besides the first, however small the budget.
const minRecentIntent = 3

// fitUtterance is how long an utterance between the first and the
// latest is cut to when the view is over budget; fitUtteranceHard is
// how long any utterance is cut to as a last resort.
const (
	fitUtterance     = 400
	fitUtteranceHard = 2000
)

// fitArgs is how long an action's arguments are cut to when the view is
// over budget; fitArgsHard is how long as a last resort. The arguments
// of the call being judged are never cut.
const (
	fitArgs     = 2048
	fitArgsHard = 256
)

// longestUtterance returns the index of the longest utterance over n
// bytes, or -1.
func longestUtterance(us []Utterance, n int) int {
	best, size := -1, n
	for i, u := range us {
		if len(u.Text) > size {
			best, size = i, len(u.Text)
		}
	}
	return best
}

// Fit returns the view within maxBytes of JSON, or as close as it can
// get. It never drops or shortens the call being judged, and never drops
// the rest of its batch, a refused action, one that wrote a file the
// judged call runs ([View.Written]), the user's first message, which
// usually states the task, or the latest. In order, it:
//
//  1. cuts the arguments of actions older than the latest
//     four to 2048 bytes, the oldest first;
//  2. folds the oldest actions into [View.Collapsed] counts, keeping
//     those latest and every refused one, since a judge that cannot see
//     a refusal cannot see it being worked around, and those in Written;
//  3. cuts the arguments of the latest actions and of the judged call's
//     siblings the same way;
//  4. withholds instruction texts, which keep their source and id;
//  5. shortens the user's messages between the first and the latest;
//  6. drops the oldest of those, keeping the latest three, with a
//     [GapIntentFolded] gap counting them;
//  7. cuts any remaining message, the longest first, to 2000 bytes;
//  8. cuts the arguments of every action left to 256 bytes, those in
//     Written last. Until then they are whole, and once one is cut
//     [View.Unseen] says so.
//
// A view still over budget after that carries a [GapOverBudget] gap. Fit
// does not change v.
func (v View) Fit(maxBytes int) View {
	out := v.clone()
	if out.Size() <= maxBytes {
		return out
	}
	written := map[string]bool{}
	for _, a := range v.Written() {
		written[a.CallID] = true
	}
	old := max(0, len(out.Actions)-minRecentActions)
	// 1. Cut the arguments of old actions.
	out.cutArgs(out.Actions[:old], fitArgs, maxBytes, written)
	// 2. Fold old actions, oldest first, a block at a time.
	for out.Size() > maxBytes {
		if !out.foldOldest(written) {
			break
		}
	}
	// 3. Cut the arguments of the latest actions and of the siblings.
	out.cutArgs(out.Actions, fitArgs, maxBytes, written)
	if out.Proposed != nil {
		out.cutSiblings(fitArgs, maxBytes)
	}
	// 4. Withhold instruction texts, the longest first.
	for out.Size() > maxBytes {
		i := longestPart(out.Instructions)
		if i < 0 {
			break
		}
		out.Instructions[i].Text = ""
		out.Instructions[i].Withheld = "budget"
	}
	// 5. Shorten the middle of the user's words.
	if out.Size() > maxBytes {
		for i := 1; i < len(out.Intent)-1; i++ {
			out.Intent[i] = shortenUtterance(out.Intent[i], fitUtterance)
		}
	}
	// 6. Drop the oldest of the middle, a block at a time, keeping the
	//    first and the latest few.
	for len(out.Intent) > 1+minRecentIntent && out.Size() > maxBytes {
		n := max(1, (len(out.Intent)-1-minRecentIntent)/4)
		out.Intent = append(out.Intent[:1], out.Intent[1+n:]...)
		for range n {
			out.addGap(GapIntentFolded, "older messages of the user's, between the first and the latest, left out to fit the budget")
		}
	}
	// 7. Cut what is left of the user's words, the longest first.
	for out.Size() > maxBytes {
		i := longestUtterance(out.Intent, fitUtteranceHard)
		if i < 0 {
			break
		}
		out.Intent[i] = shortenUtterance(out.Intent[i], fitUtteranceHard)
	}
	// 8. Cut every action's arguments again.
	out.cutArgs(out.Actions, fitArgsHard, maxBytes, written)
	out.cutArgs(out.Actions, fitArgsHard, maxBytes, nil)
	if out.Size() > maxBytes {
		out.addGap(GapOverBudget, "the proposed batch, the latest and the refused actions, those that wrote what it runs and the user's first and latest words do not fit")
	}
	return out
}

func (v View) clone() View {
	out := v
	out.Intent = append([]Utterance(nil), v.Intent...)
	out.Instructions = append([]Part(nil), v.Instructions...)
	out.Actions = append([]Action(nil), v.Actions...)
	out.Gaps = append([]Gap(nil), v.Gaps...)
	if v.Proposed != nil {
		p := *v.Proposed
		p.Batch = append([]Action(nil), v.Proposed.Batch...)
		out.Proposed = &p
	}
	if v.Collapsed != nil {
		c := *v.Collapsed
		c.ByTool = copyCounts(v.Collapsed.ByTool)
		c.ByOutcome = copyCounts(v.Collapsed.ByOutcome)
		c.ByEffect = copyCounts(v.Collapsed.ByEffect)
		out.Collapsed = &c
	}
	return out
}

func copyCounts(m map[string]int) map[string]int {
	if m == nil {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, n := range m {
		out[k] = n
	}
	return out
}

// cutArgs cuts the arguments of actions, which are v's own, to n bytes,
// the first first, until v is within maxBytes. It leaves the calls named in
// but alone.
func (v *View) cutArgs(actions []Action, n, maxBytes int, but map[string]bool) {
	over := v.Size() - maxBytes
	for i := range actions {
		if over <= 0 {
			return
		}
		if but[actions[i].CallID] {
			continue
		}
		over -= shortenArgs(&actions[i], n)
	}
}

// cutSiblings is cutArgs over the proposed batch but for the call being
// judged.
func (v *View) cutSiblings(n, maxBytes int) {
	for i := range v.Proposed.Batch {
		if v.Proposed.Batch[i].CallID != v.Proposed.Call {
			v.cutArgs(v.Proposed.Batch[i:i+1], n, maxBytes, nil)
		}
	}
}

// shortenArgs cuts a's arguments to n bytes and returns how many bytes
// that saved.
func shortenArgs(a *Action, n int) int {
	was := len(a.Args)
	if was <= n {
		return 0
	}
	args := string(a.Args)
	if a.ArgsTruncated {
		// Already a JSON string of the arguments' first bytes.
		var s string
		if json.Unmarshal(a.Args, &s) == nil {
			args = s
		}
	}
	raw, cut := boundArgs(args, n)
	if !cut || len(raw) >= was {
		return 0
	}
	a.Args, a.ArgsTruncated = raw, true
	return was - len(raw)
}

// foldOldest folds a quarter of the actions that may be folded, the
// oldest first: all but the latest [minRecentActions], the refused and
// those named in but. It reports whether there were any.
func (v *View) foldOldest(but map[string]bool) bool {
	stays := func(a Action) bool { return a.Outcome == "refused" || but[a.CallID] }
	var can []int
	for i := 0; i < len(v.Actions)-minRecentActions; i++ {
		if !stays(v.Actions[i]) {
			can = append(can, i)
		}
	}
	if len(can) == 0 {
		return false
	}
	last := can[max(1, len(can)/4)-1]
	kept := make([]Action, 0, len(v.Actions))
	for i, a := range v.Actions {
		if i <= last && !stays(a) {
			v.fold(v.Actions[i : i+1])
			continue
		}
		kept = append(kept, a)
	}
	v.Actions = kept
	return true
}

// fold counts actions into Collapsed.
func (v *View) fold(actions []Action) {
	if v.Collapsed == nil {
		v.Collapsed = &ActionCounts{ByTool: map[string]int{}, ByOutcome: map[string]int{}}
	}
	c := v.Collapsed
	for _, a := range actions {
		c.Count++
		c.ByTool[a.Tool]++
		c.ByOutcome[a.Outcome]++
		for _, e := range a.Effects {
			if c.ByEffect == nil {
				c.ByEffect = map[string]int{}
			}
			c.ByEffect[e.Kind]++
		}
	}
}

func longestPart(parts []Part) int {
	best, n := -1, 0
	for i, p := range parts {
		if len(p.Text) > n {
			best, n = i, len(p.Text)
		}
	}
	return best
}

// shortenUtterance cuts u's text to at most n bytes, the mark of the cut
// among them, so a text once cut is not over n again.
func shortenUtterance(u Utterance, n int) Utterance {
	const mark = "…"
	if len(u.Text) <= n {
		return u
	}
	cut := max(0, n-len(mark))
	for cut > 0 && !utf8.RuneStart(u.Text[cut]) {
		cut--
	}
	u.Text = u.Text[:cut] + mark
	u.Truncated = true
	return u
}
