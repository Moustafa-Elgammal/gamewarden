package portal_test

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
)

// replacedOnce is a studio in which everybody signs in with a password, after one finished replacement.
func replacedOnce(t *testing.T, s portal.Store, now time.Time) (r *rig, ada, bo person) {
	t.Helper()
	r = replica(t, s, now, oldSecret)
	ada = r.enroll("join", setupCode, "ada@example.com", pw)
	bo = r.enroll("join", r.invite(ada.cookie, `{"*":"viewer"}`), "bo@example.com", pw)
	r.do(ada.cookie, "POST", "/api/games", game("city", "https://city.example"), 201)
	r.do(ada.cookie, "POST", "/api/games", game("arena", "https://arena.example"), 201)
	reseal(t, s, newSecret, oldSecret)
	return replica(t, s, now, newSecret), ada, bo
}

func sealed(t *testing.T, s portal.Store) map[string][]byte {
	t.Helper()
	all, err := s.ListSealed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, one := range all {
		out[one.String()] = one.Value
	}
	return out
}

// damage breaks one stored value. Its key id stays, as after a fault on a disk.
func damage(t *testing.T, s portal.Store, item string) {
	t.Helper()
	all, _ := s.ListSealed(t.Context())
	for _, one := range all {
		if one.String() == item {
			bad := bytes.Clone(one.Value)
			bad[len(bad)-1] ^= 1
			if ok, err := s.ReplaceSealed(t.Context(), one, bad); !ok || err != nil {
				t.Fatal(ok, err)
			}
			return
		}
	}
	t.Fatalf("no %s", item)
}

func operatorLink(t *testing.T, s portal.Store, id string, now time.Time) string {
	t.Helper()
	link, _, err := portal.NewReset(t.Context(), s, "https://portal.example", id, portal.Operator, now)
	if err != nil {
		t.Fatal(err)
	}
	return link[strings.LastIndex(link, "/")+1:]
}

// The runbook's "The secret is lost".
func TestTheSecretIsLost(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		now := time.Unix(1_800_000_000, 0)
		r, ada, bo := replacedOnce(t, s[0], now)
		adaID, boID := r.staffID(ada), r.staffID(bo)
		before, inUse := sealed(t, s[0]), vault(t, newSecret).KeyID()
		same := func(what string, items ...string) {
			t.Helper()
			after := sealed(t, s[0])
			for _, item := range items {
				if !bytes.Equal(after[item], before[item]) || after[item] == nil {
					t.Errorf("%s: %s was changed", what, item)
				}
			}
		}
		all := []string{"game city", "game arena", "staff " + adaID, "staff " + boID}

		// Everybody works with a secret that is new, because the other is gone.
		r = replica(t, s[1], now, lastSecret)
		if e := r.do(ada.cookie, "PUT", "/api/games/city", game("city", "https://city.example"), 503)["error"]; e != "portal_key_replaced" {
			t.Fatal(e)
		}
		for _, accept := range []int{0, 3, 5} { // 0 is without the flag
			got, err := portal.Reseal(t.Context(), s[1], vault(t, lastSecret), accept)
			if !errors.Is(err, portal.ErrUnreadable) || got.Set || len(got.Unreadable) != 4 {
				t.Fatalf("accept %d: %+v %v", accept, got, err)
			}
			if key, _ := s[0].WriteKey(t.Context()); key != inUse {
				t.Fatalf("accept %d changed the key to %s", accept, key)
			}
		}
		got, err := portal.Reseal(t.Context(), s[1], vault(t, lastSecret), 4)
		if err != nil || !got.Set || got.Before != inUse || got.Changed != 0 || len(got.Unreadable) != 4 {
			t.Fatalf("%+v %v", got, err)
		}
		same("accepted", all...)

		// Nobody can sign in, so the operator helps the first admin.
		if status, _ := r.login(ada.email, pw, r.code(ada, 0)); status == 204 {
			t.Fatal("signed in with a secret that does not open")
		}
		ada = r.enroll("reset", operatorLink(t, s[0], adaID, now), ada.email, "a completely new one")
		r.do(ada.cookie, "PUT", "/api/games/city", game("city", "https://city.example"), 200)
		r.do(ada.cookie, "POST", "/api/games", game("bay", "https://bay.example"), 201)
		cy := r.enroll("join", r.invite(ada.cookie, `{"*":"admin"}`), "cy@example.com", pw) // a second admin
		r.do(cy.cookie, "POST", "/api/games", game("dune", "https://dune.example"), 201)
		same("before it is entered again", "game arena", "staff "+boID)
		if n, _ := portal.CountSealed(t.Context(), s[0], vault(t, lastSecret)); n[portal.SealCurrent] != 5 || n[portal.SealUnreadable] != 2 {
			t.Fatalf("%v", n)
		}
		r.now = now.Add(time.Minute)
		if status, _ := r.login(ada.email, "a completely new one", r.code(ada, 0)); status != 204 {
			t.Fatal("ada cannot sign in again")
		}

		// The lost secret is found. It opens what nobody entered again.
		reseal(t, s[0], lastSecret, newSecret)
		last := vault(t, lastSecret)
		if key, err := last.Open("arena", sealed(t, s[0])["game arena"]); err != nil || string(key) != "key-of-arena" {
			t.Errorf("arena: %q %v", key, err)
		}
		if status, _ := r.login(bo.email, pw, r.code(bo, 0)); status != 204 {
			t.Error("bo cannot sign in with the app from before")
		}
	})
}

// The runbook's "One value is damaged": with the secret in use, and in the middle of a replacement.
func TestAValueIsDamaged(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		now := time.Unix(1_800_000_000, 0)
		r, ada, bo := replacedOnce(t, s[0], now)
		boID := r.staffID(bo)
		repair := func(r *rig) {
			t.Helper()
			r.do(ada.cookie, "PUT", "/api/games/city", game("city", "https://city.example"), 200)
			link := r.do(ada.cookie, "POST", "/api/staff/"+boID+"/reset", "", 201)["link"].(string)
			r.enroll("reset", link[strings.LastIndex(link, "/")+1:], bo.email, pw)
		}
		damage(t, s[0], "game city")
		damage(t, s[0], "staff "+boID)
		repair(r)
		reseal(t, s[0], newSecret) // nothing is unreadable

		damage(t, s[0], "game city")
		damage(t, s[0], "staff "+boID)
		both := replica(t, s[1], now, lastSecret, newSecret) // step 2 of the next replacement
		got, err := portal.Reseal(t.Context(), s[1], vault(t, lastSecret, newSecret), 0)
		if !errors.Is(err, portal.ErrUnreadable) || len(got.Unreadable) != 2 {
			t.Fatalf("%+v %v", got, err)
		}
		repair(both)
		both.do(ada.cookie, "POST", "/api/games", game("bay", "https://bay.example"), 201)
		reseal(t, s[0], lastSecret, newSecret)

		// Or go on without a value, which stays, while the others are encrypted again.
		damage(t, s[0], "game arena")
		was := sealed(t, s[0])["game arena"]
		if got, err = portal.Reseal(t.Context(), s[0], vault(t, oldSecret, lastSecret), 1); err != nil || got.Changed != 4 || got.Current != 4 || len(got.Unreadable) != 1 {
			t.Fatalf("%+v %v", got, err)
		}
		if !bytes.Equal(sealed(t, s[0])["game arena"], was) {
			t.Error("the damaged value was changed")
		}
		replica(t, s[0], now, oldSecret).do(ada.cookie, "PUT", "/api/games/arena", game("arena", "https://arena.example"), 200)
		reseal(t, s[0], oldSecret)
	})
}

// Somebody accepts unreadable values with a wrong secret, while the others work.
func TestAcceptedByMistake(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		now := time.Unix(1_800_000_000, 0)
		good, ada, _ := replacedOnce(t, s[0], now)
		before := sealed(t, s[0])
		if _, err := portal.Reseal(t.Context(), s[1], vault(t, lastSecret), 4); err != nil {
			t.Fatal(err)
		}
		good.do(ada.cookie, "POST", "/api/games", game("bay", "https://bay.example"), 503)
		good.now = now.Add(time.Minute)
		if status, _ := good.login(ada.email, pw, good.code(ada, 0)); status != 204 {
			t.Error("nobody can sign in")
		}
		// The way back that the command prints. A key that somebody stored meanwhile comes along.
		replica(t, s[1], now, lastSecret).do(ada.cookie, "POST", "/api/games", game("meanwhile", "https://m.example"), 201)
		reseal(t, s[1], newSecret, lastSecret)
		good.do(ada.cookie, "POST", "/api/games", game("bay", "https://bay.example"), 201)
		after := sealed(t, s[0])
		for item, value := range before {
			if !bytes.Equal(after[item], value) {
				t.Errorf("%s was changed", item)
			}
		}
		if n, _ := portal.CountSealed(t.Context(), s[0], vault(t, newSecret)); n[portal.SealCurrent] != 6 {
			t.Errorf("%v", n)
		}
	})
}

// The portal has no staff yet, and its database names a key that is gone.
func TestFirstAdminAfterALostSecret(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		reseal(t, s[0], oldSecret)
		now := time.Unix(1_800_000_000, 0)
		r := replica(t, s[0], now, newSecret)
		_, got, _ := r.send("/api/local/setup", map[string]any{"code": setupCode})
		p := person{secret: unbase32(got["secret"].(string))}
		status, got, _ := r.send("/api/local/join", map[string]any{"code": setupCode, "email": "ada@example.com", "password": pw, "setup": got["setup"], "totp": r.code(p, 0)})
		if status != 503 || got["error"] != "portal_key_replaced" {
			t.Fatalf("%d %v", status, got)
		}
		reseal(t, s[0], newSecret) // nothing is stored, so nothing has to be accepted
		ada := r.enroll("join", setupCode, "ada@example.com", pw)
		if code, body := r.serve(ada.cookie, httptest.NewRequest("GET", "/api/session", nil)); code != 200 {
			t.Fatal(code, body)
		}
	})
}
