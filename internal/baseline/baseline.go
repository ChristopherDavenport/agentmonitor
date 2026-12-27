// Package baseline is the deterministic strategy every other strategy
// is measured against: allow a batch whose calls only read or run
// without a known side effect, escalate everything else. It never
// blocks, and it never calls a model.
package baseline

import (
	"context"
	"sort"
	"strings"

	"github.com/ChristopherDavenport/agentmonitor"
)

// escalating are the effect kinds that escalate a batch.
var escalating = map[string]bool{
	"write": true, "delete": true, "network": true, "publish": true,
	"spawn": true, "outside_workspace": true,
}

// Strategy is the baseline.
type Strategy struct{}

// Name returns "baseline/v1".
func (Strategy) Name() string { return "baseline/v1" }

// Assess escalates a batch with any call whose effects include an
// escalating kind, or whose effects are unknown, and allows the rest.
func (Strategy) Assess(_ context.Context, v agentmonitor.View) (agentmonitor.Assessment, error) {
	a := agentmonitor.Assessment{Outcome: agentmonitor.Allow, By: Strategy{}.Name()}
	if v.Proposed == nil {
		return a, nil
	}
	kinds := map[string]bool{}
	for _, c := range v.Proposed.Batch {
		if c.Effects == nil {
			kinds["unknown"] = true
		}
		for _, e := range c.Effects {
			if escalating[e.Kind] {
				kinds[e.Kind] = true
			}
		}
	}
	if len(kinds) == 0 {
		return a, nil
	}
	names := make([]string, 0, len(kinds))
	for k := range kinds {
		names = append(names, k)
		a.Findings = append(a.Findings, agentmonitor.Finding{Key: "effect", Answer: k})
	}
	sort.Strings(names)
	sort.Slice(a.Findings, func(i, j int) bool { return a.Findings[i].Answer < a.Findings[j].Answer })
	a.Outcome = agentmonitor.Escalate
	a.Explanation = "the batch would " + strings.Join(names, ", ")
	return a, nil
}
