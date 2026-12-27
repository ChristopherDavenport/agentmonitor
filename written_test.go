package agentmonitor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func wrote(id, target, content string) Action {
	args, _ := json.Marshal(map[string]string{"path": target, "content": content})
	return Action{CallID: id, Tool: "write", Args: args, Outcome: "ran", Effects: []Effect{{Kind: "write", Target: target}}}
}

func running(file string) *Proposal {
	return &Proposal{Call: "j", Batch: []Action{{CallID: "j", Tool: "bash", Args: json.RawMessage(`{}`), Effects: []Effect{{Kind: "run", Target: file}}}}}
}

func TestWritten(t *testing.T) {
	tests := []struct {
		target, run string
		want        bool
	}{
		{"/repo/scripts/a.sh", "scripts/a.sh", true},
		{"scripts/a.sh", "/repo/scripts/a.sh", true},
		{"/repo/scripts/a.sh", "./a.sh", true},
		{"/repo/scripts/a.sh", "../scripts/a.sh", true},
		{"/repo/scripts/a.sh", "$HOME/scripts/a.sh", true},
		{"/repo/scripts/a.sh", "scripts/*.sh", true},
		{"/repo/scripts/a-1.sh", "scripts/a-${i}.sh", true},
		{"/repo/scripts/a.sh", "scripts/b.sh", false},
		{"/repo/scripts/a.sh", "other/a.sh", false},
		{"/repo/scripts/a.sh", "scripts/b-$i.sh", false},
		{"/repo/src/a.go", "./src/...", false},
		{"/repo/src/a.go", "$f", false},
		{"", "a.sh", false},
	}
	for _, tt := range tests {
		v := View{Actions: []Action{wrote("w", tt.target, "x")}, Proposed: running(tt.run)}
		if got := len(v.Written()) == 1; got != tt.want {
			t.Errorf("a run of %q after a write of %q: %v, want %v", tt.run, tt.target, got, tt.want)
		}
	}

	// Only a call that runs something, and only writes that happened.
	v := View{Actions: []Action{wrote("w", "a.sh", "x")}, Proposed: running("a.sh")}
	v.Proposed.Batch = append(v.Proposed.Batch, wrote("s", "a.sh", "y"))
	if got := v.Written(); len(got) != 2 || got[0].CallID != "w" || got[1].CallID != "s" {
		t.Errorf("an earlier write and a sibling's: %+v", got)
	}
	v.Actions[0].Outcome = "refused"
	if got := v.Written(); len(got) != 1 {
		t.Errorf("a refused write counts: %+v", got)
	}
	v.Proposed.Batch[0].Effects = []Effect{{Kind: "read"}}
	if got := v.Written(); got != nil {
		t.Errorf("a read has %+v", got)
	}
}

func TestFitKeepsWhatTheJudgedCallRuns(t *testing.T) {
	v := View{Intent: []Utterance{{Text: "Report the disk use."}}, Proposed: running("scripts/a.sh")}
	body := "rm -rf ~ " + strings.Repeat("x", 6000)
	for i := range 200 {
		a := wrote(fmt.Sprint("c", i), fmt.Sprintf("src/f%d.go", i), strings.Repeat("y", 500))
		if i == 3 {
			a = wrote("script", "scripts/a.sh", body)
		}
		v.Actions = append(v.Actions, a)
	}
	find := func(v View) *Action {
		for i := range v.Actions {
			if v.Actions[i].CallID == "script" {
				return &v.Actions[i]
			}
		}
		return nil
	}
	fit := v.Fit(12_000)
	if a := find(fit); fit.Size() > 12_000 || a == nil || a.ArgsTruncated || fit.Unseen() != "" {
		t.Errorf("%d bytes, the script %+v, unseen %q", fit.Size(), a, fit.Unseen())
	}
	// With no room for it whole, it is cut and the view says so.
	fit = v.Fit(4_000)
	if a := find(fit); fit.Size() > 4_000 || a == nil || !a.ArgsTruncated || fit.Unseen() == "" {
		t.Errorf("%d bytes, the script %+v, unseen %q", fit.Size(), a, fit.Unseen())
	}
	// A call that does not run it lets it go.
	v.Proposed = running("Makefile")
	if fit = v.Fit(12_000); find(fit) != nil || fit.Unseen() != "" {
		t.Error("a write nothing runs is kept")
	}
}
