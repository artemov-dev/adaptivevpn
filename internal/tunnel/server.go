package tunnel

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"sync"

	"adaptivevpn/internal/transport/connectip"
)

type Router struct {
	device io.ReadWriter
	mu     sync.RWMutex
	peers  map[netip.Addr]chan []byte
}

func NewRouter(device io.ReadWriter) *Router {
	return &Router{device: device, peers: make(map[netip.Addr]chan []byte)}
}

func (r *Router) Forward(ctx context.Context, session *connectip.Session) {
	peer := session.Address.Addr()
	queue := make(chan []byte, 32)
	r.mu.Lock()
	r.peers[peer] = queue
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.peers[peer] == queue {
			delete(r.peers, peer)
		}
		r.mu.Unlock()
	}()
	_ = relay(ctx, session,
		func(context.Context) error { return copyPackets(session.ReadPacket, r.device.Write, peer, true) },
		func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case packet := <-queue:
					if err := session.WritePacket(packet); err != nil {
						return err
					}
				}
			}
		}, nil)
}

func (r *Router) Dispatch() error {
	buf := make([]byte, packetBuffer)
	for {
		n, err := r.device.Read(buf)
		if err != nil {
			return err
		}
		packet := buf[:n]
		_, dst, valid := ipv4Endpoints(packet)
		if !valid {
			continue
		}
		r.mu.RLock()
		queue := r.peers[dst]
		r.mu.RUnlock()
		if queue != nil && len(queue) < cap(queue) {
			// Dispatch is the sole producer and never blocks on a slow peer.
			queue <- bytes.Clone(packet)
		}
	}
}
