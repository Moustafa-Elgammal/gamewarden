package manifest

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const oneTool = "version: 1\ntools:\n  - name: a_tool\n    description: d\n    tier: read\n    http: {method: GET, url: /s}\n"

// Aliases keep working in a manifest that people write.
func TestYAMLAliases(t *testing.T) {
	m, err := ParseYAML(strings.NewReader(oneTool + `    params: &common
      region: &region {type: string, enum: [north, south]}
  - name: b_tool
    description: d
    tier: read
    http: &get {method: GET, url: /s}
    params: *common
  - name: c_tool
    description: d
    tier: read
    http: *get
    params: {to: *region}
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Tools[2]; len(m.Tools[1].Params["region"].Enum) != 2 || got.HTTP.URL != "/s" || got.Params["to"].Enum[1] != "south" {
		t.Fatalf("%+v", m.Tools)
	}
}

// Each of these took a gateway of 512 MiB down, or kept it busy for minutes.
func TestHostileYAML(t *testing.T) {
	list := func(n int, f func(i int) string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(f(i))
		}
		return b.String()
	}
	words := "&words [" + list(200, func(i int) string { return fmt.Sprintf("w%d,", i) }) + "]"
	for name, tc := range map[string]struct{ doc, want string }{
		"16 million words in 40 KiB": {oneTool + "    params: &params\n      p: {type: string, enum: " + words + "}\n" +
			list(200, func(i int) string { return fmt.Sprintf("      p%d: {type: string, enum: *words}\n", i) }) +
			list(400, func(i int) string {
				return fmt.Sprintf("  - {name: tool_%d, description: d, tier: read, http: {method: GET, url: /s}, params: *params}\n", i)
			}), "larger than 1 MiB"},
		"each alias doubles the last": {"a0: &a0 [x, x]\n" + list(40, func(i int) string { return fmt.Sprintf("a%d: &a%d [*a%d, *a%d]\n", i+1, i+1, i, i) }), "larger than 1 MiB"},
		"a long text many times":      {"t: &t \"" + strings.Repeat("x", 50_000) + "\"\nall: [" + strings.Repeat("*t,", 1000) + "]", "larger than 1 MiB"},
		"a block of text many times":  {"t: &t |\n  " + strings.Repeat("x", 50_000) + "\nall: [" + strings.Repeat("*t,", 1000) + "]", "larger than 1 MiB"},
		"merged keys":                 {"a0: &a0 {x: 1, y: 2}\n" + list(40, func(i int) string { return fmt.Sprintf("a%d: &a%d {<<: [*a%d, *a%d]}\n", i+1, i+1, i, i) }), "larger than 1 MiB"},
		"tagged and as a key":         {"a: &a !!seq [" + strings.Repeat("x,", 2000) + "]\nb: &b {k: *a, l: !!seq [*a, *a]}\nall: [" + strings.Repeat("*b,", 1000) + "]", "larger than 1 MiB"},
		"open brackets":               {"version: 1\ntools: " + strings.Repeat("[", 40_000), "nested too deeply"},
		"open braces":                 {"version: 1\ntools: " + strings.Repeat("{a: ", 10_000), "nested too deeply"},
		"dashes on one line":          {"version: 1\ntools:\n" + strings.Repeat("- ", 49_000) + "a", "nested too deeply"},
		"many values":                 {"version: 1\ntools: [" + strings.Repeat("a,", 100_000) + "]", "too many values"},
		"a mistake in a long line":    {"version: 1\ntools: [" + strings.Repeat("a,", 24_000) + "]", "[2:9]"},
		"an alias of itself":          {"version: 1\ntools: &a [*a, *a]", "manifest"},
		"a crash in the library":      {"version: 1\ntools: !t }", "cannot be read"},
		"an unknown alias":            {"version: 1\ntools: *a", "manifest"},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			_, err := ParseYAML(strings.NewReader(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(err.Error()) > 10_000 {
				t.Errorf("got %.200v, want %q", err, tc.want)
			}
			if took := time.Since(start); took > 20*time.Second { // the slowest takes a moment, and one of the old ones an hour
				t.Errorf("took %v", took)
			}
		})
	}
}

// The error text of a broken manifest stays short, whatever is in the file.
func TestProblemsAreBounded(t *testing.T) {
	long := strings.Repeat("\\u0001", 50_000)
	for name, doc := range map[string]string{
		"many empty tools": `{"version":1,"tools":[` + strings.TrimSuffix(strings.Repeat("{},", 300_000), ",") + `]}`,
		"a long name":      `{"version":1,"tools":[{"name":"` + long + `","tier":"` + long + `","http":{"method":"GET","url":"/{a` + strings.Repeat("a", 300_000) + `}"},"params":{"` + long + `":{"type":"` + long + `"}}}]}`,
	} {
		_, err := Parse(strings.NewReader(doc))
		if err == nil || len(err.Error()) > 64<<10 {
			t.Fatalf("%s: %d characters", name, len(fmt.Sprint(err)))
		}
	}
	_, err := Parse(strings.NewReader(`{"version":1,"tools":[` + strings.TrimSuffix(strings.Repeat("{},", 20), ",") + `]}`))
	if err == nil || !strings.HasSuffix(err.Error(), "and 69 more") { // 6 for each tool but the first, whose name is not a duplicate
		t.Fatalf("%v", err)
	}
}
