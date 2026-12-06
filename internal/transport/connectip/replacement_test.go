package connectip_test

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/transport/connectip"
	masque "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/yosida95/uritemplate/v3"
)

var replacementAddress = netip.MustParsePrefix("192.0.2.2/32")

type replacementEnrollment struct {
	http.Handler
	device  [sha256.Size]byte
	revoked atomic.Bool
}

func (e *replacementEnrollment) AuthorizedDevices() (map[[sha256.Size]byte]netip.Addr, error) {
	if e.revoked.Load() {
		return nil, nil
	}
	return map[[sha256.Size]byte]netip.Addr{e.device: replacementAddress.Addr()}, nil
}

// replacementServer registers a target, a different authorized certificate, and a trusted but unauthorized certificate.
func replacementServer(t *testing.T, enrollment *replacementEnrollment, forward func(context.Context, *connectip.Session)) (config.Client, config.Client, config.Client) {
	t.Helper()
	serverCA, clientCA := newTestCA(t, "Replacement server CA"), newTestCA(t, "Replacement client CA")
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := url.Parse("https://" + socket.LocalAddr().String() + config.TunnelPath)
	if err != nil {
		t.Fatal(err)
	}
	profileFor := func() config.Client {
		return config.Client{Endpoint: endpoint, TLS: &tls.Config{
			MinVersion: tls.VersionTLS13, RootCAs: serverCA.pool(), ServerName: serverName,
			Certificates: []tls.Certificate{clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")},
		}}
	}
	target, other, stranger := profileFor(), profileFor(), profileFor()
	targetID := sha256.Sum256(target.TLS.Certificates[0].Certificate[0])
	otherID := sha256.Sum256(other.TLS.Certificates[0].Certificate[0])
	server := config.Server{
		Endpoint: endpoint,
		TLS: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientCA.pool(),
			Certificates: []tls.Certificate{serverCA.issue(t, x509.ExtKeyUsageServerAuth, serverName)}},
		Devices: map[[sha256.Size]byte]netip.Addr{otherID: netip.MustParseAddr("192.0.2.3")},
	}
	var service connectip.Enrollment
	if enrollment == nil {
		server.Devices[targetID] = replacementAddress.Addr()
	} else {
		enrollment.device = targetID
		service = enrollment
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- connectip.ServeWithEnrollment(ctx, socket, server, forward, service) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = socket.Close()
	})
	return target, other, stranger
}

// openUnconfirmedSession receives the new tunnel configuration but holds back the address request.
func openUnconfirmedSession(t *testing.T, profile config.Client) *masque.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	tlsConfig := profile.TLS.Clone()
	tlsConfig.NextProtos = []string{http3.NextProtoH3}
	transport, err := quic.DialAddr(ctx, profile.Endpoint.Host, tlsConfig, &quic.Config{EnableDatagrams: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = transport.CloseWithError(0, "") })
	h3 := (&http3.Transport{EnableDatagrams: true}).NewClientConn(transport)
	endpoint, err := uritemplate.New(profile.Endpoint.String())
	if err != nil {
		t.Fatal(err)
	}
	req, err := masque.NewRequest(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	req.Header().Set("AdaptiveVPN-Session-Replace", "1")
	stream, response, err := masque.NewClientConn(h3).Dial(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	if response.Header.Get("AdaptiveVPN-Session-Replace") != "1" {
		t.Fatal("server did not negotiate replacement")
	}
	if _, err := stream.ReceiveAddressAssignment(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Routes(ctx); err != nil {
		t.Fatal(err)
	}
	return stream
}

func TestSessionReplacement(t *testing.T) {
	var targetRelays atomic.Int32
	var overlap atomic.Bool
	started := make(chan netip.Prefix, 3)
	target, other, stranger := replacementServer(t, nil, func(ctx context.Context, session *connectip.Session) {
		if session.Address == replacementAddress {
			if targetRelays.Add(1) != 1 {
				overlap.Store(true)
			}
			defer targetRelays.Add(-1)
		}
		started <- session.Address
		_ = session.Wait(ctx)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	replace := connectip.DialOptions{ReplaceSession: true}
	expectStart := func(want netip.Prefix) {
		t.Helper()
		select {
		case address := <-started:
			if address != want {
				t.Fatalf("relay started for %v, want %v", address, want)
			}
		case <-ctx.Done():
			t.Fatal("relay did not start")
		}
	}
	expectRejection := func(profile config.Client, options connectip.DialOptions, message string) {
		t.Helper()
		session, err := connectip.DialWithOptions(ctx, profile, nil, options)
		if err == nil {
			_ = session.Close()
		}
		if err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("expected %s, got %v", message, err)
		}
	}
	old, err := connectip.Dial(ctx, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	expectStart(replacementAddress)
	expectRejection(target, connectip.DialOptions{}, "HTTP 409")
	expectRejection(stranger, replace, "HTTP 403")
	otherSession, err := connectip.DialWithOptions(ctx, other, nil, replace)
	if err != nil {
		t.Fatal(err)
	}
	defer otherSession.Close()
	expectStart(netip.MustParsePrefix("192.0.2.3/32"))

	pending := openUnconfirmedSession(t, target)
	expectRejection(target, replace, "HTTP 409")
	expectRejection(target, connectip.DialOptions{}, "HTTP 409")
	if _, err := pending.RequestAddresses([]netip.Prefix{otherSession.Address}); err != nil {
		t.Fatal(err)
	}
	denied, err := pending.ReceiveAddressAssignment(ctx)
	if err != nil || len(denied) != 1 || denied[0].IPPrefix != netip.MustParsePrefix("0.0.0.0/32") {
		t.Fatalf("server did not reject the requested address: %v, %v", denied, err)
	}
	if err := pending.Close(); err != nil {
		t.Fatal(err)
	}
	if targetRelays.Load() != 1 {
		t.Fatal("an unconfirmed replacement interrupted the current relay")
	}
	var replacement *connectip.Session
	for {
		replacement, err = connectip.DialWithOptions(ctx, target, nil, replace)
		if err == nil || !strings.Contains(err.Error(), "HTTP 409") || ctx.Err() != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	expectStart(replacementAddress)
	_ = old.Wait(ctx)
	if ctx.Err() != nil || overlap.Load() || targetRelays.Load() != 1 {
		t.Fatal("replacement did not retire the previous relay before starting")
	}
	expectRejection(target, connectip.DialOptions{}, "HTTP 409")
}

func TestSessionReplacementRechecksRevocationAfterDrain(t *testing.T) {
	enrollment := &replacementEnrollment{Handler: http.NotFoundHandler()}
	started, draining := make(chan struct{}, 2), make(chan struct{}, 2)
	finish := make(chan struct{})
	target, _, _ := replacementServer(t, enrollment, func(ctx context.Context, _ *connectip.Session) {
		started <- struct{}{}
		<-ctx.Done()
		draining <- struct{}{}
		select {
		case <-finish:
		case <-t.Context().Done():
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	old, err := connectip.Dial(ctx, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("old relay did not start")
	}
	result := make(chan error, 1)
	go func() {
		session, err := connectip.DialWithOptions(ctx, target, nil, connectip.DialOptions{ReplaceSession: true})
		if err == nil {
			_ = session.Close()
		}
		result <- err
	}()
	select {
	case <-draining:
	case <-ctx.Done():
		t.Fatal("replacement did not reach old relay teardown")
	}
	enrollment.revoked.Store(true)
	close(finish)
	select {
	case err := <-result:
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected the candidate to close after revocation, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("candidate did not close after revocation")
	}
	select {
	case <-started:
		t.Fatal("a revoked candidate started forwarding")
	default:
	}
	if _, err := connectip.DialWithOptions(ctx, target, nil, connectip.DialOptions{ReplaceSession: true}); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("expected the revoked device to be denied, got %v", err)
	}
}
