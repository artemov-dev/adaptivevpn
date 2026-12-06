package connectip_test

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"adaptivevpn/internal/transport/connectip"
	"github.com/quic-go/quic-go"
)

type testPathSocket struct {
	net.PacketConn
	drop atomic.Bool
}

func (s *testPathSocket) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := s.PacketConn.ReadFrom(p)
		if err != nil || !s.drop.Load() {
			return n, addr, err
		}
	}
}

func (s *testPathSocket) WriteTo(p []byte, addr net.Addr) (int, error) {
	if s.drop.Load() {
		return len(p), nil
	}
	return s.PacketConn.WriteTo(p, addr)
}

func newTestPath(t *testing.T) (*testPathSocket, *quic.Transport) {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	socket := &testPathSocket{PacketConn: conn}
	transport := &quic.Transport{Conn: socket}
	t.Cleanup(func() {
		_ = transport.Close()
		_ = socket.Close()
	})
	return socket, transport
}

func TestCONNECTIPMigratesAfterPathLossAndReturns(t *testing.T) {
	var relays atomic.Int32
	profile, _, _ := replacementServer(t, nil, func(_ context.Context, session *connectip.Session) {
		relays.Add(1)
		var packet [1500]byte
		for {
			n, err := session.ReadPacket(packet[:])
			if err != nil {
				return
			}
			var source [4]byte
			copy(source[:], packet[12:16])
			copy(packet[12:16], packet[16:20])
			copy(packet[16:20], source[:])
			if err := session.WritePacket(packet[:n]); err != nil {
				return
			}
		}
	})
	firstSocket, firstTransport := newTestPath(t)
	secondSocket, secondTransport := newTestPath(t)
	blocked, blockedTransport := newTestPath(t)
	blocked.drop.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session, err := connectip.DialWithOptions(ctx, profile, nil, connectip.DialOptions{Transport: firstTransport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	packet, err := hex.DecodeString("450000210000400040114e8dc0000202c633640987078708000d00001234567890")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		n   int
		err error
	}
	exchange := func() {
		t.Helper()
		if err := session.CheckPath(ctx); err != nil {
			t.Fatal(err)
		}
		if err := session.WritePacket(packet); err != nil {
			t.Fatal(err)
		}
		reply := make(chan result, 1)
		go func() {
			buf := make([]byte, 1500)
			n, err := session.ReadPacket(buf)
			if err == nil && (n < 20 || netip.AddrFrom4([4]byte(buf[16:20])) != replacementAddress.Addr()) {
				err = io.ErrUnexpectedEOF
			}
			reply <- result{n: n, err: err}
		}()
		select {
		case got := <-reply:
			if got.err != nil || got.n != len(packet) {
				t.Fatalf("unexpected UDP echo: %+v", got)
			}
		case <-ctx.Done():
			t.Fatal("no UDP echo on current path")
		}
	}
	add := func(transport *quic.Transport) *quic.Path {
		t.Helper()
		path, err := session.AddPath(transport)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	switchTo := func(path *quic.Path) {
		t.Helper()
		probe, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if err := path.Probe(probe); err != nil {
			t.Fatal(err)
		}
		if err := path.Switch(); err != nil {
			t.Fatal(err)
		}
		exchange()
	}

	exchange()
	failed := add(blockedTransport)
	deadline, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	err = failed.Probe(deadline)
	stop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked path probe returned %v", err)
	}
	if err := failed.Close(); err != nil {
		t.Fatal(err)
	}
	exchange()

	first := add(firstTransport)
	second := add(secondTransport)
	for range 3 {
		firstSocket.drop.Store(true)
		secondSocket.drop.Store(false)
		switchTo(second)
		firstSocket.drop.Store(false)
		secondSocket.drop.Store(true)
		switchTo(first)
	}
	if relays.Load() != 1 {
		t.Fatalf("migration opened %d CONNECT-IP sessions", relays.Load())
	}
}
