package gateway

import (
	"encoding/json"
	"strconv"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
)

// EconomyRecorder adds calls up to daily totals. economy.Recorder implements it. Record must not block.
type EconomyRecorder interface {
	Record(economy.Row)
}

// WithEconomy gives r one row for each settled call of a tool with an economy that succeeded or may have. It
// does not change what a call does.
func WithEconomy(r EconomyRecorder) Option { return func(s *Service) { s.economy = r } }

// maxMeasured is the largest number taken from a game's answer: 2^53-1, the largest that every JSON reader
// keeps exact.
const maxMeasured = 1<<53 - 1

// total records the outcome of one call for the daily totals, when the game acted or may have. day is the UTC
// day on which its limits were claimed. It needs no context, so a caller who left changes nothing.
func (s *Service) total(p core.Principal, t core.Tool, day string, args map[string]any, result core.Result, err error) {
	if s.economy == nil || t.Economy == nil || !t.Tier.IsAction() {
		return
	}
	unknown := err != nil && mayHaveActed(t, err)
	if !unknown && (err != nil || !result.OK) {
		return
	}
	if day == "" {
		day = nowUTC().Format(economy.DayFormat)
	}
	row := economy.Row{Key: economy.Key{Tenant: p.TenantID, Tool: t.Name, Unit: t.Economy.Unit, Flow: t.Economy.Flow, Day: day}}
	if unknown { // nobody can say what it was worth
		row.UnknownCalls = 1
	} else {
		row.Calls = 1
		n, ok := measure(t, args, result.Data)
		if ok {
			row.Total = n
		} else {
			row.Unmeasured = 1
		}
	}
	s.economy.Record(row)
}

// measure returns what a call was worth: the result_field of the answer, or else the amount_param.
func measure(t core.Tool, args map[string]any, answer json.RawMessage) (int64, bool) {
	field := t.Economy.ResultField
	if field == "" {
		n, ok := args[t.Caps.AmountParam].(int64)
		return n, ok && n >= 0
	}
	if t.Backend == core.BackendRelay { // the player's own client wrote it. The manifest rules refuse this as well
		return 0, false
	}
	var fields map[string]json.RawMessage // the raw text of each, so that no number goes through a float
	if json.Unmarshal(answer, &fields) != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(string(fields[field]), 10, 64)
	return n, err == nil && n >= 0 && n <= maxMeasured
}
