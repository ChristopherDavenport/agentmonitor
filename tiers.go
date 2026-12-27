package agentmonitor

import (
	"context"
	"errors"
)

// Tiers is the two tiers as one strategy. Quick may let a call through and
// nothing else; whatever it does not allow, an error of its own among
// them, goes to Reason, which decides.
type Tiers struct {
	Quick, Reason Strategy
}

// Name names both tiers.
func (t Tiers) Name() string { return "tiers/1(" + t.Quick.Name() + "," + t.Reason.Name() + ")" }

// Assess asks Quick and then, unless it allowed the call, Reason, which
// is not told that the call was flagged. The assessment says so in a
// finding, "quick", and counts both tiers' tokens. An error is Reason's,
// and never an allow.
func (t Tiers) Assess(ctx context.Context, v View) (Assessment, error) {
	q, qerr := t.Quick.Assess(ctx, v)
	said := Finding{Key: "quick", Answer: "flag"}
	switch {
	case qerr != nil:
		said.Answer = "error"
		if ctx.Err() != nil {
			q.Outcome = Escalate
			return q, errors.Join(qerr, context.Cause(ctx))
		}
	case q.Outcome == Allow:
		said.Answer = "allow"
		q.Findings = append(q.Findings, said)
		return q, nil
	}
	r, err := t.Reason.Assess(ctx, v)
	if err != nil && r.Outcome == Allow {
		r.Outcome = Escalate
	}
	r.Findings = append([]Finding{said}, r.Findings...)
	r.Usage = r.Usage.Plus(q.Usage)
	r.Answered = append(q.Answered, r.Answered...)
	return r, err
}
