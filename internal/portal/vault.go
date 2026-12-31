package portal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// MinSecret is the shortest portal secret accepted, in bytes.
const MinSecret = 32

// Vault encrypts the games' admin keys for the database (AES-256-GCM).
type Vault struct{ aead cipher.AEAD }

// NewVault derives the key from secret, which must be at least MinSecret random bytes.
func NewVault(secret []byte) (*Vault, error) {
	if len(secret) < MinSecret {
		return nil, errors.New("portal: the encryption secret must be at least 32 bytes")
	}
	k := sha256.Sum256(append([]byte("gamewarden-portal-vault\x00"), secret...))
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

// Seal encrypts plain for one game. The game id is authenticated, so a sealed key copied to
// another game's row does not open.
func (v *Vault) Seal(game string, plain []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, plain, []byte(game)), nil
}

// Open decrypts what Seal returned for the same game.
func (v *Vault) Open(game string, sealed []byte) ([]byte, error) {
	n := v.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("portal: sealed key is damaged")
	}
	plain, err := v.aead.Open(nil, sealed[:n], sealed[n:], []byte(game))
	if err != nil {
		return nil, errors.New("portal: cannot open the sealed key (was the encryption secret changed?)")
	}
	return plain, nil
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
