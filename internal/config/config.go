package config

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"adaptivevpn/internal/policy"
)

const (
	TunnelPath = "/avp/v1/connect-ip"
	EnrollPath = "/v1/enroll"
	DefaultMTU = 1150
)

type Client struct {
	Endpoint       *url.URL
	TLS            *tls.Config
	IPv4DNSServers []netip.Addr
	MTU            int
}

type Server struct {
	Endpoint   *url.URL
	Listen     string
	TLS        *tls.Config
	Devices    map[[sha256.Size]byte]netip.Addr
	PolicyPath string
	Enrollment *Enrollment
}

type Enrollment struct {
	StateDir       string       `json:"state_dir"`
	IssuerCert     string       `json:"issuer_cert_file"`
	IssuerKey      string       `json:"issuer_key_file"`
	ServerCA       string       `json:"server_ca_file"`
	IPv4Pool       netip.Prefix `json:"ipv4_pool"`
	IPv4DNSServers []netip.Addr `json:"ipv4_dns_servers"`
}

type clientSettings struct {
	SchemaVersion  int          `json:"schema_version"`
	Endpoint       string       `json:"endpoint"`
	IPv4DNSServers []netip.Addr `json:"ipv4_dns_servers"`
	MTU            int          `json:"mtu"`
}

type clientFile struct {
	clientSettings
	ServerCAFile   string `json:"server_ca_file"`
	ClientCertFile string `json:"client_cert_file"`
	ClientKeyFile  string `json:"client_key_file"`
}

func LoadClient(path string) (Client, error) {
	var raw clientFile
	if err := readJSON(path, &raw); err != nil {
		return Client{}, err
	}
	return raw.clientSettings.load(func() (tls.Certificate, *x509.CertPool, error) {
		return loadTLSFiles(path, raw.ClientCertFile, raw.ClientKeyFile, raw.ServerCAFile)
	})
}

func (raw clientSettings) load(loadTLS func() (tls.Certificate, *x509.CertPool, error)) (Client, error) {
	endpoint, err := ParseEndpoint(raw.SchemaVersion, raw.Endpoint)
	if err != nil {
		return Client{}, err
	}
	if raw.MTU == 0 {
		raw.MTU = DefaultMTU
	}
	if raw.MTU < 576 || raw.MTU > DefaultMTU {
		return Client{}, fmt.Errorf("mtu must be between 576 and %d", DefaultMTU)
	}
	for _, addr := range raw.IPv4DNSServers {
		if !IsTunnelIPv4(addr) {
			return Client{}, errors.New("ipv4_dns_servers must contain only unicast IPv4 addresses reachable through the tunnel")
		}
	}
	cert, roots, err := loadTLS()
	if err != nil {
		return Client{}, err
	}
	return Client{
		Endpoint: endpoint,
		TLS: &tls.Config{
			MinVersion:             tls.VersionTLS13,
			ServerName:             endpoint.Hostname(),
			Certificates:           []tls.Certificate{cert},
			RootCAs:                roots,
			SessionTicketsDisabled: true,
		},
		IPv4DNSServers: raw.IPv4DNSServers,
		MTU:            raw.MTU,
	}, nil
}

func LoadServer(path string) (Server, error) {
	var raw struct {
		SchemaVersion  int         `json:"schema_version"`
		Endpoint       string      `json:"endpoint"`
		Listen         string      `json:"listen"`
		ServerCertFile string      `json:"server_cert_file"`
		ServerKeyFile  string      `json:"server_key_file"`
		ClientCAFile   string      `json:"client_ca_file"`
		Enrollment     *Enrollment `json:"enrollment"`
		Devices        []struct {
			Fingerprint string     `json:"certificate_sha256"`
			IPv4        netip.Addr `json:"ipv4"`
		} `json:"devices"`
	}
	if err := readJSON(path, &raw); err != nil {
		return Server{}, err
	}
	endpoint, err := ParseEndpoint(raw.SchemaVersion, raw.Endpoint)
	if err != nil {
		return Server{}, err
	}
	host, port, err := net.SplitHostPort(raw.Listen)
	if err != nil || !validPort(port, true) {
		return Server{}, errors.New("listen must be an address with a numeric UDP port")
	}
	if host != "" {
		if _, err := netip.ParseAddr(host); err != nil {
			return Server{}, errors.New("listen host must be an IP address or empty")
		}
	}
	devices := make(map[[sha256.Size]byte]netip.Addr, len(raw.Devices))
	used := make(map[netip.Addr]bool, len(raw.Devices))
	for i, device := range raw.Devices {
		digest, err := hex.DecodeString(device.Fingerprint)
		if err != nil || len(digest) != sha256.Size {
			return Server{}, fmt.Errorf("devices[%d].certificate_sha256 must have 64 hexadecimal digits", i)
		}
		if !IsTunnelIPv4(device.IPv4) {
			return Server{}, fmt.Errorf("devices[%d].ipv4 must be a unicast IPv4 address suitable for the tunnel", i)
		}
		fingerprint := [sha256.Size]byte(digest)
		if _, exists := devices[fingerprint]; exists {
			return Server{}, fmt.Errorf("devices[%d] has a duplicate certificate fingerprint", i)
		}
		if used[device.IPv4] {
			return Server{}, fmt.Errorf("devices[%d] has a duplicate IPv4 address", i)
		}
		devices[fingerprint] = device.IPv4
		used[device.IPv4] = true
	}
	if e := raw.Enrollment; e != nil {
		if !ValidEnrollmentPool(e.IPv4Pool) {
			return Server{}, errors.New("enrollment requires a private IPv4 pool between /24 and /30")
		}
		for addr := range used {
			if e.IPv4Pool.Contains(addr) {
				return Server{}, errors.New("enrollment IPv4 pool overlaps a configured device")
			}
		}
		for _, pathField := range []*string{&e.StateDir, &e.IssuerCert, &e.IssuerKey, &e.ServerCA} {
			if *pathField == "" {
				return Server{}, errors.New("enrollment requires state, issuer certificate, issuer key and server CA paths")
			}
			if !filepath.IsAbs(*pathField) {
				*pathField = filepath.Join(filepath.Dir(path), *pathField)
			}
		}
		if len(e.IPv4DNSServers) == 0 || len(e.IPv4DNSServers) > 4 {
			return Server{}, errors.New("enrollment requires one to four IPv4 DNS servers")
		}
		endpointIP, _ := netip.ParseAddr(endpoint.Hostname())
		for _, addr := range e.IPv4DNSServers {
			if !IsTunnelIPv4(addr) || addr == endpointIP || e.IPv4Pool.Contains(addr) {
				return Server{}, errors.New("invalid enrollment IPv4 DNS server")
			}
		}
	}
	cert, roots, err := loadTLSFiles(path, raw.ServerCertFile, raw.ServerKeyFile, raw.ClientCAFile)
	if err != nil {
		return Server{}, err
	}
	return Server{
		Endpoint: endpoint,
		Listen:   raw.Listen,
		TLS: &tls.Config{
			MinVersion:             tls.VersionTLS13,
			Certificates:           []tls.Certificate{cert},
			ClientAuth:             tls.RequireAndVerifyClientCert,
			ClientCAs:              roots,
			SessionTicketsDisabled: true,
		},
		Devices:    devices,
		PolicyPath: filepath.Join(filepath.Dir(path), policy.Directory, policy.Filename),
		Enrollment: raw.Enrollment,
	}, nil
}

func ValidEnrollmentPool(pool netip.Prefix) bool {
	return pool.Addr().Is4() && pool == pool.Masked() && pool.Addr().IsPrivate() &&
		pool.Bits() >= 24 && pool.Bits() <= 30
}

func IsTunnelIPv4(addr netip.Addr) bool {
	return addr.Is4() && addr.IsGlobalUnicast() && addr.As4()[0] < 224 && addr.As4()[0] != 0
}

func ParseEndpoint(version int, raw string) (*url.URL, error) {
	if version != 1 {
		return nil, errors.New("schema_version must be 1")
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.EscapedPath() != TunnelPath || endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(raw, "#") ||
		strings.ContainsAny(endpoint.Host, "{}%") || strings.HasSuffix(endpoint.Host, ":") {
		return nil, fmt.Errorf("endpoint must be an HTTPS URL with path %s and no credentials, query, or fragment", TunnelPath)
	}
	if port := endpoint.Port(); port != "" && !validPort(port, false) {
		return nil, errors.New("endpoint must use a valid UDP port")
	}
	return endpoint, nil
}

func validPort(text string, allowZero bool) bool {
	port, err := strconv.ParseUint(text, 10, 16)
	return err == nil && (allowZero || port > 0)
}

func readJSON(path string, value any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("invalid profile: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("invalid profile: expected a single JSON object")
	}
	return nil
}

func loadTLSFiles(profilePath, certFile, keyFile, caFile string) (tls.Certificate, *x509.CertPool, error) {
	if certFile == "" || keyFile == "" || caFile == "" {
		return tls.Certificate{}, nil, errors.New("certificate, key, and CA paths are required")
	}
	cert, err := tls.LoadX509KeyPair(clientFileLocation(profilePath, certFile), clientFileLocation(profilePath, keyFile))
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("load TLS certificate and key: %w", err)
	}
	pemData, err := os.ReadFile(clientFileLocation(profilePath, caFile))
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("load TLS CA: %w", err)
	}
	roots, err := loadRoots(pemData)
	return cert, roots, err
}

func clientFileLocation(profilePath, file string) string {
	if filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(filepath.Dir(profilePath), file)
}

func loadRoots(pemData []byte) (*x509.CertPool, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemData) {
		return nil, errors.New("TLS CA file contains no usable certificates")
	}
	return roots, nil
}
