package connectip

import (
	"context"
	"crypto/sha256"
	"sync"
)

type sessionLease struct {
	managed bool
	cancel  context.CancelFunc
	done    chan struct{}
}

type deviceSessions struct {
	active  *sessionLease
	pending *sessionLease
}

type sessionRegistry struct {
	mu      sync.Mutex
	devices map[[sha256.Size]byte]deviceSessions
}

// reserve permits one handshake per certificate and leaves the current relay in place.
func (r *sessionRegistry) reserve(id [sha256.Size]byte, lease *sessionLease, replace bool) (*sessionLease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.devices[id]
	if sessions.pending != nil || (sessions.active != nil && !replace) {
		return nil, false
	}
	if r.devices == nil {
		r.devices = make(map[[sha256.Size]byte]deviceSessions)
	}
	sessions.pending = lease
	r.devices[id] = sessions
	return sessions.active, true
}

func (r *sessionRegistry) promote(ctx context.Context, id [sha256.Size]byte, lease *sessionLease) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.devices[id]
	if ctx.Err() != nil || sessions.active != nil || sessions.pending != lease {
		return false
	}
	r.devices[id] = deviceSessions{active: lease}
	return true
}

func (r *sessionRegistry) release(id [sha256.Size]byte, lease *sessionLease) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.devices[id]
	if sessions.active == lease {
		sessions.active = nil
	}
	if sessions.pending == lease {
		sessions.pending = nil
	}
	if sessions.active == nil && sessions.pending == nil {
		delete(r.devices, id)
	} else {
		r.devices[id] = sessions
	}
	close(lease.done)
}

func (r *sessionRegistry) managed() map[*sessionLease][sha256.Size]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	var managed map[*sessionLease][sha256.Size]byte
	for id, sessions := range r.devices {
		for _, lease := range []*sessionLease{sessions.active, sessions.pending} {
			if lease != nil && lease.managed {
				if managed == nil {
					managed = make(map[*sessionLease][sha256.Size]byte)
				}
				managed[lease] = id
			}
		}
	}
	return managed
}
