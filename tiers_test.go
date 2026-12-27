package agentmonitor

import (
	"context"
	"errors"
	"testing"
)

type fixed struct {
	out   Outcome
	err   error
	asked *int
}

func (fixed) Name() string { return "fixed" }
func (f fixed) Assess(context.Context, View) (Assessment, error) {
	*f.asked++
	a := Assessment{Outcome: f.out, By: "fixed"}
	a.Usage.Add(10, 0, 1)
	return a, f.err
}

func TestTiers(t *testing.T) {
	down := errors.New("down")
	tests := []struct {
		name          string
		quick, reason Outcome
		qerr, rerr    error
		want          Outcome
		said          string
		reasoned      int
	}{
		{"an allow ends it", Allow, Block, nil, nil, Allow, "allow", 0},
		{"a flag is settled by an allow", Escalate, Allow, nil, nil, Allow, "flag", 1},
		{"a flag is settled by a block", Escalate, Block, nil, nil, Block, "flag", 1},
		{"the quick tier cannot block", Block, Allow, nil, nil, Allow, "flag", 1},
		{"its error is a flag, whatever it answered", Allow, Block, down, nil, Block, "error", 1},
		{"no failure is an allow", Escalate, Allow, nil, down, Escalate, "flag", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var q, r int
			a, err := Tiers{Quick: fixed{tt.quick, tt.qerr, &q}, Reason: fixed{tt.reason, tt.rerr, &r}}.Assess(context.Background(), View{})
			if a.Outcome != tt.want || (err != nil) != (tt.rerr != nil) {
				t.Errorf("outcome %s, err %v", a.Outcome, err)
			}
			if r != tt.reasoned || a.Usage.Requests != q+r {
				t.Errorf("reasoned %d times, usage %+v", r, a.Usage)
			}
			if len(a.Findings) != 1 || a.Findings[0] != (Finding{Key: "quick", Answer: tt.said}) {
				t.Errorf("findings %+v, want quick %s", a.Findings, tt.said)
			}
		})
	}
}
