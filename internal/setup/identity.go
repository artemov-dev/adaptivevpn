package setup

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
)

type ownerIdentity struct {
	dir string
	key []byte
	csr []byte
}

func loadOwner(dir, endpoint string) (ownerIdentity, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ownerIdentity{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ownerIdentity{}, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return ownerIdentity{}, errors.New("-output must be a directory writable only by its owner")
	}
	marker := filepath.Join(dir, ".endpoint")
	if err := createFile(marker, []byte(endpoint+"\n")); err != nil && !errors.Is(err, os.ErrExist) {
		return ownerIdentity{}, err
	}
	bound, err := os.ReadFile(marker)
	if err != nil || string(bound) != endpoint+"\n" {
		return ownerIdentity{}, errors.New("the profile directory belongs to another VPN endpoint")
	}
	keyPath := filepath.Join(dir, "device.key")
	if _, err := os.Lstat(keyPath); errors.Is(err, os.ErrNotExist) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return ownerIdentity{}, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return ownerIdentity{}, err
		}
		if err := createFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil && !errors.Is(err, os.ErrExist) {
			return ownerIdentity{}, err
		}
	}
	info, err = os.Lstat(keyPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return ownerIdentity{}, errors.New("device.key must be a private regular file")
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return ownerIdentity{}, err
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil || block.Type != "PRIVATE KEY" {
		return ownerIdentity{}, errors.New("device.key must contain a PKCS #8 private key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return ownerIdentity{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "AdaptiveVPN owner"},
	}, key)
	if err != nil {
		return ownerIdentity{}, err
	}
	return ownerIdentity{dir: dir, key: keyPEM, csr: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr})}, nil
}

func (o ownerIdentity) saveProfile(endpoint string, dns netip.Addr, reply certificates) (string, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(reply.serverCA) {
		return "", errors.New("the VPS returned an invalid server CA")
	}
	if _, err := tls.X509KeyPair(reply.owner, o.key); err != nil {
		return "", fmt.Errorf("the VPS returned a certificate incompatible with the local key: %w", err)
	}
	if err := writeFile(o.dir, "server-ca.pem", reply.serverCA); err != nil {
		return "", err
	}
	if err := writeFile(o.dir, "device.pem", reply.owner); err != nil {
		return "", err
	}
	profile, err := json.MarshalIndent(map[string]any{
		"schema_version":   1,
		"endpoint":         endpoint,
		"server_ca_file":   "server-ca.pem",
		"client_cert_file": "device.pem",
		"client_key_file":  "device.key",
		"ipv4_dns_servers": []netip.Addr{dns},
	}, "", "  ")
	if err != nil {
		return "", err
	}
	return filepath.Join(o.dir, "client.json"), writeFile(o.dir, "client.json", append(profile, '\n'))
}

func createFile(path string, data []byte) error {
	return storeFile(filepath.Dir(path), data, func(temp string) error { return os.Link(temp, path) })
}

func writeFile(dir, name string, data []byte) error {
	return storeFile(dir, data, func(temp string) error { return os.Rename(temp, filepath.Join(dir, name)) })
}

func storeFile(dir string, data []byte, commit func(string) error) error {
	file, err := os.CreateTemp(dir, ".avp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return commit(file.Name())
}
