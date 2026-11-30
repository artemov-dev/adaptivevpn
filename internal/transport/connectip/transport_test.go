package connectip_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/yosida95/uritemplate/v3"
)

const (
	serverName = "vpn.example.test"
	tunnelPath = "/avp/v1/connect-ip"
)

func TestConnectIP(t *testing.T) {
	serverCA := newTestCA(t, "Test server CA")
	clientCA := newTestCA(t, "Test client CA")
	otherCA := newTestCA(t, "Untrusted CA")
	serverCert := serverCA.issue(t, x509.ExtKeyUsageServerAuth, serverName)
	clientCert := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	otherClient := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	unknownClient := otherCA.issue(t, x509.ExtKeyUsageClientAuth, "")

	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	authority := net.JoinHostPort(serverName, strconv.Itoa(socket.LocalAddr().(*net.UDPAddr).Port))
	endpoint, err := uritemplate.New("https://" + authority + tunnelPath)
	if err != nil {
		t.Fatal(err)
	}

	assigned := netip.MustParsePrefix("192.0.2.2/32")
	route := connectip.IPRoute{StartIP: netip.IPv4Unspecified(), EndIP: netip.MustParseAddr("255.255.255.255")}
	allowed := sha256.Sum256(clientCert.Certificate[0])
	opened := make(chan *connectip.Conn, 1)
	server := &http3.Server{
		TLSConfig: &tls.Config{
			MinVersion:             tls.VersionTLS13,
			Certificates:           []tls.Certificate{serverCert},
			ClientAuth:             tls.RequireAndVerifyClientCert,
			ClientCAs:              clientCA.pool(),
			SessionTicketsDisabled: true,
		},
		QUICConfig:        &quic.Config{Allow0RTT: false},
		EnableDatagrams:   true,
		ReadHeaderTimeout: 3 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != tunnelPath || r.URL.RawQuery != "" {
				http.NotFound(w, r)
				return
			}
			if len(r.TLS.VerifiedChains) == 0 || sha256.Sum256(r.TLS.VerifiedChains[0][0].Raw) != allowed {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			req, err := connectip.ParseProxyRequest(r, endpoint)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			proxy := &connectip.Proxy{}
			conn, err := proxy.Proxy(w, req)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			if err := conn.AssignAddresses([]netip.Prefix{assigned}); err != nil {
				t.Error(err)
				return
			}
			if err := conn.AdvertiseRoute([]connectip.IPRoute{route}); err != nil {
				t.Error(err)
				return
			}
			select {
			case opened <- conn:
			case <-r.Context().Done():
				return
			}
			<-r.Context().Done()
		}),
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(socket) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-serverDone; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})

	for _, tc := range []struct {
		name        string
		verifyName  string
		trustedCA   testCA
		certs       []tls.Certificate
		wantTLSFail bool
		wantStatus  int
	}{
		{"enrolled client", serverName, serverCA, []tls.Certificate{clientCert}, false, http.StatusOK},
		{"wrong server name", "wrong.example.test", serverCA, []tls.Certificate{clientCert}, true, 0},
		{"untrusted server", serverName, otherCA, []tls.Certificate{clientCert}, true, 0},
		{"missing client certificate", serverName, serverCA, nil, true, 0},
		{"untrusted client", serverName, serverCA, []tls.Certificate{unknownClient}, true, 0},
		{"trusted client without enrollment", serverName, serverCA, []tls.Certificate{otherClient}, false, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			tlsConfig := &tls.Config{
				MinVersion:   tls.VersionTLS13,
				ServerName:   tc.verifyName,
				RootCAs:      tc.trustedCA.pool(),
				NextProtos:   []string{http3.NextProtoH3},
				Certificates: tc.certs,
			}
			if tc.name == "untrusted client" {
				// Offer the untrusted certificate even when the server lists a different CA.
				tlsConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
					return &unknownClient, nil
				}
			}
			qconn, err := quic.DialAddr(ctx, socket.LocalAddr().String(), tlsConfig, &quic.Config{EnableDatagrams: true})
			if err != nil {
				if !tc.wantTLSFail {
					t.Fatal(err)
				}
				checkTLSFailure(t, err)
				return
			}
			defer qconn.CloseWithError(0, "")
			stop := context.AfterFunc(ctx, func() { _ = qconn.CloseWithError(0, "test timeout") })
			defer stop()
			transport := &http3.Transport{EnableDatagrams: true}
			req, err := connectip.NewRequest(ctx, endpoint)
			if err != nil {
				t.Fatal(err)
			}
			conn, resp, err := connectip.NewClientConn(transport.NewClientConn(qconn)).Dial(req)
			if conn != nil {
				defer conn.Close()
			}
			if tc.wantTLSFail {
				if resp != nil {
					t.Fatalf("unexpected HTTP response after TLS failure: %s", resp.Status)
				}
				checkTLSFailure(t, err)
				return
			}
			if resp == nil || resp.StatusCode != tc.wantStatus {
				t.Fatalf("want HTTP status %d, got response %v and error %v", tc.wantStatus, resp, err)
			}
			if tc.wantStatus == http.StatusForbidden {
				if err == nil || conn != nil {
					t.Fatal("expected a rejected CONNECT-IP request")
				}
				return
			}
			if err != nil || conn == nil {
				t.Fatalf("CONNECT-IP did not open: %v", err)
			}
			if resp.Header.Get(http3.CapsuleProtocolHeader) != "?1" {
				t.Fatal("missing Capsule Protocol negotiation")
			}
			tlsState := qconn.ConnectionState().TLS
			if tlsState.Version != tls.VersionTLS13 || tlsState.NegotiatedProtocol != http3.NextProtoH3 || len(tlsState.VerifiedChains) == 0 {
				t.Fatal("expected verified TLS 1.3 with HTTP/3")
			}
			addresses, err := conn.ReceiveAddressAssignment(ctx)
			if err != nil || len(addresses) != 1 || addresses[0].IPPrefix != assigned {
				t.Fatalf("unexpected address assignment %v: %v", addresses, err)
			}
			routes, err := conn.Routes(ctx)
			if err != nil || len(routes) != 1 || routes[0] != route {
				t.Fatalf("unexpected route advertisement %v: %v", routes, err)
			}
			select {
			case peer := <-opened:
				checkPacketExchange(t, conn, peer)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func checkTLSFailure(t *testing.T, err error) {
	t.Helper()
	var transportErr *quic.TransportError
	if !errors.As(err, &transportErr) || transportErr.ErrorCode < 0x100 || transportErr.ErrorCode > 0x1ff {
		t.Fatalf("expected a QUIC TLS alert, got %v", err)
	}
}

func checkPacketExchange(t *testing.T, client, server *connectip.Conn) {
	t.Helper()
	// IPv4/UDP, total length 1150, source 192.0.2.2, destination 198.51.100.9.
	header, err := hex.DecodeString("4500047e0000400040114a30c0000202c633640987078708046a0000")
	if err != nil {
		t.Fatal(err)
	}
	packet := append(header, bytes.Repeat([]byte{0x5a}, 1150-len(header))...)
	checkPacket(t, client, server, bytes.Clone(packet))
	// Swapping both IP addresses preserves the IPv4 header checksum.
	src := [4]byte(packet[12:16])
	copy(packet[12:16], packet[16:20])
	copy(packet[16:20], src[:])
	checkPacket(t, server, client, packet)
}

func checkPacket(t *testing.T, sender, receiver *connectip.Conn, packet []byte) {
	t.Helper()
	want := bytes.Clone(packet)
	want[8] = 63
	want[10] = 0x4b // The IPv4 checksum changes from 0x4a30 to 0x4b30.
	icmp, err := sender.WritePacket(packet)
	if err != nil || len(icmp) != 0 {
		t.Fatalf("failed to send IP packet: ICMP=%x, error=%v", icmp, err)
	}
	got := make([]byte, len(want)+1)
	n, err := receiver.ReadPacket(got)
	if err != nil || !bytes.Equal(got[:n], want) {
		t.Fatalf("expected forwarded IPv4 packet (%d bytes), got %d bytes: %v", len(want), n, err)
	}
}

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, name string) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{cert: cert, key: key}
}

func (ca testCA) pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	return pool
}

func (ca testCA) issue(t *testing.T, usage x509.ExtKeyUsage, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		NotBefore:   now.Add(-time.Minute),
		NotAfter:    now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	if ip := net.ParseIP(name); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else if name != "" {
		template.DNSNames = []string{name}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, key.Public(), ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
