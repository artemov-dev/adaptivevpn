package connectip_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/transport/connectip"
)

func TestPolicyOverExistingTransport(t *testing.T) {
	dir := t.TempDir()
	serverPath := filepath.Join(dir, "server-policy.json")
	cache := filepath.Join(dir, "client-policy.json")
	serverCA, clientCA := newTestCA(t, "Policy server CA"), newTestCA(t, "Policy client CA")
	serverCert := serverCA.issue(t, x509.ExtKeyUsageServerAuth, serverName)
	allowed := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	unregistered := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	endpoint, err := url.Parse("https://" + socket.LocalAddr().String() + tunnelPath)
	if err != nil {
		t.Fatal(err)
	}
	server := config.Server{
		Endpoint: endpoint,
		TLS: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{serverCert},
			ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientCA.pool()},
		Devices: map[[sha256.Size]byte]netip.Addr{
			sha256.Sum256(allowed.Certificate[0]): netip.MustParseAddr("192.0.2.2"),
		},
		PolicyPath: serverPath,
	}
	client := config.Client{Endpoint: endpoint, TLS: &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: serverName, RootCAs: serverCA.pool(), Certificates: []tls.Certificate{allowed},
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- connectip.Serve(ctx, socket, server, func(_ context.Context, session *connectip.Session) {
			buffer := make([]byte, 1500)
			for {
				n, err := session.ReadPacket(buffer)
				if err != nil {
					return
				}
				packet := buffer[:n]
				source := [4]byte(packet[12:16])
				copy(packet[12:16], packet[16:20])
				copy(packet[16:20], source[:])
				if err := session.WritePacket(packet); err != nil {
					return
				}
			}
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	}()

	if _, _, err := connectip.RefreshPolicy(ctx, client, cache); err == nil {
		t.Fatal("missing policy unexpectedly allowed a first sync")
	}
	session, err := connectip.Dial(ctx, client, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	exchange := func() {
		t.Helper()
		header, err := hex.DecodeString("4500047e0000400040114a30c0000202c633640987078708046a0000")
		if err != nil {
			t.Fatal(err)
		}
		packet := append(header, bytes.Repeat([]byte{0x5a}, 1150-len(header))...)
		if err := session.WritePacket(packet); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 1500)
		n, err := session.ReadPacket(reply)
		if err != nil || n != len(packet) || !bytes.Equal(reply[12:16], packet[16:20]) || !bytes.Equal(reply[20:n], packet[20:]) {
			t.Fatalf("unexpected CONNECT-IP reply (%d bytes): %v", n, err)
		}
	}
	exchange()

	doc := policy.Document{SchemaVersion: 1, Revision: 1, RUDate: "2026-11-29",
		RUIPv4: []netip.Prefix{netip.MustParsePrefix("2.56.24.0/23")}, ExcludedApps: []string{}}
	publish := func() {
		t.Helper()
		if err := policy.Write(serverPath, doc); err != nil {
			t.Fatal(err)
		}
	}
	checkSync := func(wantCached bool) {
		t.Helper()
		got, cached, err := connectip.RefreshPolicy(ctx, client, cache)
		if err != nil || cached != wantCached || got.Revision != doc.Revision || !got.SameRules(doc) {
			t.Fatalf("unexpected sync: revision %d, cached %v, %v", got.Revision, cached, err)
		}
	}
	checkInitial := func(wantCached bool) {
		t.Helper()
		got, cached, err := session.InitialPolicy(ctx, cache, time.Second)
		if err != nil || cached != wantCached || got.Revision != doc.Revision || !got.SameRules(doc) {
			t.Fatalf("unexpected initial policy: revision %d, cached %v, %v", got.Revision, cached, err)
		}
	}
	publish()
	checkInitial(false)
	checkSync(false)
	doc.Revision++
	doc.ExcludedApps = []string{"dev.adaptivevpn.routing.excluded"}
	publish()
	checkSync(false)
	exchange()

	older := doc
	older.Revision--
	if err := policy.Write(serverPath, older); err != nil {
		t.Fatal(err)
	}
	if _, _, err := connectip.RefreshPolicy(ctx, client, cache); err == nil {
		t.Fatal("an older policy replaced the cache")
	}
	if _, _, err := session.InitialPolicy(ctx, cache, time.Second); err == nil {
		t.Fatal("an older policy was accepted on the tunnel connection")
	}
	publish()

	unknown := client
	unknown.TLS = client.TLS.Clone()
	unknown.TLS.Certificates = []tls.Certificate{unregistered}
	if _, _, err := connectip.RefreshPolicy(ctx, unknown, cache); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("expected rejection even with an existing cache, got %v", err)
	}
	wrongHost := client
	wrongHost.TLS = client.TLS.Clone()
	wrongHost.TLS.ServerName = "wrong.example.test"
	if _, _, err := connectip.RefreshPolicy(ctx, wrongHost, cache); err == nil {
		t.Fatal("server authentication failure unexpectedly used the cache")
	}
	if err := os.Remove(serverPath); err != nil {
		t.Fatal(err)
	}
	checkInitial(true)
	checkSync(true)
	exchange()
}
