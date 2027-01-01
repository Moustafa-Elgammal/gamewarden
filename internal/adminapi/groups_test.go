package adminapi_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/groups"
)

func TestPlayerGroup(t *testing.T) {
	store := groups.NewMemory(func() time.Time { return now })
	end := now.Add(time.Hour)
	_ = store.Set(t.Context(), "t", "subscriber", end, []string{"p 1"})
	_ = store.Set(t.Context(), "t", "new", time.Time{}, []string{"p2"})
	_ = store.Set(t.Context(), "t", "new", now, []string{"over"})
	_ = store.Set(t.Context(), "other", "new", time.Time{}, []string{"p3"})
	tests := []struct {
		name, query string
		store       groups.Store
		code        int
		want        string
	}{
		{"with an end", "?player=p%201", store, 200, `{"group":"subscriber","player":"p 1","until":"` + end.UTC().Format(time.RFC3339) + `"}`},
		{"without an end", "?player=p2", store, 200, `{"group":"new","player":"p2"}`},
		{"over", "?player=over", store, 200, `{"group":"","player":"over"}`},
		{"in another game", "?player=p3", store, 200, `{"group":"","player":"p3"}`},
		{"no player", "", store, 400, "invalid_request"},
		{"a line break", "?player=a%0Ab", store, 400, "invalid_request"},
		{"too long", "?player=" + strings.Repeat("x", 129), store, 400, "invalid_request"},
		{"without Postgres", "?player=p2", groups.Unavailable{}, 503, "temporarily_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.cfg.Groups = tt.store
			if w := r.call("GET", "/v1/studio/admin/player-groups"+tt.query, secret, nil); w.Code != tt.code || !strings.Contains(w.Body.String(), tt.want) {
				t.Fatalf("%d %s, want %d %s", w.Code, w.Body, tt.code, tt.want)
			}
		})
	}
}
