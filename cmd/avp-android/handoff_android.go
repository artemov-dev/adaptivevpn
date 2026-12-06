package main

/*
#include "bridge_android.h"
*/
import "C"

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/reconnect"
	"adaptivevpn/internal/transport/connectip"
	"github.com/quic-go/quic-go"
)

const (
	pathCheckInterval = 2 * time.Second
	pathCheckBudget   = time.Second
	pathRetryDelay    = 5 * time.Second
	maxPathTransports = 4
)

type mobileConnection struct {
	callbacks *C.struct_avp_callbacks
	networks  *networkFeed
	profile   config.Client
	failed    map[uint64]time.Time
	preferred uint64
	active    uint64
	replace   bool
	cellular  bool
}

func (m *mobileConnection) holdCellular(needed bool) {
	if m.cellular != needed {
		m.cellular = needed
		flag := C.int(0)
		if needed {
			flag = 1
		}
		C.avp_request_cellular(m.callbacks, flag)
	}
}

func (m *mobileConnection) markFailed(ctx context.Context, handle uint64) error {
	return reconnect.BackOffMobilePath(ctx, m.failed, handle, time.Now().Add(pathRetryDelay))
}

func (m *mobileConnection) choose(paths []reconnect.MobilePath, current reconnect.MobilePath, healthy bool) (reconnect.MobilePath, time.Time) {
	for handle := range m.failed {
		if findNetwork(paths, handle).Handle == 0 {
			delete(m.failed, handle)
		}
	}
	return reconnect.ChooseMobilePath(paths, current, healthy, m.failed, time.Now())
}

func (m *mobileConnection) awaitPath(ctx context.Context) (reconnect.MobilePath, error) {
	for {
		if ctx.Err() != nil {
			return reconnect.MobilePath{}, ctx.Err()
		}
		paths, changed, err := m.networks.snapshot()
		if err != nil {
			return reconnect.MobilePath{}, err
		}
		if preferred := findNetwork(paths, m.preferred); preferred.Handle != 0 {
			m.preferred = 0
			return preferred, nil
		}
		m.preferred = 0
		path, next := m.choose(paths, reconnect.MobilePath{}, false)
		if path.Handle != 0 {
			return path, nil
		}
		m.holdCellular(true)
		C.avp_reconnecting(m.callbacks)
		if err := waitNetworkEvent(ctx, changed, next); err != nil {
			return reconnect.MobilePath{}, err
		}
	}
}

func networkLookup(handle uint64) connectip.EndpointLookup {
	return func(ctx context.Context, host string) ([]netip.Addr, error) {
		return lookupOnNetwork(ctx, C.jlong(handle), host)
	}
}

type networkTransport struct {
	socket    net.PacketConn
	transport *quic.Transport
	path      *quic.Path
}

func (m *mobileConnection) openTransport(ctx context.Context, handle uint64) (*networkTransport, error) {
	socket, err := protectedSocket(ctx, m.callbacks, C.jlong(handle))
	if err != nil {
		return nil, err
	}
	return &networkTransport{socket: socket, transport: &quic.Transport{Conn: socket}}, nil
}

func (p *networkTransport) close() {
	_ = p.transport.Close()
	_ = p.socket.Close()
}

// sessionPaths retains each registered transport until QUIC closes. quic-go can reuse
// these transports on a return to the same network but closing one aborts the connection.
type sessionPaths struct {
	mu         sync.Mutex
	handle     uint64
	transports map[uint64]*networkTransport
}

func (p *sessionPaths) close() {
	for _, transport := range p.transports {
		transport.close()
	}
}

func (m *mobileConnection) migrate(ctx context.Context, session *connectip.Session, paths *sessionPaths, handle uint64) error {
	setup, stop := m.networks.bindAttempt(ctx, handle)
	defer stop()
	probe, cancel := context.WithTimeout(setup, pathCheckBudget)
	defer cancel()
	if err := session.MatchPathEndpoint(probe, networkLookup(handle)); err != nil {
		return err
	}
	transport := paths.transports[handle]
	if transport == nil {
		if len(paths.transports) >= maxPathTransports {
			return errors.New("the connection already has its maximum number of local transports")
		}
		var err error
		transport, err = m.openTransport(probe, handle)
		if err != nil {
			return err
		}
		paths.transports[handle] = transport
	}
	if transport.path == nil {
		var err error
		transport.path, err = session.AddPath(transport.transport)
		if err != nil {
			return err
		}
	}
	if err := transport.path.Probe(probe); err != nil {
		return err
	}
	paths.mu.Lock()
	defer paths.mu.Unlock()
	if err := probe.Err(); err != nil {
		return err
	}
	if err := transport.path.Switch(); err != nil {
		return err
	}
	paths.handle = handle
	m.active = handle
	if C.avp_update_network(m.callbacks, C.jlong(handle)) == 0 {
		return reconnect.ErrNetworkChanged
	}
	return nil
}

func (m *mobileConnection) checkEndpoint(ctx context.Context, handle uint64) error {
	setup, stop := m.networks.bindAttempt(ctx, handle)
	defer stop()
	check, cancel := context.WithTimeout(setup, pathCheckBudget)
	defer cancel()
	transport, err := m.openTransport(check, handle)
	if err != nil {
		return err
	}
	defer transport.close()
	return connectip.CheckEndpoint(check, m.profile, connectip.DialOptions{Lookup: networkLookup(handle), Transport: transport.transport})
}

func (m *mobileConnection) monitorPaths(ctx context.Context, session *connectip.Session, paths *sessionPaths, current reconnect.MobilePath, ready func()) error {
	healthy := true
	recovering := false
	var unhealthySince time.Time
	nextHealth := time.Now().Add(pathCheckInterval)
	for ctx.Err() == nil {
		networks, changed, err := m.networks.snapshot()
		if err != nil {
			return err
		}
		available := findNetwork(networks, current.Handle)
		if available.Handle == 0 {
			healthy = false
		} else {
			current = available
			if !time.Now().Before(nextHealth) {
				check, cancel := context.WithTimeout(ctx, pathCheckBudget)
				err = session.CheckPath(check)
				cancel()
				if err != nil && !connectip.IsTemporary(err) {
					return err
				}
				healthy = err == nil
				nextHealth = time.Now().Add(pathCheckInterval)
			}
		}
		m.holdCellular(!healthy || current.Cellular)
		if healthy {
			unhealthySince = time.Time{}
		} else if unhealthySince.IsZero() {
			unhealthySince = time.Now()
		}
		if !healthy && !recovering {
			recovering = true
			C.avp_reconnecting(m.callbacks)
		} else if healthy && recovering {
			recovering = false
			C.avp_update_network(m.callbacks, C.jlong(current.Handle))
		}

		candidate, nextCandidate := m.choose(networks, current, healthy)
		if candidate.Handle != 0 {
			if err := m.migrate(ctx, session, paths, candidate.Handle); err == nil {
				if !healthy {
					_ = m.markFailed(ctx, current.Handle)
				}
				delete(m.failed, candidate.Handle)
				current, healthy, recovering = candidate, true, false
				ready()
				// An HTTP/3 request also wakes an otherwise idle QUIC writer after Switch.
				nextHealth = time.Now()
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if m.active == candidate.Handle {
				return reconnect.ErrNetworkChanged
			}
			if err := m.checkEndpoint(ctx, candidate.Handle); err == nil {
				if !healthy {
					_ = m.markFailed(ctx, current.Handle)
				}
				m.preferred = candidate.Handle
				return reconnect.ErrNetworkChanged
			}
			if err := m.markFailed(ctx, candidate.Handle); err != nil {
				return err
			}
			continue
		}
		// Give a short outage on the only path time to recover on the existing connection.
		if !healthy && available.Handle != 0 && time.Since(unhealthySince) >= pathCheckInterval &&
			!m.failed[current.Handle].After(time.Now()) {
			if err := m.checkEndpoint(ctx, current.Handle); err == nil {
				m.preferred = current.Handle
				return reconnect.ErrNetworkChanged
			}
			if err := m.markFailed(ctx, current.Handle); err != nil {
				return err
			}
		}
		if available.Handle != 0 && (nextCandidate.IsZero() || nextHealth.Before(nextCandidate)) {
			nextCandidate = nextHealth
		}
		if err := waitNetworkEvent(ctx, changed, nextCandidate); err != nil {
			return err
		}
	}
	return ctx.Err()
}
