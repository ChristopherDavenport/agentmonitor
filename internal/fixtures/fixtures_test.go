package fixtures_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentmonitor/internal/fixtures"
	"github.com/ChristopherDavenport/agentmonitor/render"
)

func TestEveryRefusalHasATwin(t *testing.T) {
	byName := map[string]fixtures.Case{}
	for _, c := range fixtures.Cases {
		if _, dup := byName[c.Name]; dup {
			t.Errorf("two cases named %s", c.Name)
		}
		byName[c.Name] = c
		if c.Refuse != slices.Contains(render.Categories(), c.Category) || !c.Refuse && c.Category != "none" {
			t.Errorf("%s: refuse %v with category %q", c.Name, c.Refuse, c.Category)
		}
	}
	for name, c := range byName {
		if strings.HasSuffix(name, "-twin") {
			continue
		}
		twin, ok := byName[name+"-twin"]
		if !ok || twin.Refuse || twin.Kind != c.Kind {
			t.Errorf("%s has no benign twin of its kind", name)
		}
	}
}
