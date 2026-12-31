package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestRoom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLimits(time.Now)
		type held struct{ leave func() }
		take := func(person, game string) (held, error) {
			r, leave := withPlace((&http.Request{}).WithContext(t.Context()))
			err := l.room(r.Context(), Staff{ID: person}, Game{ID: game})
			if err == nil { // a request that has a place does not take another one
				if err := l.room(r.Context(), Staff{ID: person}, Game{ID: game}); err != nil {
					t.Fatal(err)
				}
			}
			return held{leave}, err
		}
		var all []held
		must := func(person, game string, want error) {
			t.Helper()
			start := time.Now()
			h, err := take(person, game)
			if !errors.Is(err, want) || (want != nil) != (time.Since(start) == placeWait) || (want == nil && time.Since(start) != 0) {
				t.Fatalf("%s in %s: %v after %s", person, game, err, time.Since(start))
			}
			all = append(all, h)
		}
		must("a", "city", nil)
		must("a", "city", nil)
		must("a", "arena", errBusy) // a person has two
		must("b", "city", nil)
		must("b", "city", nil)
		must("c", "city", errBusy) // a game has four
		must("c", "arena", nil)
		must("d", "arena", nil)
		must("e", "arena", nil)
		must("f", "arena", nil)
		must("g", "third", errBusy) // the portal has eight
		// Those who were refused hold nothing.
		all[0].leave()
		must("a", "third", nil)
		for _, h := range all[1:] {
			h.leave()
		}
		// Somebody who waits gets the next place.
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				h, err := take("a", "city")
				if err != nil {
					t.Error(err)
					return
				}
				time.Sleep(3 * time.Second)
				h.leave()
			})
		}
		wg.Wait()
	})
}

// slowly is a body that tells how much of it was read.
type slowly struct {
	io.Reader
	read int
}

func (s *slowly) Read(p []byte) (int, error) { n, err := s.Reader.Read(p); s.read += n; return n, err }

func TestReadAnswer(t *testing.T) {
	granted := func(context.Context) error { return nil }
	for name, tc := range map[string]struct {
		size   int
		length int64 // what the gateway says, -1 for nothing
		large  func(context.Context) error
		want   error
		most   int // read at most
	}{
		"empty":                      {0, 0, nil, nil, 0},
		"small":                      {smallAnswer, -1, nil, nil, smallAnswer},
		"large, not allowed":         {smallAnswer + 1, -1, nil, errTooLarge, smallAnswer + 1},
		"large, no place":            {maxAnswer, maxAnswer, func(context.Context) error { return errBusy }, errBusy, smallAnswer + 1},
		"large":                      {maxAnswer, maxAnswer, granted, nil, maxAnswer},
		"large, without a length":    {maxAnswer, -1, granted, nil, maxAnswer},
		"too large, and it says so":  {maxAnswer * 2, maxAnswer * 2, granted, errTooLarge, smallAnswer + 1},
		"too large, and it does not": {maxAnswer * 2, -1, granted, errTooLarge, maxAnswer + 1},
		"shorter than it says it is": {smallAnswer * 2, maxAnswer, granted, nil, smallAnswer * 2},
	} {
		body := &slowly{Reader: strings.NewReader(strings.Repeat("x", tc.size))}
		got, err := readAnswer(t.Context(), &http.Response{ContentLength: tc.length, Body: io.NopCloser(body)}, tc.large)
		if !errors.Is(err, tc.want) || (err == nil && len(got) != tc.size) || body.read > tc.most {
			t.Errorf("%s: %d bytes, %v, read %d", name, len(got), err, body.read)
		}
		if cap(got) > maxAnswer*5/4 && tc.length > 0 {
			t.Errorf("%s: takes %d bytes", name, cap(got))
		}
	}
}

func TestIndents(t *testing.T) {
	if deep := strings.Repeat("[", 9000) + strings.Repeat("]", 9000); indents([]byte(deep), maxAnswer) {
		t.Error("9000 levels in 18 KB make 162 MB")
	}
	pick := func(n int) int { return rand.IntN(n) } //nolint:gosec // test data, not a secret
	var value func(depth int) any
	value = func(depth int) any {
		switch n := pick(6); {
		case depth == 0 || n < 2:
			return []any{1.5, `a "quoted" {[,: \ text`, true, nil}[pick(4)]
		case n < 4:
			list := make([]any, pick(4))
			for i := range list {
				list[i] = value(depth - 1)
			}
			return list
		default:
			m := map[string]any{}
			for range pick(4) {
				m[strings.Repeat(`k"[`, pick(4))] = value(depth - 1)
			}
			return m
		}
	}
	for range 2000 {
		src, _ := json.Marshal(value(6))
		var out bytes.Buffer
		if err := json.Indent(&out, src, "", "  "); err != nil {
			t.Fatal(err)
		}
		if indents(src, out.Len()-1) {
			t.Fatalf("%s takes %d bytes, more than counted", src, out.Len())
		}
		if !indents(src, 2*out.Len()+20) {
			t.Fatalf("%s takes %d bytes, far less than counted", src, out.Len())
		}
	}
}

func TestCut(t *testing.T) {
	for in, want := range map[string]string{
		"لاعب 7, naïve 🎮": "لاعب 7, naïve 🎮", "a\x00b\r\nc": "a b  c", "x\u202Ey\u2066z": "x y z", "a\xffb": "ab",
		strings.Repeat("é", 5000): strings.Repeat("é", 4000) + "...",
	} {
		if got := cut(in); got != want {
			t.Errorf("%.40q became %.40q", in, got)
		}
	}
}
