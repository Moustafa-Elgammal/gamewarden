package portal

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/auth"
	"github.com/Moustafa-Elgammal/gamewarden/internal/turns"
)

// What one person may ask for. Every call to a gateway takes room in its memory of used requests, and
// large documents take room in the portal's memory. Without limits, one viewer could use up either, and
// then nobody could stop a tool. The same goes for drafts and the portal's database.
const (
	readsPerMinute   = 600 // from all gateways
	changesPerMinute = 120 // counted apart, so that reading too much does not keep anybody from a stop
	draftsPerHour    = 120 // made, saved and discarded
	places           = 8   // documents in memory at a time
	placesPerGame    = 4
	placesPerPerson  = 2
	placeWait        = 10 * time.Second
)

var errSlowDown = errors.New("portal: too many calls by one person")

type limits struct {
	reads, changes, drafts *auth.MemoryLimiter
	previews               *auth.MemoryLimiter
	person, game           *turns.Named
	all                    turns.Turns
	metrics                *Metrics
}

func newLimits(now func() time.Time) *limits {
	return &limits{
		reads: auth.NewMemoryLimiter(readsPerMinute, time.Minute, now), changes: auth.NewMemoryLimiter(changesPerMinute, time.Minute, now),
		drafts:   auth.NewMemoryLimiter(draftsPerHour, time.Hour, now),
		previews: auth.NewMemoryLimiter(previewsPerHour, time.Hour, now),
		person:   turns.NewNamed(placesPerPerson), game: turns.NewNamed(placesPerGame), all: turns.New(places),
	}
}

// allow takes one from who's share of limit, and counts a refusal.
func (l *limits) allow(ctx context.Context, limit auth.RateLimiter, who Staff, reason string) bool {
	ok, _, _ := limit.Allow(ctx, who.ID)
	if !ok {
		l.metrics.refused(reason)
	}
	return ok
}

type placeKey struct{}

// place is one request's right to hold large documents. It has it until it ends.
type place struct{ leave []func() }

func withPlace(r *http.Request) (*http.Request, func()) {
	p := &place{}
	return r.WithContext(context.WithValue(r.Context(), placeKey{}, p)), func() {
		for _, leave := range slices.Backward(p.leave) {
			leave()
		}
	}
}

// room waits for a place, once for each request. Whoever waits for their own place, or for one of their
// game, holds none of the others.
func (l *limits) room(ctx context.Context, who Staff, g Game) error {
	p := ctx.Value(placeKey{}).(*place)
	if p.leave != nil {
		return nil
	}
	asked := ctx
	ctx, cancel := context.WithTimeout(ctx, placeWait)
	defer cancel()
	var got []func()
	for _, wait := range []func() (func(), error){
		func() (func(), error) { return l.person.Wait(ctx, who.ID) },
		func() (func(), error) { return l.game.Wait(ctx, g.ID) },
		func() (func(), error) { return l.all.Wait(ctx) },
	} {
		leave, err := wait()
		if err != nil {
			for _, leave := range got {
				leave()
			}
			if asked.Err() == nil { // or the browser left
				l.metrics.refused(refusedBusy)
			}
			return errBusy
		}
		got = append(got, leave)
	}
	p.leave = got
	return nil
}

// room is limits.room for a handler. It answers when there is no place.
func (s *server) room(w http.ResponseWriter, r *http.Request, who Staff, g Game) bool {
	if err := s.limits.room(r.Context(), who, g); err != nil {
		fail(w, http.StatusServiceUnavailable, "busy")
		return false
	}
	return true
}
