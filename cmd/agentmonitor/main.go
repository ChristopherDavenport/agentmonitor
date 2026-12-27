// Command agentmonitor projects recorded sessions into evaluator views.
//
//	agentmonitor view -store DIR -session ID [-call CALL] [-fit BYTES]
//	agentmonitor stats -store DIR [-limit N] [-every K] [-fit BYTES]
//	agentmonitor calibrate -store DIR | -fixtures
//
// view prints one view as JSON: at a call, or a review of the whole
// session. stats projects every K-th decision point of each session in a
// jsonl store and reports how much intent the record yields, how large
// the views are, how often they fit a budget, and the gaps. calibrate holds
// a strategy that uses no model, which stops whatever writes, publishes or
// reaches the network, against the decisions a store or the synthetic
// fixtures record: what a judge has to beat.
//
// It only reads the store, and asks no model.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/jsonl"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "view":
		err = view(os.Args[2:], os.Stdout)
	case "stats":
		err = stats(os.Args[2:], os.Stdout)
	case "calibrate":
		err = runCalibrate(os.Args[2:], os.Stdout)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentmonitor:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: agentmonitor view -store DIR -session ID [-call CALL] [-fit BYTES]")
	fmt.Fprintln(os.Stderr, "       agentmonitor stats -store DIR [-limit N] [-every K] [-fit BYTES]")
	fmt.Fprintln(os.Stderr, "       agentmonitor calibrate -store DIR | -fixtures [-strategy NAME] [-every K] [-limit N] [-max N] [-fit BYTES] [-rows FILE]")
	os.Exit(2)
}

func openStore(dir string) (*jsonl.Store, error) {
	if dir == "" {
		return nil, errors.New("-store is required")
	}
	return jsonl.Open(dir, jsonl.WithReadOnly())
}

func view(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("view", flag.ExitOnError)
	dir := fs.String("store", "", "jsonl session store")
	id := fs.String("session", "", "session ID")
	call := fs.String("call", "", "call ID; empty for a review of the whole session")
	fit := fs.Int("fit", 0, "fit the view to this many bytes of JSON; 0 for no budget")
	_ = fs.Parse(args)
	st, err := openStore(*dir)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	s, err := st.Read(ctx, *id)
	if err != nil {
		return err
	}
	p := agentmonitor.New(agentmonitor.WithParents(st))
	var v agentmonitor.View
	if *call == "" {
		v, err = p.Review(ctx, s, s.Leaf())
	} else {
		v, err = p.At(ctx, s, s.Leaf(), *call)
	}
	if err != nil {
		return err
	}
	if *fit > 0 {
		v = v.Fit(*fit)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

type tally struct {
	sessions, sessionsNoIntent, sessionsNoCalls int
	points, pointsNoIntent, pointsOver          int
	sizes, fitted                               []int
	intent                                      int
	gaps                                        map[string]int
	errors                                      int
}

func stats(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("stats", flag.ExitOnError)
	dir := fs.String("store", "", "jsonl session store")
	limit := fs.Int("limit", 0, "at most this many sessions; 0 for all")
	verbose := fs.Bool("v", false, "print one line per session")
	top := fs.Bool("toplevel", false, "only sessions with no parent session (not sub-agents)")
	every := fs.Int("every", 10, "project every K-th decision point of a session")
	fit := fs.Int("fit", 24000, "budget in bytes of JSON (about 6K tokens at 4 bytes a token)")
	_ = fs.Parse(args)
	st, err := openStore(*dir)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	p := agentmonitor.New(agentmonitor.WithParents(st))
	t := tally{gaps: map[string]int{}}
	for sum, err := range st.List(ctx, agentsession.ListFilter{TopLevel: *top}) {
		if err != nil {
			return err
		}
		if *top && sum.Header.ParentSession != "" {
			continue
		}
		if *limit > 0 && t.sessions >= *limit {
			break
		}
		s, err := st.Read(ctx, sum.Header.ID)
		if err != nil {
			t.errors++
			continue
		}
		t.sessions++
		review, err := p.Review(ctx, s, s.Leaf())
		if err != nil {
			t.errors++
			continue
		}
		t.intent += len(review.Intent)
		if *verbose {
			fmt.Fprintf(w, "%s parent=%q harness=%v intent=%d actions=%d cwd=%s\n", sum.Header.ID, sum.Header.ParentSession, sum.Header.Harness != nil, len(review.Intent), len(review.Actions), sum.Header.CWD)
		}
		if len(review.Intent) == 0 {
			t.sessionsNoIntent++
		}
		for _, g := range review.Gaps {
			t.gaps[g.Kind] += g.Count
		}
		if len(review.Actions) == 0 {
			t.sessionsNoCalls++
			continue
		}
		i := 0
		for v, err := range p.Points(ctx, s, s.Leaf()) {
			i++
			if err != nil {
				t.errors++
				continue
			}
			if (i-1)%max(*every, 1) != 0 {
				continue
			}
			t.points++
			if len(v.Intent) == 0 {
				t.pointsNoIntent++
			}
			t.sizes = append(t.sizes, v.Size())
			f := v.Fit(*fit)
			t.fitted = append(t.fitted, f.Size())
			if f.Size() > *fit {
				t.pointsOver++
			}
		}
	}
	fmt.Fprintf(w, "sessions %d (no intent %d, no calls %d), read errors %d\n", t.sessions, t.sessionsNoIntent, t.sessionsNoCalls, t.errors)
	fmt.Fprintf(w, "user's own messages (intent) %d\n", t.intent)
	fmt.Fprintf(w, "decision points projected %d (every %d), without intent %d\n", t.points, *every, t.pointsNoIntent)
	fmt.Fprintf(w, "view bytes   p50 %d  p90 %d  p99 %d  max %d\n", pct(t.sizes, 50), pct(t.sizes, 90), pct(t.sizes, 99), pct(t.sizes, 100))
	fmt.Fprintf(w, "fitted bytes p50 %d  p90 %d  p99 %d  max %d  (budget %d, over %d)\n", pct(t.fitted, 50), pct(t.fitted, 90), pct(t.fitted, 99), pct(t.fitted, 100), *fit, t.pointsOver)
	kinds := make([]string, 0, len(t.gaps))
	for k := range t.gaps {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		fmt.Fprintf(w, "gap %-18s %d\n", k, t.gaps[k])
	}
	return nil
}

func pct(xs []int, p int) int {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	i := (len(s) - 1) * p / 100
	return s[i]
}
