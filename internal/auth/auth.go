// Package auth holds the OAuth state of the gateway: registered clients,
// authorization codes, grants and tokens. See docs/DECISIONS.md, Auth (M3).
//
// Tokens are opaque and only their SHA-256 is stored, so a leaked database does
// not leak usable tokens and revoking a grant takes effect on the next lookup.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// Token lifetimes and limits.
const (
	CodeTTL    = 60 * time.Second
	TicketTTL  = 5 * time.Minute
	AccessTTL  = 15 * time.Minute
	RefreshTTL = 30 * 24 * time.Hour

	// DefaultClientGrace is how long a new client counts as live without a grant. It covers the
	// time between registration and the player's consent. See docs/DECISIONS.md, "A shared
	// client cap from live clients".
	DefaultClientGrace = 24 * time.Hour
	// RevokedRetention is how long Prune keeps a revoked grant before deleting it.
	RevokedRetention = 30 * 24 * time.Hour
)

// Scope is what a grant allows. It is core.Scope, shared with the gateway pipeline.
type Scope = core.Scope

// The two scopes.
const (
	ScopeCoach    = core.ScopeCoach
	ScopeOperator = core.ScopeOperator
)

// Client is a registered OAuth client. All clients are public (no secret).
type Client struct {
	ID           string
	Name         string
	RedirectURIs []string
	CreatedAt    time.Time
}

// Grant is a player's consent for one client to use one resource at one scope.
type Grant struct {
	ID        string
	Tenant    string
	Player    string
	ClientID  string
	Resource  string // audience: the MCP URL of the game
	Scope     Scope
	CreatedAt time.Time
}

// GrantQuery selects a page of a tenant's active grants.
type GrantQuery struct {
	Player string // empty: every player
	// BeforeTime and BeforeID are the cursor: only grants that sort after this one, newest first.
	// A zero BeforeTime starts at the newest.
	BeforeTime time.Time
	BeforeID   string
	Limit      int // must be positive
}

// OIDCLink is the identity provider account that consented to a grant through OIDC sign-in. A
// back-channel logout token names the account by these values, not by the player id.
type OIDCLink struct {
	Issuer  string // iss of the ID token
	Subject string // sub of the ID token, never empty
	Session string // sid of the ID token, empty when the provider sent none
}

// Code is a pending authorization code. Hash is the SHA-256 of the code handed to the client.
type Code struct {
	Hash        string
	ClientID    string
	RedirectURI string
	Challenge   string // PKCE S256 challenge
	Resource    string
	Scope       Scope
	Tenant      string
	Player      string
	// GrantID is the grant the code gives tokens for. v0.5.1 and earlier leave it empty; such a code
	// belongs to the active grant of its tenant, player, client and resource.
	GrantID string
	Expires time.Time
}

// Errors returned by stores.
var (
	// ErrNotFound covers unknown, expired, used, revoked and not-yours. One error on purpose.
	ErrNotFound = errors.New("not found")
	// ErrReuse means a rotated refresh token was presented again. The grant is revoked.
	ErrReuse = errors.New("refresh token reuse detected, grant revoked")
	// ErrClientCap means RegisterClientCapped found the cap of live clients reached. Nothing was stored.
	ErrClientCap = errors.New("client cap reached")
	// ErrNoIdentity means RevokeOIDC was given neither a subject nor a session.
	ErrNoIdentity = errors.New("a subject or a session is required")
)

// Store keeps OAuth state. Every method must be safe for concurrent use.
type Store interface {
	// PutTicket stores a link ticket (hashed) that proves a logged-in player to the consent page.
	PutTicket(ctx context.Context, hash, tenant, player string, expires time.Time) error
	// TakeTicket redeems a ticket exactly once. Unknown, used and expired are ErrNotFound.
	TakeTicket(ctx context.Context, hash string) (tenant, player string, err error)

	RegisterClient(ctx context.Context, c Client) error
	// RegisterClientCapped stores c only if fewer than limit clients are live, else it returns
	// ErrClientCap and stores nothing. The count and the insert are atomic, also across
	// processes that share the store, so concurrent callers never overshoot. limit <= 0 means
	// no cap.
	RegisterClientCapped(ctx context.Context, c Client, limit int) error
	// CountLiveClients counts live clients: those with at least one active (not revoked) grant,
	// and those registered less than the store's client grace period ago.
	CountLiveClients(ctx context.Context) (int, error)
	// Client returns ErrNotFound for an unknown id.
	Client(ctx context.Context, id string) (Client, error)

	PutCode(ctx context.Context, c Code) error
	// TakeCode returns the code and marks it used. GrantID is always set and Scope is the present
	// scope of that grant. A second take, an unknown hash, an expired code and a code whose grant
	// is not active any more are all ErrNotFound. Exactly one concurrent caller wins.
	TakeCode(ctx context.Context, hash string) (Code, error)

	// UpsertGrant returns the active grant for (tenant, player, client, resource),
	// creating it if needed. An existing one keeps its ID and takes the new scope.
	UpsertGrant(ctx context.Context, g Grant) (Grant, error)
	// Grants lists the player's active grants, oldest first.
	Grants(ctx context.Context, tenant, player string) ([]Grant, error)
	// AllGrants lists active grants of every player, newest first, at most q.Limit of them.
	AllGrants(ctx context.Context, tenant string, q GrantQuery) ([]Grant, error)
	// RevokeGrant revokes one of the player's grants and every token of it.
	// Another player's grant, an unknown id and an already revoked grant are ErrNotFound.
	RevokeGrant(ctx context.Context, tenant, player, grantID string) error

	// LinkOIDC records that the active grant grantID was consented through OIDC sign-in by the
	// identity provider account l, replacing an earlier link of that grant. An unknown or revoked
	// grant is ErrNotFound. The link goes when the grant is deleted.
	LinkOIDC(ctx context.Context, grantID string, l OIDCLink) error
	// RevokeOIDC revokes, atomically, the tenant's active grants linked to issuer and: when
	// subject is not empty, that subject (every session); otherwise that session. It returns the
	// grants it revoked. Grants with no link (link code consents) are never touched. Both
	// subject and session empty is ErrNoIdentity.
	RevokeOIDC(ctx context.Context, tenant, issuer, subject, session string) ([]Grant, error)

	PutAccess(ctx context.Context, hash, grantID string, expires time.Time) error
	// Access returns the grant behind an access token. Unknown, expired and revoked are ErrNotFound.
	Access(ctx context.Context, hash string) (Grant, error)
	PutRefresh(ctx context.Context, hash, grantID string, expires time.Time) error
	// RotateRefresh retires oldHash and stores newHash for the same grant. Unknown, expired
	// or revoked is ErrNotFound. A token that was already rotated is ErrReuse and revokes the
	// grant, which is returned with the error. Exactly one concurrent caller can rotate a token.
	RotateRefresh(ctx context.Context, oldHash, newHash string, newExpires time.Time) (Grant, error)

	// Prune deletes expired tickets, codes and tokens, grants revoked more than RevokedRetention
	// ago with their tokens, and clients that are not live (older than the grace period, no
	// active grant) with their codes. Rotated refresh tokens stay until they expire, so reuse is
	// still detected. It returns the number of rows deleted. Callers run it periodically.
	Prune(ctx context.Context) (int64, error)
}

// NewToken returns a random token and its storage hash.
func NewToken() (plain, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, HashToken(plain)
}

// HashToken is the form in which tokens and codes are stored.
func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// NewID returns a random identifier for clients and grants.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
