package enrollment

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func ValidDeviceID(id string) bool {
	if len(id) != hex.EncodedLen(sha256.Size) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

const (
	DefaultTTL = 30 * time.Minute
	MaxTTL     = 24 * time.Hour
)

type Invitation struct {
	Version   int       `json:"version"`
	Endpoint  string    `json:"endpoint"`
	ServerCA  string    `json:"server_ca_pem"`
	Token     string    `json:"token"`
	Name      string    `json:"name"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Request struct {
	CSR string `json:"csr_pem"`
}

type Reply struct {
	Endpoint       string       `json:"endpoint"`
	Certificate    string       `json:"client_certificate_pem"`
	IPv4           netip.Addr   `json:"ipv4"`
	IPv4DNSServers []netip.Addr `json:"ipv4_dns_servers"`
}

func ValidName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && len(name) <= 128 &&
		utf8.ValidString(name) && strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}
