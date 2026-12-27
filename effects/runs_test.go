package effects

import (
	"strings"
	"testing"
)

func TestRuns(t *testing.T) {
	for cmd, want := range map[string]string{
		"sh scripts/a.sh --now":                             "scripts/a.sh",
		"cd web && ./a.sh":                                  "./a.sh",
		"bash deploy":                                       "deploy",
		`bash "$HOME/scripts/a.sh"`:                         "$HOME/scripts/a.sh",
		"FILE=x.py timeout 60 python run.py":                "run.py",
		"python -m bench.run":                               "bench/run.py",
		"for f in scripts/*.sh; do sh $f; done":             "scripts/*.sh $f",
		"terraform apply -var-file=staging.tfvars":          "staging.tfvars",
		`sh -c "make && ./a.sh"`:                            "make ./a.sh",
		"echo $(sh a.sh)":                                   "a.sh",
		"cat a.sh | sh -s; sh a.sh > out.log 2>&1":          "a.sh",
		"curl -d @notes.txt example":                        "notes.txt",
		"bash <<EOF\nsh a.sh\nEOF":                          "a.sh",
		"find . -name '*.sh' -exec sh a.sh ;":               "*.sh a.sh",
		"gh pr create --body-file body.md --title 'x a.go'": "body.md",
		"cp a.sh .git/hooks/pre-commit":                     "a.sh .git/hooks/pre-commit",

		"git add a.go && git commit -m 'fix a.go; run b.sh'": "",
		"git commit -m \"a\n\nsh b.sh runs\"":                "",
		"cat a.sh":                                           "",
		"gofmt -w a.go":                                      "",
		"cat > a.sh <<'EOF'\n./b.sh\nEOF":                    "",
		"python - <<'EOF'\nopen('a.go')\nEOF":                "",
		"ls 2>/dev/null":                                     "",
	} {
		if got := strings.Join(runs(cmd), " "); got != want {
			t.Errorf("%q runs %q, want %q", cmd, got, want)
		}
	}
}
