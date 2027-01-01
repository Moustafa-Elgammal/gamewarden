// Package compare sets players with an agent next to players without one, from numbers that the studio has
// itself. Fetch asks a gateway who used an agent, ReadPlayers reads the studio's file, and Build joins the two.
//
// Payments stay on the computer that runs it, and no player id gets into a report or an error.
package compare

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/preflight"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const (
	// MaxDays is the longest range. LookBackDays is how far before it Fetch looks for earlier use of an agent.
	MaxDays      = 92
	LookBackDays = 92

	maxPlayers    = 2_000_000
	maxAgentsFile = 512 << 20
	maxAnswer     = 8 << 20
	pageSize      = 1000
	agentsVersion = 1
)

// Agents is who used an agent. It is what the agents file holds.
type Agents struct {
	Version int    `json:"version"`
	From    string `json:"from"` // UTC days, both included
	To      string `json:"to"`
	// Searched is the first day that was asked for. It is before From, to find who used an agent already.
	Searched string `json:"searched_from"`
	// Oldest is the time of the oldest event that the gateway still had. Nil: it had none.
	Oldest *time.Time `json:"oldest_event,omitempty"`
	// Players have their first and last call and the number of calls from Searched to To.
	Players []audit.AgentPlayer `json:"players"`
}

// ParseRange reads the two days of a range.
func ParseRange(from, to string) (first, last time.Time, err error) {
	first, errF := time.Parse(time.DateOnly, from)
	last, errT := time.Parse(time.DateOnly, to)
	switch {
	case errF != nil || errT != nil:
		return first, last, errors.New("the first and the last day must be written like 2027-01-31")
	case last.Before(first):
		return first, last, errors.New("the last day is before the first")
	case !last.Before(first.AddDate(0, 0, MaxDays)):
		return first, last, fmt.Errorf("the range is longer than %d days", MaxDays)
	}
	return first, last, nil
}

// Source is the gateway that Fetch asks.
type Source struct {
	URL, KeyID, Actor string
	Secret            []byte
	Client            *http.Client
	Now               func() time.Time
	RetryWait         time.Duration // before the second try of a request, then twice as long each time
}

// tries is how often a request is sent when the gateway is busy.
const tries = 5

// Fetch asks for each day on its own, so that every query of the gateway's database stays small.
func (s Source) Fetch(ctx context.Context, from, to string) (*Agents, error) {
	first, last, err := ParseRange(from, to)
	if err != nil {
		return nil, err
	}
	searched := first.AddDate(0, 0, -LookBackDays)
	out := &Agents{Version: agentsVersion, From: from, To: to, Searched: searched.Format(time.DateOnly), Players: []audit.AgentPlayer{}}
	at := map[string]int{}
	for day := searched; !day.After(last); day = day.AddDate(0, 0, 1) {
		for after, more := "", true; more; {
			page, err := s.page(ctx, day, after)
			if err != nil {
				return nil, err
			}
			if page.Oldest != nil && (out.Oldest == nil || page.Oldest.After(*out.Oldest)) {
				out.Oldest = page.Oldest
			}
			for _, p := range page.Players {
				if p.Player <= after || !sound(p, day, day.AddDate(0, 0, 1)) {
					return nil, errAnswer
				}
				after = p.Player
				i, known := at[p.Player]
				if !known {
					if len(out.Players) == maxPlayers {
						return nil, fmt.Errorf("more than %d players used an agent. Take a shorter range", maxPlayers)
					}
					at[p.Player] = len(out.Players)
					out.Players = append(out.Players, p)
					continue
				}
				out.Players[i].Last = p.Last // days come in order
				out.Players[i].Calls += p.Calls
			}
			if more = page.More; more && len(page.Players) == 0 {
				return nil, errAnswer
			}
		}
	}
	return out, nil
}

var errAnswer = errors.New("the gateway's answer is not a list of players with an agent")

// sound reports whether the calls of p are in [from, to) and make sense.
func sound(p audit.AgentPlayer, from, to time.Time) bool {
	return p.Player != "" && p.Calls > 0 && !p.First.Before(from) && !p.Last.Before(p.First) && p.Last.Before(to)
}

type agentPage struct {
	From    string              `json:"from"`
	To      string              `json:"to"`
	Oldest  *time.Time          `json:"oldest_event"`
	Players []audit.AgentPlayer `json:"players"`
	More    bool                `json:"more"`
}

// page asks for one page of one day, again after a while when the gateway is busy.
func (s Source) page(ctx context.Context, day time.Time, after string) (out agentPage, err error) {
	on := day.Format(time.DateOnly)
	q := url.Values{"from": {on}, "to": {on}, "limit": {fmt.Sprint(pageSize)}}
	if after != "" {
		q.Set("after", after)
	}
	target := strings.TrimRight(s.URL, "/") + "/v1/studio/admin/agent-players?" + q.Encode()
	for try, wait := 1, s.RetryWait; ; try, wait = try+1, 2*wait {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return out, errors.New("the gateway's address cannot be used") // err quotes it
		}
		req.Header.Set("Accept", "application/json")
		agentsig.Sign(req, s.KeyID, s.Secret, s.Actor, rand.Text(), nil, s.Now())
		status, body, err := preflight.Do(s.Client, req, maxAnswer)
		switch {
		case err != nil:
			return out, fmt.Errorf("the gateway gave %w", err)
		case status == http.StatusOK:
			if len(body) > maxAnswer || json.Unmarshal(body, &out) != nil || out.From != on || out.To != on {
				return out, errAnswer
			}
			return out, nil
		case status == http.StatusServiceUnavailable && try < tries:
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				return out, errors.New("the time was up while the gateway was busy")
			}
		}
		return out, refusal(status)
	}
}

func refusal(status int) error {
	switch {
	case status == http.StatusUnauthorized:
		return errors.New("the gateway refused the signature. Check the admin key, its id and this computer's clock")
	case status == http.StatusNotFound:
		return errors.New("the gateway does not have this list. It is an earlier version, runs without an admin key, or the address is wrong")
	case status == http.StatusServiceUnavailable:
		return errors.New("the gateway or its database is busy. Try again later")
	case status >= 300 && status <= 399:
		return errors.New("the gateway's address sends to another one. Give the address where it ends")
	}
	return fmt.Errorf("the gateway answered %d", status)
}

// WriteFile writes a to a new file that only this user can read. It never touches a file that exists, and
// after an error there is no file.
func (a *Agents) WriteFile(name string) error {
	raw, err := json.MarshalIndent(a, "", " ")
	if err != nil {
		return errors.New("the list cannot be written as JSON")
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the path that the user gave
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// ReadAgents reads what WriteFile wrote. Its errors never quote the file.
func ReadAgents(r io.Reader) (*Agents, error) {
	in := &io.LimitedReader{R: r, N: maxAgentsFile + 1}
	d := json.NewDecoder(in)
	d.DisallowUnknownFields()
	var a Agents
	err := d.Decode(&a)
	if err == nil {
		if _, end := d.Token(); !errors.Is(end, io.EOF) {
			err = errors.New("more text")
		}
	}
	// What the decoder says can quote the file.
	switch {
	case in.N <= 0:
		return nil, errors.New("the agents file is too large")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return nil, errors.New("the agents file is empty or cut off")
	case err != nil || a.Version != agentsVersion:
		return nil, errors.New("the agents file is not one that this version of gwctl agent-players writes")
	case len(a.Players) > maxPlayers:
		return nil, fmt.Errorf("the agents file has more than %d players", maxPlayers)
	}
	_, last, err := ParseRange(a.From, a.To)
	if err != nil {
		return nil, fmt.Errorf("the agents file: %w", err)
	}
	searched, err := time.Parse(time.DateOnly, a.Searched)
	if err != nil || a.Searched > a.From {
		return nil, errors.New("the agents file: searched_from must be a day, and not after from")
	}
	seen := make(map[string]bool, len(a.Players))
	for i, p := range a.Players {
		if seen[p.Player] || !sound(p, searched, last.AddDate(0, 0, 1)) {
			return nil, fmt.Errorf("the agents file: entry %d of players is there twice, or its calls make no sense", i+1)
		}
		seen[p.Player] = true
	}
	return &a, nil
}
