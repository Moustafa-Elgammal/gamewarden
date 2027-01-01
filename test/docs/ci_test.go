package docs

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// run runs a script of the repository and returns what it prints.
func run(t *testing.T, stdin, script string, args ...string) string {
	t.Helper()
	cmd := exec.Command("bash", append([]string{script}, args...)...) //nolint:gosec // scripts of this repository
	cmd.Dir, cmd.Stdin = root, strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v", script, args, err)
	}
	return string(out)
}

// What CI runs for a pull request. A path that is not text has to bring every test.
func TestWhatCIRuns(t *testing.T) {
	const docs, all = "./test/docs/... ./internal/docgen/...", "./..."
	for _, tc := range []struct {
		paths    string
		go_, run string
		packages string
	}{
		{"docs/RUNBOOK.md\nREADME.md\nsite/src/content/docs/index.mdx", "false", "true", docs},
		{"docs/tutorials/03-accept-signed-calls.sh\ndocs/openapi/studio.yaml", "false", "true", docs},
		{"docs/RUNBOOK.md\ninternal/gateway/gateway.go", "true", "true", all},
		{"internal/gateway/gateway.go\ndocs/RUNBOOK.md", "true", "true", all},
		{"docs/RUNBOOK.md\ndeploy/helm/gamewarden/values.yaml", "false", "true", all},
		{"examples/city/manifest.yaml", "false", "true", all},
		{"web/portal/src/reasons.ts", "false", "true", all},
		{"web/portal/test/caps-at.json", "false", "true", all},
		{"go.mod", "true", "true", all},
		{"examples/README.md", "false", "true", all}, // not a text at the root
		{"site/astro.config.mjs", "false", "false", ""},
		// A Go file that was renamed to a text: both names arrive.
		{"docs/old.txt\ninternal/gateway/old.go", "true", "true", all},
		{"docs/RUNBOOK.md\ninternal/gateway/é.go", "true", "true", all},
		{"docs/RUNBOOK.md\n" + `"internal/gateway/\303\251.go"`, "true", "true", all}, // as git prints it
		{"docs/RUNBOOK.md\ngo.work", "true", "true", all},
		{"examples/game/go.mod", "true", "true", all},
		// Nobody knows what changed.
		{"", "true", "true", all},
		{strings.Repeat("docs/a.md\n", 3000), "true", "true", all},
	} {
		got := run(t, tc.paths+"\n", "scripts/ci-changes.sh")
		for _, want := range []string{"go=" + tc.go_ + "\n", "test=" + tc.run + "\n", "packages=" + tc.packages} {
			if !strings.Contains(got, want) || (tc.packages != "" && !strings.Contains(got, "packages="+tc.packages+"\n")) {
				t.Errorf("%q: want %q in %q", tc.paths, want, got)
			}
		}
	}
}

// Only the packages that CI runs for a change of text may read the text. Another one would not be run.
func TestOnlyTheseTestsReadTheDocs(t *testing.T) {
	reads := regexp.MustCompile(`"(\.\./)+(docs|[A-Z_]+\.md|site/src/content)[/"]|"docs/[^"]*"|"(README|CHANGELOG|SECURITY|AGENTS|CONTRIBUTING)\.md"`)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (strings.HasPrefix(d.Name(), ".") && len(d.Name()) > 2 || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+string(filepath.Separator)))
		if !strings.HasSuffix(p, "_test.go") || strings.HasPrefix(rel, "test/docs/") || strings.HasPrefix(rel, "internal/docgen/") {
			return nil
		}
		src, err := os.ReadFile(p) //nolint:gosec // repository file
		if err != nil {
			return err
		}
		if hit := reads.Find(src); hit != nil {
			t.Errorf("%s reads %s. Move that test to test/docs, or change docs_packages in scripts/ci-changes.sh", rel, hit)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The parts that CI runs side by side have every tutorial once, and the workflow has every part.
func TestEveryTutorialIsInOnePart(t *testing.T) {
	list := func(args ...string) []string {
		var out []string
		for l := range strings.Lines(run(t, "", "docs/tutorials/run-all.sh", append(args, "--list")...)) {
			if l = strings.TrimSpace(l); strings.HasSuffix(l, ".sh") {
				out = append(out, l)
			}
		}
		return out
	}
	all := list()
	if len(all) < 15 {
		t.Fatalf("only %d tutorials: %v", len(all), all)
	}
	workflow, err := os.ReadFile(filepath.Join(root, ".github/workflows/guides.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, p := range []string{"1/3", "2/3", "3/3"} {
		mine := list("--part", p)
		if len(mine) == 0 {
			t.Errorf("part %s is empty", p)
		}
		if !strings.Contains(string(workflow), `"`+p+`"`) {
			t.Errorf("guides.yml does not run part %s", p)
		}
		parts = append(parts, mine...)
	}
	slices.Sort(parts)
	if !slices.Equal(parts, all) {
		t.Errorf("parts have %v\nall are %v", parts, all)
	}
}
