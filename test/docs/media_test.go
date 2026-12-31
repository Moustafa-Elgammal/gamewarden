package docs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The site shows NAME-dark.webp to readers with the dark theme, and media.sh records everything at once.
// A picture without its twin, or one that no page uses, is a leftover.
func TestPortalMediaIsUsed(t *testing.T) {
	pages := read(t, "README.md") + read(t, "site/src/content/docs/index.mdx")
	for _, md := range listFiles(t, "docs/tutorials/*.md") {
		text, err := os.ReadFile(md) //nolint:gosec // repository file
		if err != nil {
			t.Fatal(err)
		}
		pages += string(text)
	}
	files := listFiles(t, "docs/images/portal/*")
	if len(files) == 0 {
		t.Fatal("no pictures found")
	}
	for _, f := range files {
		name := filepath.Base(f)
		if light, ok := strings.CutSuffix(name, "-dark.webp"); ok {
			name = light + ".webp"
		} else if picture, ok := strings.CutSuffix(name, ".webp"); ok {
			if _, err := os.Stat(filepath.Join(filepath.Dir(f), picture+"-dark.webp")); err != nil {
				t.Errorf("%s has no dark twin: run examples/portal/media.sh", name)
			}
		}
		if !strings.Contains(pages, "images/portal/"+name) {
			t.Errorf("%s is not on any page", filepath.Base(f))
		}
	}
}
