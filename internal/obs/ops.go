package obs

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Check reports whether one dependency is ready. A nil error means ready.
type Check struct {
	Name string
	Fn   func(ctx context.Context) error
	// NoteOnly is for what stops only a part of the work. Its error is shown, and the process stays ready.
	NoteOnly bool
}

// CheckTimeout bounds each readiness check.
const CheckTimeout = 2 * time.Second

// Ops builds the handler for the operations listener: GET /healthz, GET /readyz and GET
// /metrics. Serve it on its own address (loopback by default), never on the public one.
// /healthz is 200 whenever the process is serving. /readyz is 200 only when every check
// passes, otherwise 503 with {"status":"unready","failing":[{"check":...,"error":...}]}.
// A failing check that is NoteOnly is listed under "notes" in the same form, and does not change the status.
// reg may be nil to leave /metrics off.
func Ops(reg *Registry, checks ...Check) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		type failure struct {
			Check string `json:"check"`
			Error string `json:"error"`
		}
		var (
			mu      sync.Mutex
			failing = []failure{}
			notes   = []failure{}
			wg      sync.WaitGroup
		)
		for _, c := range checks {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(r.Context(), CheckTimeout)
				defer cancel()
				done := make(chan error, 1) // buffered: a check that ignores ctx must not leak on send
				go func() { done <- c.Fn(ctx) }()
				var err error
				select {
				case err = <-done:
				case <-ctx.Done():
					err = ctx.Err()
				}
				if err != nil {
					mu.Lock()
					if f := (failure{c.Name, err.Error()}); c.NoteOnly {
						notes = append(notes, f)
					} else {
						failing = append(failing, f)
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		status, out := http.StatusOK, map[string]any{"status": "ready"}
		byName := func(a, b failure) int { return strings.Compare(a.Check, b.Check) }
		if len(failing) > 0 {
			slices.SortFunc(failing, byName)
			status, out = http.StatusServiceUnavailable, map[string]any{"status": "unready", "failing": failing}
		}
		if len(notes) > 0 {
			slices.SortFunc(notes, byName)
			out["notes"] = notes
		}
		writeJSON(w, status, out)
	})
	if reg != nil {
		mux.Handle("GET /metrics", reg.Handler())
	}
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
