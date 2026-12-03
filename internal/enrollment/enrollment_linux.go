package enrollment

import (
	"bytes"
	"context"
	"crypto"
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
	"math/big"
	"net/netip"
	"net/url"
	"os"
	"time"

	"adaptivevpn/internal/config"
)

var (
	errDenied = errors.New("invitation is invalid, expired or already used")
	errCSR    = errors.New("a signed P-256 certificate request is required")
)

type Service struct {
	*Registry
	endpoint   string
	serverCA   string
	dns        []netip.Addr
	issuer     *x509.Certificate
	issuerPEM  []byte
	signer     crypto.Signer
	now        func() time.Time
	inProgress chan struct{}
}

func Open(profile config.Server) (*Service, error) {
	settings := profile.Enrollment
	registry, err := OpenRegistry(settings)
	if err != nil {
		return nil, err
	}
	identity, err := tls.LoadX509KeyPair(settings.IssuerCert, settings.IssuerKey)
	if err != nil {
		return nil, errors.New("could not load the enrollment issuer identity")
	}
	ca, err := x509.ParseCertificate(identity.Certificate[0])
	if err != nil || len(identity.Certificate) != 1 || !ca.BasicConstraintsValid || !ca.IsCA ||
		!ca.MaxPathLenZero || ca.KeyUsage&x509.KeyUsageCertSign == 0 ||
		len(ca.ExtKeyUsage) != 1 || ca.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		return nil, errors.New("enrollment issuer must be a client-auth-only intermediate with path length zero")
	}
	chains, err := ca.Verify(x509.VerifyOptions{Roots: profile.TLS.ClientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if err != nil || len(chains[0]) != 2 {
		return nil, errors.New("enrollment issuer must be signed by the configured client CA")
	}
	signer, ok := identity.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, errors.New("unsupported enrollment signing key")
	}
	publicCA, err := os.ReadFile(settings.ServerCA)
	if err != nil {
		return nil, err
	}
	if err := verifyServer(profile, publicCA); err != nil {
		return nil, err
	}
	return &Service{
		Registry: registry, endpoint: profile.Endpoint.String(),
		serverCA: string(publicCA), dns: settings.IPv4DNSServers, issuer: ca, signer: signer,
		issuerPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}),
		now:       time.Now, inProgress: make(chan struct{}, 8),
	}, nil
}

func verifyServer(profile config.Server, publicCA []byte) error {
	roots := x509.NewCertPool()
	if len(publicCA) > 16<<10 || !roots.AppendCertsFromPEM(publicCA) || len(profile.TLS.Certificates) == 0 {
		return errors.New("invalid public CA or server identity for invitations")
	}
	chain := profile.TLS.Certificates[0].Certificate
	if len(chain) == 0 {
		return errors.New("missing server certificate")
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		return err
	}
	intermediates := x509.NewCertPool()
	for _, der := range chain[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return err
		}
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, DNSName: profile.Endpoint.Hostname()}); err != nil {
		return errors.New("the public CA does not authenticate the VPN endpoint")
	}
	return nil
}

func hash(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func tokenDigest(token string) string {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return ""
	}
	value, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(value) != 32 {
		return ""
	}
	return hash(value)
}

// Create returns the invitation link to the authenticated administrator.
func (s *Service) Create(ctx context.Context, name string, ttl time.Duration) (string, error) {
	if !ValidName(name) || ttl < time.Second || ttl > MaxTTL {
		return "", errors.New("specify a printable device name and a lifetime between 1 second and 24 hours")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	now := s.now().UTC()
	expires := now.Add(ttl)
	digest := hash(secret)
	err := s.store.update(ctx, func(state ledger) (bool, error) {
		for key, invite := range state.Invitations {
			if invite.Device == nil && !now.Before(invite.ExpiresAt) {
				delete(state.Invitations, key)
			}
		}
		if len(state.Invitations) >= maxInvitations {
			return false, errors.New("enrollment invitation limit reached")
		}
		if _, exists := state.Invitations[digest]; exists {
			return false, errors.New("invitation token collision")
		}
		state.Invitations[digest] = invitation{Name: name, ExpiresAt: expires}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(Invitation{Version: 1, Endpoint: s.endpoint, ServerCA: s.serverCA,
		Token: base64.RawURLEncoding.EncodeToString(secret), Name: name, ExpiresAt: expires})
	if err != nil {
		return "", err
	}
	link := url.URL{Scheme: "adaptivevpn", Host: "invite", Fragment: base64.RawURLEncoding.EncodeToString(body)}
	return link.String(), nil
}

func parseCSR(input string) (*x509.CertificateRequest, error) {
	b, rest := pem.Decode([]byte(input))
	if b == nil || b.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errCSR
	}
	csr, err := x509.ParseCertificateRequest(b.Bytes)
	if err != nil {
		return nil, errCSR
	}
	key, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() || csr.CheckSignature() != nil {
		return nil, errCSR
	}
	return csr, nil
}

func allocate(state ledger) (netip.Addr, error) {
	used := make(map[netip.Addr]bool)
	for _, invite := range state.Invitations {
		if invite.Device != nil {
			used[invite.Device.IPv4] = true
		}
	}
	for addr := state.Pool.Addr().Next(); usable(state.Pool, addr); addr = addr.Next() {
		if !used[addr] {
			return addr, nil
		}
	}
	return netip.Addr{}, errors.New("enrollment IPv4 pool is exhausted")
}

func (s *Service) redeem(ctx context.Context, digest, request string) (Reply, error) {
	var granted device
	err := s.store.update(ctx, func(state ledger) (bool, error) {
		invite, ok := state.Invitations[digest]
		now := s.now().UTC()
		if !ok || !now.Before(invite.ExpiresAt) {
			return false, errDenied
		}
		if invite.Device != nil && invite.Device.RevokedAt != nil {
			return false, errDenied
		}
		csr, err := parseCSR(request)
		if err != nil {
			return false, err
		}
		publicKeyHash := hash(csr.RawSubjectPublicKeyInfo)
		if invite.Device != nil {
			if publicKeyHash != invite.Device.PublicKeyHash {
				return false, errDenied
			}
			granted = *invite.Device
			return false, nil
		}

		address, err := allocate(state)
		if err != nil {
			return false, err
		}
		der, err := s.sign(now, invite.Name, csr.PublicKey)
		if err != nil {
			return false, err
		}
		chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), s.issuerPEM...)
		granted = device{IPv4: address, PublicKeyHash: publicKeyHash, CertificateHash: hash(der), Certificate: string(chain)}
		invite.Device = &granted
		state.Invitations[digest] = invite
		return true, nil
	})
	if err != nil {
		return Reply{}, err
	}
	return Reply{Endpoint: s.endpoint, Certificate: granted.Certificate, IPv4: granted.IPv4, IPv4DNSServers: s.dns}, nil
}

func (s *Service) sign(now time.Time, name string, publicKey crypto.PublicKey) ([]byte, error) {
	if now.Before(s.issuer.NotBefore) || !now.Before(s.issuer.NotAfter) {
		return nil, errors.New("enrollment issuer is outside its validity period")
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	serial.Add(serial, big.NewInt(1))
	cert := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if cert.NotBefore.Before(s.issuer.NotBefore) {
		cert.NotBefore = s.issuer.NotBefore
	}
	if cert.NotAfter.After(s.issuer.NotAfter) {
		cert.NotAfter = s.issuer.NotAfter
	}
	return x509.CreateCertificate(rand.Reader, cert, s.issuer, publicKey, s.signer)
}
