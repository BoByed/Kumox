package bootstrap

import (
	"crypto/subtle"
	"sort"
	"sync"
	"time"

	"kumox/internal/model"
)

// Registry manages short-lived, single-use pending node bootstrap authorizations.
type Registry struct {
	mu           sync.Mutex
	sharedSecret string
	pendingTTL   time.Duration
	pending      map[string]model.PendingBootstrap
	now          func() time.Time
}

// NewRegistry creates a new Registry with the given shared secret and pending TTL.
func NewRegistry(sharedSecret string, pendingTTL time.Duration) *Registry {
	return &Registry{
		sharedSecret: sharedSecret,
		pendingTTL:   pendingTTL,
		pending:      make(map[string]model.PendingBootstrap),
		now:          time.Now,
	}
}

// VerifySecret validates the X-Bootstrap-Secret header using constant-time comparison.
func (r *Registry) VerifySecret(secret string) bool {
	if r.sharedSecret == "" || secret == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.sharedSecret), []byte(secret)) == 1
}

// RegisterPending authorizes a newly cloned LXC hostname to request one join token.
func (r *Registry) RegisterPending(hostname string, vmid int, host string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneExpiredLocked(now)
	r.pending[hostname] = model.PendingBootstrap{
		Hostname:  hostname,
		VMID:      vmid,
		Host:      host,
		CreatedAt: now,
		ExpiresAt: now.Add(r.pendingTTL),
	}
}

// ConsumePending validates and atomically consumes a pending bootstrap entry (one-time use).
func (r *Registry) ConsumePending(hostname string) (model.PendingBootstrap, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneExpiredLocked(now)

	entry, ok := r.pending[hostname]
	if !ok {
		return model.PendingBootstrap{}, false
	}
	delete(r.pending, hostname)
	if now.After(entry.ExpiresAt) {
		return model.PendingBootstrap{}, false
	}
	return entry, true
}

// RemovePending deletes a pending entry (used during rollback if provisioning fails).
func (r *Registry) RemovePending(hostname string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, hostname)
}

// ListPending returns all unexpired pending bootstrap entries sorted by creation time.
func (r *Registry) ListPending() []model.PendingBootstrap {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneExpiredLocked(now)

	out := make([]model.PendingBootstrap, 0, len(r.pending))
	for _, entry := range r.pending {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

func (r *Registry) pruneExpiredLocked(now time.Time) {
	for k, v := range r.pending {
		if now.After(v.ExpiresAt) {
			delete(r.pending, k)
		}
	}
}
