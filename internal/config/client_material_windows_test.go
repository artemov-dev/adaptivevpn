package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClientMaterialDecodesWithoutProfileFiles(t *testing.T) {
	dir := t.TempDir()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	credentials := map[string][]byte{
		"client.json": []byte(`{"schema_version":1,"endpoint":"https://192.0.2.1:8443/avp/v1/connect-ip","server_ca_file":"ca.pem","client_cert_file":"cert.pem","client_key_file":"key.pem","ipv4_dns_servers":["9.9.9.9"],"mtu":1080}`),
		"ca.pem":      certPEM,
		"cert.pem":    certPEM,
		"key.pem":     pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
	}
	for name, payload := range credentials {
		if err := os.WriteFile(filepath.Join(dir, name), payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "client.json")
	want, err := LoadClient(path)
	if err != nil {
		t.Fatal(err)
	}
	material, err := ReadClientMaterial(path)
	if err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(material)
	if err != nil {
		t.Fatal(err)
	}
	for name := range credentials {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	var transferred ClientMaterial
	if err := json.Unmarshal(request, &transferred); err != nil {
		t.Fatal(err)
	}
	got, err := transferred.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Endpoint.String() != want.Endpoint.String() || got.MTU != 1080 ||
		len(got.IPv4DNSServers) != 1 || got.IPv4DNSServers[0] != netip.MustParseAddr("9.9.9.9") ||
		len(got.TLS.Certificates) != 1 || !got.TLS.RootCAs.Equal(want.TLS.RootCAs) {
		t.Fatal("material changed the client configuration")
	}
}
