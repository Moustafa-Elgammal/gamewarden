package portal_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth/oidc"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/portaltest"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

var (
	oldSecret = bytes.Repeat([]byte("k"), 32)
	newSecret = bytes.Repeat([]byte("n"), 32)
	// for the replacement after the first one
	lastSecret = bytes.Repeat([]byte("l"), 32)
)

// What the portal of commit fc83873 stored with oldSecret, before values had a key id.
const (
	oldGameValue = "bd528d703d9f427e6d74c385aa9249cae072482bbd1663d496a4f7008889c90f5f94f2e660"                       // admin-key, for the game city
	oldTOTPValue = "72bef35ad8b67148999586c15c23bf6c46affd9d7cf81a5537fcee01b7223954fad790a43a085ed5bc3a5c8ce7b3fa3f" // of ada@example.com
	// The form with a key id. Portals of different versions share a database, so it must not change.
	taggedValue = "677776015c56348db164c92a217706ed5301301b43aad04fb4c272e0f0e9038365d537f8264d2db78abecc4e2c7480172e"
)

func unbase32(s string) []byte {
	b, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s)
	return b
}

func unhex(s string) []byte { b, _ := hex.DecodeString(s); return b }

func vault(t *testing.T, secret []byte, second ...[]byte) *portal.Vault {
	t.Helper()
	v, err := portal.NewVault(secret, second...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVaultWithTwoKeys(t *testing.T) {
	before, both, after := vault(t, oldSecret), vault(t, newSecret, oldSecret), vault(t, newSecret, nil)
	for _, v := range []*portal.Vault{before, both} {
		if got, err := v.Open("city", unhex(oldGameValue)); err != nil || string(got) != "admin-key" {
			t.Fatalf("a value stored before key ids: %q %v", got, err)
		}
		if got, err := v.Open(portal.SecretName("ada@example.com"), unhex(oldTOTPValue)); err != nil || string(got) != "12345678901234567890" {
			t.Fatalf("a secret stored before key ids: %q %v", got, err)
		}
		if got, err := v.Open("city", unhex(taggedValue)); err != nil || string(got) != "admin-key" {
			t.Fatalf("a value stored with a key id: %q %v", got, err)
		}
	}
	first, _ := before.Seal("city", []byte("a"))
	second, _ := both.Seal("city", []byte("b"))
	if id := portal.SealedKeyID(second); id != both.KeyID() || id != after.KeyID() || id == before.KeyID() || len(id) != 16 || portal.SealedKeyID(unhex(oldGameValue)) != "" {
		t.Fatalf("key id %q", id)
	}
	swapped := append(bytes.Clone(second[:4]), first[4:12]...) // the other key's id on this value
	swapped = append(swapped, second[12:]...)
	// A random nonce can begin like the tag. The value is still in the old form.
	lucky := append([]byte("gwv\x01"), bytes.Repeat([]byte{7}, 40)...)
	for _, tc := range []struct {
		name  string
		v     *portal.Vault
		value []byte
		want  portal.SealState
	}{
		{"its own", before, first, portal.SealCurrent},
		{"its own without a key id", before, unhex(oldGameValue), portal.SealOld},
		{"the second key's", both, first, portal.SealOld},
		{"the second key's without a key id", both, unhex(oldGameValue), portal.SealOld},
		{"the first key's", both, second, portal.SealCurrent},
		{"a key that is gone", after, first, portal.SealUnreadable},
		{"a key that is gone, without its id", after, unhex(oldGameValue), portal.SealUnreadable},
		{"a wrong key id", both, swapped, portal.SealUnreadable},
		{"only a head", both, second[:12], portal.SealUnreadable},
		{"cut short", both, second[:20], portal.SealUnreadable},
		{"nothing", both, nil, portal.SealUnreadable},
		{"like the tag", both, lucky, portal.SealUnreadable},
	} {
		if got := tc.v.State("city", tc.value); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	if both.State("arena", second) != portal.SealUnreadable {
		t.Error("a value opens under another name")
	}
	for name, second := range map[string][]byte{"the same": newSecret, "short": []byte("short")} {
		if _, err := portal.NewVault(newSecret, second); err == nil {
			t.Errorf("accepted a second secret that is %s", name)
		}
	}
}

// stores runs a test in memory and on Postgres, with two stores on one database.
func stores(t *testing.T, run func(t *testing.T, s []portal.Store)) {
	t.Run("memory", func(t *testing.T) { m := portal.NewMemory(); run(t, []portal.Store{m, m}) })
	t.Run("postgres", func(t *testing.T) { s, _ := portaltest.Postgres(t, 2); run(t, s) })
}

// replica is one portal process: a store and its secrets.
func replica(t *testing.T, s portal.Store, now time.Time, secret []byte, second ...[]byte) *rig {
	t.Helper()
	r := &rig{t: t, now: now}
	v := vault(t, secret, second...)
	clock := func() time.Time { return r.now }
	r.h = portal.Handler(portal.Config{Store: s, Local: true, PasswordRounds: 1, Vault: v, Gateways: portal.NewGateways(v, time.Now),
		PublicURL: "https://portal.example", SetupCode: setupCode, AllowHTTPGateway: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: clock})
	return r
}

func reseal(t *testing.T, s portal.Store, secret []byte, second ...[]byte) {
	t.Helper()
	r, err := portal.Reseal(t.Context(), s, vault(t, secret, second...), 0)
	if err != nil || r.Retry != 0 || len(r.Unreadable) != 0 {
		t.Fatalf("reseal: %+v %v", r, err)
	}
}

// The runbook's steps 1 to 4 with two replicas that never change at the same moment, and going back.
func TestReplaceTheSecret(t *testing.T) {
	for _, back := range []bool{false, true} {
		t.Run(map[bool]string{false: "to the end", true: "and back from step 3"}[back], func(t *testing.T) {
			stores(t, func(t *testing.T, s []portal.Store) { walk(t, s, back) })
		})
	}
}

func walk(t *testing.T, s []portal.Store, back bool) {
	// One gateway for all games. It takes the key that belongs to the game that asks.
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := agentsig.Verify(r, nil, func(id string) []byte { return []byte("key-of-" + id) }, time.Now(), time.Minute); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"version":{"id":1,"tools":1}}`))
	}))
	defer gw.Close()
	gameOf := func(id string) string {
		return `{"id":"` + id + `","name":"` + id + `","url":"` + gw.URL + `","key_id":"` + id + `","admin_key":"key-of-` + id + `"}`
	}
	now := time.Unix(1_800_000_000, 0)
	a, b := replica(t, s[0], now, oldSecret), replica(t, s[1], now, oldSecret)
	ada := a.enroll("join", setupCode, "ada@example.com", pw)
	var games []string
	people := []person{ada}

	// try uses both replicas for everything that needs the secret.
	try := func(step string) {
		t.Helper()
		for i, r := range []*rig{a, b} {
			other := []*rig{b, a}[i]
			now = now.Add(time.Minute)
			a.now, b.now = now, now
			id := fmt.Sprintf("g%d", len(games))
			games = append(games, id)
			r.do(ada.cookie, "POST", "/api/games", gameOf(id), 201)
			// An account that is started on one replica and finished on the other.
			code := r.invite(ada.cookie, `{"*":"viewer"}`)
			_, got, _ := r.send("/api/local/setup", map[string]any{"code": code})
			p := person{email: fmt.Sprintf("p%d@example.com", len(people))}
			p.secret = unbase32(got["secret"].(string))
			if status, e, _ := other.send("/api/local/join", map[string]any{"code": code, "email": p.email, "password": pw, "setup": got["setup"], "totp": r.code(p, 0)}); status != 200 {
				t.Fatalf("%s: join: %d %v", step, status, e)
			}
			people = append(people, p)
			now = now.Add(time.Minute)
			a.now, b.now = now, now
			for _, id := range games { // all that was ever stored, on both
				if st := r.do(ada.cookie, "GET", "/api/games/"+id+"/status", "", 200)["state"]; st != "ok" {
					t.Fatalf("%s: replica %d: the key of %s: %v", step, i, id, st)
				}
			}
			for _, p := range people {
				status, c := r.login(p.email, pw, r.code(p, 0))
				if status != 204 {
					t.Fatalf("%s: replica %d: %s cannot sign in", step, i, p.email)
				}
				if p.email == ada.email {
					ada.cookie = c
				}
			}
		}
	}
	// roll replaces one replica after the other, and tries everything in between.
	roll := func(step string, secret []byte, second ...[]byte) {
		t.Helper()
		was := ada.cookie
		a = replica(t, s[0], now, secret, second...)
		try(step + ", halfway")
		b = replica(t, s[1], now, secret, second...)
		try(step)
		a.do(was, "GET", "/api/session", "", 200) // nobody was signed out
	}
	state := func(what string, v *portal.Vault, old, unreadable int) {
		t.Helper()
		n, err := portal.CountSealed(t.Context(), s[0], v)
		if err != nil || n[portal.SealOld] != old || n[portal.SealUnreadable] != unreadable || n[portal.SealCurrent] != len(games)+len(people)-old-unreadable {
			t.Fatalf("%s: %v %v", what, n, err)
		}
	}
	try("before")
	roll("step 1", oldSecret, newSecret)
	before := len(games) + len(people)
	roll("step 2", newSecret, oldSecret)
	state("after step 2", vault(t, newSecret), 0, before+2) // the replica that was not yet replaced added two
	reseal(t, s[0], newSecret, oldSecret)
	state("after step 3", vault(t, newSecret), 0, 0)
	try("step 3")
	if !back {
		roll("step 4", newSecret)
		state("at the end", vault(t, newSecret), 0, 0)
		// The next replacement. The database names a key by now, and everything still works at every step.
		roll("second time, step 1", newSecret, lastSecret)
		roll("second time, step 2", lastSecret, newSecret)
		state("second time, after step 2", vault(t, lastSecret, newSecret), len(games)+len(people), 0)
		reseal(t, s[1], lastSecret, newSecret)
		try("second time, step 3")
		roll("second time, step 4", lastSecret)
		state("second time, at the end", vault(t, lastSecret), 0, 0)
		return
	}
	// Swapped back: these replicas store with the new secret, until the values are encrypted again.
	roll("swapped back", oldSecret, newSecret)
	state("swapped back", vault(t, newSecret), 0, 0)
	reseal(t, s[1], oldSecret, newSecret)
	state("back", vault(t, oldSecret), 0, 0)
	try("back at step 1")
	roll("back at the start", oldSecret)
	state("back at the start", vault(t, oldSecret), 0, 0)
}

// failing stops a Reseal before or after its nth call that changes something.
type failing struct {
	portal.Store
	left  int
	after bool
}

var errStopped = errors.New("stopped")

func (f *failing) step(do func() error) error {
	if f.left--; f.left > 0 {
		return do()
	}
	if f.after {
		_ = do()
	}
	return errStopped
}

func (f *failing) SetWriteKey(ctx context.Context, id string) error {
	return f.step(func() error { return f.Store.SetWriteKey(ctx, id) })
}

func (f *failing) ReplaceSealed(ctx context.Context, old portal.Sealed, value []byte) (ok bool, err error) {
	err = f.step(func() error { ok, err = f.Store.ReplaceSealed(ctx, old, value); return err })
	return ok, err
}

// mixed fills a store with values of every age, and returns what is in them by String of the item.
func mixed(t *testing.T, s portal.Store) map[string]string {
	t.Helper()
	ctx, now := t.Context(), time.Now()
	before, both := vault(t, oldSecret), vault(t, newSecret, oldSecret)
	seal := func(v *portal.Vault, name, plain string) []byte {
		b, err := v.Seal(name, []byte(plain))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	out := map[string]string{"game city": "admin-key", "game arena": "key-a", "game bay": "key-b"}
	for id, value := range map[string][]byte{"city": unhex(oldGameValue), "arena": seal(before, "arena", "key-a"), "bay": seal(both, "bay", "key-b")} {
		if err := s.CreateGame(ctx, portal.Game{ID: id, Name: id, URL: "https://" + id, KeyID: "k", SealedKey: value, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	ada := portal.Identity{Issuer: portal.LocalIssuer, Subject: "ada@example.com", Login: "ada@example.com"}
	p, err := s.Bootstrap(ctx, ada, &portal.Credential{Password: "x", Secret: unhex(oldTOTPValue), Recovery: []string{}}, now)
	if err != nil {
		t.Fatal(err)
	}
	out["staff "+p.ID] = "12345678901234567890"
	return out
}

// holds checks that v opens everything and finds what was put in.
func holds(t *testing.T, s portal.Store, v *portal.Vault, want map[string]string) {
	t.Helper()
	all, err := s.ListSealed(t.Context())
	if err != nil || len(all) != len(want) {
		t.Fatalf("%d values, want %d: %v", len(all), len(want), err)
	}
	for _, one := range all {
		if got, err := v.Open(one.Name, one.Value); err != nil || string(got) != want[one.String()] {
			t.Errorf("%s holds %q, want %q: %v", one, got, want[one.String()], err)
		}
	}
}

func TestResealCanStopAnywhere(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		want := mixed(t, s[0])
		values, err := s[0].ListSealed(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		// Every place to stop starts from the same values. Three of the four have to be changed.
		again := func() {
			if err := s[0].SetWriteKey(t.Context(), ""); err != nil {
				t.Fatal(err)
			}
			now, _ := s[0].ListSealed(t.Context())
			for i := range now {
				if ok, err := s[0].ReplaceSealed(t.Context(), now[i], values[i].Value); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
		}
		both, after := vault(t, newSecret, oldSecret), vault(t, newSecret)
		for step := 1; step <= 4; step++ {
			for _, late := range []bool{false, true} {
				again()
				r, err := portal.Reseal(t.Context(), &failing{s[0], step, late}, both, 0)
				if !errors.Is(err, errStopped) || r.Changed != max(step-2, 0) {
					t.Fatalf("step %d: %+v %v", step, r, err)
				}
				holds(t, s[1], both, want)
				first, err := portal.Reseal(t.Context(), s[1], both, 0)
				if err != nil || first.Current != 4 || first.Retry != 0 {
					t.Fatalf("again after step %d: %+v %v", step, first, err)
				}
				holds(t, s[0], after, want)
				done, _ := s[0].ListSealed(t.Context())
				if r, err = portal.Reseal(t.Context(), s[0], both, 0); err != nil || r.Changed != 0 || r.Current != 4 {
					t.Fatalf("a run with nothing to do: %+v %v", r, err)
				}
				same, _ := s[0].ListSealed(t.Context())
				if fmt.Sprint(done) != fmt.Sprint(same) {
					t.Fatal("a run with nothing to do changed values")
				}
			}
		}
	})
}

func TestResealStopsBeforeAnUnreadableValue(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		mixed(t, s[0])
		before, _ := s[0].ListSealed(t.Context())
		r, err := portal.Reseal(t.Context(), s[0], vault(t, newSecret), 0) // the second secret was forgotten
		if !errors.Is(err, portal.ErrUnreadable) || len(r.Unreadable) != 3 || r.Unreadable[0] != "game arena" || !strings.HasPrefix(r.Unreadable[2], "staff ") {
			t.Fatalf("%+v %v", r, err)
		}
		after, _ := s[0].ListSealed(t.Context())
		if key, _ := s[0].WriteKey(t.Context()); key != "" || fmt.Sprint(before) != fmt.Sprint(after) {
			t.Fatalf("something changed, write key %q", key)
		}
	})
}

// meanwhile runs then once, right after a game was read or right before a value is replaced.
type meanwhile struct {
	portal.Store
	read, replace func()
}

func (m *meanwhile) Game(ctx context.Context, id string) (portal.Game, error) {
	g, err := m.Store.Game(ctx, id)
	if do := m.read; do != nil {
		m.read = nil
		do()
	}
	return g, err
}

func (m *meanwhile) ReplaceSealed(ctx context.Context, old portal.Sealed, value []byte) (bool, error) {
	if do := m.replace; do != nil {
		m.replace = nil
		do()
	}
	return m.Store.ReplaceSealed(ctx, old, value)
}

func TestEditsDuringAReseal(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		m := &meanwhile{Store: s[0]}
		now := time.Unix(1_800_000_000, 0)
		r := replica(t, m, now, newSecret, oldSecret)
		ada := replica(t, s[1], now, oldSecret).enroll("join", setupCode, "ada@example.com", pw)
		r.now = now
		if err := s[0].CreateGame(t.Context(), portal.Game{ID: "city", Name: "City", URL: "https://city.example", KeyID: "k", SealedKey: unhex(oldGameValue), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		edit := func(name, url, key string) string {
			return `{"name":"` + name + `","url":"` + url + `","key_id":"k","admin_key":"` + key + `"}`
		}
		after := vault(t, newSecret)
		check := func(name, key string) {
			t.Helper()
			g, _ := s[0].Game(t.Context(), "city")
			got, err := after.Open("city", g.SealedKey)
			if err != nil || string(got) != key || g.Name != name {
				t.Fatalf("%s holds %q: %v", g.Name, got, err)
			}
		}
		// The edit has read the old value when the whole re-encryption runs.
		m.read = func() { reseal(t, s[1], newSecret, oldSecret) }
		r.do(ada.cookie, "PUT", "/api/games/city", edit("City 2", "https://city.example", ""), 200)
		check("City 2", "admin-key")

		// A new key arrives between reading a value and replacing it. The new key wins.
		if err := s[0].SetWriteKey(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		if err := s[0].UpdateGame(t.Context(), portal.Game{ID: "city", Name: "City 2", URL: "https://city.example", KeyID: "k", SealedKey: unhex(oldGameValue)}); err != nil {
			t.Fatal(err)
		}
		m.replace = func() {
			replica(t, s[1], now, newSecret, oldSecret).do(ada.cookie, "PUT", "/api/games/city", edit("City 3", "https://city.example", "a new key"), 200)
		}
		reseal(t, m, newSecret, oldSecret)
		check("City 3", "a new key")

		// Somebody else moves the game with its new key. An edit that began before must not bring the old
		// address back, because the new key would then go there.
		m.read = func() {
			replica(t, s[1], now, newSecret).do(ada.cookie, "PUT", "/api/games/city", edit("Moved", "https://moved.example", "its key"), 200)
		}
		r.do(ada.cookie, "PUT", "/api/games/city", edit("City 4", "https://city.example", ""), 409)
		check("Moved", "its key")
		if g, _ := s[0].Game(t.Context(), "city"); g.URL != "https://moved.example" {
			t.Fatalf("at %s", g.URL)
		}
	})
}

// A replica that still has the old secret first after step 3 reads, signs in, and stores with the new one. A
// replica that has only the old secret stores nothing sealed.
func TestAReplicaWithTheOldSecretStoresNothing(t *testing.T) {
	stores(t, func(t *testing.T, s []portal.Store) {
		now := time.Unix(1_800_000_000, 0)
		late := replica(t, s[0], now, oldSecret, newSecret)
		ada := late.enroll("join", setupCode, "ada@example.com", pw)
		late.do(ada.cookie, "POST", "/api/games", game("city", "https://city.example"), 201)
		join := late.invite(ada.cookie, `{"*":"viewer"}`)
		link := late.do(ada.cookie, "POST", "/api/staff/"+late.staffID(ada)+"/reset", "", 201)["link"].(string)
		reset := link[strings.LastIndex(link, "/")+1:]

		stop := make(chan struct{})
		var wg sync.WaitGroup
		var mu sync.Mutex
		made := map[string]bool{}
		for w := range 3 { // people keep adding games on the replica that is late
			wg.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					id := "g" + strconv.Itoa(w) + "-" + strconv.Itoa(n)
					req := httptest.NewRequest("POST", "/api/games", strings.NewReader(game(id, "https://city.example")))
					code, body := late.serve(ada.cookie, req)
					switch {
					case code == 201:
						mu.Lock()
						made["game "+id] = true
						mu.Unlock()
					case code != 503 || !strings.Contains(body, "portal_key_replaced"):
						t.Errorf("%d %s", code, body)
					}
				}
			})
		}
		time.Sleep(50 * time.Millisecond)
		reseal(t, s[1], newSecret, oldSecret)
		time.Sleep(20 * time.Millisecond)
		close(stop)
		wg.Wait()
		after := vault(t, newSecret)
		all, _ := s[1].ListSealed(t.Context())
		if len(all) != len(made)+2 || len(made) == 0 {
			t.Errorf("%d values, %d games were made", len(all), len(made))
		}
		for _, one := range all {
			if plain, err := after.Open(one.Name, one.Value); err != nil || (one.Kind == portal.SealedGame && string(plain) != "key-of-"+one.ID) {
				t.Errorf("%s: %q %v", one, plain, err)
			}
		}

		// With both secrets, what it stores now opens with the new one alone.
		late.do(ada.cookie, "PUT", "/api/games/city", game("city", "https://city.example"), 200)
		if n, err := portal.CountSealed(t.Context(), s[1], after); err != nil || n[portal.SealCurrent] != len(all) {
			t.Errorf("after a new key on the late replica: %v %v", n, err)
		}
		late.now = now.Add(time.Minute)
		if status, _ := late.login(ada.email, pw, late.code(ada, 0)); status != 204 {
			t.Error("reading stopped")
		}

		late = replica(t, s[0], now, oldSecret)
		refused := func(what string, code int, got map[string]any) {
			t.Helper()
			if code != 503 || got["error"] != "portal_key_replaced" {
				t.Errorf("%s: %d %v", what, code, got)
			}
		}
		refused("a new key", 503, late.do(ada.cookie, "PUT", "/api/games/city", game("city", "https://city.example"), 503))
		for path, code := range map[string]string{"join": join, "reset": reset} {
			_, got, _ := late.send("/api/local/setup", map[string]any{"code": code})
			p := person{secret: unbase32(got["secret"].(string))}
			status, got, _ := late.send("/api/local/"+path, map[string]any{"code": code, "email": "bo@example.com", "password": pw, "setup": got["setup"], "totp": late.code(p, 0)})
			refused(path, status, got)
		}
		late.do(ada.cookie, "PUT", "/api/games/city", `{"name":"A new name","url":"https://city.example","key_id":"admin-1"}`, 200)
		// Both links are still good on a replica with the new secret.
		next := replica(t, s[1], late.now, newSecret)
		next.enroll("join", join, "bo@example.com", pw)
		next.enroll("reset", reset, "", "a completely new one")
	})
}

func TestCheckSealedWarns(t *testing.T) {
	s := portal.NewMemory()
	mixed(t, s)
	look := func(v *portal.Vault) string {
		t.Helper()
		var out bytes.Buffer
		if _, err := portal.CheckSealed(t.Context(), s, v, slog.New(slog.NewTextHandler(&out, nil))); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	both, swapped := vault(t, newSecret, oldSecret), vault(t, oldSecret, newSecret)
	if got := look(both); got != "" {
		t.Errorf("nothing is wrong: %s", got)
	}
	if got := look(vault(t, newSecret)); !strings.Contains(got, "unreadable=3") {
		t.Errorf("unreadable: %q", got)
	}
	reseal(t, s, newSecret, oldSecret)
	if got := look(both); got != "" {
		t.Errorf("nothing is wrong: %s", got)
	}
	if got := look(swapped); !strings.Contains(got, "SECOND_SECRET: run --reseal") || !strings.Contains(got, both.KeyID()) {
		t.Errorf("the key in use is the second: %q", got)
	}
	if got := look(vault(t, oldSecret)); !strings.Contains(got, "cannot store") || !strings.Contains(got, both.KeyID()) {
		t.Errorf("the wrong key: %q", got)
	}
}

type answer struct{ err error }

func (a answer) Begin(context.Context, http.ResponseWriter, map[string]string) (string, error) {
	return fmt.Sprint(a.err), nil
}

func (a answer) Complete(context.Context, http.ResponseWriter, *http.Request) (oidc.Result, error) {
	return oidc.Result{Player: fmt.Sprint(a.err)}, a.err
}

// The second flow is asked only when the first cannot open the cookie. After any other refusal it must
// not get a second chance.
func TestSignInPair(t *testing.T) {
	second := errors.New("second")
	for first, want := range map[error]error{
		nil: nil, oidc.ErrSession: second, fmt.Errorf("x: %w", oidc.ErrSession): second, oidc.ErrReplay: oidc.ErrReplay, oidc.ErrState: oidc.ErrState, oidc.ErrDenied: oidc.ErrDenied,
	} {
		p := portal.SignInPair(answer{first}, answer{second})
		if _, err := p.Complete(t.Context(), nil, nil); !errors.Is(err, want) {
			t.Errorf("%v became %v", first, err)
		}
		if to, _ := p.Begin(t.Context(), nil, nil); to != fmt.Sprint(first) {
			t.Errorf("began with %s", to)
		}
	}
}
