package compare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
)

const marker = "MARKER77"

var (
	first = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	last  = time.Date(2027, 1, 28, 0, 0, 0, 0, time.UTC)
)

func read(text string) ([]Player, error) { return ReadPlayers(strings.NewReader(text), first, last) }

func TestReadPlayers(t *testing.T) {
	rows := "p1,2027-01-01,0,14,0,12.5\r\n\r\n\"p,2\",2027-01-28,366,0,-3.000001,999999999999.999999\r\n-p3,2027-01-02,1,2,007,0.10"
	for name, text := range map[string]string{"plain": Columns + "\r\n" + rows, "byte order mark": "\ufeff" + Columns + "\n" + rows,
		"quoted header": `"player",group_date,active_days_before,active_days_after,spend_before,spend_after` + "\n" + rows} {
		got, err := read(text)
		want := []Player{{"p1", first, 0, 14, 0, 12_500_000}, {"p,2", last, 366, 0, -3_000_001, 999_999_999_999_999_999},
			{"-p3", first.AddDate(0, 0, 1), 1, 2, 7_000_000, 100_000}}
		if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// Every error has the line and the problem, and never what the file says there.
func TestReadPlayersErrors(t *testing.T) {
	line := func(s string) string { return Columns + "\nok,2027-01-01,1,1,1,1\n" + s + "\n" }
	for _, tc := range []struct{ name, text, want string }{
		{"empty", "", "the file is empty"},
		{"only a mark", "\ufeff", "the file is empty"},
		{"only a header", Columns + "\n", "no players"},
		{"no header", marker + ",2027-01-01,1,1,1,1\n", "line 1: the header"},
		{"semicolons", strings.ReplaceAll(Columns, ",", ";") + "\n" + marker, "line 1: the header"},
		{"UTF-16", "\xff\xfep\x00l\x00", "line 1: the header"},
		{"another order", "group_date,player,active_days_before,active_days_after,spend_before,spend_after\n", "line 1: the header"},
		{"a quote in the header", "\"" + marker + "\n", "line 1: the header"},
		{"few fields", line(marker + ",2027-01-01"), "line 3: it has 2 fields"},
		{"many fields", line(marker + ",2027-01-01,1,1,1,1,1"), "line 3: it has 7 fields"},
		{"no player", line(",2027-01-01,1,1,1,1"), "line 3: player is empty"},
		{"long player", line(marker + strings.Repeat("x", 1024) + ",2027-01-01,1,1,1,1"), "line 3: player is longer"},
		{"not UTF-8", line(marker + "\xff,2027-01-01,1,1,1,1"), "line 3: player is not UTF-8"},
		{"line break", line("\"" + marker + "\nx\",2027-01-01,1,1,1,1"), "line 3: player has a control"},
		{"space", line(" " + marker + ",2027-01-01,1,1,1,1"), "line 3: player begins or ends"},
		{"formula", line("=" + marker + ",2027-01-01,1,1,1,1"), "line 3: player is a formula"},
		{"formula for text", line(`"=""` + marker + `""",2027-01-01,1,1,1,1`), "line 3: player is a formula"},
		{"shortened", line("7.65612E+16,2027-01-01,1,1,1,1"), "line 3: player is a number"},
		{"twice", line("x,2027-01-01,1,1,1,1\n\nok,2027-01-01,1,1,1,1"), "line 5: the player is already in line 2"},
		{"bare quote", line(marker + `"x,2027-01-01,1,1,1,1`), "line 3: a quote"},
		{"open quote", line(`"` + marker + ",2027-01-01,1,1,1,1\n\n"), "line 3: a quote"},
		{"date", line("p," + marker + ",1,1,1,1"), "line 3: group_date must be a day"},
		{"date of a spreadsheet", line("p,01/02/2027,1,1,1,1"), "line 3: group_date must be a day"},
		{"too early", line("p,2026-12-31,1,1,1,1"), "line 3: group_date is not in the range"},
		{"too late", line("p,2027-01-29,1,1,1,1"), "line 3: group_date is not in the range"},
		{"days before", line("p,2027-01-01," + marker + ",1,1,1"), "line 3: active_days_before"},
		{"days after", line("p,2027-01-01,1," + marker + ",1,1"), "line 3: active_days_after"},
		{"negative days", line("p,2027-01-01,-1,1,1,1"), "line 3: active_days_before"},
		{"half days", line("p,2027-01-01,1,1.5,1,1"), "line 3: active_days_after"},
		{"many days", line("p,2027-01-01,1,367,1,1"), "line 3: active_days_after"},
		{"spend before", line("p,2027-01-01,1,1," + marker + ",1"), "line 3: spend_before"},
		{"spend after", line("p,2027-01-01,1,1,1," + marker), "line 3: spend_after"},
		{"no spend", line("p,2027-01-01,1,1,1,"), "line 3: spend_after"},
		{"decimal comma", line(`p,2027-01-01,1,1,1,"1,5"`), "line 3: spend_after"},
		{"exponent", line("p,2027-01-01,1,1,1,1e3"), "line 3: spend_after"},
		{"not a number", line("p,2027-01-01,1,1,NaN,1"), "line 3: spend_before"},
		{"currency", line("p,2027-01-01,1,1,$1,1"), "line 3: spend_before"},
		{"spend as a formula", line("p,2027-01-01,1,1,=1+1,1"), "line 3: spend_before"},
		{"too exact", line("p,2027-01-01,1,1,1.1234567,1"), "line 3: spend_before"},
		{"too much", line("p,2027-01-01,1,1,1000000000000,1"), "line 3: spend_before"},
	} {
		_, err := read(tc.text)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), "7.65") {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	_, err := ReadPlayers(io.MultiReader(strings.NewReader(Columns+"\n"), broken{}), first, last)
	if err == nil || strings.Contains(err.Error(), marker) {
		t.Errorf("a file that breaks off: %v", err)
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errors.New(marker) }

// endless is a file without an end: one quote, and then no more.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
		if i%1000 == 0 {
			p[i] = '\n'
		}
	}
	return len(p), nil
}

func TestReadPlayersIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("reads 256 MiB")
	}
	_, err := ReadPlayers(io.MultiReader(strings.NewReader(Columns+"\n"), endless{}), first, last)
	if err == nil {
		t.Error("an endless file must be refused")
	}
}

func FuzzReadPlayers(f *testing.F) {
	f.Add("p,2027-01-01,1,1,1.5,1")
	f.Add("\"p\n,2027-01-01,1,1,-1.5,1")
	f.Fuzz(func(t *testing.T, row string) {
		got, err := read(Columns + "\n" + row)
		if err != nil && len(row) > 12 && strings.Contains(err.Error(), row) {
			t.Errorf("the error quotes the file: %v", err)
		}
		for _, p := range got {
			if p.ID == "" || p.DaysBefore < 0 || p.DaysAfter > maxActiveDays || p.Date.Before(first) || p.Date.After(last) {
				t.Errorf("accepted %+v", p)
			}
		}
	})
}

func agentsOf(players ...audit.AgentPlayer) *Agents {
	oldest := first.AddDate(0, 0, -LookBackDays)
	return &Agents{Version: 1, From: "2027-01-01", To: "2027-01-28", Searched: "2026-10-01", Oldest: &oldest, Players: players}
}

func call(player string, at time.Time) audit.AgentPlayer {
	return audit.AgentPlayer{Player: player, First: at, Last: at, Calls: 1}
}

func TestAgentsFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "agents.json")
	a := agentsOf(call("p1", first), call("p2", first.AddDate(0, 0, -3)))
	if err := a.WriteFile(name); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	raw, _ := os.ReadFile(name) //nolint:gosec // our own file
	if got, err := ReadAgents(bytes.NewReader(raw)); err != nil || fmt.Sprint(got.Players) != fmt.Sprint(a.Players) || !got.Oldest.Equal(*a.Oldest) {
		t.Errorf("read back %+v, %v", got, err)
	}
	if err := agentsOf().WriteFile(name); !errors.Is(err, os.ErrExist) {
		t.Errorf("a file that exists: %v", err)
	}
	if after, _ := os.ReadFile(name); !bytes.Equal(raw, after) { //nolint:gosec // our own file
		t.Error("the file was changed")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(t.TempDir(), "target"), link); err != nil {
		t.Fatal(err)
	}
	if err := a.WriteFile(link); !errors.Is(err, os.ErrExist) {
		t.Errorf("a link that leads nowhere: %v", err)
	}

	good := string(raw)
	for n, tc := range map[string]struct{ text, want string }{
		"empty":           {"", "cut off"},
		"cut off":         {good[:len(good)/2], "cut off"},
		"more after it":   {good + marker, "not one that"},
		"not JSON":        {marker, "not one that"},
		"another version": {strings.Replace(good, `"version": 1`, `"version": 2`, 1), "not one that"},
		"unknown field":   {strings.Replace(good, `"version"`, `"`+marker+`": 1, "version"`, 1), "not one that"},
		"time":            {strings.Replace(good, `"first_call": "2027`, `"first_call": "`+marker, 1), "not one that"},
		"number":          {strings.Replace(good, `"calls": 1`, `"calls": "`+marker+`"`, 1), "not one that"},
		"no calls":        {strings.Replace(good, `"calls": 1`, `"calls": 0`, 1), "entry 1 "},
		"from":            {strings.Replace(good, `"from": "2027-01-01"`, `"from": "`+marker+`"`, 1), "written like"},
		"searched":        {strings.Replace(good, `"searched_from": "2026-10-01"`, `"searched_from": "`+marker+`"`, 1), "searched_from"},
		"a player twice":  {strings.Replace(good, `"p2"`, `"p1"`, 1), "entry 2 "},
		"out of range":    {strings.ReplaceAll(good, "2026-12-29", "2026-09-30"), "entry 2 "},
	} {
		if _, err := ReadAgents(strings.NewReader(tc.text)); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), marker) {
			t.Errorf("%s: %v, want %q", n, err, tc.want)
		}
	}
}

// group makes n players who change by days and by money of turn i.
func group(name string, n int, days, spend func(i int) int64) (out []Player) {
	for i := range n {
		out = append(out, Player{ID: fmt.Sprint(name, i), Date: first.AddDate(0, 0, 5), DaysBefore: 10, DaysAfter: 10 + days(i), SpendBefore: 1e6, SpendAfter: 1e6 + spend(i)})
	}
	return out
}

func plain(n json.Number) float64 { v, _ := n.Float64(); return v }

// By hand, with 30 players in each group and the changes of days 1 and 3 in turn against 0 and 2:
// the means are 2 and 1, both variances 30/29, the error of the difference sqrt(2/29) = 0.262613, df is 58, t is
// 2.001717, so the range is 1 +- 0.525677.
func TestReportByHand(t *testing.T) {
	with := group("a", 30, func(i int) int64 { return int64(1 + i%2*2) }, func(int) int64 { return 333_333 })
	without := group("b", 30, func(i int) int64 { return int64(i % 2 * 2) }, func(int) int64 { return 0 })
	var calls []audit.AgentPlayer
	for _, p := range with {
		calls = append(calls, call(p.ID, p.Date)) // on the first moment of the day: that is not before
	}
	r := Build(agentsOf(append(calls, call("nobody", first))...), append(with, without...))
	if r.WithAgent.Players != 30 || r.WithoutAgent.Players != 30 || r.UsedBefore != 0 || r.AgentsNotFile != 1 {
		t.Fatalf("%+v", r)
	}
	d := r.Difference.ActiveDays
	if d.Value != "1.0000" || math.Abs(plain(*d.Low)-0.474323) > 1e-4 || math.Abs(plain(*d.High)-1.525677) > 1e-4 {
		t.Errorf("days %s, %s to %s", d.Value, *d.Low, *d.High)
	}
	if s := r.Difference.Spend; s.Value != "0.3333" || s.Low != nil {
		t.Errorf("spend %+v: every change is the same, so there is no range", s)
	}
	if s := r.WithAgent.Numbers.Spend; s != (Average{"1.0000", "1.3333", "0.3333"}) {
		t.Errorf("spend %+v", s)
	}
}

func TestReportGroups(t *testing.T) {
	zero := func(int) int64 { return 0 }
	for _, tc := range []struct {
		name                  string
		with, without, before int
		numbers               [2]bool
	}{
		{"both large", 30, 30, 0, [2]bool{true, true}},
		{"few with an agent", 29, 100, 0, [2]bool{false, true}},
		{"few without", 30, 29, 0, [2]bool{true, false}},
		{"used before do not count", 30, 40, 1, [2]bool{false, true}},
		{"nobody", 0, 30, 0, [2]bool{false, true}},
	} {
		players := group("a", tc.with, zero, zero)
		var calls []audit.AgentPlayer
		for i, p := range players {
			at := p.Date.Add(time.Hour)
			if i < tc.before {
				at = p.Date.Add(-time.Second)
			}
			calls = append(calls, call(p.ID, at))
		}
		players = append(players, group("b", tc.without, zero, zero)...)
		r := Build(agentsOf(calls...), players)
		if r.WithAgent.Players != tc.with-tc.before || r.WithoutAgent.Players != tc.without || r.UsedBefore != tc.before {
			t.Errorf("%s: %+v", tc.name, r)
		}
		if got := [2]bool{r.WithAgent.Numbers != nil, r.WithoutAgent.Numbers != nil}; got != tc.numbers {
			t.Errorf("%s: numbers %v", tc.name, got)
		}
		if (r.Difference != nil) != (tc.numbers[0] && tc.numbers[1]) {
			t.Errorf("%s: difference %v", tc.name, r.Difference)
		}
		var text bytes.Buffer
		if err := r.Text(&text); err != nil {
			t.Fatal(err)
		}
		words := strings.Join(strings.Fields(text.String()), " ")
		raw, _ := json.Marshal(r)
		for _, must := range []string{notProof, fairTest} {
			if !strings.Contains(words, must) || !strings.Contains(string(raw), must) {
				t.Errorf("%s: the report must say %q", tc.name, must)
			}
		}
		if tc.before > 0 && !strings.Contains(words, "are in neither group, because their time before is not one without an agent: 1.") {
			t.Errorf("%s: %s", tc.name, words)
		}
	}
}

func TestReportSaysWhatTheGatewayNoLongerHas(t *testing.T) {
	players := group("b", 3, func(int) int64 { return 0 }, func(int) int64 { return 0 })
	at := func(d time.Time) *time.Time { return &d }
	for _, tc := range []struct {
		oldest *time.Time
		want   string
	}{
		{at(first.AddDate(0, 0, -LookBackDays)), ""},
		{at(first), "some players may be in the wrong group"},
		{at(first.Add(time.Second)), "are missing from their group"},
		{nil, "no events at all"},
	} {
		a := agentsOf()
		a.Oldest = tc.oldest
		notes := strings.Join(Build(a, players).Notes, "\n")
		if tc.want == "" && strings.Contains(notes, "The gateway") || !strings.Contains(notes, tc.want) {
			t.Errorf("%v: want %q in\n%s", tc.oldest, tc.want, notes)
		}
	}
}
