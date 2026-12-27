package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"

	"pigeon/internal/protocol"
)

// tokenClaims are the authority fields bound to an in-memory capability
// token. The plaintext token is never stored, logged, or persisted.
type tokenClaims struct {
	PrincipalID string
	ActorID     string
	MissionID   string
	RunID       string
	SessionID   string
	Slot        string
	Generation  int64
	Epoch       int64
	ExpiresAt   time.Time
	Tools       []string
}

func (c tokenClaims) allows(tool string) bool {
	for _, t := range c.Tools {
		if t == tool {
			return true
		}
	}
	return false
}

type tokenEntry struct {
	claims  tokenClaims
	revoked bool
}

// tokenRegistry is process-local and deliberately not durable. A restart
// therefore invalidates every previously issued capability token.
type tokenRegistry struct {
	mu      sync.Mutex
	entries map[[32]byte]tokenEntry
}

func newTokenRegistry() *tokenRegistry {
	return &tokenRegistry{entries: make(map[[32]byte]tokenEntry)}
}

func (r *tokenRegistry) issue(c tokenClaims) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	hash := sha256.Sum256([]byte(token))
	r.mu.Lock()
	r.entries[hash] = tokenEntry{claims: c}
	r.mu.Unlock()
	return token, nil
}

func (r *tokenRegistry) lookup(token string, now time.Time) (tokenClaims, *protocol.Error) {
	if token == "" {
		return tokenClaims{}, protocol.E(protocol.CodeUnauthenticated, "missing capability token")
	}
	hash := sha256.Sum256([]byte(token))
	r.mu.Lock()
	entry, ok := r.entries[hash]
	r.mu.Unlock()
	if !ok {
		return tokenClaims{}, protocol.E(protocol.CodeUnauthenticated, "unknown capability token")
	}
	if entry.revoked {
		return tokenClaims{}, protocol.E(protocol.CodeStaleEpoch, "capability token was revoked")
	}
	if !now.Before(entry.claims.ExpiresAt) {
		return tokenClaims{}, protocol.E(protocol.CodeTokenExpired, "capability token expired")
	}
	return entry.claims, nil
}

// revokeAll invalidates every token while retaining only its in-memory hash.
func (r *tokenRegistry) revokeAll() {
	r.mu.Lock()
	for h, e := range r.entries {
		e.revoked = true
		r.entries[h] = e
	}
	r.mu.Unlock()
}

// RevokeMission invalidates every in-memory capability token bound to one
// mission. The hashes stay in memory so a revoked token is distinguishable
// from an unknown one and can never be re-issued by an old reference.
func (r *tokenRegistry) RevokeMission(missionID string) {
	if missionID == "" {
		return
	}
	r.mu.Lock()
	for h, e := range r.entries {
		if e.claims.MissionID == missionID {
			e.revoked = true
			r.entries[h] = e
		}
	}
	r.mu.Unlock()
}

func (r *tokenRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}
