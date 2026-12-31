// Package authtest is the behavior contract every auth store must pass.
package authtest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
)

// Factory builds a fresh, empty store that reads time from now.
type Factory func(t *testing.T, now func() time.Time) auth.Store

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

var ctx = context.Background()

func grant(player, client, resource string, scope auth.Scope) auth.Grant {
	return auth.Grant{Tenant: "t", Player: player, ClientID: client, Resource: resource, Scope: scope}
}

// Run executes the whole contract against stores made by f.
func Run(t *testing.T, f Factory) {
	t.Helper()
	cases := []struct {
		name string
		fn   func(t *testing.T, f Factory)
	}{
		{"ClientsRegisterAndLookUp", clients},
		{"TicketsAreSingleUseAndExpire", tickets},
		{"CodeIsSingleUse", codeSingleUse},
		{"CodeExpires", codeExpires},
		{"ConcurrentTakeCodeHasOneWinner", codeConcurrent},
		{"CodeEndsWithItsGrant", codeEndsWithGrant},
		{"UpsertGrantReusesTheActiveGrant", grantUpsert},
		{"GrantsAreScopedAndListedOldestFirst", grantList},
		{"AllGrantsPagesNewestFirst", grantListAll},
		{"RevokeIsOwnerOnlyAndKillsTokens", grantRevoke},
		{"AccessTokenLookupAndExpiry", accessLookup},
		{"RefreshRotates", refreshRotates},
		{"RefreshReuseRevokesTheGrant", refreshReuse},
		{"RefreshExpiresAndRespectsRevocation", refreshExpiry},
		{"ConcurrentRotationHasOneWinner", refreshConcurrent},
		{"ARevokedGrantStartsFresh", regrantAfterRevoke},
		{"OIDCLinkNeedsAnActiveGrant", oidcLinkNeedsGrant},
		{"RevokeOIDC", revokeOIDC},
		{"RevokeOIDCFollowsTheLatestLink", revokeOIDCRelink},
		{"ClientCapIsRespected", clientCap},
		{"LiveClientsAreGrantedOrYoung", liveClients},
		{"PruneRemovesOnlyDeadClients", pruneClients},
		{"ConcurrentRegistrationsNeverExceedTheCap", clientCapConcurrent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.fn(t, f) })
	}
}

func mustNotFound(t *testing.T, err error, what string) {
	t.Helper()
	if !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("%s: want ErrNotFound, got %v", what, err)
	}
}

func clients(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	want := auth.Client{ID: "c1", Name: "Agent", RedirectURIs: []string{"http://127.0.0.1/cb", "https://app.example/cb"}}
	if err := s.RegisterClient(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Client(ctx, "c1")
	if err != nil || got.Name != "Agent" || len(got.RedirectURIs) != 2 || got.RedirectURIs[1] != "https://app.example/cb" {
		t.Fatalf("client = %+v, %v", got, err)
	}
	_, err = s.Client(ctx, "nope")
	mustNotFound(t, err, "unknown client")
}

func tickets(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	_ = s.PutTicket(ctx, "th", "t", "alice", c.now().Add(auth.TicketTTL))
	tenant, player, err := s.TakeTicket(ctx, "th")
	if err != nil || tenant != "t" || player != "alice" {
		t.Fatalf("take = %q %q %v", tenant, player, err)
	}
	_, _, err = s.TakeTicket(ctx, "th")
	mustNotFound(t, err, "second redemption")
	_, _, err = s.TakeTicket(ctx, "unknown")
	mustNotFound(t, err, "unknown ticket")
	_ = s.PutTicket(ctx, "old", "t", "alice", c.now().Add(auth.TicketTTL))
	c.advance(auth.TicketTTL + time.Second)
	_, _, err = s.TakeTicket(ctx, "old")
	mustNotFound(t, err, "expired ticket")

	_ = s.PutTicket(ctx, "race", "t", "alice", c.now().Add(auth.TicketTTL))
	var wg sync.WaitGroup
	var won atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := s.TakeTicket(ctx, "race"); err == nil {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d callers redeemed one ticket, want exactly 1", won.Load())
	}
}

func code(c *clock, hash string) auth.Code {
	return auth.Code{Hash: hash, ClientID: "c1", RedirectURI: "http://127.0.0.1/cb", Challenge: "chal",
		Resource: "https://gw/mcp", Scope: auth.ScopeOperator, Tenant: "t", Player: "alice", Expires: c.now().Add(auth.CodeTTL)}
}

// consent makes the grant that the codes made by code belong to.
func consent(t *testing.T, s auth.Store, client string) auth.Grant {
	t.Helper()
	g, err := s.UpsertGrant(ctx, grant("alice", client, "https://gw/mcp", auth.ScopeOperator))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// Every way to end a grant also ends the codes nobody has redeemed yet, whether the code names its
// grant or was made by a version that did not write it down.
func codeEndsWithGrant(t *testing.T, f Factory) {
	revoke := func(s auth.Store, g auth.Grant) error { return s.RevokeGrant(ctx, "t", "alice", g.ID) }
	tests := []struct {
		name  string
		end   func(s auth.Store, g auth.Grant) error
		again bool // the player consents again before the code comes back
	}{
		{"revoked", revoke, false},
		{"revoked and consented again", revoke, true},
		{"logged out at the provider", func(s auth.Store, g auth.Grant) error {
			_ = s.LinkOIDC(ctx, g.ID, auth.OIDCLink{Issuer: idp, Subject: "sub-a"})
			_, err := s.RevokeOIDC(ctx, "t", idp, "sub-a", "")
			return err
		}, false},
		{"refresh token reused", func(s auth.Store, g auth.Grant) error {
			exp := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
			_ = s.PutRefresh(ctx, "r1", g.ID, exp)
			_, _ = s.RotateRefresh(ctx, "r1", "r2", exp)
			if _, err := s.RotateRefresh(ctx, "r1", "r3", exp); !errors.Is(err, auth.ErrReuse) {
				return errors.New("reuse not detected")
			}
			return nil
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newClock()
			s := f(t, c.now)
			g := consent(t, s, "c1")
			named, old := code(c, "named"), code(c, "old")
			named.GrantID = g.ID
			if err := errors.Join(s.PutCode(ctx, named), s.PutCode(ctx, old), tc.end(s, g)); err != nil {
				t.Fatal(err)
			}
			if tc.again {
				consent(t, s, "c1")
			}
			_, err := s.TakeCode(ctx, "named")
			mustNotFound(t, err, "code of an ended grant")
			if tc.again {
				return // a code without a grant belongs to whatever grant is active
			}
			_, err = s.TakeCode(ctx, "old")
			mustNotFound(t, err, "code without a grant id")
			if list, _ := s.Grants(ctx, "t", "alice"); len(list) != 0 {
				t.Fatalf("the grant came back: %+v", list)
			}
		})
	}

	// While the grant is active, a code gives the grant as it is now.
	c := newClock()
	s := f(t, c.now)
	g := consent(t, s, "c1")
	named, old := code(c, "named"), code(c, "old")
	named.GrantID = g.ID
	_ = errors.Join(s.PutCode(ctx, named), s.PutCode(ctx, old))
	if _, err := s.UpsertGrant(ctx, grant("alice", "c1", "https://gw/mcp", auth.ScopeCoach)); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"named", "old"} {
		if got, err := s.TakeCode(ctx, h); err != nil || got.GrantID != g.ID || got.Scope != auth.ScopeCoach {
			t.Fatalf("take %s = %+v, %v; want grant %s with its present scope", h, got, err, g.ID)
		}
	}
}

func codeSingleUse(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	consent(t, s, "c1")
	if err := s.PutCode(ctx, code(c, "h1")); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeCode(ctx, "h1")
	if err != nil || got.Player != "alice" || got.Challenge != "chal" || got.Scope != auth.ScopeOperator || got.Resource != "https://gw/mcp" {
		t.Fatalf("take = %+v, %v", got, err)
	}
	_, err = s.TakeCode(ctx, "h1")
	mustNotFound(t, err, "second take")
	_, err = s.TakeCode(ctx, "unknown")
	mustNotFound(t, err, "unknown code")
}

func codeExpires(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	consent(t, s, "c1")
	_ = s.PutCode(ctx, code(c, "h1"))
	c.advance(auth.CodeTTL + time.Second)
	_, err := s.TakeCode(ctx, "h1")
	mustNotFound(t, err, "expired code")
}

func codeConcurrent(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	consent(t, s, "c1")
	_ = s.PutCode(ctx, code(c, "h1"))
	var wg sync.WaitGroup
	var won atomic.Int32
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.TakeCode(ctx, "h1"); err == nil {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d callers took the same code, want exactly 1", won.Load())
	}
}

func grantUpsert(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	g1, err := s.UpsertGrant(ctx, grant("alice", "c1", "https://gw/mcp", auth.ScopeCoach))
	if err != nil || g1.ID == "" {
		t.Fatalf("upsert = %+v, %v", g1, err)
	}
	g2, err := s.UpsertGrant(ctx, grant("alice", "c1", "https://gw/mcp", auth.ScopeOperator))
	if err != nil || g2.ID != g1.ID || g2.Scope != auth.ScopeOperator {
		t.Fatalf("consenting again must update the same grant: %+v, %v", g2, err)
	}
	list, _ := s.Grants(ctx, "t", "alice")
	if len(list) != 1 || list[0].Scope != auth.ScopeOperator {
		t.Fatalf("grants = %+v", list)
	}
	other, _ := s.UpsertGrant(ctx, grant("alice", "c2", "https://gw/mcp", auth.ScopeCoach))
	if other.ID == g1.ID {
		t.Fatal("another client gets its own grant")
	}
	other2, _ := s.UpsertGrant(ctx, grant("alice", "c1", "https://other/mcp", auth.ScopeCoach))
	if other2.ID == g1.ID {
		t.Fatal("another resource gets its own grant")
	}
}

func grantList(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	a, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeCoach))
	c.advance(time.Second)
	b, _ := s.UpsertGrant(ctx, grant("alice", "c2", "r", auth.ScopeCoach))
	_, _ = s.UpsertGrant(ctx, grant("bob", "c1", "r", auth.ScopeCoach))
	list, err := s.Grants(ctx, "t", "alice")
	if err != nil || len(list) != 2 || list[0].ID != a.ID || list[1].ID != b.ID {
		t.Fatalf("grants = %+v, %v", list, err)
	}
	if list, _ := s.Grants(ctx, "other-tenant", "alice"); len(list) != 0 {
		t.Fatalf("tenants are separate: %+v", list)
	}
}

func grantListAll(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	var ids []string // oldest first; the second and third share a timestamp
	for i, p := range []string{"alice", "bob", "carol", "alice"} {
		if i != 2 {
			c.advance(time.Second)
		}
		g, err := s.UpsertGrant(ctx, grant(p, "c"+strconv.Itoa(i), "r", auth.ScopeCoach))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, g.ID)
	}
	gone, _ := s.UpsertGrant(ctx, grant("dave", "c9", "r", auth.ScopeCoach))
	if err := s.RevokeGrant(ctx, "t", "dave", gone.ID); err != nil {
		t.Fatal(err)
	}
	var got []string
	q := auth.GrantQuery{Limit: 1}
	for range 10 { // one at a time, so every cursor position is tried
		page, err := s.AllGrants(ctx, "t", q)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if len(page) != 1 {
			t.Fatalf("page of %d, want 1", len(page))
		}
		got = append(got, page[0].ID)
		q.BeforeTime, q.BeforeID = page[0].CreatedAt, page[0].ID
	}
	if len(got) != 4 || got[0] != ids[3] || got[3] != ids[0] || got[1] == got[2] {
		t.Fatalf("paged %v, want %v newest first without the revoked grant", got, ids)
	}
	if one, err := s.AllGrants(ctx, "t", auth.GrantQuery{Player: "alice", Limit: 10}); err != nil || len(one) != 2 || one[0].ID != ids[3] || one[1].ID != ids[0] {
		t.Errorf("alice: %+v, %v", one, err)
	}
	if other, _ := s.AllGrants(ctx, "other-tenant", auth.GrantQuery{Limit: 10}); len(other) != 0 {
		t.Errorf("tenants are separate: %+v", other)
	}
}

func grantRevoke(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeOperator))
	_ = s.PutAccess(ctx, "acc", g.ID, c.now().Add(auth.AccessTTL))
	_ = s.PutRefresh(ctx, "ref", g.ID, c.now().Add(auth.RefreshTTL))

	mustNotFound(t, s.RevokeGrant(ctx, "t", "bob", g.ID), "bob revoking alice's grant")
	mustNotFound(t, s.RevokeGrant(ctx, "t", "alice", "no-such"), "unknown grant")
	if _, err := s.Access(ctx, "acc"); err != nil {
		t.Fatalf("a failed revoke must change nothing: %v", err)
	}
	if err := s.RevokeGrant(ctx, "t", "alice", g.ID); err != nil {
		t.Fatal(err)
	}
	_, err := s.Access(ctx, "acc")
	mustNotFound(t, err, "access after revoke")
	_, err = s.RotateRefresh(ctx, "ref", "ref2", c.now().Add(auth.RefreshTTL))
	mustNotFound(t, err, "refresh after revoke")
	mustNotFound(t, s.RevokeGrant(ctx, "t", "alice", g.ID), "revoking twice")
	if list, _ := s.Grants(ctx, "t", "alice"); len(list) != 0 {
		t.Fatalf("revoked grants are not listed: %+v", list)
	}
}

func accessLookup(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "https://gw/mcp", auth.ScopeCoach))
	_ = s.PutAccess(ctx, "acc", g.ID, c.now().Add(auth.AccessTTL))
	got, err := s.Access(ctx, "acc")
	if err != nil || got.ID != g.ID || got.Player != "alice" || got.Scope != auth.ScopeCoach || got.Resource != "https://gw/mcp" || got.ClientID != "c1" {
		t.Fatalf("access = %+v, %v", got, err)
	}
	_, err = s.Access(ctx, "unknown")
	mustNotFound(t, err, "unknown token")
	c.advance(auth.AccessTTL + time.Second)
	_, err = s.Access(ctx, "acc")
	mustNotFound(t, err, "expired token")
}

func refreshRotates(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeOperator))
	_ = s.PutRefresh(ctx, "r1", g.ID, c.now().Add(auth.RefreshTTL))
	got, err := s.RotateRefresh(ctx, "r1", "r2", c.now().Add(auth.RefreshTTL))
	if err != nil || got.ID != g.ID {
		t.Fatalf("rotate = %+v, %v", got, err)
	}
	if _, err := s.RotateRefresh(ctx, "r2", "r3", c.now().Add(auth.RefreshTTL)); err != nil {
		t.Fatalf("the new token must rotate again: %v", err)
	}
	_, err = s.RotateRefresh(ctx, "unknown", "x", c.now().Add(auth.RefreshTTL))
	mustNotFound(t, err, "unknown refresh token")
}

func refreshReuse(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeOperator))
	_ = s.PutAccess(ctx, "acc", g.ID, c.now().Add(auth.AccessTTL))
	_ = s.PutRefresh(ctx, "r1", g.ID, c.now().Add(auth.RefreshTTL))
	_, _ = s.RotateRefresh(ctx, "r1", "r2", c.now().Add(auth.RefreshTTL))

	// An attacker replays the old token. The grant dies, including the legitimate new tokens.
	if _, err := s.RotateRefresh(ctx, "r1", "evil", c.now().Add(auth.RefreshTTL)); !errors.Is(err, auth.ErrReuse) {
		t.Fatalf("want ErrReuse, got %v", err)
	}
	_, err := s.RotateRefresh(ctx, "r2", "r3", c.now().Add(auth.RefreshTTL))
	mustNotFound(t, err, "legitimate refresh after reuse")
	_, err = s.Access(ctx, "acc")
	mustNotFound(t, err, "access after reuse")
}

func refreshExpiry(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeOperator))
	_ = s.PutRefresh(ctx, "r1", g.ID, c.now().Add(auth.RefreshTTL))
	c.advance(auth.RefreshTTL + time.Second)
	_, err := s.RotateRefresh(ctx, "r1", "r2", c.now().Add(auth.RefreshTTL))
	mustNotFound(t, err, "expired refresh token")
}

func refreshConcurrent(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeOperator))
	_ = s.PutRefresh(ctx, "r1", g.ID, c.now().Add(auth.RefreshTTL))
	var wg sync.WaitGroup
	var ok, reuse atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.RotateRefresh(ctx, "r1", fmt.Sprintf("new-%d", i), c.now().Add(auth.RefreshTTL))
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, auth.ErrReuse):
				reuse.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d rotations succeeded, want exactly 1 (reuse results: %d)", ok.Load(), reuse.Load())
	}
}

func regrantAfterRevoke(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	g1, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeOperator))
	_ = s.RevokeGrant(ctx, "t", "alice", g1.ID)
	g2, err := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeCoach))
	if err != nil || g2.ID == g1.ID || g2.Scope != auth.ScopeCoach {
		t.Fatalf("a revoked grant must not come back: %+v vs %+v, %v", g2, g1, err)
	}
}

const idp = "https://idp.example"

func oidcLinkNeedsGrant(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	link := auth.OIDCLink{Issuer: idp, Subject: "sub-a", Session: "sid-1"}
	mustNotFound(t, s.LinkOIDC(ctx, "no-such", link), "link of an unknown grant")
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeCoach))
	_ = s.RevokeGrant(ctx, "t", "alice", g.ID)
	mustNotFound(t, s.LinkOIDC(ctx, g.ID, link), "link of a revoked grant")
	if n, err := s.RevokeOIDC(ctx, "t", idp, "sub-a", ""); err != nil || len(n) != 0 {
		t.Fatalf("revoke = %d, %v; nothing was linked", len(n), err)
	}
	if _, err := s.RevokeOIDC(ctx, "t", idp, "", ""); !errors.Is(err, auth.ErrNoIdentity) {
		t.Fatalf("no subject and no session: want ErrNoIdentity, got %v", err)
	}
}

// active reports whether the grant's access token still works.
func active(t *testing.T, s auth.Store, token string) bool {
	t.Helper()
	_, err := s.Access(ctx, token)
	if err != nil && !errors.Is(err, auth.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func revokeOIDC(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	mk := func(tenant, player, client string, link *auth.OIDCLink) string {
		t.Helper()
		g, err := s.UpsertGrant(ctx, auth.Grant{Tenant: tenant, Player: player, ClientID: client, Resource: "r", Scope: auth.ScopeCoach})
		if err != nil {
			t.Fatal(err)
		}
		if link != nil {
			if err := s.LinkOIDC(ctx, g.ID, *link); err != nil {
				t.Fatal(err)
			}
		}
		tok := "acc-" + g.ID
		_ = s.PutAccess(ctx, tok, g.ID, c.now().Add(auth.AccessTTL))
		return tok
	}
	aliceS1 := mk("t", "alice", "c1", &auth.OIDCLink{Issuer: idp, Subject: "sub-a", Session: "sid-1"})
	aliceS2 := mk("t", "alice", "c2", &auth.OIDCLink{Issuer: idp, Subject: "sub-a", Session: "sid-2"})
	aliceNoSid := mk("t", "alice", "c5", &auth.OIDCLink{Issuer: idp, Subject: "sub-a"})
	aliceCode := mk("t", "alice", "c3", nil) // link code grant, same player
	bob := mk("t", "bob", "c1", &auth.OIDCLink{Issuer: idp, Subject: "sub-b", Session: "sid-3"})
	otherIdP := mk("t", "alice", "c4", &auth.OIDCLink{Issuer: "https://other.example", Subject: "sub-a", Session: "sid-1"})
	otherTenant := mk("t2", "alice", "c1", &auth.OIDCLink{Issuer: idp, Subject: "sub-a", Session: "sid-1"})

	// A session only logout ends the grants made in that session.
	if n, err := s.RevokeOIDC(ctx, "t", idp, "", "sid-2"); err != nil || len(n) != 1 {
		t.Fatalf("revoke by session = %d, %v; want 1", len(n), err)
	}
	if active(t, s, aliceS2) || !active(t, s, aliceS1) || !active(t, s, aliceNoSid) {
		t.Fatal("a session logout must end that session's grant and only that one")
	}
	// A subject logout ends every grant of the subject, whatever session made it.
	if n, err := s.RevokeOIDC(ctx, "t", idp, "sub-a", "sid-unrelated"); err != nil || len(n) != 2 {
		t.Fatalf("revoke by subject = %d, %v; want 2", len(n), err)
	}
	if active(t, s, aliceS1) || active(t, s, aliceNoSid) {
		t.Fatal("the subject's grants must be revoked")
	}
	for name, tok := range map[string]string{"link code grant": aliceCode, "another subject": bob, "another issuer": otherIdP, "another tenant": otherTenant} {
		if !active(t, s, tok) {
			t.Errorf("%s must not be revoked", name)
		}
	}
	if list, _ := s.Grants(ctx, "t", "alice"); len(list) != 2 {
		t.Fatalf("alice keeps her link code grant and the other issuer's: %+v", list)
	}
	if n, err := s.RevokeOIDC(ctx, "t", idp, "sub-a", ""); err != nil || len(n) != 0 {
		t.Fatalf("revoking again = %d, %v; want 0", len(n), err)
	}
	// Consenting again after a logout makes a fresh grant that has no link until one is made.
	fresh := mk("t", "alice", "c1", nil)
	if n, _ := s.RevokeOIDC(ctx, "t", idp, "sub-a", ""); len(n) != 0 || !active(t, s, fresh) {
		t.Fatal("a new grant after a logout must not inherit the old link")
	}
}

func revokeOIDCRelink(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	g, _ := s.UpsertGrant(ctx, grant("alice", "c1", "r", auth.ScopeCoach))
	if err := s.LinkOIDC(ctx, g.ID, auth.OIDCLink{Issuer: idp, Subject: "sub-a", Session: "sid-1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkOIDC(ctx, g.ID, auth.OIDCLink{Issuer: idp, Subject: "sub-a", Session: "sid-2"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.RevokeOIDC(ctx, "t", idp, "", "sid-1"); len(n) != 0 {
		t.Fatal("the earlier session no longer owns the grant")
	}
	if n, err := s.RevokeOIDC(ctx, "t", idp, "", "sid-2"); err != nil || len(n) != 1 || n[0] != g {
		t.Fatalf("revoke by the latest session = %d, %v; want 1", len(n), err)
	}
}

func client(id string) auth.Client {
	return auth.Client{ID: id, Name: "Agent " + id, RedirectURIs: []string{"http://127.0.0.1/cb"}}
}

func liveCount(t *testing.T, s auth.Store) int {
	t.Helper()
	n, err := s.CountLiveClients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func clientCap(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	for i := 0; i < 3; i++ {
		if err := s.RegisterClientCapped(ctx, client(fmt.Sprintf("c%d", i)), 3); err != nil {
			t.Fatalf("registration %d under the cap: %v", i, err)
		}
	}
	if err := s.RegisterClientCapped(ctx, client("over"), 3); !errors.Is(err, auth.ErrClientCap) {
		t.Fatalf("over the cap: want ErrClientCap, got %v", err)
	}
	_, err := s.Client(ctx, "over")
	mustNotFound(t, err, "a refused client must not be stored")
	if n := liveCount(t, s); n != 3 {
		t.Fatalf("live clients = %d, want 3", n)
	}
	got, err := s.Client(ctx, "c1")
	if err != nil || got.Name != "Agent c1" || len(got.RedirectURIs) != 1 {
		t.Fatalf("a capped registration stores the client: %+v, %v", got, err)
	}
	// Clients registered without the cap count too.
	if err := s.RegisterClient(ctx, client("plain")); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterClientCapped(ctx, client("over2"), 4); !errors.Is(err, auth.ErrClientCap) {
		t.Fatalf("cap 4 with 4 live: want ErrClientCap, got %v", err)
	}
	// limit <= 0 is no cap.
	for _, limit := range []int{0, -1} {
		if err := s.RegisterClientCapped(ctx, client(fmt.Sprintf("free%d", limit)), limit); err != nil {
			t.Fatalf("limit %d means no cap: %v", limit, err)
		}
	}
}

func liveClients(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	if n := liveCount(t, s); n != 0 {
		t.Fatalf("empty store: %d live", n)
	}
	for _, id := range []string{"granted", "idle", "revoked"} {
		if err := s.RegisterClient(ctx, client(id)); err != nil {
			t.Fatal(err)
		}
	}
	if n := liveCount(t, s); n != 3 {
		t.Fatalf("new clients are live: %d, want 3", n)
	}
	ag, _ := s.UpsertGrant(ctx, grant("alice", "granted", "r", auth.ScopeCoach))
	rg, _ := s.UpsertGrant(ctx, grant("bob", "revoked", "r", auth.ScopeCoach))
	if err := s.RevokeGrant(ctx, "t", "bob", rg.ID); err != nil {
		t.Fatal(err)
	}

	c.advance(auth.DefaultClientGrace - time.Second)
	if n := liveCount(t, s); n != 3 {
		t.Fatalf("inside the grace period all are live: %d, want 3", n)
	}
	c.advance(time.Second)
	if n := liveCount(t, s); n != 1 {
		t.Fatalf("after the grace period only the granted client is live: %d, want 1", n)
	}
	// Dead clients free their slots: cap 2 has room for one more.
	if err := s.RegisterClientCapped(ctx, client("new"), 2); err != nil {
		t.Fatalf("dead clients must not hold the cap: %v", err)
	}
	if err := s.RegisterClientCapped(ctx, client("new2"), 2); !errors.Is(err, auth.ErrClientCap) {
		t.Fatalf("want ErrClientCap, got %v", err)
	}
	// A grant brings an old client back, a revocation takes it away.
	g, _ := s.UpsertGrant(ctx, grant("carol", "idle", "r", auth.ScopeCoach))
	if n := liveCount(t, s); n != 3 {
		t.Fatalf("a grant keeps a client live: %d, want 3", n)
	}
	if err := s.RevokeGrant(ctx, "t", "carol", g.ID); err != nil {
		t.Fatal(err)
	}
	if n := liveCount(t, s); n != 2 {
		t.Fatalf("revoking the only grant ends liveness after the grace period: %d, want 2", n)
	}
	// Refresh token reuse revokes the grant, and with it the client's liveness.
	_ = s.PutRefresh(ctx, "r1", ag.ID, c.now().Add(auth.RefreshTTL))
	if _, err := s.RotateRefresh(ctx, "r1", "r2", c.now().Add(auth.RefreshTTL)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RotateRefresh(ctx, "r1", "evil", c.now().Add(auth.RefreshTTL)); !errors.Is(err, auth.ErrReuse) {
		t.Fatalf("want ErrReuse, got %v", err)
	}
	if n := liveCount(t, s); n != 1 {
		t.Fatalf("a grant revoked by reuse no longer counts: %d, want 1 (the young client)", n)
	}
}

func pruneClients(t *testing.T, f Factory) {
	c := newClock()
	s := f(t, c.now)
	for _, id := range []string{"granted", "dead", "revoked"} {
		if err := s.RegisterClient(ctx, client(id)); err != nil {
			t.Fatal(err)
		}
	}
	g, _ := s.UpsertGrant(ctx, grant("alice", "granted", "r", auth.ScopeCoach))
	_ = s.PutAccess(ctx, "acc", g.ID, c.now().Add(48*time.Hour))
	_ = s.PutRefresh(ctx, "ref", g.ID, c.now().Add(auth.RefreshTTL))
	rg, _ := s.UpsertGrant(ctx, grant("bob", "revoked", "r", auth.ScopeCoach))
	_ = s.RevokeGrant(ctx, "t", "bob", rg.ID)

	if n, err := s.Prune(ctx); err != nil || n != 0 {
		t.Fatalf("prune inside the grace period = %d, %v; every client is live", n, err)
	}
	for _, id := range []string{"granted", "dead", "revoked"} {
		if _, err := s.Client(ctx, id); err != nil {
			t.Fatalf("young client %s pruned: %v", id, err)
		}
	}

	c.advance(auth.DefaultClientGrace + time.Hour)
	if err := s.RegisterClient(ctx, client("young")); err != nil {
		t.Fatal(err)
	}
	// Unexpired codes when the prune runs: one for the dead client, one for the live one.
	dc := code(c, "dead-code")
	dc.ClientID = "dead"
	gc := code(c, "granted-code")
	gc.ClientID, gc.GrantID = "granted", consent(t, s, "granted").ID
	if err := s.PutCode(ctx, dc); err != nil {
		t.Fatal(err)
	}
	if err := s.PutCode(ctx, gc); err != nil {
		t.Fatal(err)
	}

	n, err := s.Prune(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("pruned %d rows, want 3 (2 clients, 1 code)", n)
	}
	for _, id := range []string{"dead", "revoked"} {
		_, err := s.Client(ctx, id)
		mustNotFound(t, err, "dead client "+id+" after prune")
	}
	for _, id := range []string{"granted", "young"} {
		if _, err := s.Client(ctx, id); err != nil {
			t.Fatalf("live client %s pruned: %v", id, err)
		}
	}
	_, err = s.TakeCode(ctx, "dead-code")
	mustNotFound(t, err, "a code of a pruned client")
	if _, err := s.TakeCode(ctx, "granted-code"); err != nil {
		t.Fatalf("a code of a live client must survive: %v", err)
	}
	if got, err := s.Access(ctx, "acc"); err != nil || got.ID != g.ID {
		t.Fatalf("the live grant's token must keep working: %+v, %v", got, err)
	}
	if _, err := s.RotateRefresh(ctx, "ref", "ref2", c.now().Add(auth.RefreshTTL)); err != nil {
		t.Fatalf("the live grant's refresh token must keep working: %v", err)
	}
	if n := liveCount(t, s); n != 2 {
		t.Fatalf("live clients after prune = %d, want 2", n)
	}
	if n, err := s.Prune(ctx); err != nil || n != 0 {
		t.Fatalf("a second prune = %d, %v; want nothing", n, err)
	}
}

func clientCapConcurrent(t *testing.T, f Factory) {
	s := f(t, newClock().now)
	const n, limit = 20, 5
	var wg sync.WaitGroup
	var ok, capped, other atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := s.RegisterClientCapped(ctx, client(fmt.Sprintf("c%d", i)), limit)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, auth.ErrClientCap):
				capped.Add(1)
			default:
				other.Add(1)
				t.Errorf("registration %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != limit || capped.Load() != n-limit {
		t.Fatalf("%d registered, %d capped, %d failed; want %d and %d", ok.Load(), capped.Load(), other.Load(), limit, n-limit)
	}
	if got := liveCount(t, s); got != limit {
		t.Fatalf("live clients = %d, want %d", got, limit)
	}
}
