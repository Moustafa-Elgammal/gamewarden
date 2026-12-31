package portal

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
)

// MinSecret is the shortest portal secret accepted, in bytes.
const MinSecret = 32

// A sealed value is sealTag, the id of its key, a nonce and the ciphertext. What was stored before key
// ids existed is only a nonce and the ciphertext. That old form still opens.
const (
	sealTag   = "gwv\x01"
	keyIDSize = 8
	headSize  = len(sealTag) + keyIDSize
)

type vaultKey struct {
	id   []byte
	aead cipher.AEAD
}

// Vault encrypts the games' admin keys and the authenticator secrets for the database (AES-256-GCM).
// The first key writes, unless SealFor is told to use another. Every key reads.
type Vault struct{ keys []vaultKey }

// NewVault derives a key from secret, and one from each second secret that is not empty. Those only
// read. Each secret must be at least MinSecret random bytes, and all must differ.
func NewVault(secret []byte, second ...[]byte) (*Vault, error) {
	v := &Vault{}
	for i, s := range append([][]byte{secret}, second...) {
		if i > 0 && len(s) == 0 {
			continue
		}
		if len(s) < MinSecret {
			return nil, errors.New("portal: the encryption secret must be at least 32 bytes")
		}
		k := sha256.Sum256(append([]byte("gamewarden-portal-vault\x00"), s...))
		b, err := aes.NewCipher(k[:])
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(b)
		if err != nil {
			return nil, err
		}
		id := sha256.Sum256(append([]byte("gamewarden-portal-key-id\x00"), k[:]...))
		for _, other := range v.keys {
			if bytes.Equal(other.id, id[:keyIDSize]) {
				return nil, errors.New("portal: the second encryption secret must differ from the first")
			}
		}
		v.keys = append(v.keys, vaultKey{id: id[:keyIDSize], aead: aead})
	}
	return v, nil
}

// KeyID names the key that writes, in hex. The key cannot be found from it.
func (v *Vault) KeyID() string { return hex.EncodeToString(v.keys[0].id) }

// Seal encrypts plain under a name, for example a game's id. The name is authenticated, so a sealed key
// copied to another game's row does not open.
func (v *Vault) Seal(name string, plain []byte) ([]byte, error) {
	return v.keys[0].seal(name, plain)
}

// Has tells whether one of the keys has this id.
func (v *Vault) Has(keyID string) bool {
	return slices.ContainsFunc(v.keys, func(k vaultKey) bool { return hex.EncodeToString(k.id) == keyID })
}

// SealFor is Seal with the key of that id. Without such a key it is Seal, and the store then refuses the value.
func (v *Vault) SealFor(keyID, name string, plain []byte) ([]byte, error) {
	for _, k := range v.keys {
		if hex.EncodeToString(k.id) == keyID {
			return k.seal(name, plain)
		}
	}
	return v.Seal(name, plain)
}

func (k vaultKey) seal(name string, plain []byte) ([]byte, error) {
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	head := append([]byte(sealTag), k.id...)
	return k.aead.Seal(append(bytes.Clone(head), nonce...), nonce, plain, append(head, name...)), nil
}

// Open decrypts what Seal returned for the same name, with any of the keys.
func (v *Vault) Open(name string, sealed []byte) ([]byte, error) {
	plain, _, err := v.open(name, sealed)
	return plain, err
}

func (v *Vault) open(name string, sealed []byte) (plain []byte, state SealState, err error) {
	if SealedKeyID(sealed) != "" {
		head, rest := sealed[:headSize], sealed[headSize:]
		for i, k := range v.keys {
			if n := k.aead.NonceSize(); bytes.Equal(head[len(sealTag):], k.id) && len(rest) >= n {
				if plain, err := k.aead.Open(nil, rest[:n], rest[n:], append(bytes.Clone(head), name...)); err == nil {
					if i == 0 {
						return plain, SealCurrent, nil
					}
					return plain, SealOld, nil
				}
			}
		}
	}
	// The old form is a random nonce first, which can look like sealTag by chance. So it is tried always.
	for _, k := range v.keys {
		if n := k.aead.NonceSize(); len(sealed) >= n {
			if plain, err := k.aead.Open(nil, sealed[:n], sealed[n:], []byte(name)); err == nil {
				return plain, SealOld, nil
			}
		}
	}
	return nil, SealUnreadable, errors.New("portal: cannot open the sealed value (is it damaged, or was the encryption secret changed?)")
}

// SealState says how a stored value relates to a vault.
type SealState string

// States of a sealed value.
const (
	SealCurrent    SealState = "current"    // it has a key id, and opens with the key that writes
	SealOld        SealState = "old"        // it opens, but with a second key or without a key id
	SealUnreadable SealState = "unreadable" // no key opens it
)

// State opens a value to find out its state.
func (v *Vault) State(name string, sealed []byte) SealState {
	_, state, _ := v.open(name, sealed)
	return state
}

// SealedKeyID returns the key id in a stored value, or "" for the old form.
func SealedKeyID(sealed []byte) string {
	if len(sealed) < headSize || !bytes.HasPrefix(sealed, []byte(sealTag)) {
		return ""
	}
	return hex.EncodeToString(sealed[len(sealTag):headSize])
}

// NewToken returns 32 random bytes as hex, for sessions and invites. Stores see only its Hash.
func NewToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}

// Hash is the form in which a token is stored.
func Hash(token string) string {
	s := sha256.Sum256([]byte(token))
	return hex.EncodeToString(s[:])
}
