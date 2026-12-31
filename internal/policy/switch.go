package policy

import (
	"context"
	"maps"
	"slices"
	"sort"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Switch is a kill switch. Empty fields are wildcards, so a Switch matches a
// call when every non-empty field equals the call's value:
//
//	Switch{}                          everything
//	Switch{Tenant: "g"}               one game
//	Switch{Tenant: "g", Tool: "buy"}  one tool in one game
//	Switch{Tenant: "g", Player: "p"}  one player in one game
//
// A switch blocks every tier it matches, reads included. To keep reads working,
// switch off the action tools by name.
type Switch struct {
	Tenant string `json:"tenant,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Player string `json:"player,omitempty"`
}

func (s Switch) matches(p core.Principal, t core.Tool) bool {
	return (s.Tenant == "" || s.Tenant == p.TenantID) &&
		(s.Tool == "" || s.Tool == t.Name) &&
		(s.Player == "" || s.Player == p.PlayerID)
}

// Switchboard stores kill switches. Admit consults it before anything else, and
// a store error makes Admit fail closed.
type Switchboard interface {
	// SetSwitch turns a switch on or off. Setting an already-set state is not an error.
	SetSwitch(ctx context.Context, s Switch, on bool) error
	// Switches lists the switches that are on, in a stable order.
	Switches(ctx context.Context) ([]Switch, error)
}

// SwitchRecord is the lasting record of switches, for a policy store that can lose them.
type SwitchRecord interface {
	// Update calls fn with the recorded switches and records what it returns. Of all replicas one Update
	// runs at a time. When fn fails nothing is recorded.
	Update(ctx context.Context, fn func(on []Switch) ([]Switch, error)) error
	// Tenant is the game whose switches this records. Several games may share a store, each with a record of
	// its own. Switches without a tenant (only the dev API can set them) are not recorded.
	Tenant() string
}

// SwitchSyncer is a policy store that works with a SwitchRecord.
type SwitchSyncer interface {
	// RecordSwitches sets the record. Call it before the store is used.
	RecordSwitches(r SwitchRecord)
	// SyncSwitches brings the store and its record together. Call it before the first call is served and
	// every few seconds after that.
	SyncSwitches(ctx context.Context) error
}

// WithSwitch returns the list with s on or off.
func WithSwitch(list []Switch, s Switch, on bool) []Switch {
	out := slices.DeleteFunc(slices.Clone(list), func(x Switch) bool { return x == s })
	if on {
		out = append(out, s)
	}
	return out
}

// RecordSwitches makes r the lasting record of the switches: they survive a restart, and other processes
// with the same record follow at their next SyncSwitches. Call it before the store is used.
func (m *Memory) RecordSwitches(r SwitchRecord) { m.record = r }

// SyncSwitches implements SwitchSyncer. The switches become those of the record.
func (m *Memory) SyncSwitches(ctx context.Context) error {
	if m.record == nil {
		return nil
	}
	return m.record.Update(ctx, func(on []Switch) ([]Switch, error) {
		m.setSwitches(on)
		return on, nil
	})
}

func (m *Memory) setSwitches(on []Switch) {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.switches, func(s Switch, _ bool) bool { return s.Tenant == m.record.Tenant() })
	for _, s := range on {
		m.switches[s] = true
	}
}

// SetSwitch implements Switchboard.
func (m *Memory) SetSwitch(ctx context.Context, s Switch, on bool) error {
	if m.record != nil && m.record.Tenant() == s.Tenant {
		return m.record.Update(ctx, func(list []Switch) ([]Switch, error) {
			list = WithSwitch(list, s, on)
			m.setSwitches(list)
			return list, nil
		})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if on {
		m.switches[s] = true
	} else {
		delete(m.switches, s)
	}
	return nil
}

// Switches implements Switchboard.
func (m *Memory) Switches(_ context.Context) ([]Switch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Switch, 0, len(m.switches))
	for s := range m.switches {
		out = append(out, s)
	}
	SortSwitches(out)
	return out, nil
}

// SortSwitches orders switches by tenant, tool, player. Every store lists in this order.
func SortSwitches(out []Switch) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Tenant != b.Tenant {
			return a.Tenant < b.Tenant
		}
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		return a.Player < b.Player
	})
}

// killed reports whether any switch matches. Caller holds m.mu.
func (m *Memory) killed(p core.Principal, t core.Tool) bool {
	for s := range m.switches {
		if s.matches(p, t) {
			return true
		}
	}
	return false
}
