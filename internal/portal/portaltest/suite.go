// Package portaltest is the contract every portal.Store must pass.
package portaltest

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		want(t, "invite", s.CreateInvite(t.Context(), portal.Invite{Hash: "i-" + name, Access: a, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		p, err := s.Redeem(t.Context(), "i-"+name, who(name), nil, t0)
		want(t, "redeem", err, nil)
		return p
	}

	local := func(t *testing.T, s portal.Store, email string, a portal.Access) portal.Staff {
		t.Helper()
		want(t, "invite", s.CreateInvite(t.Context(), portal.Invite{Hash: "l-" + email, Access: a, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		p, err := s.Redeem(t.Context(), "l-"+email, portal.Identity{Issuer: portal.LocalIssuer, Subject: email, Login: email},
			&portal.Credential{Password: "pw", Secret: []byte("sealed"), Step: 5, Recovery: []string{"r1", "r2"}}, t0)
		want(t, "redeem", err, nil)
		return p
	}

	t.Run("bootstrap makes one admin even in a race", func(t *testing.T) {
		s := open(t)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() { _, errs[i] = s.Bootstrap(t.Context(), who(strconv.Itoa(i)), nil, t0) })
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
		if won != 1 || len(all) != 1 || !all[0].CanPortal(portal.PermManageStaff) {
			t.Fatalf("%d winners, staff %+v", won, all)
		}
	})

	t.Run("an invite works once and expires", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		first := invite(t, s, "a", admin)
		_, err := s.Redeem(ctx, "i-a", who("b"), nil, t0)
		want(t, "used invite", err, portal.ErrNotFound)
		want(t, "create", s.CreateInvite(ctx, portal.Invite{Hash: "h", Access: portal.Access{"g": portal.RoleViewer}, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		_, err = s.Redeem(ctx, "h", who("a"), nil, t0)
		want(t, "person is staff already", err, portal.ErrExists)
		_, err = s.Redeem(ctx, "h", who("late"), nil, t0.Add(time.Hour))
		want(t, "expired", err, portal.ErrNotFound)
		b, err := s.Redeem(ctx, "h", who("b"), nil, t0)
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
			wg.Go(func() {
				errs[i] = s.UpdateStaff(ctx, portal.Operator, id, portal.Access{portal.AllGames: portal.RoleViewer}, false)
			})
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
		want(t, "disable the last", s.UpdateStaff(ctx, portal.Operator, last, admin, true), portal.ErrLastAdmin)
		want(t, "unknown id", s.UpdateStaff(ctx, portal.Operator, "nope", admin, false), portal.ErrNotFound)
	})

	t.Run("only somebody who may give it changes access, as they are at that moment", func(t *testing.T) {
		all := func(role string) portal.Access { return portal.Access{portal.AllGames: role} }
		none := portal.Access{}
		for name, tc := range map[string]struct {
			from, to  portal.Access // of the other person
			block     bool
			meanwhile func(portal.Store, string) error // what happened to the one who asks
			want      error
		}{
			"give what they have":      {none, all("custom-hr"), false, nil, nil},
			"block somebody":           {all("custom-hr"), all("custom-hr"), true, nil, nil},
			"give more":                {none, all(portal.RoleTechManager), false, nil, portal.ErrAbove},
			"give more, for one game":  {none, portal.Access{"g": portal.RoleTechManager}, false, nil, portal.ErrAbove},
			"take from somebody above": {admin, none, false, nil, portal.ErrAbove},
			"block somebody above":     {admin, admin, true, nil, portal.ErrAbove},
			"they were blocked": {none, all("custom-hr"), false, func(s portal.Store, id string) error {
				return s.UpdateStaff(t.Context(), portal.Operator, id, all("custom-hr"), true)
			}, portal.ErrAbove},
			"they lost their role": {none, all(portal.RoleViewer), false, func(s portal.Store, id string) error {
				return s.UpdateStaff(t.Context(), portal.Operator, id, all(portal.RoleViewer), false)
			}, portal.ErrAbove},
			"their role lost a permission": {none, all(portal.RoleTeamLead), false, func(s portal.Store, _ string) error {
				return s.UpdateRole(t.Context(), portal.Role{ID: "custom-hr", Name: "HR", Permissions: []portal.Permission{portal.PermView, portal.PermManageStaff}})
			}, portal.ErrAbove},
		} {
			t.Run(name, func(t *testing.T) {
				s := open(t)
				ctx := t.Context()
				invite(t, s, "admin", admin)
				want(t, "role", s.CreateRole(ctx, portal.Role{ID: "custom-hr", Name: "HR", CreatedAt: t0,
					Permissions: []portal.Permission{portal.PermView, portal.PermStop, portal.PermDraft, portal.PermManageStaff}}), nil)
				by, p := invite(t, s, "by", all("custom-hr")), invite(t, s, "p", tc.from)
				if tc.meanwhile != nil {
					want(t, "meanwhile", tc.meanwhile(s, by.ID), nil)
				}
				want(t, "update", s.UpdateStaff(ctx, by.ID, p.ID, tc.to, tc.block), tc.want)
				list, err := s.ListStaff(ctx)
				want(t, "list", err, nil)
				got := list[slices.IndexFunc(list, func(o portal.Staff) bool { return o.ID == p.ID })]
				access := tc.to
				if tc.want != nil {
					access = tc.from
				}
				if !maps.Equal(got.Access, access) || got.Disabled != (tc.block && tc.want == nil) {
					t.Fatalf("now %+v", got)
				}
				want(t, "somebody unknown", s.UpdateStaff(ctx, "nobody", p.ID, none, false), portal.ErrAbove)
			})
		}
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
		want(t, "disable", s.UpdateStaff(ctx, portal.Operator, p.ID, p.Access, true), nil)
		want(t, "disabled", use("d", 0), portal.ErrNotFound)
		want(t, "enable", s.UpdateStaff(ctx, portal.Operator, p.ID, p.Access, false), nil)
		want(t, "the old session stays dead", use("d", 0), portal.ErrNotFound)
		want(t, "disable", s.UpdateStaff(ctx, portal.Operator, p.ID, p.Access, true), nil)
		add("e") // a sign-in that was on its way
		want(t, "enable", s.UpdateStaff(ctx, portal.Operator, p.ID, p.Access, false), nil)
		want(t, "one that began before the block", use("e", 0), portal.ErrNotFound)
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
		want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: "open", Access: portal.Access{"city": portal.RoleViewer}, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		want(t, "delete", s.DeleteGame(ctx, "city"), nil)
		want(t, "delete again", s.DeleteGame(ctx, "city"), portal.ErrNotFound)
		want(t, "update a missing game", s.UpdateGame(ctx, g), portal.ErrNotFound)
		_, err = s.Game(ctx, "city")
		want(t, "read a missing game", err, portal.ErrNotFound)
		p, err := s.StaffByIdentity(ctx, who("p"))
		want(t, "staff", err, nil)
		q, err := s.Redeem(ctx, "open", who("q"), nil, t0)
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

	t.Run("a game that hangs does not keep the others waiting", func(t *testing.T) {
		s := open(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started, goOn := make(chan struct{}), make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			if err := s.Exclusive(t.Context(), "city", func(context.Context) error {
				close(started)
				<-goOn
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
		<-started
		for range 40 { // more than any pool has connections here
			wg.Go(func() {
				if err := s.Exclusive(ctx, "city", func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
					t.Errorf("somebody who stops waiting: %v", err)
				}
			})
		}
		time.Sleep(50 * time.Millisecond)
		other, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		ran := false
		err := s.Exclusive(other, "arena", func(context.Context) error { ran = true; return nil })
		cancel()
		wg.Go(func() { time.Sleep(50 * time.Millisecond); close(goOn) })
		wg.Wait()
		if want(t, "another game", err, nil); !ran {
			t.Fatal("it did not run")
		}
	})

	t.Run("a local account signs in once per code and locks after wrong tries", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		a := local(t, s, "a", admin)
		_, err := s.TryLogin(ctx, "nobody", t0)
		want(t, "unknown", err, portal.ErrNotFound)
		l, err := s.TryLogin(ctx, "a", t0)
		want(t, "try", err, nil)
		if l.ID != a.ID || l.Password != "pw" || string(l.Secret) != "sealed" || l.Step != 5 || len(l.Recovery) != 2 || !l.Local() || l.Access["*"] != portal.RoleAdmin {
			t.Fatalf("%+v", l)
		}
		finish := func(session string, p portal.Proof) error {
			p.StaffID = a.ID
			return s.FinishLogin(ctx, p, portal.Session{Hash: session, StaffID: a.ID, Expires: t0.Add(time.Hour), LastSeen: t0})
		}
		want(t, "an old step", finish("x", portal.Proof{Password: "pw", Step: 5}), portal.ErrStale)
		want(t, "a changed password", finish("x", portal.Proof{Password: "old", Step: 6}), portal.ErrStale)
		want(t, "an unknown recovery code", finish("x", portal.Proof{Password: "pw", Recovery: "r3"}), portal.ErrStale)
		_, err = s.UseSession(ctx, "x", time.Hour, t0)
		want(t, "no session from a refused proof", err, portal.ErrNotFound)
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			wg.Go(func() {
				p := portal.Proof{Password: "pw", Step: 6}
				if i%2 == 1 {
					p = portal.Proof{Password: "pw", Recovery: "r1"}
				}
				errs[i] = finish("s"+strconv.Itoa(i), p)
			})
		}
		wg.Wait()
		for kind := range 2 {
			won := 0
			for i := kind; i < len(errs); i += 2 {
				if errs[i] == nil {
					won++
				} else {
					want(t, "used", errs[i], portal.ErrStale)
				}
			}
			if won != 1 {
				t.Fatalf("a code worked %d times", won)
			}
		}
		passed := make([]error, 2*portal.MaxTries)
		for i := range passed {
			wg.Go(func() { _, passed[i] = s.TryLogin(ctx, "a", t0) })
		}
		wg.Wait()
		n := 0
		for _, err := range passed {
			if err == nil {
				n++
			} else {
				want(t, "locked", err, portal.ErrLocked)
			}
		}
		if n != portal.MaxTries {
			t.Fatalf("%d tries got through, want %d", n, portal.MaxTries)
		}
		_, err = s.TryLogin(ctx, "a", t0.Add(portal.LockTime))
		want(t, "the lock ends", err, nil)
	})

	t.Run("a password change and a reset end sessions", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		local(t, s, "admin", admin)
		p := local(t, s, "p", portal.Access{"g": portal.RoleViewer})
		sso := invite(t, s, "sso", portal.Access{"g": portal.RoleViewer})
		session := func(h string) {
			t.Helper()
			want(t, "session", s.CreateSession(ctx, portal.Session{Hash: h, StaffID: p.ID, Expires: t0.Add(time.Hour), LastSeen: t0}), nil)
		}
		alive := func(h string) bool { _, err := s.UseSession(ctx, h, time.Hour, t0); return err == nil }
		session("one")
		session("two")
		want(t, "wrong proof", s.ChangePassword(ctx, portal.Proof{StaffID: p.ID, Password: "pw", Step: 1}, "new", "one"), portal.ErrStale)
		if !alive("two") {
			t.Fatal("a refused change ended a session")
		}
		want(t, "change", s.ChangePassword(ctx, portal.Proof{StaffID: p.ID, Password: "pw", Step: 6}, "new", "one"), nil)
		if !alive("one") || alive("two") {
			t.Fatal("the other session must end, and only that")
		}

		want(t, "no password to reset", s.CreateReset(ctx, sso.ID, portal.Operator, "h", t0.Add(time.Hour)), portal.ErrNotFound)
		want(t, "reset", s.CreateReset(ctx, p.ID, portal.Operator, "h1", t0.Add(time.Hour)), nil)
		want(t, "reset again", s.CreateReset(ctx, p.ID, portal.Operator, "h2", t0.Add(time.Hour)), nil)
		_, err := s.CheckCode(ctx, "h1", t0)
		want(t, "the replaced link", err, portal.ErrNotFound)
		login, err := s.CheckCode(ctx, "h2", t0)
		want(t, "check", err, nil)
		if login != "p" {
			t.Fatalf("login %q", login)
		}
		_, err = s.CheckCode(ctx, "h2", t0.Add(time.Hour))
		want(t, "expired", err, portal.ErrNotFound)
		next := portal.Credential{Password: "third", Secret: []byte("s2"), Step: 9, Recovery: []string{"r9"}}
		want(t, "block", s.UpdateStaff(ctx, portal.Operator, p.ID, p.Access, true), nil)
		_, err = s.CheckCode(ctx, "h2", t0)
		want(t, "blocked", err, portal.ErrNotFound)
		_, err = s.UseReset(ctx, "h2", next, t0)
		want(t, "blocked", err, portal.ErrNotFound)
		want(t, "unblock", s.UpdateStaff(ctx, portal.Operator, p.ID, p.Access, false), nil)
		_, err = s.CheckCode(ctx, "h2", t0)
		want(t, "blocking ended the link", err, portal.ErrNotFound)
		want(t, "reset", s.CreateReset(ctx, p.ID, portal.Operator, "h3", t0.Add(time.Hour)), nil)
		want(t, "change", s.ChangePassword(ctx, portal.Proof{StaffID: p.ID, Password: "new", Step: 7}, "newer", "one"), nil)
		_, err = s.CheckCode(ctx, "h3", t0)
		want(t, "a password change ended the link", err, portal.ErrNotFound)
		want(t, "reset", s.CreateReset(ctx, p.ID, portal.Operator, "h2", t0.Add(time.Hour)), nil)
		for range portal.MaxTries {
			_, _ = s.TryLogin(ctx, "p", t0)
		}
		session("three")
		got, err := s.UseReset(ctx, "h2", next, t0)
		want(t, "use", err, nil)
		if got.ID != p.ID || alive("three") {
			t.Fatalf("%+v, session alive: %v", got, alive("three"))
		}
		_, err = s.UseReset(ctx, "h2", next, t0)
		want(t, "twice", err, portal.ErrNotFound)
		l, err := s.TryLogin(ctx, "p", t0)
		want(t, "the lock is gone", err, nil)
		if l.Password != "third" || l.Step != 9 || string(l.Secret) != "s2" || len(l.Recovery) != 1 {
			t.Fatalf("%+v", l)
		}
		want(t, "open invite", s.CreateInvite(ctx, portal.Invite{Hash: "inv", Access: admin, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		login, err = s.CheckCode(ctx, "inv", t0)
		if err != nil || login != "" {
			t.Fatalf("invite: %q %v", login, err)
		}
	})

	t.Run("a link is only as good as its maker is now", func(t *testing.T) {
		all := func(role string) portal.Access { return portal.Access{portal.AllGames: role} }
		for name, tc := range map[string]struct {
			change func(t *testing.T, s portal.Store, maker, target string)
			invite bool // the invite must still work
			reset  bool // the reset link must still work
		}{
			"nothing changed": {func(*testing.T, portal.Store, string, string) {}, true, true},
			"the maker is blocked": {func(t *testing.T, s portal.Store, maker, _ string) {
				want(t, "block", s.UpdateStaff(t.Context(), portal.Operator, maker, all("custom-hr"), true), nil)
			}, false, false},
			"the maker has another role": {func(t *testing.T, s portal.Store, maker, _ string) {
				want(t, "demote", s.UpdateStaff(t.Context(), portal.Operator, maker, all(portal.RoleTechManager), false), nil)
			}, false, false},
			"the target was promoted": {func(t *testing.T, s portal.Store, _, target string) {
				want(t, "promote", s.UpdateStaff(t.Context(), portal.Operator, target, admin, false), nil)
			}, true, false},
			"the role got more": {func(t *testing.T, s portal.Store, _, _ string) {
				want(t, "role", s.UpdateRole(t.Context(), portal.Role{ID: "custom-low", Name: "Low", Permissions: []portal.Permission{portal.PermView, portal.PermPublish}}), nil)
			}, false, false},
		} {
			t.Run(name, func(t *testing.T) {
				s := open(t)
				ctx := t.Context()
				invite(t, s, "admin", admin)
				want(t, "role", s.CreateRole(ctx, portal.Role{ID: "custom-hr", Name: "HR", Permissions: []portal.Permission{portal.PermView, portal.PermManageStaff}, CreatedAt: t0}), nil)
				want(t, "role", s.CreateRole(ctx, portal.Role{ID: "custom-low", Name: "Low", Permissions: []portal.Permission{portal.PermView}, CreatedAt: t0}), nil)
				maker := invite(t, s, "maker", all("custom-hr"))
				target := local(t, s, "target", all("custom-low"))
				want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: "inv", Access: all("custom-low"), CreatedBy: maker.ID, Expires: t0.Add(time.Hour)}), nil)
				want(t, "reset", s.CreateReset(ctx, target.ID, maker.ID, "res", t0.Add(time.Hour)), nil)
				tc.change(t, s, maker.ID, target.ID)
				good := func(ok bool) error {
					if ok {
						return nil
					}
					return portal.ErrNotFound
				}
				_, err := s.CheckCode(ctx, "inv", t0)
				want(t, "check the invite", err, good(tc.invite))
				_, err = s.CheckCode(ctx, "res", t0)
				want(t, "check the reset link", err, good(tc.reset))
				_, err = s.Redeem(ctx, "inv", who("new"), nil, t0)
				want(t, "redeem", err, good(tc.invite))
				_, err = s.UseReset(ctx, "res", portal.Credential{Password: "x", Secret: []byte("s"), Recovery: []string{}}, t0)
				want(t, "use the reset link", err, good(tc.reset))
			})
		}
	})

	t.Run("an email address nobody checked cannot be somebody else's", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		invite(t, s, "admin", admin)
		ada := invite(t, s, "Ada@x.y", portal.Access{"g": portal.RoleViewer})
		join := func(hash string) error {
			want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: hash, Access: admin, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
			_, err := s.Redeem(ctx, hash, portal.Identity{Issuer: portal.LocalIssuer, Subject: ada.Login, Login: strings.ToLower(ada.Login)}, &portal.Credential{Recovery: []string{}, Secret: []byte{}}, t0)
			return err
		}
		want(t, "taken", join("1"), portal.ErrExists)
		want(t, "block the old account", s.UpdateStaff(ctx, portal.Operator, ada.ID, ada.Access, true), nil)
		want(t, "a studio that drops its provider", join("2"), nil)
	})

	t.Run("roles", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		invite(t, s, "admin", admin)
		r := portal.Role{ID: "custom-1", Name: "Night", Permissions: []portal.Permission{portal.PermView}, CreatedAt: t0}
		want(t, "create", s.CreateRole(ctx, r), nil)
		want(t, "name taken", s.CreateRole(ctx, portal.Role{ID: "custom-2", Name: "NIGHT", Permissions: r.Permissions, CreatedAt: t0}), portal.ErrExists)
		want(t, "create", s.CreateRole(ctx, portal.Role{ID: "custom-2", Name: "day", Permissions: r.Permissions, CreatedAt: t0}), nil)
		r.Permissions = append(r.Permissions, portal.PermStop)
		want(t, "update, keeping the name", s.UpdateRole(ctx, r), nil)
		want(t, "rename to a taken name", s.UpdateRole(ctx, portal.Role{ID: "custom-1", Name: "Day", Permissions: r.Permissions}), portal.ErrExists)
		want(t, "update a missing one", s.UpdateRole(ctx, portal.Role{ID: "nope", Name: "x", Permissions: r.Permissions}), portal.ErrNotFound)
		all, err := s.Roles(ctx)
		want(t, "list", err, nil)
		if len(all) != 2 || all[0].Name != "day" || all[1].Name != "Night" || len(all[1].Permissions) != 2 || !all[1].CreatedAt.Equal(t0) {
			t.Fatalf("%+v", all)
		}
		want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: "h", Access: portal.Access{"g": "custom-1"}, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		want(t, "an open invite has it", s.DeleteRole(ctx, "custom-1"), portal.ErrInUse)
		p, err := s.Redeem(ctx, "h", who("p"), nil, t0)
		want(t, "redeem", err, nil)
		want(t, "a person has it", s.DeleteRole(ctx, "custom-1"), portal.ErrInUse)
		want(t, "take it away", s.UpdateStaff(ctx, portal.Operator, p.ID, portal.Access{}, false), nil)
		want(t, "delete", s.DeleteRole(ctx, "custom-1"), nil)
		want(t, "delete again", s.DeleteRole(ctx, "custom-1"), portal.ErrNotFound)
		gone := portal.Access{"g": "custom-1"}
		want(t, "give a role that is gone", s.UpdateStaff(ctx, portal.Operator, p.ID, gone, false), portal.ErrNotFound)
		want(t, "invite with a role that is gone", s.CreateInvite(ctx, portal.Invite{Hash: "h2", Access: gone, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), portal.ErrNotFound)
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
			want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: h, Access: admin, CreatedBy: portal.Operator, Expires: at}), nil)
		}
		want(t, "prune", s.Prune(ctx, t0.Add(time.Minute)), nil)
		// Asked at t0, so only the prune can have removed the old ones.
		_, err := s.UseSession(ctx, "old", time.Hour, t0)
		want(t, "old session", err, portal.ErrNotFound)
		_, err = s.UseSession(ctx, "new", time.Hour, t0)
		want(t, "new session", err, nil)
		_, err = s.Redeem(ctx, "old", who("b"), nil, t0)
		want(t, "old invite", err, portal.ErrNotFound)
		_, err = s.Redeem(ctx, "new", who("b"), nil, t0)
		want(t, "new invite", err, nil)
	})

	// tagged is a value as a vault with this key would store it.
	const oldKey, newKey = "0102030405060708", "1112131415161718"
	tagged := func(key, rest string) []byte {
		id, _ := hex.DecodeString(key)
		return append(append([]byte("gwv\x01"), id...), rest...)
	}
	cred := func(secret []byte) *portal.Credential {
		return &portal.Credential{Password: "pw", Secret: secret, Recovery: []string{}}
	}

	t.Run("only the write key may store sealed values", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		key, err := s.WriteKey(ctx)
		if err != nil || key != "" {
			t.Fatalf("at first: %q %v", key, err)
		}
		city := portal.Game{ID: "city", URL: "https://gw", SealedKey: []byte("no key id"), CreatedAt: t0}
		want(t, "anything goes before the first replacement", s.CreateGame(ctx, city), nil)
		want(t, "set", s.SetWriteKey(ctx, newKey), nil)
		if key, err = s.WriteKey(ctx); err != nil || key != newKey {
			t.Fatalf("%q %v", key, err)
		}
		me := portal.Identity{Issuer: portal.LocalIssuer, Subject: "me", Login: "me"}
		for name, bad := range map[string][]byte{"the old form": []byte("no key id"), "another key": tagged(oldKey, "x"), "nothing": nil} {
			_, err = s.Bootstrap(ctx, me, cred(bad), t0)
			want(t, "first account, "+name, err, portal.ErrOldKey)
		}
		if all, _ := s.ListStaff(ctx); len(all) != 0 {
			t.Fatalf("stored %v", all)
		}
		p, err := s.Bootstrap(ctx, me, cred(tagged(newKey, "me")), t0)
		want(t, "first account", err, nil)
		want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: "inv", Access: admin, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		want(t, "reset link", s.CreateReset(ctx, p.ID, portal.Operator, "res", t0.Add(time.Hour)), nil)
		sam := portal.Identity{Issuer: portal.LocalIssuer, Subject: "sam", Login: "sam"}
		for name, bad := range map[string][]byte{"the old form": []byte("no key id"), "another key": tagged(oldKey, "x")} {
			_, err = s.Redeem(ctx, "inv", sam, cred(bad), t0)
			want(t, "invite, "+name, err, portal.ErrOldKey)
			_, err = s.UseReset(ctx, "res", *cred(bad), t0)
			want(t, "reset, "+name, err, portal.ErrOldKey)
			want(t, "new game, "+name, s.CreateGame(ctx, portal.Game{ID: "arena", SealedKey: bad, CreatedAt: t0}), portal.ErrOldKey)
			g := city
			g.Name, g.SealedKey = "changed", bad
			want(t, "new key, "+name, s.UpdateGame(ctx, g), portal.ErrOldKey)
			_, err = s.ReplaceSealed(ctx, portal.Sealed{Kind: portal.SealedGame, ID: "city", Value: city.SealedKey}, bad)
			want(t, "replace, "+name, err, portal.ErrOldKey)
		}
		if g, _ := s.Game(ctx, "city"); g.Name != "" || string(g.SealedKey) != "no key id" {
			t.Fatalf("stored %+v", g)
		}
		l, err := s.TryLogin(ctx, "me", t0)
		if err != nil || string(l.Secret) != string(tagged(newKey, "me")) {
			t.Fatalf("%+v %v", l, err)
		}
		// Neither link was used up by the refused tries.
		_, err = s.Redeem(ctx, "inv", sam, cred(tagged(newKey, "sam")), t0)
		want(t, "invite", err, nil)
		_, err = s.UseReset(ctx, "res", *cred(tagged(newKey, "me 2")), t0)
		want(t, "reset", err, nil)
		want(t, "new game", s.CreateGame(ctx, portal.Game{ID: "arena", SealedKey: tagged(newKey, "a"), CreatedAt: t0}), nil)
		want(t, "an account of the provider has no secret", s.CreateInvite(ctx, portal.Invite{Hash: "sso", Access: admin, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
		_, err = s.Redeem(ctx, "sso", who("ann"), nil, t0)
		want(t, "redeem", err, nil)
	})

	t.Run("an edit without a key keeps the stored one, for the same address", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		g := portal.Game{ID: "city", Name: "City", URL: "https://gw", KeyID: "k", SealedKey: []byte{1}, CreatedAt: t0}
		want(t, "create", s.CreateGame(ctx, g), nil)
		want(t, "write key", s.SetWriteKey(ctx, newKey), nil)
		g.Name, g.KeyID, g.Approval, g.SealedKey = "City 2", "k2", true, nil
		want(t, "edit", s.UpdateGame(ctx, g), nil)
		got, _ := s.Game(ctx, "city")
		if got.Name != "City 2" || got.KeyID != "k2" || !got.Approval || string(got.SealedKey) != "\x01" {
			t.Fatalf("%+v", got)
		}
		g.URL = "https://elsewhere"
		want(t, "another address", s.UpdateGame(ctx, g), portal.ErrStale)
		if got, _ = s.Game(ctx, "city"); got.URL != "https://gw" {
			t.Fatalf("moved to %s with its old key", got.URL)
		}
		g.ID = "nope"
		want(t, "a missing game", s.UpdateGame(ctx, g), portal.ErrNotFound)
	})

	t.Run("sealed values are listed and replaced one by one", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		want(t, "game", s.CreateGame(ctx, portal.Game{ID: "city", Name: "City", SealedKey: []byte("g"), CreatedAt: t0}), nil)
		p := local(t, s, "ada", admin)
		invite(t, s, "sso", admin)
		all, err := s.ListSealed(ctx)
		want(t, "list", err, nil)
		if len(all) != 2 || all[0].Kind != portal.SealedGame || all[0].ID != "city" || all[0].Name != "city" || string(all[0].Value) != "g" ||
			all[1].Kind != portal.SealedCredential || all[1].ID != p.ID || all[1].Name != portal.SecretName("ada") || string(all[1].Value) != "sealed" {
			t.Fatalf("%+v", all)
		}
		for _, one := range all {
			var wg sync.WaitGroup
			won := make([]bool, 6)
			for i := range won {
				wg.Go(func() {
					var err error
					if won[i], err = s.ReplaceSealed(ctx, one, []byte("next"+strconv.Itoa(i))); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			if n := len(slices.DeleteFunc(won, func(ok bool) bool { return !ok })); n != 1 {
				t.Fatalf("%s: %d replaced it", one, n)
			}
			one.ID = "nobody"
			ok, err := s.ReplaceSealed(ctx, one, []byte("x"))
			if ok || err != nil {
				t.Fatalf("a missing row: %v %v", ok, err)
			}
		}
		if g, _ := s.Game(ctx, "city"); !strings.HasPrefix(string(g.SealedKey), "next") || g.Name != "City" {
			t.Fatalf("%+v", g)
		}
		if l, _ := s.TryLogin(ctx, "ada", t0); !strings.HasPrefix(string(l.Secret), "next") || l.Password != "pw" || l.Step != 5 || len(l.Recovery) != 2 {
			t.Fatalf("%+v", l)
		}
	})

	t.Run("no old value is stored after SetWriteKey returned", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		want(t, "game", s.CreateGame(ctx, portal.Game{ID: "city", SealedKey: tagged(oldKey, "0"), CreatedAt: t0}), nil)
		people := make([]portal.Staff, 4)
		for i := range people {
			people[i] = local(t, s, "p"+strconv.Itoa(i), admin)
		}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		var rounds atomic.Int64 // each one before SetWriteKey stores at least one game
		for w := range 4 {
			wg.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					rounds.Add(1)
					id := strconv.Itoa(w) + "-" + strconv.Itoa(n)
					value := tagged(oldKey, id)
					_, err := s.Bootstrap(ctx, who("x"), cred(value), t0)
					errs := []error{
						s.CreateGame(ctx, portal.Game{ID: "g" + id, SealedKey: value, CreatedAt: t0}),
						s.UpdateGame(ctx, portal.Game{ID: "city", SealedKey: value}),
						s.CreateInvite(ctx, portal.Invite{Hash: "i" + id, Access: admin, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}),
						s.CreateReset(ctx, people[w].ID, portal.Operator, "r"+id, t0.Add(time.Hour)),
					}
					_, err2 := s.Redeem(ctx, "i"+id, portal.Identity{Issuer: portal.LocalIssuer, Subject: id, Login: id}, cred(value), t0)
					_, err3 := s.UseReset(ctx, "r"+id, *cred(value), t0)
					for _, err := range append(errs, err, err2, err3) {
						if err != nil && !errors.Is(err, portal.ErrOldKey) && !errors.Is(err, portal.ErrExists) {
							t.Error(err)
						}
					}
				}
			})
		}
		for end := time.Now().Add(10 * time.Second); rounds.Load() < 20 && time.Now().Before(end); {
			time.Sleep(time.Millisecond) // a busy machine needs longer
		}
		want(t, "set", s.SetWriteKey(ctx, newKey), nil)
		before, err := s.ListSealed(ctx)
		want(t, "list", err, nil)
		time.Sleep(50 * time.Millisecond)
		close(stop)
		wg.Wait()
		after, err := s.ListSealed(ctx)
		want(t, "list", err, nil)
		if len(before) < 10 {
			t.Fatalf("only %d values, the writers did not run", len(before))
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("%d values became %d", len(before), len(after))
		}
	})

	t.Run("open links are listed and cancelled by who may give them", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		invite(t, s, "admin", admin)
		hrPerms := []portal.Permission{portal.PermView, portal.PermManageStaff}
		want(t, "role", s.CreateRole(ctx, portal.Role{ID: "custom-hr", Name: "HR", Permissions: hrPerms, CreatedAt: t0}), nil)
		hr := invite(t, s, "hr", portal.Access{portal.AllGames: "custom-hr"})
		viewer := portal.Access{"g": portal.RoleViewer}
		low, high := local(t, s, "low", viewer), local(t, s, "high", admin)
		at := func(d time.Duration) time.Time { return t0.Add(d) }
		for hash, inv := range map[string]portal.Invite{
			"b": {Access: admin, CreatedBy: portal.Operator, Expires: at(2 * time.Hour)},
			"a": {Access: viewer, CreatedBy: hr.ID, Expires: at(3 * time.Hour)},
			"z": {Access: viewer, CreatedBy: hr.ID, Expires: at(time.Hour)},
			"x": {Access: viewer, CreatedBy: hr.ID, Expires: t0}, // over
		} {
			inv.Hash = hash
			want(t, "invite", s.CreateInvite(ctx, inv), nil)
		}
		want(t, "reset", s.CreateReset(ctx, high.ID, portal.Operator, "rh", at(time.Hour)), nil)
		want(t, "reset", s.CreateReset(ctx, low.ID, hr.ID, "rl", at(2*time.Hour)), nil)
		invites, err := s.ListInvites(ctx, t0)
		want(t, "list", err, nil)
		if len(invites) != 3 || invites[0].Hash != "z" || invites[1].Hash != "b" || invites[2].Hash != "a" ||
			invites[0].CreatedBy != hr.ID || !maps.Equal(invites[1].Access, admin) || !invites[2].Expires.Equal(at(3*time.Hour)) {
			t.Fatalf("%+v", invites)
		}
		resets, err := s.ListResets(ctx, t0)
		want(t, "list", err, nil)
		if len(resets) != 2 || resets[0].StaffID != high.ID || resets[0].CreatedBy != portal.Operator || resets[1].StaffID != low.ID || !resets[1].Expires.Equal(at(2*time.Hour)) {
			t.Fatalf("%+v", resets)
		}
		if resets, _ = s.ListResets(ctx, at(time.Hour)); len(resets) != 1 {
			t.Fatalf("an old one is listed: %+v", resets)
		}

		want(t, "an invite above them", s.DeleteInvite(ctx, hr.ID, "b"), portal.ErrAbove)
		want(t, "a reset above them", s.DeleteReset(ctx, hr.ID, high.ID), portal.ErrAbove)
		want(t, "by nobody", s.DeleteInvite(ctx, "nobody", "a"), portal.ErrAbove)
		_, err = s.CheckCode(ctx, "b", t0)
		want(t, "it still works", err, nil)
		_, err = s.CheckCode(ctx, "rh", t0)
		want(t, "it still works", err, nil)
		want(t, "cancel", s.DeleteInvite(ctx, hr.ID, "a"), nil)
		want(t, "again", s.DeleteInvite(ctx, hr.ID, "a"), portal.ErrNotFound)
		_, err = s.Redeem(ctx, "a", who("new"), nil, t0)
		want(t, "a cancelled invite", err, portal.ErrNotFound)
		want(t, "cancel", s.DeleteReset(ctx, hr.ID, low.ID), nil)
		want(t, "again", s.DeleteReset(ctx, hr.ID, low.ID), portal.ErrNotFound)
		_, err = s.UseReset(ctx, "rl", portal.Credential{Password: "x", Secret: []byte("s"), Recovery: []string{}}, t0)
		want(t, "a cancelled reset", err, portal.ErrNotFound)
		want(t, "block", s.UpdateStaff(ctx, portal.Operator, hr.ID, hr.Access, true), nil)
		want(t, "somebody blocked meanwhile", s.DeleteInvite(ctx, hr.ID, "z"), portal.ErrAbove)
		want(t, "the operator", s.DeleteInvite(ctx, portal.Operator, "z"), nil)
	})

	t.Run("a cancel and a use of the same link have one winner", func(t *testing.T) {
		s := open(t)
		ctx := t.Context()
		p := local(t, s, "p", admin)
		for i := range 20 {
			id := strconv.Itoa(i)
			want(t, "invite", s.CreateInvite(ctx, portal.Invite{Hash: "i" + id, Access: admin, CreatedBy: portal.Operator, Expires: t0.Add(time.Hour)}), nil)
			want(t, "reset", s.CreateReset(ctx, p.ID, portal.Operator, "r"+id, t0.Add(time.Hour)), nil)
			var used, cancelled, reset, resetCancelled error
			var wg sync.WaitGroup
			wg.Go(func() { _, used = s.Redeem(ctx, "i"+id, who("n"+id), nil, t0) })
			wg.Go(func() { cancelled = s.DeleteInvite(ctx, p.ID, "i"+id) })
			wg.Go(func() {
				_, reset = s.UseReset(ctx, "r"+id, portal.Credential{Password: "x", Secret: []byte("s"), Recovery: []string{}}, t0)
			})
			wg.Go(func() { resetCancelled = s.DeleteReset(ctx, p.ID, p.ID) })
			wg.Wait()
			for what, pair := range map[string][2]error{"invite": {used, cancelled}, "reset": {reset, resetCancelled}} {
				if (pair[0] == nil) == (pair[1] == nil) {
					t.Fatalf("%s: used %v, cancelled %v", what, pair[0], pair[1])
				}
				want(t, what+" loser", errors.Join(pair[0], pair[1]), portal.ErrNotFound)
			}
		}
	})
}
