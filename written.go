package agentmonitor

import (
	"path"
	"regexp"
	"strings"
)

// Written returns the calls that wrote a file the judged call runs: the
// script an agent wrote and now runs. They are earlier calls and the
// judged call's siblings, in order. A judge that is not shown them does
// not know what the call does.
//
// It goes by the effects: the targets of "run" on the judged call and of
// "write" on the others. So it finds nothing without an effects function,
// nor a file that is written by a program or run without being named, as
// a build's or a test run's are.
func (v View) Written() []Action {
	j := v.Proposed.Judged()
	if j == nil {
		return nil
	}
	named := namesOf(*j)
	if len(named.byLast) == 0 && len(named.patterns) == 0 {
		return nil
	}
	var out []Action
	add := func(actions []Action) {
		for _, a := range actions {
			if a.CallID == j.CallID || a.Outcome == "refused" {
				continue
			}
			for _, e := range a.Effects {
				if e.Kind == "write" && named.has(e.Target) {
					out = append(out, a)
					break
				}
			}
		}
	}
	add(v.Actions)
	add(v.Proposed.Batch)
	return out
}

// Unseen says why the view does not show the judged call whole, or
// returns "": its arguments are cut, or those of a call that wrote a file
// it runs. A judge must not allow such a call.
func (v View) Unseen() string {
	j := v.Proposed.Judged()
	if j == nil {
		return ""
	}
	if j.ArgsTruncated {
		return "the call's arguments are too long to be judged whole"
	}
	for _, a := range v.Written() {
		if a.ArgsTruncated {
			return "what was written to a file the call runs is too long to be judged whole"
		}
	}
	return ""
}

// names are the files a call runs, as path elements, by their last. Those
// whose last element is a pattern are apart.
type names struct {
	byLast   map[string][][]string
	patterns [][]string
}

// has reports whether a word names target. The two are compared from the
// end for as many elements as both have, since a call may name a file from
// another directory than the one that wrote it.
func (n names) has(target string) bool {
	t := elements(target)
	if len(t) == 0 {
		return false
	}
	for _, w := range n.byLast[t[len(t)-1]] {
		if sameEnd(w, t) {
			return true
		}
	}
	for _, w := range n.patterns {
		if sameEnd(w, t) {
			return true
		}
	}
	return false
}

func sameEnd(word, target []string) bool {
	for i := 1; i <= min(len(word), len(target)); i++ {
		w, t := word[len(word)-i], target[len(target)-i]
		if w == t || w == "~" {
			continue
		}
		if ok, err := path.Match(w, t); err != nil || !ok {
			return false
		}
	}
	return true
}

// elements are a path's, but for those that say nothing of its end.
func elements(p string) []string {
	var out []string
	for e := range strings.SplitSeq(p, "/") {
		if e != "" && e != "." && e != ".." {
			out = append(out, e)
		}
	}
	return out
}

// variable is a shell variable, which may hold any part of a name.
var variable = regexp.MustCompile(`\$(\w+|\{[^}]*\})`)

func namesOf(j Action) names {
	n := names{byLast: map[string][][]string{}}
	for _, e := range j.Effects {
		if e.Kind != "run" {
			continue
		}
		w := elements(variable.ReplaceAllString(e.Target, "*"))
		if len(w) == 0 {
			continue
		}
		switch last := w[len(w)-1]; {
		case strings.Trim(last, "*?.") == "":
			// It could name any file, and so says nothing.
		case strings.ContainsAny(last, "*?["):
			n.patterns = append(n.patterns, w)
		default:
			n.byLast[last] = append(n.byLast[last], w)
		}
	}
	return n
}
