package main

import (
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
)

func TestReportValidNamesTheGameLimits(t *testing.T) {
	var b strings.Builder
	reportValid(&b, &manifest.Manifest{Tools: []core.Tool{{Name: "look"},
		{Name: "sell", Caps: core.Caps{PerDayAmount: 300, AmountParam: "q", GamePerDayAmount: 2_000_000}}}})
	if want := "ok: 2 tools\nsell: game_per_day_amount of 2000000 can be used up by 6667 players who each use their 300\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// Release builds replace version with -ldflags; an unset build must still say something.
func TestVersionHasADefault(t *testing.T) {
	if version == "" {
		t.Fatal("version must not be empty")
	}
}
