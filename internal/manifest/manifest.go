// Package manifest loads and validates a studio's tool manifest.
//
// Two formats compile to the same structure: JSON (the wire format) and YAML
// (the authoring format). Both are strict: unknown fields are errors.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Manifest is the top-level document.
type Manifest struct {
	Version int         `json:"version"`
	Game    string      `json:"game,omitempty"`
	Tools   []core.Tool `json:"tools"`
	Groups  []string    `json:"groups,omitempty"`
}

var (
	nameRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
	validTypes  = map[string]bool{"string": true, "integer": true, "number": true, "boolean": true}
	validMethod = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
)

// LoadFile reads and validates a manifest file. A .yaml or .yml extension selects
// the YAML format, anything else is read as JSON.
func LoadFile(path string) (*Manifest, error) {
	f, err := os.Open(path) //nolint:gosec // path comes from the operator's own CLI flag
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if IsYAML(path) {
		return ParseYAML(f)
	}
	return Parse(f)
}

// IsYAML reports whether a file of this name is read as YAML.
func IsYAML(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yaml" || ext == ".yml"
}

// maxManifest bounds what ParseYAML will read.
const maxManifest = 4 << 20

// ParseYAML decodes and validates a YAML manifest. Unknown fields and duplicate
// keys are rejected so typos fail loudly, the same as for JSON.
func ParseYAML(r io.Reader) (*Manifest, error) { return checked(readNewYAML(r)) }

// readNewYAML refuses what would be read as something else.
func readNewYAML(r io.Reader) (*Manifest, error) {
	m, wrong, err := readYAML(r)
	if err == nil {
		err = wrong.err()
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

// readYAML also returns what it read as something else than what is written.
func readYAML(r io.Reader) (*Manifest, found, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxManifest+1))
	if err != nil {
		return nil, found{}, fmt.Errorf("manifest: read: %w", err)
	}
	if len(data) > maxManifest {
		return nil, found{}, errors.New("manifest: file too large")
	}
	var m Manifest
	wrong, err := decodeYAML(data, &m)
	if err != nil {
		return nil, found{}, err
	}
	return &m, wrong, nil
}

// Parse decodes and validates a manifest. Unknown fields are rejected so typos fail loudly.
func Parse(r io.Reader) (*Manifest, error) { return checked(readJSON(r)) }

func checked(m *Manifest, err error) (*Manifest, error) {
	if err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// ParseInUse reads a manifest that may have been accepted by an earlier version, such as the active one or
// the file a gateway starts with. A new version must not stop a gateway that ran, so breaking only a rule
// that came later is not an error. The caller logs what it breaks. The gateway keeps such a tool
// safe on every call. Anything new goes through Parse or ParseYAML.
func ParseInUse(r io.Reader, yaml bool) (m *Manifest, breaks []string, err error) {
	var wrong found
	if yaml {
		m, wrong, err = readYAML(r)
	} else {
		m, err = readJSON(r)
	}
	m, breaks, err = forgiving(m, err)
	return m, append(wrong.list(), breaks...), err
}

// ParseDraft reads a draft, which may start as a copy of a manifest in use, so it forgives what ParseInUse does.
// But somebody typed it just now, so what would be read as something else is an error.
func ParseDraft(r io.Reader, yaml bool) (m *Manifest, breaks []string, err error) {
	if yaml {
		return forgiving(readNewYAML(r))
	}
	return forgiving(readJSON(r))
}

func forgiving(m *Manifest, err error) (*Manifest, []string, error) {
	if err != nil {
		return nil, nil, err
	}
	problems, later := m.problems()
	if err := problems.err(); err != nil {
		return nil, nil, err
	}
	return m, later.list(), nil
}

func readJSON(r io.Reader) (*Manifest, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("manifest: decode: %w", err)
	}
	if dec.More() {
		return nil, errors.New("manifest: trailing data after document")
	}
	return &m, nil
}

// maxProblems bounds an error text. A person fixes them step by step, and a broken file of 1 MiB would
// otherwise give one of 100 MiB. Names in it are cut for the same reason.
const maxProblems = 50

// Validate checks every rule and reports the problems at once.
func (m *Manifest) Validate() error {
	problems, later := m.problems()
	return found{append(problems.texts, later.texts...), problems.n + later.n}.err()
}

// found is a list of problems, with the text of the first maxProblems of them.
type found struct {
	texts []string
	n     int
}

func (f *found) add(format string, a ...any) {
	if f.n++; f.n <= maxProblems {
		f.texts = append(f.texts, fmt.Sprintf(format, a...))
	}
}

// list has the first problems and the number of the others.
func (f found) list() []string {
	if f.n <= maxProblems {
		return f.texts
	}
	return append(f.texts[:maxProblems:maxProblems], fmt.Sprintf("and %d more", f.n-maxProblems))
}

func (f found) err() error {
	if f.n == 0 {
		return nil
	}
	return fmt.Errorf("manifest invalid:\n  - %s", strings.Join(f.list(), "\n  - "))
}

// problems checks every rule. later has what breaks a rule that came after 0.5.1.
func (m *Manifest) problems() (problems, later found) {
	add, addLater := problems.add, later.add

	if m.Version != 1 {
		add("version must be 1, got %d", m.Version)
	}
	if len(m.Tools) == 0 {
		add("at least one tool is required")
	}
	seen := map[string]bool{}
	for i, t := range m.Tools {
		where := fmt.Sprintf("tools[%d] (%.80q)", i, t.Name)
		if !nameRe.MatchString(t.Name) {
			add("%s: name must match %s", where, nameRe)
		}
		if seen[t.Name] {
			add("%s: duplicate tool name", where)
		}
		seen[t.Name] = true
		if strings.TrimSpace(t.Description) == "" {
			add("%s: description is required (the agent reads it)", where)
		}
		if !t.Tier.Valid() {
			add("%s: unknown tier %.80q", where, t.Tier)
		}
		switch t.Backend {
		case "", core.BackendHTTP:
			if !validMethod[t.HTTP.Method] {
				add("%s: http.method must be one of GET, POST, PUT, PATCH, DELETE", where)
			}
			if !strings.HasPrefix(t.HTTP.URL, "/") {
				add("%s: http.url must be a path starting with /", where)
			}
			if strings.ContainsAny(t.HTTP.URL, "?#") {
				addLater("%s: http.url must not contain ? or #. Params that are not in the path become the query of a GET or DELETE", where)
			}
			for _, ph := range placeholder.FindAllStringSubmatch(t.HTTP.URL, -1) {
				if _, ok := t.Params[ph[1]]; !ok {
					add("%s: url placeholder {%.80s} has no matching param", where, ph[1])
				}
			}
		case core.BackendRelay:
			if t.HTTP.Method != "" || t.HTTP.URL != "" {
				add("%s: relay tools take no http binding", where)
			}
		default:
			add("%s: backend must be %q or %q", where, core.BackendHTTP, core.BackendRelay)
		}
		if t.Confirm && t.Tier == core.TierRead {
			add("%s: read tools cannot require confirmation", where)
		}
		if t.Tier == core.TierRead && max(t.Caps.PerDayAmount, int64(t.Caps.PerDayCalls), t.Caps.GamePerDayAmount, int64(t.Caps.GamePerDayCalls)) > 0 {
			add("%s: read tools take no daily caps", where)
		}
		if t.Caps.PerDayAmount > 0 {
			p, ok := t.Params[t.Caps.AmountParam]
			if !ok || p.Type != "integer" {
				add("%s: caps.per_day_amount needs caps.amount_param naming an integer param", where)
			} else if p.Optional || p.Min == nil || *p.Min < 0 {
				addLater("%s: param %.80q is counted by caps.per_day_amount, so it needs min of 0 or more and must not be optional", where, t.Caps.AmountParam)
			}
		}
		if min(t.Caps.PerDayAmount, int64(t.Caps.PerDayCalls), int64(t.Caps.CooldownSeconds), t.Caps.GamePerDayAmount, int64(t.Caps.GamePerDayCalls)) < 0 {
			add("%s: caps must not be negative", where)
		}
		if max(t.Caps.PerDayAmount, int64(t.Caps.PerDayCalls)) > core.MaxLimit {
			addLater("%s: caps must not be larger than %d", where, int64(core.MaxLimit))
		}
		if t.Caps.CooldownSeconds > core.MaxCooldownSeconds {
			addLater("%s: caps.cooldown_seconds must not be above %d, which is 10 years", where, core.MaxCooldownSeconds)
		}
		switch {
		case t.Tier == core.TierRead:
		case t.Backend == core.BackendRelay && t.Caps.ForGame():
			add("%s: relay tools take no limits for the whole game: the player's own client says what happened", where)
		default:
			for _, p := range gameCapProblems(t.Caps) {
				add("%s: %s", where, p)
			}
		}
		for _, p := range economyProblems(t) {
			add("%s: %s", where, p)
		}
		names := make([]string, 0, len(t.Params))
		for n := range t.Params {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			p := t.Params[n]
			if !validTypes[p.Type] {
				add("%s: param %.80q has unknown type %.80q", where, n, p.Type)
			}
			if len(p.Enum) > 0 && p.Type != "string" {
				add("%s: param %.80q: enum only applies to strings", where, n)
			}
			if (p.Min != nil || p.Max != nil) && p.Type != "integer" && p.Type != "number" {
				add("%s: param %.80q: min/max only apply to numbers", where, n)
			}
			if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
				add("%s: param %.80q: min is greater than max", where, n)
			}
		}
	}
	m.variantProblems(add)
	return problems, later
}

// Marshal renders the manifest as indented JSON (used by tooling and tests).
func (m *Manifest) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
