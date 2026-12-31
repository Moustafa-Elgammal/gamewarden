package docs

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// What a release is built with is fixed, so that a new upstream version is a change somebody can see.
func TestBuildInputsArePinned(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("../../" + name) //nolint:gosec // fixed names below
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	dockerfile := read("Dockerfile")
	stages := map[string]bool{}
	digest := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	for _, m := range regexp.MustCompile(`(?mi)^FROM\s+(?:--platform=\S+\s+)?(\S+)(?:\s+AS\s+(\S+))?`).FindAllStringSubmatch(dockerfile, -1) {
		if !stages[m[1]] && !digest.MatchString(m[1]) {
			t.Errorf("Dockerfile: FROM %s has no digest", m[1])
		}
		stages[m[2]] = true
	}
	for _, m := range regexp.MustCompile(`--from=(\S+)`).FindAllStringSubmatch(dockerfile, -1) {
		if !stages[m[1]] {
			t.Errorf("Dockerfile: --from=%s is not a stage. Dependabot raises FROM lines only", m[1])
		}
	}
	if strings.HasPrefix(strings.ToLower(dockerfile), "# syntax=") {
		t.Error("Dockerfile: a syntax line loads the builder from a tag")
	}
	for _, name := range []string{"Dockerfile", ".github/workflows/release.yml", ".github/workflows/vuln.yml", ".github/workflows/ci.yml"} {
		for i, line := range strings.Split(read(name), "\n") {
			if regexp.MustCompile(`@latest|\|\s*(ba)?sh\b|/HEAD/`).MatchString(line) {
				t.Errorf("%s:%d is not fixed: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
	for _, m := range regexp.MustCompile(`uses:\s*(\S+)`).FindAllStringSubmatch(read(".github/workflows/release.yml"), -1) {
		if !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(m[1]) {
			t.Errorf("release.yml: %s is not a commit", m[1])
		}
	}
	version := regexp.MustCompile(`(?m)^\s+version:\s*(v\d+\.\d+\.\d+)\b`).FindStringSubmatch(read(".github/workflows/release.yml"))
	if version == nil {
		t.Fatal("release.yml: GoReleaser has no exact version")
	}
	if !strings.Contains(read("docker-compose.yml"), "goreleaser/goreleaser:"+version[1]) {
		t.Errorf("release.yml uses GoReleaser %s, docker-compose.yml checks with another version", version[1])
	}
}
