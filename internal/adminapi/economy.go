package adminapi

import (
	"context"
	"net/http"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// Bounds of the daily totals.
const (
	DefaultEconomyDays = 30
	MaxEconomyDays     = 90
)

// Economy is what the daily totals need.
type Economy struct {
	Totals economy.Store
	Turns  turns.Turns            // shared with the other queries of staff on the same database. nil: one at a time
	Tools  func() []core.Tool     // of the active manifest, by name
	Usage  policy.GameUsageReader // nil: today has zeros
}

type economyRow struct {
	Day          string `json:"day"`
	Tool         string `json:"tool"`
	Unit         string `json:"unit"`
	Flow         string `json:"flow"`
	Calls        int64  `json:"calls"`
	Total        int64  `json:"total"`
	UnknownCalls int64  `json:"unknown_calls"`
	Unmeasured   int64  `json:"unmeasured"`
}

type economyToday struct {
	Tool          string `json:"tool"`
	Calls         int64  `json:"calls"`
	Amount        int64  `json:"amount"`
	UnknownCalls  int64  `json:"unknown_calls"`  // part of Calls
	UnknownAmount int64  `json:"unknown_amount"` // part of Amount
	CallsCap      int64  `json:"calls_cap"`
	AmountCap     int64  `json:"amount_cap"`
}

// capsNow are the limits of a tool at a time, for a player without a group.
func capsNow(t core.Tool, _ time.Time) core.Caps { return t.Caps }

// economy answers with the totals of the last days, and with what today's limits for the game have counted.
func (h *handler) economy(w http.ResponseWriter, r *http.Request, _ string) {
	if h.Economy == nil {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	days, ok := number(r, "days", DefaultEconomyDays, MaxEconomyDays)
	if !ok {
		invalid(w, "days must be a positive number")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	now := h.Now().UTC()
	from, to := now.AddDate(0, 0, 1-days).Format(economy.DayFormat), now.Format(economy.DayFormat)
	stored, err := h.economyDays(ctx, from, to)
	if err != nil {
		unavailable(w, "economy", err)
		return
	}
	today, err := h.economyToday(ctx, now)
	if err != nil {
		unavailable(w, "economy today", err)
		return
	}
	rows := make([]economyRow, len(stored))
	for i, s := range stored {
		rows[i] = economyRow{s.Day, s.Tool, s.Unit, s.Flow, s.Calls, s.Total, s.UnknownCalls, s.Unmeasured}
	}
	reply(w, http.StatusOK, map[string]any{"from": from, "to": to, "rows": rows, "today": today})
}

func (h *handler) economyDays(ctx context.Context, from, to string) ([]economy.Row, error) {
	leave, err := h.totals.Wait(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return h.Economy.Totals.Days(ctx, h.Tenant, from, to)
}

func (h *handler) economyToday(ctx context.Context, now time.Time) ([]economyToday, error) {
	out, names := []economyToday{}, []string{}
	for _, t := range h.Economy.Tools() {
		if t.Tier.IsAction() {
			caps := capsNow(t, now)
			names = append(names, t.Name)
			out = append(out, economyToday{Tool: t.Name, CallsCap: int64(caps.GamePerDayCalls), AmountCap: caps.GamePerDayAmount})
		}
	}
	if h.Economy.Usage == nil || len(names) == 0 {
		return out, nil
	}
	used, err := h.Economy.Usage.GameUsage(ctx, h.Tenant, names)
	if err != nil {
		return nil, err
	}
	for i := range out {
		u := used[out[i].Tool]
		out[i].Calls, out[i].Amount, out[i].UnknownCalls, out[i].UnknownAmount = u.Calls, u.Amount, u.UnknownCalls, u.UnknownAmount
	}
	return out, nil
}
