package core

import (
	"fmt"
	"time"
)

// Times reads when the season begins and ends. Only RFC 3339 with a zone is a time.
func (s Season) Times() (from, to time.Time, err error) {
	if err = from.UnmarshalText([]byte(s.From)); err != nil {
		return from, to, fmt.Errorf("from: %w", err)
	}
	if err = to.UnmarshalText([]byte(s.To)); err != nil {
		return from, to, fmt.Errorf("to: %w", err)
	}
	return from, to, nil
}

// CapsAt is what limits a player of group at a time. group "" means none. It is the only place that decides
// this. For each number on its own, the first of these that is set counts:
//
//  1. the season's caps_by_group for the group
//  2. the tool's caps_by_group for the group. Where the season's caps are stricter than the tool's caps, the
//     stricter one of the group's and the season's. So a season that lowers a limit holds for groups too, and
//     one that raises it does not.
//  3. the season's caps
//  4. the tool's caps
//
// The manifest rules refuse a season whose times cannot be read, and seasons that overlap. If there is one all the
// same, nobody knows which limits are meant, so the strictest of the possible ones counts.
func (t Tool) CapsAt(group string, now time.Time) Caps {
	caps, running := t.capsIn(group, nil), false
	var unreadable []*Season // stays nil for a manifest that was checked
	for i := range t.Seasons {
		s := &t.Seasons[i]
		from, to, err := s.Times()
		switch {
		case err != nil:
			unreadable = append(unreadable, s)
		case now.Before(from) || !now.Before(to):
		case running:
			caps = strictest(caps, t.capsIn(group, s))
		default:
			caps, running = t.capsIn(group, s), true
		}
	}
	for _, s := range unreadable {
		caps = strictest(caps, t.capsIn(group, s))
	}
	return caps
}

// HasGroupCaps reports whether the group of a player can change the limits of the tool, now or in a season.
func (t Tool) HasGroupCaps() bool {
	if len(t.CapsByGroup) > 0 {
		return true
	}
	for _, s := range t.Seasons {
		if len(s.CapsByGroup) > 0 {
			return true
		}
	}
	return false
}

// capsIn is CapsAt for a season that runs, or for none.
func (t Tool) capsIn(group string, s *Season) Caps {
	var season SeasonCaps
	var inSeason, always GroupCaps
	if s != nil {
		season = s.Caps
	}
	if group != "" {
		always = t.CapsByGroup[group]
		if s != nil {
			inSeason = s.CapsByGroup[group]
		}
	}
	c := t.Caps // keeps amount_param
	c.PerDayCalls = decide(inSeason.PerDayCalls, always.PerDayCalls, season.PerDayCalls, c.PerDayCalls, smaller)
	c.PerDayAmount = decide(inSeason.PerDayAmount, always.PerDayAmount, season.PerDayAmount, c.PerDayAmount, smaller)
	c.CooldownSeconds = decide(inSeason.CooldownSeconds, always.CooldownSeconds, season.CooldownSeconds, c.CooldownSeconds, longer)
	c.GamePerDayCalls = decide(0, 0, season.GamePerDayCalls, c.GamePerDayCalls, smaller)
	c.GamePerDayAmount = decide(0, 0, season.GamePerDayAmount, c.GamePerDayAmount, smaller)
	return c
}

// decide picks one number from the four places that can set it, as CapsAt says. 0 or less is not set. stricter
// gives the stricter one of two.
func decide[N int | int64](inSeason, always, season, tool N, stricter func(a, b N) N) N {
	switch {
	case inSeason > 0:
		return inSeason
	case always > 0 && season > 0 && season != tool && stricter(season, tool) == season:
		return stricter(always, season)
	case always > 0:
		return always
	case season > 0:
		return season
	}
	return max(tool, 0)
}

// strictest takes the smaller limit of each kind, and the longer cooldown. 0 is no limit.
func strictest(a, b Caps) Caps {
	a.PerDayCalls = smaller(a.PerDayCalls, b.PerDayCalls)
	a.PerDayAmount = smaller(a.PerDayAmount, b.PerDayAmount)
	a.CooldownSeconds = longer(a.CooldownSeconds, b.CooldownSeconds)
	a.GamePerDayCalls = smaller(a.GamePerDayCalls, b.GamePerDayCalls)
	a.GamePerDayAmount = smaller(a.GamePerDayAmount, b.GamePerDayAmount)
	return a
}

func smaller[N int | int64](a, b N) N {
	if a <= 0 || (b > 0 && b < a) {
		return b
	}
	return a
}

func longer(a, b int) int { return max(a, b) }
