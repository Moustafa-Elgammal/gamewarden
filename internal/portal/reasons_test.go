package portal_test

import (
	"os"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// The Activity page explains every result code that a gateway can record, in words for staff.
func TestEveryCodeIsExplainedToStaff(t *testing.T) {
	src, err := os.ReadFile("../../web/portal/src/reasons.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range core.Codes {
		if c.Source != "dev API" && !strings.Contains(string(src), "\n  "+c.Code+": '") {
			t.Errorf("web/portal/src/reasons.ts has no words for %s: %s", c.Code, c.Meaning)
		}
	}
}
