package portal_test

import (
	"bytes"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/portaltest"
)

func TestMemoryContract(t *testing.T) {
	portaltest.Run(t, func(*testing.T) portal.Store { return portal.NewMemory() })
}

func TestAccess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		access portal.Access
		perm   portal.Permission
		game   string
		want   bool
	}{
		{"viewer sees its game", portal.Access{"a": "viewer"}, portal.PermView, "a", true},
		{"viewer does not see another", portal.Access{"a": "viewer"}, portal.PermView, "b", false},
		{"viewer cannot stop", portal.Access{"a": "viewer"}, portal.PermStop, "a", false},
		{"team lead stops", portal.Access{"a": "team_lead"}, portal.PermStop, "a", true},
		{"team lead cannot publish", portal.Access{"a": "team_lead"}, portal.PermPublish, "a", false},
		{"tech manager publishes", portal.Access{"a": "tech_manager"}, portal.PermPublish, "a", true},
		{"all games covers a new game", portal.Access{"*": "viewer"}, portal.PermView, "new", true},
		{"the higher of two roles counts", portal.Access{"*": "viewer", "a": "tech_manager"}, portal.PermPublish, "a", true},
		{"but only on its game", portal.Access{"*": "viewer", "a": "tech_manager"}, portal.PermPublish, "b", false},
		{"one-game admin cannot manage staff", portal.Access{"a": "admin"}, portal.PermManageStaff, "*", false},
		{"portal admin manages staff", portal.Access{"*": "admin"}, portal.PermManageStaff, "*", true},
		{"unknown role allows nothing", portal.Access{"*": "root"}, portal.PermView, "a", false},
		{"a role of the studio's own", portal.Access{"a": "custom-1"}, portal.PermPublish, "a", true},
		{"gives only what it lists", portal.Access{"a": "custom-1"}, portal.PermStop, "a", false},
		{"no access", nil, portal.PermView, "a", false},
	} {
		if got := (portal.Staff{Access: tc.access, Roles: portal.Roles{"custom-1": {portal.PermView, portal.PermPublish}, "admin": nil}}).Can(tc.perm, tc.game); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestVault(t *testing.T) {
	v, err := portal.NewVault(bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := v.Seal("city", []byte("admin-key"))
	if err != nil || bytes.Contains(sealed, []byte("admin-key")) {
		t.Fatalf("seal: %v", err)
	}
	if got, err := v.Open("city", sealed); err != nil || string(got) != "admin-key" {
		t.Fatalf("open: %q %v", got, err)
	}
	other, _ := portal.NewVault(bytes.Repeat([]byte("x"), 32))
	_, e1 := v.Open("arena", sealed)
	_, e2 := other.Open("city", sealed)
	sealed[len(sealed)-1] ^= 1
	_, e3 := v.Open("city", sealed)
	_, e4 := v.Open("city", nil)
	_, e5 := portal.NewVault([]byte("short"))
	for i, err := range []error{e1, e2, e3, e4, e5} {
		if err == nil {
			t.Errorf("case %d must fail", i+1)
		}
	}
}

func TestCovers(t *testing.T) {
	roles := portal.Roles{"custom-hr": {portal.PermView, portal.PermManageStaff}, "custom-pub": {portal.PermView, portal.PermPublish}}
	for _, tc := range []struct {
		name      string
		who, what portal.Access
		want      bool
	}{
		{"an admin covers an admin", portal.Access{"*": "admin"}, portal.Access{"*": "admin", "a": "admin"}, true},
		{"staff manager and an admin", portal.Access{"*": "custom-hr"}, portal.Access{"*": "admin"}, false},
		{"staff manager and an admin of one game", portal.Access{"*": "custom-hr"}, portal.Access{"a": "admin"}, false},
		{"staff manager and a viewer", portal.Access{"*": "custom-hr"}, portal.Access{"a": "viewer", "*": "viewer"}, true},
		{"what is held for one game", portal.Access{"*": "custom-hr", "a": "custom-pub"}, portal.Access{"a": "custom-pub"}, true},
		{"does not count for another", portal.Access{"*": "custom-hr", "a": "custom-pub"}, portal.Access{"b": "custom-pub"}, false},
		{"nor for all games", portal.Access{"*": "custom-hr", "a": "custom-pub"}, portal.Access{"*": "custom-pub"}, false},
		{"nobody", portal.Access{"*": "custom-hr"}, nil, true},
	} {
		if got := (portal.Staff{Access: tc.who, Roles: roles}).Covers(tc.what); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
