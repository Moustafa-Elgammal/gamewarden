package compare

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Columns is the header of the studio's file.
const Columns = "player,group_date,active_days_before,active_days_after,spend_before,spend_after"

const (
	maxPlayersFile = 256 << 20
	maxPlayerID    = 1024 // bytes
	maxActiveDays  = 366

	// Money is counted in millionths, in whole numbers, so that adding it up is exact.
	moneyDecimals = 6
	moneyDigits   = 12
)

// Player is one line of the studio's file.
type Player struct {
	ID                      string
	Date                    time.Time // group_date, a UTC day
	DaysBefore, DaysAfter   int64
	SpendBefore, SpendAfter int64 // millionths
}

var (
	money = regexp.MustCompile(`^(-?)([0-9]{1,12})(?:\.([0-9]{1,6}))?$`)
	// shortened is how a spreadsheet writes a long number.
	shortened = regexp.MustCompile(`^[0-9]([.,][0-9]+)?E\+[0-9]+$`)
)

// ReadPlayers reads the studio's file. Each group_date must be from first to last. An error names the line
// and the kind of problem, never the text.
func ReadPlayers(r io.Reader, first, last time.Time) ([]Player, error) {
	in := &io.LimitedReader{R: r, N: maxPlayersFile + 1}
	b := bufio.NewReader(in)
	if bom, _ := b.Peek(3); string(bom) == "\ufeff" {
		_, _ = b.Discard(3)
	}
	c := csv.NewReader(b)
	c.FieldsPerRecord = -1 // counted below
	c.ReuseRecord = true
	head, err := c.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("the file is empty")
	}
	if err != nil || strings.Join(head, ",") != Columns {
		return nil, errors.New("line 1: the header must be " + Columns + ", with commas and in UTF-8")
	}
	var out []Player
	lines := map[string]int{}
	for {
		row, err := c.Read()
		if in.N <= 0 {
			return nil, fmt.Errorf("the file is larger than %d MiB. Take a random part of the players", maxPlayersFile>>20)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, unreadable(err)
		}
		line, _ := c.FieldPos(0)
		p, problem := parsePlayer(row, first, last)
		if problem != "" {
			return nil, fmt.Errorf("line %d: %s", line, problem)
		}
		if before, twice := lines[p.ID]; twice {
			return nil, fmt.Errorf("line %d: the player is already in line %d", line, before)
		}
		if len(out) == maxPlayers {
			return nil, fmt.Errorf("line %d: more than %d players. Take a random part of them", line, maxPlayers)
		}
		lines[p.ID] = line
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("the file has a header and no players")
	}
	return out, nil
}

// unreadable says what the csv package found, in fixed words.
func unreadable(err error) error {
	var at *csv.ParseError
	if !errors.As(err, &at) {
		return errors.New("the file cannot be read to its end")
	}
	return fmt.Errorf("line %d: a quote is in the wrong place or is never closed", at.StartLine)
}

// parsePlayer returns what is wrong, without the value.
func parsePlayer(row []string, first, last time.Time) (p Player, problem string) {
	if len(row) != 6 {
		return p, fmt.Sprintf("it has %d fields and needs 6", len(row))
	}
	switch id := row[0]; {
	case id == "":
		return p, "player is empty"
	case len(id) > maxPlayerID:
		return p, fmt.Sprintf("player is longer than %d bytes", maxPlayerID)
	case !utf8.ValidString(id):
		return p, "player is not UTF-8"
	case strings.ContainsFunc(id, unicode.IsControl):
		return p, "player has a control character"
	case strings.TrimSpace(id) != id:
		return p, "player begins or ends with a space"
	case id[0] == '=':
		return p, "player is a formula of a spreadsheet. Export the ids as text"
	case shortened.MatchString(id):
		return p, "player is a number that a spreadsheet has shortened. Export the ids as text"
	}
	p.ID = strings.Clone(row[0]) // the record is used again, and shares memory with the other fields
	var err error
	if p.Date, err = time.Parse(time.DateOnly, row[1]); err != nil {
		return p, "group_date must be a day such as 2027-01-31"
	}
	if p.Date.Before(first) || p.Date.After(last) {
		return p, "group_date is not in the range of the agents file, " + first.Format(time.DateOnly) + " to " + last.Format(time.DateOnly)
	}
	for _, f := range []struct {
		name, text string
		to         *int64
	}{{"active_days_before", row[2], &p.DaysBefore}, {"active_days_after", row[3], &p.DaysAfter}} {
		n, err := strconv.ParseUint(f.text, 10, 32)
		if err != nil || n > maxActiveDays {
			return p, fmt.Sprintf("%s must be a whole number from 0 to %d", f.name, maxActiveDays)
		}
		*f.to = int64(n) //nolint:gosec // at most maxActiveDays
	}
	for _, f := range []struct {
		name, text string
		to         *int64
	}{{"spend_before", row[4], &p.SpendBefore}, {"spend_after", row[5], &p.SpendAfter}} {
		n, ok := parseMoney(f.text)
		if !ok {
			return p, fmt.Sprintf("%s must be a number such as 12.50, with at most %d digits before the point and %d after it", f.name, moneyDigits, moneyDecimals)
		}
		*f.to = n
	}
	return p, ""
}

// parseMoney returns millionths. An amount below zero is a refund.
func parseMoney(s string) (int64, bool) {
	m := money.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1]+m[2]+m[3]+strings.Repeat("0", moneyDecimals-len(m[3])), 10, 64)
	return n, err == nil
}
