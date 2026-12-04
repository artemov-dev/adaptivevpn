package enrollment

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"adaptivevpn/internal/config"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

const (
	MaxLinkLength = 24 << 10
	linkPrefix    = "adaptivevpn://invite#"
	maxReplyBytes = 32 << 10
	profileFile   = "client.json"
	keyFile       = "device.key"
	certFile      = "device.pem"
	caFile        = "server-ca.pem"
)

var (
	ErrInvalidInvitation = errors.New("invalid AdaptiveVPN invitation")
	ErrExpiredInvitation = errors.New("the invitation has expired")
	ErrInvitationDenied  = errors.New("the invitation was refused, expired or used on another device")
	ErrUntrustedServer   = errors.New("the server certificate does not match the invitation")
	ErrServerUnavailable = errors.New("registration server is unavailable. Retry the same invitation")
	errInvalidReply      = errors.New("invalid registration response")
)

// Import registers the local key and returns a profile path in the private storage directory.
// The same invitation always selects the same directory and key, including after a lost response.
func Import(ctx context.Context, link, storage string) (string, error) {
	invite, endpoint, roots, err := parseLink(strings.TrimSpace(link))
	if err != nil {
		return "", err
	}
	binding := sha256.Sum256([]byte(invite.Token + "\x00" + invite.Endpoint + "\x00" + invite.ServerCA))
	dir := filepath.Join(storage, "invite-"+hex.EncodeToString(binding[:]))
	path := filepath.Join(dir, profileFile)
	if _, err := os.Stat(path); err == nil {
		if _, err := config.LoadClient(path); err != nil {
			return "", fmt.Errorf("load registered profile: %w", err)
		}
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !time.Now().Before(invite.ExpiresAt) {
		return "", ErrExpiredInvitation
	}
	if err := makeClientDir(dir); err != nil {
		return "", err
	}
	key, encoded, err := localKey(filepath.Join(dir, keyFile))
	if err != nil {
		return "", fmt.Errorf("load registration key: %w", err)
	}
	reply, err := register(ctx, invite, endpoint, roots, key)
	if err != nil {
		return "", err
	}
	if err := validateReply(invite, endpoint, reply, encoded); err != nil {
		return "", err
	}
	profile, err := json.Marshal(struct {
		SchemaVersion  int          `json:"schema_version"`
		Endpoint       string       `json:"endpoint"`
		ServerCAFile   string       `json:"server_ca_file"`
		ClientCertFile string       `json:"client_cert_file"`
		ClientKeyFile  string       `json:"client_key_file"`
		IPv4DNSServers []netip.Addr `json:"ipv4_dns_servers"`
	}{1, invite.Endpoint, caFile, certFile, keyFile, reply.IPv4DNSServers})
	if err != nil {
		return "", err
	}
	// Publish the profile last, so the VPN only sees fully written credentials.
	for _, file := range []struct{ name, content string }{
		{caFile, invite.ServerCA}, {certFile, reply.Certificate}, {profileFile, string(profile) + "\n"},
	} {
		if err := saveClientFile(filepath.Join(dir, file.name), []byte(file.content)); err != nil {
			return "", fmt.Errorf("save registered profile: %w", err)
		}
	}
	return path, nil
}

// InvitationExpiry validates an invitation without registering a device.
func InvitationExpiry(link string) (time.Time, error) {
	invite, _, _, err := parseLink(link)
	return invite.ExpiresAt, err
}

func parseLink(link string) (Invitation, *url.URL, *x509.CertPool, error) {
	var invite Invitation
	payload, ok := strings.CutPrefix(link, linkPrefix)
	if !ok || len(link) > MaxLinkLength || strings.ContainsAny(payload, "\r\n") {
		return Invitation{}, nil, nil, ErrInvalidInvitation
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(payload)
	if err != nil || decodeObject(strings.NewReader(string(data)), &invite) != nil {
		return Invitation{}, nil, nil, ErrInvalidInvitation
	}
	endpoint, err := config.ParseEndpoint(invite.Version, invite.Endpoint)
	token, tokenErr := base64.RawURLEncoding.Strict().DecodeString(invite.Token)
	roots := x509.NewCertPool()
	if err != nil || tokenErr != nil || len(token) != 32 || len(invite.Token) != base64.RawURLEncoding.EncodedLen(32) ||
		!ValidName(invite.Name) || invite.ExpiresAt.IsZero() || !roots.AppendCertsFromPEM([]byte(invite.ServerCA)) {
		return Invitation{}, nil, nil, ErrInvalidInvitation
	}
	return invite, endpoint, roots, nil
}

func register(ctx context.Context, invite Invitation, endpoint *url.URL, roots *x509.CertPool, key *ecdsa.PrivateKey) (Reply, error) {
	var reply Reply
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return reply, err
	}
	request, err := json.Marshal(Request{CSR: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))})
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	target := *endpoint
	target.Path = config.EnrollPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(string(request)))
	if err != nil {
		return reply, ErrInvalidInvitation
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set("Content-Type", "application/json")
	transport := &http3.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: endpoint.Hostname(), SessionTicketsDisabled: true,
		},
		QUICConfig:             &quic.Config{InitialPacketSize: 1200},
		MaxResponseHeaderBytes: 8 << 10,
	}
	defer transport.Close()
	response, err := transport.RoundTrip(req)
	if err != nil {
		var verify *tls.CertificateVerificationError
		if errors.As(err, &verify) {
			return reply, ErrUntrustedServer
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return reply, ctx.Err()
		}
		return reply, ErrServerUnavailable
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusForbidden:
		return reply, ErrInvitationDenied
	case http.StatusNotFound, http.StatusServiceUnavailable:
		return reply, ErrServerUnavailable
	case http.StatusOK:
	default:
		return reply, errInvalidReply
	}
	limited := &io.LimitedReader{R: response.Body, N: maxReplyBytes + 1}
	if err := decodeObject(limited, &reply); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || ctx.Err() != nil {
			return reply, ErrServerUnavailable
		}
		return reply, errInvalidReply
	}
	if limited.N == 0 {
		return reply, errInvalidReply
	}
	return reply, nil
}

func decodeObject(reader io.Reader, value any) error {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	err := decoder.Decode(new(json.RawMessage))
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return errInvalidReply
	}
	return err
}

func validateReply(invite Invitation, endpoint *url.URL, reply Reply, key []byte) error {
	if reply.Endpoint != invite.Endpoint || !config.IsTunnelIPv4(reply.IPv4) || !reply.IPv4.IsPrivate() ||
		len(reply.IPv4DNSServers) == 0 || len(reply.IPv4DNSServers) > 4 {
		return errInvalidReply
	}
	hostIP, _ := netip.ParseAddr(endpoint.Hostname())
	for _, ip := range reply.IPv4DNSServers {
		if !config.IsTunnelIPv4(ip) || ip == reply.IPv4 || ip == hostIP {
			return errInvalidReply
		}
	}
	chain, err := tls.X509KeyPair([]byte(reply.Certificate), key)
	if err != nil || len(chain.Certificate) != 2 || chain.Leaf.IsCA ||
		len(chain.Leaf.ExtKeyUsage) != 1 || chain.Leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth ||
		chain.Leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return errInvalidReply
	}
	issuer, err := x509.ParseCertificate(chain.Certificate[1])
	now := time.Now()
	if err != nil || chain.Leaf.CheckSignatureFrom(issuer) != nil ||
		now.Before(chain.Leaf.NotBefore) || !now.Before(chain.Leaf.NotAfter) {
		return errInvalidReply
	}
	return nil
}

func localKey(path string) (*ecdsa.PrivateKey, []byte, error) {
	encoded, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createLocalKey(path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, nil, err
		}
		encoded, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := syncClientDir(filepath.Dir(path)); err != nil {
		return nil, nil, err
	}
	p, tail := pem.Decode(encoded)
	if p == nil || p.Type != "PRIVATE KEY" || len(tail) != 0 {
		return nil, nil, errors.New("invalid saved registration key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(p.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return nil, nil, errors.New("invalid saved registration key")
	}
	return key, encoded, nil
}

func createLocalKey(path string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return publishClientFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}
