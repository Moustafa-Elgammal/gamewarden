package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/adminapi"
	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/compare"
	"github.com/Moustafa-Elgammal/gamewarden/internal/studiosig"
)

func run(t *testing.T, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	c := exec.Command(binary, args...) //nolint:gosec // the command under test
	var out, errOut bytes.Buffer
	c.Env, c.Stdout, c.Stderr = append([]string{"X=1"}, env...), &out, &errOut // empty would pass on this process's own
	var exit *exec.ExitError
	if err := c.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return c.ProcessState.ExitCode(), out.String(), errOut.String()
}

var adminEnv = []string{"GAMEWARDEN_ADMIN_SECRET=" + marker}

func ask(url, out string, more ...string) []string {
	return append([]string{"agent-players", "--gateway-url=" + url, "--from=2026-11-01", "--to=2026-11-28", "--out=" + out}, more...)
}

// From the audit log of a gateway to the report: more players than fit on a page, on several days.
func TestAgentPlayersToReport(t *testing.T) {
	events := &audit.Ring{}
	day := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.UTC) }
	record := func(player string, at time.Time) {
		events.Record(t.Context(), audit.Event{Time: at, Tenant: "t", Player: player, Tool: "x", Tier: "low", Outcome: "ok"})
	}
	var csv strings.Builder
	csv.WriteString(compare.Columns + "\n")
	for i := range 1100 {
		id := fmt.Sprintf("%s-%d&?", marker, i)
		record(id, day(3, 1))
		record(id, day(20, 1))
		if i < 50 {
			record(id, day(1, 0).AddDate(0, 0, -40)) // used one before
		}
		fmt.Fprintf(&csv, "%s,2026-11-02,5,%d,1.10,2.20\n", id, 5+i%3)
	}
	for i := range 40 {
		fmt.Fprintf(&csv, "%s-none-%d,2026-11-02,5,%d,1,1\n", marker, i, 4+i%3)
	}
	gw := httptest.NewServer(adminapi.Handler(adminapi.Config{Tenant: "t", Activity: events,
		Verifier: studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: []byte(marker)})}))
	defer gw.Close()

	dir := t.TempDir()
	agents, players, key := filepath.Join(dir, "agents.json"), filepath.Join(dir, "players.csv"), filepath.Join(dir, "key")
	for name, text := range map[string]string{players: csv.String(), key: marker + "\n"} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := run(t, nil, ask(gw.URL+"/", agents, "--admin-secret-file="+key)...)
	if code != 0 || !strings.HasPrefix(out, "1100 players used an agent from 2026-08-01 to 2026-11-28.") || strings.Contains(out+errOut, marker) {
		t.Fatalf("%d %s%s", code, out, errOut)
	}
	if info, err := os.Stat(agents); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v, %v", info, err)
	}
	if code, _, errOut := run(t, adminEnv, ask(gw.URL, agents)...); code != 2 || !strings.Contains(errOut, "--out names a file that exists") {
		t.Errorf("a second time: %d %s", code, errOut)
	}

	code, out, errOut = run(t, nil, "compare", "--players="+players, "--agents="+agents)
	if code != 0 || strings.Contains(out+errOut, marker) || !strings.Contains(out, "a comparison, not a proof") || !strings.Contains(out, "A fair test") {
		t.Errorf("%d %s%s", code, out, errOut)
	}
	code, out, errOut = run(t, nil, "compare", "--players="+players, "--agents="+agents, "--json")
	var r compare.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 || strings.Contains(out+errOut, marker) {
		t.Fatalf("%d %v %s%s", code, err, out, errOut)
	}
	if r.WithAgent.Players != 1050 || r.WithoutAgent.Players != 40 || r.UsedBefore != 50 || r.AgentsNotFile != 0 ||
		r.WithAgent.Numbers.Spend.Change != "1.1000" || r.Difference == nil || r.Difference.ActiveDays.Low == nil {
		t.Errorf("%s", out)
	}
}

// What goes wrong leaves no file, and says nothing that the server said.
func TestAgentPlayersFails(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	var n atomic.Int32
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }
	}
	page := func(players string, more bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			d := r.URL.Query().Get("from")
			_, _ = fmt.Fprintf(w, `{"from":%q,"to":%q,"more":%t,"players":[%s]}`, d, d, more, strings.ReplaceAll(players, "DAY", d)) //nolint:gosec // JSON for the command under test
		}
	}
	one := `{"player":"` + marker + `","first_call":"DAYT01:00:00Z","last_call":"DAYT01:00:00Z","calls":1}`
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
		want string
	}{
		{"wrong key", answer(401, marker), "refused the signature"},
		{"earlier version", answer(404, marker), "does not have this list"},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/"+marker, http.StatusTemporaryRedirect)
		}, "sends to another"},
		{"broken", answer(500, marker), "answered 500"},
		{"no JSON", answer(200, marker), "is not a list"},
		{"other JSON", answer(200, `{"players":[]}`), "is not a list"},
		{"the same page for ever", page(one, true), "is not a list"},
		{"empty pages for ever", page("", true), "is not a list"},
		{"calls of another day", page(strings.ReplaceAll(one, "DAY", "2020-01-01"), false), "is not a list"},
		{"breaks in the middle", func(w http.ResponseWriter, r *http.Request) {
			if n.Add(1) > 50 {
				w.WriteHeader(500)
				return
			}
			page(one, false)(w, r)
		}, "answered 500"},
		{"too slow", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gw := httptest.NewServer(tc.h)
			defer gw.Close()
			dir := t.TempDir()
			code, out, errOut := run(t, adminEnv, ask(gw.URL, filepath.Join(dir, "a.json"), "--timeout=2s")...)
			if code != 1 || out != "" || !strings.Contains(errOut, tc.want) || strings.Contains(errOut, marker) {
				t.Errorf("%d %s%s", code, out, errOut)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("files are left: %v", left)
			}
		})
	}
	if elsewhere.Load() != 0 {
		t.Error("a redirect was followed")
	}
}

// A busy gateway is asked again, with a new signature each time.
func TestAgentPlayersWaitsForABusyGateway(t *testing.T) {
	var n atomic.Int32
	real := adminapi.Handler(adminapi.Config{Tenant: "t", Activity: &audit.Ring{},
		Verifier: studiosig.New(studiosig.Config{KeyID: "admin-1", Secret: []byte(marker)})})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 3 {
			w.WriteHeader(503)
			return
		}
		real.ServeHTTP(w, r)
	}))
	defer gw.Close()
	if code, out, errOut := run(t, adminEnv, ask(gw.URL, filepath.Join(t.TempDir(), "a.json"))...); code != 0 || !strings.HasPrefix(out, "0 players") {
		t.Errorf("%d %s%s", code, out, errOut)
	}
}

func TestCompareUsage(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "a.json")
	https := "https://gw.example"
	for _, tc := range []struct {
		name string
		env  []string
		args []string
		code int
		want string
	}{
		{"http to another computer", adminEnv, ask("http://gw.example", out), 2, "--gateway-url must be"},
		{"password in the address", adminEnv, ask("https://u:"+marker+"@gw.example", out), 2, "--gateway-url must be"},
		{"no address", adminEnv, ask("", out), 2, "--gateway-url must be"},
		{"no secret", nil, ask(https, out), 2, "the secret of the admin key is missing"},
		{"no secret file", adminEnv, ask(https, out, "--admin-secret-file="+dir+"/none"), 2, "--admin-secret-file cannot be read"},
		{"a secret as a flag", nil, ask(https, out, "--admin-secret="+marker), 2, "unknown flag"},
		{"no out", adminEnv, ask(https, ""), 2, "--out is missing"},
		{"a folder that is not there", adminEnv, ask("https://127.0.0.1:1", dir+"/none/a.json"), 2, "a folder that does not exist"},
		{"nobody answers", adminEnv, ask("https://127.0.0.1:1", out), 1, "the connection was refused"},
		{"wrong day", adminEnv, ask(https, out, "--from="+marker), 2, "must be written like"},
		{"backwards", adminEnv, ask(https, out, "--from=2026-11-29"), 2, "before the first"},
		{"too long", adminEnv, ask(https, out, "--from=2026-08-28"), 2, "longer than 92 days"},
		{"future", adminEnv, ask(https, out, "--from=9999-01-01", "--to=9999-01-02"), 2, "in the future"},
		{"key id", adminEnv, ask(https, out, "--key-id=a b"), 2, "--key-id and --actor"},
		{"help", nil, []string{"agent-players", "-h"}, 0, "-admin-secret-file"},
		{"compare without files", nil, []string{"compare"}, 2, "give --players and --agents"},
		{"compare with an argument", nil, []string{"compare", marker}, 2, "everything is given with flags"},
		{"compare help", nil, []string{"compare", "-h"}, 0, "-players"},
		{"no such file", nil, []string{"compare", "--players=none.csv", "--agents=none.json"}, 1, "none.json"},
		{"files the wrong way round", nil, []string{"compare", "--players=../../examples/compare/agents.json", "--agents=../../examples/compare/players.csv"}, 1, "the agents file is not one"},
		{"not a CSV", nil, []string{"compare", "--players=main.go", "--agents=../../examples/compare/agents.json"}, 1, "the players file: line 1"},
		{"the example", nil, []string{"compare", "--players=../../examples/compare/players.csv", "--agents=../../examples/compare/agents.json"}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, errOut := run(t, tc.env, tc.args...)
			if code != tc.code || !strings.Contains(errOut, tc.want) || strings.Contains(stdout+errOut, marker) {
				t.Errorf("%d, want %d and %q\n%s%s", code, tc.code, tc.want, stdout, errOut)
			}
		})
	}
}
