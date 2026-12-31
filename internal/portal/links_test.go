package portal_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

func TestOpenLinks(t *testing.T) {
	r := localRig(t)
	ada := r.enroll("join", setupCode, "ada@example.com", pw)
	hr := r.do(ada.cookie, "POST", "/api/roles", `{"name":"People","permissions":["staff.manage"]}`, 201)["id"].(string)
	pat := r.enroll("join", r.invite(ada.cookie, `{"*":"`+hr+`"}`), "pat@example.com", pw)
	sam := r.enroll("join", r.invite(ada.cookie, `{"*":"viewer"}`), "sam@example.com", pw)
	adaID, patID, samID := r.staffID(ada), r.staffID(pat), r.staffID(sam)
	reset := func(by person, id string) string {
		t.Helper()
		link := r.do(by.cookie, "POST", "/api/staff/"+id+"/reset", "", 201)["link"].(string)
		return link[strings.LastIndex(link, "/")+1:]
	}
	codes := map[string]string{"boss": r.invite(ada.cookie, `{"*":"admin"}`), "low": r.invite(pat.cookie, `{"*":"viewer"}`), "ada": reset(ada, adaID), "sam": reset(pat, samID)}
	if _, _, err := portal.NewReset(t.Context(), r.store, "", patID, portal.Operator, r.now); err != nil {
		t.Fatal(err)
	}

	var bodies strings.Builder
	list := func(p person) (invites, resets []map[string]any, hidden float64) {
		t.Helper()
		code, body := r.serve(p.cookie, httptest.NewRequest("GET", "/api/invites", nil))
		bodies.WriteString(body)
		if code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		got := r.do(p.cookie, "GET", "/api/invites", "", 200)
		for _, one := range got["invites"].([]any) {
			invites = append(invites, one.(map[string]any))
		}
		for _, one := range got["resets"].([]any) {
			resets = append(resets, one.(map[string]any))
		}
		return invites, resets, got["hidden"].(float64)
	}
	invites, resets, hidden := list(ada)
	if len(invites) != 2 || len(resets) != 3 || hidden != 0 {
		t.Fatalf("ada: %v %v %v", invites, resets, hidden)
	}
	boss, low := invites[0]["id"].(string), invites[1]["id"].(string)
	if invites[0]["access"].(map[string]any)["*"] == "viewer" { // both expire at the same time
		boss, low = low, boss
	}
	by := map[any]any{}
	for _, one := range resets {
		by[one["login"]] = one["by"]
		if one["works"] != true || one["expires"] == nil || one["staff"] == nil {
			t.Errorf("%v", one)
		}
	}
	if by["pat@example.com"] != "operator" || by["sam@example.com"] != "pat@example.com" || by["ada@example.com"] != "ada@example.com" {
		t.Errorf("made by %v", by)
	}

	// Pat has less than an admin, so Pat does not see that link, and cannot cancel it with its id either.
	invites, resets, hidden = list(pat)
	if len(invites) != 1 || invites[0]["id"] != low || invites[0]["by"] != "pat@example.com" || len(resets) != 2 || hidden != 2 {
		t.Fatalf("pat: %v %v %v", invites, resets, hidden)
	}
	for _, path := range []string{"/api/invites/" + boss, "/api/staff/" + adaID + "/reset"} {
		if e := r.do(pat.cookie, "DELETE", path, "", 403)["error"]; e != "above_you" {
			t.Errorf("%s: %v", path, e)
		}
	}
	for _, call := range [][2]string{{"GET", "/api/invites"}, {"DELETE", "/api/invites/" + low}, {"DELETE", "/api/staff/" + samID + "/reset"}} {
		r.do(sam.cookie, call[0], call[1], "", 403)
	}
	works := func(name string) bool {
		status, _, _ := r.send("/api/local/setup", map[string]any{"code": codes[name]})
		return status == 200
	}
	if !works("boss") || !works("ada") || !works("low") || !works("sam") {
		t.Fatal("a refused cancel ended a link")
	}
	r.do(ada.cookie, "DELETE", "/api/invites/"+codes["low"], "", 404)
	r.do(ada.cookie, "DELETE", "/api/invites/"+portal.Hash(codes["low"]), "", 404)

	// Pat may not give anything any more, so what Pat made is dead. It is still there to be cleaned up.
	r.do(ada.cookie, "PUT", "/api/staff/"+patID, `{"access":{"*":"viewer"}}`, 204)
	invites, resets, _ = list(ada)
	for _, one := range append(invites, resets...) {
		if one["works"] == (one["by"] == "pat@example.com") {
			t.Errorf("%v", one)
		}
	}
	r.do(ada.cookie, "PUT", "/api/staff/"+patID, `{"access":{"*":"`+hr+`"}}`, 204)

	r.do(pat.cookie, "DELETE", "/api/invites/"+low, "", 204)
	if got := r.newest(); got != `staff.invite_cancel access {"*":"viewer"}` {
		t.Error(got)
	}
	r.do(pat.cookie, "DELETE", "/api/invites/"+low, "", 404)
	r.do(pat.cookie, "DELETE", "/api/staff/"+samID+"/reset", "", 204)
	if got := r.newest(); got != "staff.reset_cancel for sam@example.com" {
		t.Error(got)
	}
	r.do(pat.cookie, "DELETE", "/api/staff/"+samID+"/reset", "", 404)
	r.do(pat.cookie, "DELETE", "/api/staff/nobody/reset", "", 404)
	if works("low") || works("sam") || !works("boss") {
		t.Error("the wrong links ended")
	}
	log, err := r.store.Log(t.Context(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range log {
		bodies.WriteString(e.Detail)
	}
	for name, code := range codes {
		if all := bodies.String(); strings.Contains(all, code) || strings.Contains(all, portal.Hash(code)) || strings.Contains(all, portal.Hash(code)[:16]) {
			t.Errorf("the code of %s, or its hash, is in an answer or in the log", name)
		}
	}
	if left, _ := r.store.ListInvites(t.Context(), r.now.Add(portal.InviteTTL)); len(left) != 0 {
		t.Errorf("expired links are listed: %v", left)
	}
}
