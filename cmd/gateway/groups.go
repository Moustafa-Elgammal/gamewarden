package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/obs"
)

// localGroups is where the groups of players are without Postgres: in memory for development, otherwise nowhere.
func localGroups(devAuth bool) groups.Store {
	if devAuth {
		return groups.NewMemory(nil)
	}
	return groups.Unavailable{}
}

// refusedForGroups names the tools that are refused because there is no store for the groups of players.
func refusedForGroups(s groups.Store, tools []core.Tool) (names []string) {
	if _, missing := s.(groups.Unavailable); !missing {
		return nil
	}
	for _, t := range tools {
		if t.HasGroupCaps() {
			names = append(names, t.Name)
		}
	}
	return names
}

// groupsNote says on /readyz why some tools are refused. Every other tool works, so the gateway stays ready.
func groupsNote(s groups.Store, svc *gateway.Service) obs.Check {
	return obs.Check{Name: "player_groups", NoteOnly: true, Fn: func(context.Context) error {
		if len(refusedForGroups(s, svc.Tools())) > 0 {
			return errGroupsRefused
		}
		return nil
	}}
}

var errGroupsRefused = errors.New("tools with caps_by_group are refused: groups of players need --postgres-url")

// warnGroups says the same in the log each time a manifest becomes active, also at start.
type warnGroups struct {
	*gateway.Service
	store groups.Store
	log   *slog.Logger
}

// SetManifest implements manifeststore.Applier.
func (w warnGroups) SetManifest(m *manifest.Manifest) {
	w.Service.SetManifest(m)
	if names := refusedForGroups(w.store, m.Tools); len(names) > 0 {
		w.log.Error(errGroupsRefused.Error(), "tools", names)
	}
}
