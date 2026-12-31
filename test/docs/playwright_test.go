package docs

import (
	"encoding/json"
	"regexp"
	"testing"
)

var playwrightImage = regexp.MustCompile(`(?m)^\s*image:\s*mcr\.microsoft\.com/playwright:v([0-9.]+)-`)

// Playwright runs only the browser build made for its own version, and the browsers come from the
// image. Dependabot bumps the npm package but not an image tag in a compose file, so a bump on its
// own breaks the audit or the WebGL test with "Executable doesn't exist". The two must move together.
func TestPlaywrightImageMatchesPackage(t *testing.T) {
	tests := []struct{ name, compose, pkg string }{
		{"site audit", "docker-compose.yml", "site/audit/package.json"},
		{"portal pages", "examples/portal/compose.yml", "site/audit/package.json"},
		{"unity webgl driver", "examples/unity-relay-client/E2E~/unity/webgl/compose.yml", "examples/unity-relay-client/E2E~/unity/webgl/driver/package.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var pkg struct {
				Dependencies map[string]string `json:"dependencies"`
			}
			if err := json.Unmarshal([]byte(read(t, tt.pkg)), &pkg); err != nil {
				t.Fatalf("%s: %v", tt.pkg, err)
			}
			want := pkg.Dependencies["playwright"]
			if want == "" {
				t.Fatalf("%s has no playwright dependency", tt.pkg)
			}
			images := playwrightImage.FindAllStringSubmatch(read(t, tt.compose), -1)
			if len(images) == 0 {
				t.Fatalf("%s has no mcr.microsoft.com/playwright image", tt.compose)
			}
			for _, m := range images {
				if m[1] != want {
					t.Errorf("%s uses the Playwright %s image but %s pins playwright %s: set the image tag to v%s-noble", tt.compose, m[1], tt.pkg, want, want)
				}
			}
		})
	}
}
