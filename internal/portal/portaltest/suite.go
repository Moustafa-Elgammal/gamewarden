// Package portaltest is the contract every portal.Store must pass.
package portaltest

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

var t0 = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func who(n string) portal.Identity {
	return portal.Identity{Issuer: "https://idp.example", Subject: n, Login: n + "@example.com"}
}

func want(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

// Run checks a store. open returns an empty one for each case.
func Run(t *testing.T, open func(t *testing.T) portal.Store) {
	admin := portal.Access{portal.AllGames: portal.RoleAdmin}
	invite := func(t *testing.T, s portal.Store, name string, a portal.Access) portal.Staff {
		t.Helper()
		want(t, "invite", s.CreateInvite(t.Context(), portal.Invite{Hash: "i-" + name, Access: a, CreatedBy: "x", Expires: t0.Add(time.Hour)}), nil)
		p, err := s.Redeem(t.Context(), "i-"+name, who(name), t0)
		want(t, "redeem", err, nil)
		return p
	}

	t.Run("bootstrap makes one admin even in a race", func(t *testing.T) {
		s := open(t)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() { _, errs[i] = s.Bootstrap(t.Context(), who(strconv.Itoa(i)), t0) })
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
			} else {
				want(t, "loser", err, portal.ErrExists)
			}
		}
		all, err := s.ListStaff(t.Context())
		want(t, "list", err, nil)
		if won != 1 || len(all) != 1 || !all[0].Access.CanPortal(portal.PermManageStaff) {
			t.Fatalf("%d winners, staff %+v", won, all)
		}
	})

	t.Run("an invite works once and expires", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		first := invite(t, s, "a", admin)
		_, err := s.Redeem(ctx, "i-a", who("b"), t0)
		want(t, "used invite", err, portal.ErrNotFound)
		want(t, "create", s.CreateInvite(ctx, portal.Invite{Hash: "h", Access: portal.Access{"g": portal.RoleViewer}, Expires: t0.Add(time.Hour)}), nil)
		_, err = s.Redeem(ctx, "h", who("a"), t0)
		want(t, "person is staff already", err, portal.ErrExists)
		_, err = s.Redeem(ctx, "h", who("late"), t0.Add(time.Hour))
		want(t, "expired", err, portal.ErrNotFound)
		b, err := s.Redeem(ctx, "h", who("b"), t0)
		want(t, "the refused try kept it usable", err, nil)
		if b.Access["g"] != portal.RoleViewer || b.ID == first.ID || !b.CreatedAt.Equal(t0) {
			t.Fatalf("staff %+v", b)
		}
	})

	t.Run("identity is issuer and subject, login is only updated", func(t *testing.T) {
		s := open(t)
		a := invite(t, s, "a", admin)
		id := who("a")
		id.Login = "new@example.com"
		got, err := s.StaffByIdentity(t.Context(), id)
		want(t, "find", err, nil)
		if got.ID != a.ID || got.Login != "new@example.com" {
			t.Fatalf("%+v", got)
		}
		id.Issuer = "https://other.example"
		_, err = s.StaffByIdentity(t.Context(), id)
		want(t, "other issuer, same subject and login", err, portal.ErrNotFound)
	})

	t.Run("the last admin stays, also in a race", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		a, b := invite(t, s, "a", admin), invite(t, s, "b", admin)
		invite(t, s, "one-game-admin", portal.Access{"g": portal.RoleAdmin})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, id := range []string{a.ID, b.ID} {
			wg.Go(func() { errs[i] = s.UpdateStaff(ctx, id, portal.Access{portal.AllGames: portal.RoleViewer}, false) })
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("exactly one may step down: %v, %v", errs[0], errs[1])
		}
		want(t, "loser", errors.Join(errs...), portal.ErrLastAdmin)
		last := a.ID
		if errs[0] == nil {
			last = b.ID
		}
		want(t, "disable the last", s.UpdateStaff(ctx, last, admin, true), portal.ErrLastAdmin)
		want(t, "unknown id", s.UpdateStaff(ctx, "nope", admin, false), portal.ErrNotFound)
	})

	t.Run("sessions end by expiry, idling, sign-out and disabling", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		invite(t, s, "admin", admin)
		p := invite(t, s, "p", portal.Access{"g": portal.RoleViewer})
		add := func(h string) {
			t.Helper()
			want(t, "create", s.CreateSession(ctx, portal.Session{Hash: h, StaffID: p.ID, Expires: t0.Add(3 * time.Hour), LastSeen: t0}), nil)
		}
		use := func(h string, at time.Duration) error {
			_, err := s.UseSession(ctx, h, time.Hour, t0.Add(at))
			return err
		}
		add("a")
		got, err := s.UseSession(ctx, "a", time.Hour, t0.Add(50*time.Minute))
		want(t, "use", err, nil)
		if got.ID != p.ID || got.Access["g"] != portal.RoleViewer {
			t.Fatalf("%+v", got)
		}
		want(t, "use moved the idle limit", use("a", 100*time.Minute), nil)
		want(t, "idle", use("a", 170*time.Minute), portal.ErrNotFound)
		add("b")
		want(t, "b", use("b", 55*time.Minute), nil)
		want(t, "b", use("b", 110*time.Minute), nil)
		want(t, "b", use("b", 165*time.Minute), nil)
		want(t, "expired although active", use("b", 180*time.Minute), portal.ErrNotFound)
		add("c")
		want(t, "sign out", s.DeleteSession(ctx, "c"), nil)
		want(t, "after sign out", use("c", 0), portal.ErrNotFound)
		add("d")
		want(t, "disable", s.UpdateStaff(ctx, p.ID, p.Access, true), nil)
		want(t, "disabled", use("d", 0), portal.ErrNotFound)
		want(t, "enable", s.UpdateStaff(ctx, p.ID, p.Access, false), nil)
		want(t, "the old session stays dead", use("d", 0), portal.ErrNotFound)
		want(t, "unknown", use("nope", 0), portal.ErrNotFound)
	})

	t.Run("games, and deleting one removes its access", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		g := portal.Game{ID: "city", Name: "City", URL: "https://gw", KeyID: "k", SealedKey: []byte{1, 2}, CreatedAt: t0}
		want(t, "create", s.CreateGame(ctx, g), nil)
		want(t, "taken", s.CreateGame(ctx, g), portal.ErrExists)
		want(t, "create", s.CreateGame(ctx, portal.Game{ID: "arena", Name: "Arena", URL: "https://b", KeyID: "k", SealedKey: []byte{3}, CreatedAt: t0}), nil)
		g.Name, g.SealedKey, g.CreatedAt = "City 2", []byte{9}, t0.Add(time.Hour)
		want(t, "update", s.UpdateGame(ctx, g), nil)
		got, err := s.Game(ctx, "city")
		want(t, "read", err, nil)
		if got.Name != "City 2" || string(got.SealedKey) != "\x09" || !got.CreatedAt.Equal(t0) {
			t.Fatalf("%+v", got)
		}
		all, err := s.ListGames(ctx)
		want(t, "list", err, nil)
		if len(all) != 2 || all[0].ID != "arena" {
			t.Fatalf("%+v", all)
		}
		invite(t, s, "p", portal.Access{"city": portal.RoleTeamLead, "arena": portal.RoleViewer})
		want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: "open", Access: portal.Access{"city": portal.RoleViewer}, Expires: t0.Add(time.Hour)}), nil)
		want(t, "delete", s.DeleteGame(ctx, "city"), nil)
		want(t, "delete again", s.DeleteGame(ctx, "city"), portal.ErrNotFound)
		want(t, "update a missing game", s.UpdateGame(ctx, g), portal.ErrNotFound)
		_, err = s.Game(ctx, "city")
		want(t, "read a missing game", err, portal.ErrNotFound)
		p, err := s.StaffByIdentity(ctx, who("p"))
		want(t, "staff", err, nil)
		q, err := s.Redeem(ctx, "open", who("q"), t0)
		want(t, "redeem", err, nil)
		if len(p.Access) != 1 || p.Access["arena"] == "" || len(q.Access) != 0 {
			t.Fatalf("access left behind: %v, %v", p.Access, q.Access)
		}
	})

	t.Run("changes are edited by one person at a time and end once", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		mk := func(game, id string, at time.Duration) portal.Change {
			return portal.Change{ID: id, Game: game, Title: "t-" + id, State: portal.Draft, Rev: 1, Doc: []byte(`{"a": 1}`), SHA: "s", Tools: 2,
				Base: 7, Editors: []string{"p"}, Author: "ann", UpdatedBy: "ann", CreatedAt: t0, UpdatedAt: t0.Add(at)}
		}
		want(t, "no such game", s.CreateChange(ctx, mk("city", "a", 0)), portal.ErrNotFound)
		for _, g := range []string{"city", "arena"} {
			want(t, "game", s.CreateGame(ctx, portal.Game{ID: g, SealedKey: []byte{1}, Approval: g == "city", CreatedAt: t0}), nil)
		}
		if g, err := s.Game(ctx, "city"); err != nil || !g.Approval {
			t.Fatalf("approval lost: %+v %v", g, err)
		}
		want(t, "create", s.CreateChange(ctx, mk("city", "a", 0)), nil)
		want(t, "create", s.CreateChange(ctx, mk("city", "b", time.Minute)), nil)
		want(t, "create", s.CreateChange(ctx, mk("arena", "c", 0)), nil)
		_, err := s.Change(ctx, "arena", "a")
		want(t, "a change of another game", err, portal.ErrNotFound)

		c, err := s.Change(ctx, "city", "a")
		want(t, "read", err, nil)
		if string(c.Doc) != `{"a": 1}` || c.Base != 7 || c.Editors[0] != "p" || !c.CreatedAt.Equal(t0) || c.Tools != 2 {
			t.Fatalf("%+v", c)
		}
		c.Doc, c.Editors, c.UpdatedBy, c.UpdatedAt, c.Author = []byte("2"), []string{"p", "q"}, "bob", t0.Add(time.Hour), "nobody"
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			wg.Go(func() { errs[i] = s.UpdateChange(ctx, c) })
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
			} else {
				want(t, "the others are told", err, portal.ErrStale)
			}
		}
		c, err = s.Change(ctx, "city", "a")
		want(t, "read", err, nil)
		if won != 1 || c.Rev != 2 || string(c.Doc) != "2" || len(c.Editors) != 2 || c.Author != "ann" || c.UpdatedBy != "bob" {
			t.Fatalf("%d won, %+v", won, c)
		}
		c.State, c.Version = portal.Published, 9
		want(t, "publish", s.UpdateChange(ctx, c), nil)
		c.Rev = 3
		want(t, "after publishing", s.UpdateChange(ctx, c), portal.ErrStale)
		c.ID = "nope"
		want(t, "unknown", s.UpdateChange(ctx, c), portal.ErrNotFound)

		all, err := s.ListChanges(ctx, "city", 10)
		want(t, "list", err, nil)
		if len(all) != 2 || all[0].ID != "a" || all[0].Version != 9 || len(all[0].Doc) != 0 {
			t.Fatalf("%+v", all)
		}
		if one, _ := s.ListChanges(ctx, "city", 1); len(one) != 1 {
			t.Fatalf("limit ignored: %d", len(one))
		}
		want(t, "delete the game", s.DeleteGame(ctx, "city"), nil)
		_, err = s.Change(ctx, "city", "b")
		want(t, "its changes are gone", err, portal.ErrNotFound)
	})

	t.Run("exclusive runs one at a time and passes the error on", func(t *testing.T) {
		s := open(t)
		var wg sync.WaitGroup
		inside, most := 0, 0 // the race detector would see two at once
		for range 4 {
			wg.Go(func() {
				err := s.Exclusive(t.Context(), "city", func(context.Context) error {
					inside++
					most = max(most, inside)
					time.Sleep(5 * time.Millisecond)
					inside--
					return portal.ErrStale
				})
				if !errors.Is(err, portal.ErrStale) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if most != 1 {
			t.Fatalf("%d at once", most)
		}
	})

	t.Run("log pages newest first", func(t *testing.T) {
		s := open(t)
		for i := range 5 {
			want(t, "append", s.AppendLog(t.Context(), portal.LogEntry{Time: t0, StaffID: "s", Login: "l", Action: strconv.Itoa(i), Game: "g", Detail: "d"}), nil)
		}
		one, err := s.Log(t.Context(), 0, 2)
		want(t, "log", err, nil)
		if len(one) != 2 {
			t.Fatalf("%+v", one)
		}
		two, err := s.Log(t.Context(), one[1].ID, 10)
		want(t, "log", err, nil)
		if one[0].Action != "4" || len(two) != 3 || two[0].Action != "2" || two[0].Detail != "d" {
			t.Fatalf("%+v %+v", one, two)
		}
	})

	t.Run("prune keeps what is live", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		p := invite(t, s, "a", admin)
		for h, at := range map[string]time.Time{"old": t0.Add(time.Minute), "new": t0.Add(time.Hour)} {
			want(t, "session", s.CreateSession(ctx, portal.Session{Hash: h, StaffID: p.ID, Expires: at, LastSeen: t0}), nil)
			want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: h, Access: admin, Expires: at}), nil)
		}
		want(t, "prune", s.Prune(ctx, t0.Add(time.Minute)), nil)
		// Asked at t0, so only the prune can have removed the old ones.
		_, err := s.UseSession(ctx, "old", time.Hour, t0)
		want(t, "old session", err, portal.ErrNotFound)
		_, err = s.UseSession(ctx, "new", time.Hour, t0)
		want(t, "new session", err, nil)
		_, err = s.Redeem(ctx, "old", who("b"), t0)
		want(t, "old invite", err, portal.ErrNotFound)
		_, err = s.Redeem(ctx, "new", who("b"), t0)
		want(t, "new invite", err, nil)
	})
}
