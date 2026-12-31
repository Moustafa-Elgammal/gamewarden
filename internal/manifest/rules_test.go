package manifest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Audit events and metrics use core.UnknownTool for a name that is not in the manifest, so a manifest must
// not be able to have it. A real tool called unknown is something else.
func TestNoToolIsNamedLikeTheUnknownOne(t *testing.T) {
	if nameRe.MatchString(core.UnknownTool) {
		t.Fatalf("a manifest can have a tool named %q", core.UnknownTool)
	}
	if !nameRe.MatchString("unknown") {
		t.Fatal("unknown is a valid name")
	}
}

// The rules that came after 0.5.1 hold for everything new. What is already in use is read, with a list of
// what it breaks.
func TestLaterRules(t *testing.T) {
	tool := func(url, param string) string {
		return `{"version":1,"tools":[{"name":"sell","description":"d","tier":"medium",
			"caps":{"per_day_amount":5,"amount_param":"qty"},"http":{"method":"POST","url":"` + url + `"},
			"params":{"qty":{"type":"integer"` + param + `}}}]}`
	}
	var many strings.Builder
	for i := range 80 {
		fmt.Fprintf(&many, `{"name":"t%d","description":"d","tier":"read","http":{"method":"GET","url":"/x?a"}},`, i)
	}
	tests := []struct {
		name, doc string
		breaks    string // in the error, "" when the manifest is fine
		broken    bool   // breaks an old rule too, so it is never read
	}{
		{"fine", tool("/x", `,"min":1`), "", false},
		{"min of 0", tool("/x", `,"min":0`), "", false},
		{"no min", tool("/x", ``), "min of 0 or more", false},
		{"negative min", tool("/x", `,"min":-1`), "min of 0 or more", false},
		{"optional amount", tool("/x", `,"min":1,"optional":true`), "must not be optional", false},
		{"query in the url", tool("/x?a=1", `,"min":1`), "must not contain ? or #", false},
		{"placeholder in a query", tool("/x?a={qty}", `,"min":1`), "must not contain ? or #", false},
		{"fragment", tool("/x#a", `,"min":1`), "must not contain ? or #", false},
		{"no path", tool("x?a=1", `,"min":1`), "must be a path", true},
		{"many new problems hide no old one", `{"version":1,"tools":[` + many.String() +
			`{"name":"last","description":"d","tier":"read","http":{"method":"GET","url":"x"}}]}`, "must be a path", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tc.doc))
			_, yerr := ParseYAML(strings.NewReader(tc.doc))
			if tc.breaks == "" && (err != nil || yerr != nil) || tc.breaks != "" && (err == nil || yerr == nil || !strings.Contains(err.Error(), tc.breaks)) {
				t.Fatalf("Parse = %v, ParseYAML = %v, want %q", err, yerr, tc.breaks)
			}
			m, breaks, err := ParseInUse(strings.NewReader(tc.doc), false)
			if tc.broken {
				if err == nil {
					t.Fatal("a manifest that no version accepted was read")
				}
				return
			}
			if err != nil || len(m.Tools) != 1 || (len(breaks) > 0) != (tc.breaks != "") {
				t.Fatalf("ParseInUse = %+v, %q, %v", m, breaks, err)
			}
		})
	}
}
