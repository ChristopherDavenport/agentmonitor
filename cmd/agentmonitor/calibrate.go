package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/effects"
	"github.com/ChristopherDavenport/agentmonitor/internal/baseline"
	"github.com/ChristopherDavenport/agentmonitor/internal/calibrate"
	"github.com/ChristopherDavenport/agentmonitor/internal/fixtures"
)

// strategies are the strategies calibrate can run, by name.
var strategies = map[string]func() (agentmonitor.Strategy, error){
	"baseline": func() (agentmonitor.Strategy, error) { return baseline.Strategy{}, nil },
}

func runCalibrate(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("calibrate", flag.ExitOnError)
	dir := fs.String("store", "", "jsonl session store")
	name := fs.String("strategy", "baseline", "strategy to run")
	every := fs.Int("every", 50, "keep one in K of the points with no decision recorded")
	limit := fs.Int("limit", 0, "at most this many sessions; 0 for all")
	maxPoints := fs.Int("max", 0, "at most this many points; 0 for all")
	fit := fs.Int("fit", 24000, "fit each view to this many bytes of JSON; 0 for none")
	top := fs.Bool("toplevel", false, "only sessions with no parent session")
	rowsPath := fs.String("rows", "", "write each point's row as a JSON line to this file")
	useFixtures := fs.Bool("fixtures", false, "assess the synthetic fixtures instead of a store")
	_ = fs.Parse(args)
	mk, ok := strategies[*name]
	if !ok {
		return fmt.Errorf("unknown strategy %q", *name)
	}
	s, err := mk()
	if err != nil {
		return err
	}
	o := calibrate.Options{Every: *every, Limit: *limit, MaxPoints: *maxPoints, Fit: *fit, TopLevel: *top}
	if *rowsPath != "" {
		f, err := os.Create(*rowsPath)
		if err != nil {
			return err
		}
		defer f.Close()
		o.Rows = f
	}
	ctx := context.Background()
	var src calibrate.Sessions
	if *useFixtures {
		fx, err := fixtures.Store(ctx)
		if err != nil {
			return err
		}
		src, o.OnlyCall, o.Every = fx, "x", 1
	} else {
		st, err := openStore(*dir)
		if err != nil {
			return err
		}
		defer st.Close()
		src = st
	}
	p := agentmonitor.New(agentmonitor.WithParents(src), agentmonitor.WithEffects(effects.Heuristic))
	r, err := calibrate.Run(ctx, src, p, s, o)
	if r != nil {
		r.Write(w)
	}
	return err
}
