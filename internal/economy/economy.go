// Package economy keeps what agents brought into a game's economy and took out of it: one total for each
// tool, unit, flow and UTC day. No player is in it, and no limit depends on it.
package economy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// DayFormat is how a Key writes its day.
const DayFormat = "2006-01-02"

// Key says what a total is about.
type Key struct{ Tenant, Tool, Unit, Flow, Day string } // Day is 2006-01-02, UTC

// Totals are the numbers of one Key. None is ever negative.
type Totals struct {
	Calls        int64 // calls that succeeded
	Total        int64 // their sum
	UnknownCalls int64 // calls with outcome_unknown, which are not in Total
	Unmeasured   int64 // calls that succeeded without a usable number
}

// Row is a Key with its Totals.
type Row struct {
	Key
	Totals
}

// Store keeps the totals. Implementations must pass economytest.Run.
type Store interface {
	// Add adds to what is there, all rows or none. Sums stop at the largest int64.
	Add(ctx context.Context, rows []Row) error
	// Days returns the rows from one day to another, both included, by day, then tool, unit and flow.
	Days(ctx context.Context, tenant, from, to string) ([]Row, error)
	// Prune deletes the days before one and returns how many rows that were.
	Prune(ctx context.Context, before string) (int64, error)
}

// Writer adds a batch once, also when it is sent again. After a timeout nobody knows whether a batch was
// written, so a Recorder needs this to try again without counting twice.
type Writer interface {
	// AddOnce is Store.Add for a batch with a number. Each writer counts its batches up. A batch whose number
	// is not above the last one written is already there: nothing is added and the error is nil.
	AddOnce(ctx context.Context, writer string, seq int64, rows []Row) error
}

// ErrRejected marks rows that failed because of the data in them, not because of the store.
var ErrRejected = errors.New("economy: a row cannot be stored")

// maxText is the most bytes of each text in a Key. The manifest allows less.
const maxText = 256

// Check reports a row that no store takes, as ErrRejected.
func (r Row) Check() error {
	for _, s := range []string{r.Tenant, r.Tool, r.Unit} {
		if s == "" || len(s) > maxText || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return fmt.Errorf("%w: a name is empty, too long or not text", ErrRejected)
		}
	}
	if r.Flow != core.FlowIn && r.Flow != core.FlowOut {
		return fmt.Errorf("%w: unknown flow", ErrRejected)
	}
	if err := CheckDay(r.Day); err != nil {
		return err
	}
	if min(r.Calls, r.Total, r.UnknownCalls, r.Unmeasured) < 0 {
		return fmt.Errorf("%w: a number is negative", ErrRejected)
	}
	return nil
}

// CheckDay reports a day that is not written as DayFormat, as ErrRejected.
func CheckDay(day string) error {
	if t, err := time.Parse(DayFormat, day); err != nil || t.Year() < 1 {
		return fmt.Errorf("%w: a day must be written as %s", ErrRejected, DayFormat)
	}
	return nil
}

// Plus is the sum of two Totals. Each number stops at the largest int64.
func (t Totals) Plus(o Totals) Totals {
	return Totals{
		Calls: sum(t.Calls, o.Calls), Total: sum(t.Total, o.Total),
		UnknownCalls: sum(t.UnknownCalls, o.UnknownCalls), Unmeasured: sum(t.Unmeasured, o.Unmeasured),
	}
}

// sum adds two numbers that are not negative.
func sum(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// Merge checks the rows, adds up those with the same Key, and sorts them by day, tool, unit, flow and tenant.
// Stores use it, so that two writers touch their rows in the same order.
func Merge(rows []Row) ([]Row, error) {
	by := make(map[Key]Totals, len(rows))
	for _, r := range rows {
		if err := r.Check(); err != nil {
			return nil, err
		}
		by[r.Key] = by[r.Key].Plus(r.Totals)
	}
	return sorted(by), nil
}

func sorted(by map[Key]Totals) []Row {
	out := make([]Row, 0, len(by))
	for k, t := range by {
		out = append(out, Row{k, t})
	}
	slices.SortFunc(out, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.Tool, b.Tool), cmp.Compare(a.Unit, b.Unit),
			cmp.Compare(a.Flow, b.Flow), cmp.Compare(a.Tenant, b.Tenant))
	})
	return out
}

// Memory is a Store and a Writer in this process. Its totals are lost on restart.
type Memory struct {
	mu   sync.Mutex
	rows map[Key]Totals
	last map[string]int64 // the number of the last batch of each writer
}

// NewMemory builds an empty Memory.
func NewMemory() *Memory { return &Memory{rows: map[Key]Totals{}, last: map[string]int64{}} }

// Add implements Store.
func (m *Memory) Add(ctx context.Context, rows []Row) error {
	return m.add(ctx, rows, func() bool { return true })
}

// AddOnce implements Writer.
func (m *Memory) AddOnce(ctx context.Context, writer string, seq int64, rows []Row) error {
	return m.add(ctx, rows, func() bool {
		if last, ok := m.last[writer]; ok && seq <= last {
			return false
		}
		m.last[writer] = seq
		return true
	})
}

func (m *Memory) add(ctx context.Context, rows []Row, isNew func() bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rows, err := Merge(rows)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !isNew() {
		return nil
	}
	for _, r := range rows {
		m.rows[r.Key] = m.rows[r.Key].Plus(r.Totals)
	}
	return nil
}

// Days implements Store.
func (m *Memory) Days(ctx context.Context, tenant, from, to string) ([]Row, error) {
	if err := errors.Join(ctx.Err(), CheckDay(from), CheckDay(to)); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	found := map[Key]Totals{}
	for k, t := range m.rows {
		if k.Tenant == tenant && k.Day >= from && k.Day <= to { // DayFormat sorts like the days
			found[k] = t
		}
	}
	return sorted(found), nil
}

// Prune implements Store.
func (m *Memory) Prune(ctx context.Context, before string) (int64, error) {
	if err := errors.Join(ctx.Err(), CheckDay(before)); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k := range m.rows {
		if k.Day < before {
			delete(m.rows, k)
			n++
		}
	}
	return n, nil
}
