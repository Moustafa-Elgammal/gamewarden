package portal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// Kinds of a Sealed.
const (
	SealedGame       = "game"
	SealedCredential = "credential"
)

// Sealed is one encrypted value in the store.
type Sealed struct {
	Kind  string // SealedGame or SealedCredential
	ID    string // game id or staff id
	Name  string // what it is sealed under: the game id, or SecretName of the subject
	Value []byte
}

// String names the item for a person, without the value.
func (s Sealed) String() string {
	if s.Kind == SealedCredential {
		return "staff " + s.ID
	}
	return s.Kind + " " + s.ID
}

// SecretName is what the authenticator secret of a local account is sealed under.
func SecretName(subject string) string { return sealSecret + subject }

// ErrUnreadable means that Reseal changed nothing, because the report lists values that no key opens and
// their number was not accepted.
var ErrUnreadable = errors.New("portal: some values open with neither secret, so nothing was changed")

// resealPasses is how often Reseal looks for what is left.
const resealPasses = 5

// ResealReport is what Reseal did.
type ResealReport struct {
	Set     bool   // the first key is now the only one that may write
	Before  string // the key that could write until then, "" for any
	Changed int    // encrypted again now
	Current int    // carry the key that writes, after the last look
	Retry   int    // changed by somebody else at the same moment, and still left after the last look
	// Unreadable lists the values that no key opens, like "game city" and "staff 1a2b".
	Unreadable []string
}

// Unreadable lists the stored values that no key of v opens, and counts all values.
func Unreadable(ctx context.Context, s Store, v *Vault) (list []string, stored int, err error) {
	all, err := s.ListSealed(ctx)
	for _, one := range all {
		if v.State(one.Name, one.Value) == SealUnreadable {
			list = append(list, one.String())
		}
	}
	return list, len(all), err
}

// Reseal makes v's first key the only one that may write, and encrypts every stored value with it.
// Each value is replaced in one step and only if nobody changed it meanwhile, so it can stop anywhere
// and run again. Unreadable values at the start stop it before anything changes, unless accept is exactly
// their number. Accepted ones stay as they are, so a secret that is found again still opens them.
func Reseal(ctx context.Context, s Store, v *Vault, accept int) (ResealReport, error) {
	var r ResealReport
	var err error
	if r.Unreadable, _, err = Unreadable(ctx, s, v); err != nil {
		return r, err
	}
	if n := len(r.Unreadable); n > 0 && n != accept {
		return r, ErrUnreadable
	}
	if r.Before, err = s.WriteKey(ctx); err != nil {
		return r, err
	}
	if err := s.SetWriteKey(ctx, v.KeyID()); err != nil {
		return r, err
	}
	r.Set = true
	for range resealPasses {
		// Read again after SetWriteKey: a write that was under way before it is stored by now.
		all, err := s.ListSealed(ctx)
		if err != nil {
			return r, err
		}
		changed := 0
		r.Current, r.Retry, r.Unreadable = 0, 0, nil
		for _, one := range all {
			plain, state, _ := v.open(one.Name, one.Value)
			switch state {
			case SealCurrent:
				r.Current++
				continue
			case SealUnreadable:
				r.Unreadable = append(r.Unreadable, one.String())
				continue
			}
			value, err := v.Seal(one.Name, plain)
			if err != nil {
				return r, err
			}
			ok, err := s.ReplaceSealed(ctx, one, value)
			if err != nil {
				return r, err
			}
			if !ok {
				r.Retry++
				continue
			}
			changed++
			r.Changed++
			r.Current++
		}
		if changed == 0 && r.Retry == 0 {
			break
		}
	}
	return r, nil
}

// LogReseal writes a run of Reseal that changed something to the staff log.
func LogReseal(ctx context.Context, s Store, v *Vault, r ResealReport, now time.Time) error {
	detail := strconv.Itoa(r.Changed) + " values encrypted again, key " + v.KeyID()
	if r.Before != "" && r.Before != v.KeyID() {
		detail += ", before it key " + r.Before
	}
	if n := len(r.Unreadable); n > 0 {
		detail += ", " + strconv.Itoa(n) + " unreadable values left as they are"
	}
	return s.AppendLog(ctx, LogEntry{Time: now, StaffID: Operator, Login: Operator, Action: "secret.reseal", Detail: detail})
}

// CountSealed counts the stored values by state. Every state is in the answer.
func CountSealed(ctx context.Context, s Store, v *Vault) (map[SealState]int, error) {
	all, err := s.ListSealed(ctx)
	if err != nil {
		return nil, err
	}
	out := map[SealState]int{SealCurrent: 0, SealOld: 0, SealUnreadable: 0}
	for _, one := range all {
		out[v.State(one.Name, one.Value)]++
	}
	return out, nil
}

// CheckSealed is CountSealed for a running portal: it warns about what an operator has to look at.
func CheckSealed(ctx context.Context, s Store, v *Vault, log *slog.Logger) (map[SealState]int, error) {
	n, err := CountSealed(ctx, s, v)
	if err != nil {
		return nil, fmt.Errorf("count the sealed values: %w", err)
	}
	if n[SealUnreadable] > 0 {
		log.Warn("stored keys or authenticator secrets open with no secret this portal has", "unreadable", n[SealUnreadable])
	}
	key, err := s.WriteKey(ctx)
	if err != nil {
		return n, fmt.Errorf("read the write key: %w", err)
	}
	switch {
	case key == "" || key == v.KeyID():
	case v.Has(key):
		log.Warn("the secret in use is this portal's GAMEWARDEN_PORTAL_SECOND_SECRET: run --reseal, or finish the rollout", "key", v.KeyID(), "in_use", key)
	default:
		log.Warn("this portal cannot store keys or accounts: its GAMEWARDEN_PORTAL_SECRET is not the one in use. If nobody replaced it on purpose, see the runbook", "key", v.KeyID(), "in_use", key)
	}
	return n, nil
}
