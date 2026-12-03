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
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/transport/connectip"
	"github.com/quic-go/quic-go/http3"
)

func TestEnrollmentOverHTTP3(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "enrollment")
	if err := os.Mkdir(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	serverCA, clientCA := newTestCA(t, "Enrollment server CA"), newTestCA(t, "Existing client CA")
	writePEM(t, filepath.Join(dir, "server-ca.pem"), "CERTIFICATE", serverCA.cert.Raw)
	writePEM(t, filepath.Join(dir, "client-ca.pem"), "CERTIFICATE", clientCA.cert.Raw)
	writeIdentity(t, dir, "server", serverCA.issue(t, x509.ExtKeyUsageServerAuth, "127.0.0.1"))
	issuerKey := enrollmentKey(t)
	issuer := &x509.Certificate{
		Subject: pkix.Name{CommonName: "Enrollment issuer"}, SerialNumber: clientCA.cert.SerialNumber,
		NotBefore: clientCA.cert.NotBefore, NotAfter: clientCA.cert.NotAfter,
		BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	issuerDER, err := x509.CreateCertificate(rand.Reader, issuer, clientCA.cert, issuerKey.Public(), clientCA.key)
	if err != nil {
		t.Fatal(err)
	}
	writeIdentity(t, dir, "issuer", tls.Certificate{Certificate: [][]byte{issuerDER}, PrivateKey: issuerKey})

	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	listen := socket.LocalAddr().String()
	baseURL := "https://" + listen
	owner := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	ownerFingerprint := sha256.Sum256(owner.Certificate[0])
	profileFile := filepath.Join(dir, "server.json")
	writeProfile(t, profileFile, map[string]any{
		"schema_version": 1, "endpoint": baseURL + config.TunnelPath, "listen": listen,
		"server_cert_file": "server.pem", "server_key_file": "server.key", "client_ca_file": "client-ca.pem",
		"devices": []map[string]string{{"certificate_sha256": hex.EncodeToString(ownerFingerprint[:]), "ipv4": "10.73.0.2"}},
		"enrollment": config.Enrollment{
			StateDir: "enrollment", IssuerCert: "issuer.pem", IssuerKey: "issuer.key", ServerCA: "server-ca.pem",
			IPv4Pool: netip.MustParsePrefix("10.73.1.0/29"), IPv4DNSServers: []netip.Addr{netip.MustParseAddr("9.9.9.9")},
		},
	})
	profile, err := config.LoadServer(profileFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(profile.PolicyPath), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := policy.Document{SchemaVersion: 1, Revision: 1, RUDate: "2026-11-29",
		RUIPv4: []netip.Prefix{netip.MustParsePrefix("2.56.24.0/23")}, ExcludedApps: []string{}}
	if err := policy.Write(profile.PolicyPath, cfg); err != nil {
		t.Fatal(err)
	}

	service, err := enrollment.Open(profile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	start := func(socket net.PacketConn, service connectip.Enrollment) func() {
		child, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- connectip.ServeWithEnrollment(child, socket, profile, nil, service) }()
		return func() {
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
			_ = socket.Close()
		}
	}
	stopServer := start(socket, service)
	defer func() { stopServer() }()
	// This is an independent store handle, as used by the administrator's CLI.
	admin, err := enrollment.Open(profile)
	if err != nil {
		t.Fatal(err)
	}
	create := func(ttl time.Duration) enrollment.Invitation {
		t.Helper()
		link, err := admin.Create(ctx, "Kitchen tablet", ttl)
		if err != nil {
			t.Fatal(err)
		}
		uri, err := url.Parse(link)
		if err != nil || uri.Scheme != "adaptivevpn" || uri.Host != "invite" || uri.RawQuery != "" {
			t.Fatal("invalid invitation link")
		}
		raw, err := base64.RawURLEncoding.DecodeString(uri.Fragment)
		if err != nil {
			t.Fatal("invalid invitation payload")
		}
		var invite enrollment.Invitation
		if err := json.Unmarshal(raw, &invite); err != nil || invite.Version != 1 || invite.Endpoint != profile.Endpoint.String() {
			t.Fatal("invalid invitation metadata")
		}
		return invite
	}
	invite := create(time.Minute)
	expiring := create(time.Second)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(invite.ServerCA)) {
		t.Fatal("invalid invitation server trust")
	}
	newHTTP := func() *http3.Transport {
		return &http3.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}}
	}
	transport := newHTTP()
	defer func() { _ = transport.Close() }()
	type result struct {
		status int
		reply  enrollment.Reply
		err    error
	}
	request := func(method, path, token, body string) result {
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, strings.NewReader(body))
		if err != nil {
			return result{err: err}
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return result{err: err}
		}
		defer resp.Body.Close()
		got := result{status: resp.StatusCode}
		if got.status == http.StatusOK && path == config.EnrollPath {
			if resp.Header.Get("Cache-Control") != "private, no-store" {
				return result{err: io.ErrUnexpectedEOF}
			}
			got.err = json.NewDecoder(resp.Body).Decode(&got.reply)
		}
		return got
	}
	assertStatus := func(got result, status int) {
		t.Helper()
		if got.err != nil || got.status != status {
			t.Fatalf("HTTP status %d, want %d, error %v", got.status, status, got.err)
		}
	}
	assertStatus(request(http.MethodGet, policy.Path, "", ""), http.StatusForbidden)
	none := config.Client{Endpoint: profile.Endpoint, TLS: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}}
	if session, err := connectip.Dial(ctx, none, nil); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		if session != nil {
			session.Close()
		}
		t.Fatalf("unregistered TLS connection must not open a VPN tunnel: %v", err)
	}

	key := enrollmentKey(t)
	retry := enrollmentCSR(t, key, "Retry of the same key")
	csr := enrollmentCSR(t, key, "Untrusted CSR subject")
	other := enrollmentCSR(t, enrollmentKey(t), "Other key")
	assertStatus(request(http.MethodGet, config.EnrollPath, invite.Token, ""), http.StatusMethodNotAllowed)
	assertStatus(request(http.MethodPost, config.EnrollPath+"?token=", invite.Token, csr), http.StatusNotFound)
	assertStatus(request(http.MethodPost, config.EnrollPath, "", csr), http.StatusForbidden)
	assertStatus(request(http.MethodPost, config.EnrollPath, invite.Token, `{"csr_pem":"invalid"}`), http.StatusBadRequest)
	assertStatus(request(http.MethodPost, config.EnrollPath, invite.Token, `{"csr_pem":"`+strings.Repeat("x", 9000)+`"}`), http.StatusRequestEntityTooLarge)

	redeem := func(token, csr string) result { return request(http.MethodPost, config.EnrollPath, token, csr) }
	out := make(chan result, 2)
	go func() { out <- redeem(invite.Token, csr) }()
	go func() { out <- redeem(invite.Token, retry) }()
	first, second := <-out, <-out
	assertStatus(first, http.StatusOK)
	assertStatus(second, http.StatusOK)
	if first.reply.Certificate != second.reply.Certificate || first.reply.IPv4 != second.reply.IPv4 || first.reply.Endpoint != invite.Endpoint {
		t.Fatal("simultaneous retries issued different device identities")
	}
	assertStatus(redeem(invite.Token, other), http.StatusForbidden)

	racing := create(time.Minute)
	go func() { out <- redeem(racing.Token, csr) }()
	go func() { out <- redeem(racing.Token, other) }()
	a, b := <-out, <-out
	if b.status == http.StatusOK {
		a, b = b, a
	}
	assertStatus(a, http.StatusOK)
	assertStatus(b, http.StatusForbidden)
	if a.reply.IPv4 == first.reply.IPv4 {
		t.Fatal("different invitations reserved the same IPv4 address")
	}

	select {
	case <-time.After(time.Until(expiring.ExpiresAt) + 10*time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertStatus(redeem(expiring.Token, csr), http.StatusForbidden)
	data, err := os.ReadFile(filepath.Join(stateDir, "enrollment.json"))
	if err != nil || bytes.Contains(data, []byte(invite.Token)) {
		t.Fatal("the invitation secret must not appear in the ledger")
	}
	minted := loadEnrolledIdentity(t, key, first.reply.Certificate)
	leaf, err := x509.ParseCertificate(minted.Certificate[0])
	if err != nil || leaf.Subject.CommonName != invite.Name || len(leaf.DNSNames) != 0 ||
		leaf.IsCA || len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatal("issued identity did not use the expected client-only certificate template")
	}

	// Reopen on the same socket address to simulate a restart after a lost response.
	_ = transport.Close()
	stopServer()
	stopServer = func() {}
	socket, err = net.ListenPacket("udp4", listen)
	if err != nil {
		t.Fatal(err)
	}
	service, err = enrollment.Open(profile)
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	lab := &enrollmentReplyLoss{Service: service}
	stopServer = start(socket, lab)
	transport = newHTTP()
	repeated := redeem(invite.Token, retry)
	assertStatus(repeated, http.StatusOK)
	if repeated.reply.Certificate != first.reply.Certificate {
		t.Fatal("the same key could not recover the issued certificate after restart")
	}

	for _, peer := range []struct {
		cert tls.Certificate
		addr netip.Addr
	}{{minted, first.reply.IPv4}, {owner, netip.MustParseAddr("10.73.0.2")}} {
		client := config.Client{Endpoint: profile.Endpoint, TLS: &tls.Config{
			RootCAs: roots, MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{peer.cert},
		}}
		session, err := connectip.Dial(ctx, client, nil)
		if err != nil {
			t.Fatal(err)
		}
		if session.Address != netip.PrefixFrom(peer.addr, 32) {
			t.Fatal("CONNECT-IP assigned an unexpected IPv4 address")
		}
		session.Close()
		if _, cached, err := connectip.RefreshPolicy(ctx, client, filepath.Join(t.TempDir(), "cache.json")); err != nil || cached {
			t.Fatalf("authorized policy request failed: %v", err)
		}
	}

	t.Run("revocation closes only the selected session", func(t *testing.T) {
		otherInvite := create(time.Minute)
		otherKey := enrollmentKey(t)
		otherReply := redeem(otherInvite.Token, enrollmentCSR(t, otherKey, "Second device"))
		assertStatus(otherReply, http.StatusOK)
		otherDevice := loadEnrolledIdentity(t, otherKey, otherReply.reply.Certificate)
		registry, err := enrollment.OpenRegistry(profile.Enrollment)
		if err != nil {
			t.Fatal(err)
		}
		id := sha256.Sum256(minted.Certificate[0])
		deviceID := hex.EncodeToString(id[:])
		listed, err := registry.List()
		if err != nil || len(listed) != 3 {
			t.Fatalf("expected the three enrolled devices: %v", err)
		}
		for i, device := range listed {
			if device.Name != invite.Name || device.RevokedAt != nil || (i > 0 && listed[i-1].ID >= device.ID) {
				t.Fatal("unexpected list contents or ordering for devices with identical names")
			}
		}
		if _, err := registry.Revoke(ctx, hex.EncodeToString(ownerFingerprint[:])); err == nil {
			t.Fatal("the configured owner must be outside the enrollment registry")
		}

		profileFor := func(cert tls.Certificate) config.Client {
			return config.Client{Endpoint: profile.Endpoint, TLS: &tls.Config{
				RootCAs: roots, MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
			}}
		}
		selected := profileFor(minted)
		connect := func(client config.Client) *connectip.Session {
			t.Helper()
			session, err := connectip.Dial(ctx, client, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			return session
		}
		removed := connect(selected)
		remaining := connect(profileFor(otherDevice))
		ownerSession := connect(profileFor(owner))
		entry, err := registry.Revoke(ctx, strings.ToUpper(deviceID))
		if err != nil || entry.RevokedAt == nil || entry.ID != deviceID || entry.IPv4 != first.reply.IPv4 {
			t.Fatalf("unexpected revocation result: %v", err)
		}
		repeated, err := registry.Revoke(ctx, deviceID)
		if err != nil || repeated.RevokedAt == nil || !repeated.RevokedAt.Equal(*entry.RevokedAt) {
			t.Fatalf("repeated revoke must preserve the original revocation time: %v", err)
		}
		listed, err = registry.List()
		if err != nil || len(listed) != 3 {
			t.Fatalf("list after revocation: %v", err)
		}
		for _, device := range listed {
			if (device.RevokedAt != nil) != (device.ID == deviceID) {
				t.Fatal("list must mark only the selected device as revoked")
			}
		}
		closeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = removed.Wait(closeCtx)
		if closeCtx.Err() != nil {
			t.Fatal("server left the revoked client's session open")
		}
		for _, session := range []*connectip.Session{remaining, ownerSession} {
			live, stop := context.WithTimeout(ctx, 650*time.Millisecond)
			err := session.Wait(live)
			stop()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("an unrelated client lost its active session: %v", err)
			}
		}

		assertRevoked := func() {
			t.Helper()
			assertStatus(redeem(invite.Token, retry), http.StatusForbidden)
			if session, err := connectip.Dial(ctx, selected, nil); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
				if session != nil {
					session.Close()
				}
				t.Fatalf("revoked device can reconnect: %v", err)
			}
			// A cached policy must also be rejected after the server denies authorization.
			cache := filepath.Join(t.TempDir(), "policy.json")
			if err := policy.Write(cache, cfg); err != nil {
				t.Fatal(err)
			}
			if _, _, err := connectip.CheckPolicy(ctx, selected, cache, nil); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
				t.Fatalf("revoked device can load policy: %v", err)
			}
		}
		assertRevoked()
		_ = transport.Close()
		stopServer()
		stopServer = func() {}
		socket, err := net.ListenPacket("udp4", listen)
		if err != nil {
			t.Fatal(err)
		}
		service, err := enrollment.Open(profile)
		if err != nil {
			socket.Close()
			t.Fatal(err)
		}
		lab = &enrollmentReplyLoss{Service: service}
		stopServer = start(socket, lab)
		transport = newHTTP()
		assertRevoked()
		connect(profileFor(owner)).Close()
		connect(profileFor(otherDevice)).Close()
	})

	t.Run("client recovers a lost reply using its saved key", func(t *testing.T) {
		storage := t.TempDir()
		link, err := admin.Create(ctx, "Client import", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := enrollment.Import(ctx, link+"!", storage); !errors.Is(err, enrollment.ErrInvalidInvitation) {
			t.Fatalf("malformed link: %v", err)
		}
		bad := expiring
		bad.ExpiresAt = time.Now().Add(time.Minute)
		bad.ServerCA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCA.cert.Raw}))
		if _, err := enrollment.Import(ctx, enrollmentTestLink(t, bad), storage); !errors.Is(err, enrollment.ErrUntrustedServer) {
			t.Fatalf("wrong trust root: %v", err)
		}
		if _, err := enrollment.Import(ctx, enrollmentTestLink(t, expiring), storage); !errors.Is(err, enrollment.ErrExpiredInvitation) {
			t.Fatalf("expired link: %v", err)
		}
		lab.drop.Store(true)
		if _, err := enrollment.Import(ctx, link, storage); !errors.Is(err, enrollment.ErrServerUnavailable) {
			t.Fatalf("lost registration reply: %v", err)
		}
		profiles, err := filepath.Glob(filepath.Join(storage, "invite-*", "client.json"))
		if err != nil || len(profiles) != 0 {
			t.Fatal("an incomplete response became a usable profile")
		}
		if _, err := enrollment.Import(ctx, link, t.TempDir()); !errors.Is(err, enrollment.ErrInvitationDenied) {
			t.Fatalf("second device with a new key: %v", err)
		}
		path, err := enrollment.Import(ctx, link, storage)
		if err != nil {
			t.Fatal(err)
		}
		registered, err := config.LoadClient(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := connectip.RefreshPolicy(ctx, registered, filepath.Join(t.TempDir(), "policy.json")); err != nil {
			t.Fatal(err)
		}
		session, err := connectip.Dial(ctx, registered, nil)
		if err != nil {
			t.Fatal(err)
		}
		session.Close()
		if session.Address.Addr() == first.reply.IPv4 {
			t.Fatal("an address reserved by a revoked device was reassigned")
		}
		racingLink, err := admin.Create(ctx, "Parallel client import", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		type savedProfile struct {
			path string
			err  error
		}
		parallel := make(chan savedProfile, 2)
		for range 2 {
			go func() {
				path, err := enrollment.Import(ctx, racingLink, storage)
				parallel <- savedProfile{path, err}
			}()
		}
		first, second := <-parallel, <-parallel
		if first.err != nil || second.err != nil || first.path != second.path || first.path == path {
			t.Fatalf("parallel imports did not share the same local identity: %v, %v", first.err, second.err)
		}
		stopServer()
		stopServer = func() {}
		if reused, err := enrollment.Import(ctx, link, storage); err != nil || reused != path {
			t.Fatalf("saved profile was not reused with the server offline: %v", err)
		}
	})
}

type enrollmentReplyLoss struct {
	*enrollment.Service
	drop atomic.Bool
}

func (s *enrollmentReplyLoss) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.drop.Swap(false) {
		response := httptest.NewRecorder()
		s.Service.ServeHTTP(response, r)
		w.WriteHeader(response.Code)
		_, _ = io.WriteString(w, "{")
		return
	}
	s.Service.ServeHTTP(w, r)
}

func enrollmentTestLink(t *testing.T, invite enrollment.Invitation) string {
	t.Helper()
	data, err := json.Marshal(invite)
	if err != nil {
		t.Fatal(err)
	}
	return "adaptivevpn://invite#" + base64.RawURLEncoding.EncodeToString(data)
}

func enrollmentKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func enrollmentCSR(t *testing.T, key *ecdsa.PrivateKey, subject string) string {
	t.Helper()
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: subject}, DNSNames: []string{"ignored.example.test"},
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(enrollment.Request{CSR: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}))})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func loadEnrolledIdentity(t *testing.T, key *ecdsa.PrivateKey, chain string) tls.Certificate {
	t.Helper()
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(chain), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))
	if err != nil {
		t.Fatal(err)
	}
	return pair
}
