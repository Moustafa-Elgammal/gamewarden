// Package portaltest is the contract every portal.Store must pass.
package portaltest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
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
}
