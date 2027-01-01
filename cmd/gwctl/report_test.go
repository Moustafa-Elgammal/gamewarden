package main

import (
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
)

func TestValidateWarnsAboutAStrictGroup(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"groups":["new"],"tools":[{"name":"sell","description":"d","tier":"safe",
		"caps":{"per_day_calls":5},"caps_by_group":{"new":{"per_day_calls":2}},"http":{"method":"POST","url":"/x"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	reportValid(&out, m)
	if !strings.HasPrefix(out.String(), "ok: 1 tools\n") || !strings.Contains(out.String(), "warning: tools[0] (\"sell\"): caps_by_group.new.per_day_calls (2) is stricter") {
		t.Error(out.String())
	}
}
