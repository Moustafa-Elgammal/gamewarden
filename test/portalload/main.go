// Command portalload puts load on a studio portal: signed-in people who read what the pages read,
// at a fixed rate, and then the same while others flood the password sign-in. It writes its people,
// their sessions and one game straight into the portal's database, so use it only on a demo stack.
// It exits 1 when a request fails or a page is slower than --max-p95.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Moustafa-Elgammal/gamewarden/internal/portal"
	"github.com/Moustafa-Elgammal/gamewarden/internal/portal/pgstore"
)

var pages = []string{
	"/api/session", "/api/games", "/api/games/load/status", "/api/games/load/read/usage", "/api/games/load/read/tools",
	"/api/games/load/read/activity?limit=50", "/api/games/load/read/players", "/api/games/load/changes",
}

func main() {
	url := flag.String("url", "http://portal-local:18091", "the portal")
	gateway := flag.String("gateway", "http://gateway-city:8080", "a gateway the portal can reach")
	key := flag.String("admin-key", "demo-admin-key-city", "the gateway's admin key")
	staff := flag.Int("staff", 50, "signed-in people")
	rate := flag.Int("rate", 100, "requests per second")
	flood := flag.Int("flood", 20, "parallel sign-ins in the second half")
	length := flag.Duration("duration", 25*time.Second, "length of each half")
	maxP95 := flag.Duration("max-p95", 250*time.Millisecond, "slowest accepted 95th percentile of a page")
	flag.Parse()
	ctx := context.Background()
	sessions, err := seed(ctx, *staff, *gateway, *key)
	if err != nil {
		log.Fatal("seed: ", err)
	}
	// Every person has a browser of their own, so connections are kept.
	hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: *staff + *flood}}
	good := run(ctx, hc, *url, sessions, *rate, *length, *maxP95, "reading")
	stop, floods := context.WithCancel(ctx)
	var tries, busy atomic.Int64
	var wg sync.WaitGroup
	for i := range *flood {
		wg.Go(func() {
			for stop.Err() == nil {
				body := fmt.Sprintf(`{"email":"flood%d@example.com","password":"wrong wrong wrong","totp":"000000"}`, i)
				if code, _, _ := do(stop, hc, http.MethodPost, *url+"/api/local/login", "", body); code == http.StatusServiceUnavailable {
					busy.Add(1)
				}
				tries.Add(1)
			}
		})
	}
	good = run(ctx, hc, *url, sessions, *rate, *length, *maxP95, "reading while others flood the sign-in") && good
	floods()
	wg.Wait()
	fmt.Printf("sign-ins in the flood: %d, of which %d were told to try later\n", tries.Load(), busy.Load())
	if !good {
		os.Exit(1)
	}
}

// seed makes one game and people with a session each, and returns the session tokens.
func seed(ctx context.Context, n int, gateway, key string) ([]string, error) {
	vault, err := portal.NewVault([]byte(os.Getenv("GAMEWARDEN_PORTAL_SECRET")))
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, os.Getenv("GAMEWARDEN_PORTAL_POSTGRES_URL"))
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	st, now := pgstore.New(pool), time.Now()
	sealed, err := vault.Seal("load", []byte(key))
	if err != nil {
		return nil, err
	}
	if err := st.CreateGame(ctx, portal.Game{ID: "load", Name: "Load", URL: gateway, KeyID: "admin-1", SealedKey: sealed, CreatedAt: now}); err != nil && !errors.Is(err, portal.ErrExists) {
		return nil, err
	}
	var out []string
	for i := range n {
		code, token := portal.NewToken(), portal.NewToken()
		if err := st.CreateInvite(ctx, portal.Invite{Hash: portal.Hash(code), Access: portal.Access{"load": portal.RoleTeamLead}, CreatedBy: portal.Operator, Expires: now.Add(time.Hour)}); err != nil {
			return nil, err
		}
		email := fmt.Sprintf("load-%s-%d@example.com", code[:8], i)
		p, err := st.Redeem(ctx, portal.Hash(code), portal.Identity{Issuer: portal.LocalIssuer, Subject: email, Login: email},
			&portal.Credential{Password: "none", Secret: []byte{}, Recovery: []string{}}, now)
		if err != nil {
			return nil, err
		}
		if err := st.CreateSession(ctx, portal.Session{Hash: portal.Hash(token), StaffID: p.ID, Expires: now.Add(time.Hour), LastSeen: now}); err != nil {
			return nil, err
		}
		out = append(out, token)
	}
	return out, nil
}

func do(ctx context.Context, hc *http.Client, method, url, session, body string) (int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader([]byte(body)))
	if err != nil {
		return 0, 0, err
	}
	if session != "" {
		req.Header.Set("Cookie", "gwportal="+session)
	}
	start := time.Now()
	res, err := hc.Do(req)
	if err != nil {
		return 0, time.Since(start), err
	}
	defer func() { _ = res.Body.Close() }()
	_, err = io.Copy(io.Discard, res.Body)
	return res.StatusCode, time.Since(start), err
}

// run sends rate requests a second and prints how long each page took. Requests start on time even
// when earlier ones are still open, so a slow portal cannot hide by being asked less.
func run(ctx context.Context, hc *http.Client, url string, sessions []string, rate int, length, maxP95 time.Duration, title string) bool {
	took := make([][]time.Duration, len(pages))
	bad := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()
	for i := range int(length.Seconds()) * rate {
		<-tick.C
		wg.Go(func() {
			page := i % len(pages)
			code, d, err := do(ctx, hc, http.MethodGet, url+pages[page], sessions[(i/len(pages))%len(sessions)], "")
			mu.Lock()
			defer mu.Unlock()
			took[page] = append(took[page], d)
			if err != nil || code != http.StatusOK {
				bad[fmt.Sprintf("%s: %d %v", pages[page], code, err)]++
			}
		})
	}
	wg.Wait()
	ok := len(bad) == 0
	fmt.Printf("\n%s: %d requests a second, %d people\n%-42s %6s %8s %8s %8s\n", title, rate, len(sessions), "page", "count", "p50", "p95", "max")
	for i, all := range took {
		slices.Sort(all)
		at := func(q float64) time.Duration { return all[int(q*float64(len(all)-1))].Round(100 * time.Microsecond) }
		fmt.Printf("%-42s %6d %8s %8s %8s\n", pages[i], len(all), at(0.5), at(0.95), at(1))
		if at(0.95) > maxP95 {
			fmt.Printf("  slower than %s\n", maxP95)
			ok = false
		}
	}
	for what, n := range bad {
		fmt.Printf("FAILED %d times: %s\n", n, what)
	}
	return ok
}
