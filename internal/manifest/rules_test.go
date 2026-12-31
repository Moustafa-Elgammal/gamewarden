package manifest

import (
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
