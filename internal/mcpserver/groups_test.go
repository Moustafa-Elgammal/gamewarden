package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
)

// An agent never learns that there are groups and seasons, or how large a limit is.
func TestTheToolListHasNoGroupsAndSeasons(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(`{"version":1,"groups":["whales"],"tools":[{"name":"sell","description":"d","tier":"safe",
		"caps":{"per_day_calls":4321},"caps_by_group":{"whales":{"per_day_calls":8765}},
		"seasons":[{"name":"frost","from":"2027-01-01T00:00:00Z","to":"2027-01-02T00:00:00Z","caps":{"per_day_calls":5555}}],
		"http":{"method":"POST","url":"/x"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(Handler(gateway.New(m, policy.NewMemory(policy.DefaultLimits, nil), &fakeConn{}, &audit.Memory{}), DevAuth("t")))
	defer ts.Close()
	res, err := connect(t, ts.URL, "p1").ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 1 {
		t.Fatal(res, err)
	}
	raw, _ := json.Marshal(res)
	for _, word := range []string{"whales", "frost", "group", "season", "4321", "8765", "5555"} {
		if strings.Contains(string(raw), word) {
			t.Errorf("%q is in the tool list: %s", word, raw)
		}
	}
}
