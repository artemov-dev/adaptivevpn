package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
)

const clientPEMLimit = 64 << 10

// ClientMaterial carries credentials read by the interactive user. A privileged
// worker can validate the material without opening paths supplied by the user.
type ClientMaterial struct {
	clientSettings
	Certificate []byte `json:"certificate"`
	Key         []byte `json:"key"`
	CA          []byte `json:"ca"`
}

func ReadClientMaterial(path string) (ClientMaterial, error) {
	var raw clientFile
	if err := readJSON(path, &raw); err != nil {
		return ClientMaterial{}, err
	}
	material := ClientMaterial{clientSettings: raw.clientSettings}
	for _, file := range []struct {
		path string
		data *[]byte
	}{
		{raw.ClientCertFile, &material.Certificate},
		{raw.ClientKeyFile, &material.Key},
		{raw.ServerCAFile, &material.CA},
	} {
		if file.path == "" {
			return ClientMaterial{}, errors.New("certificate, key, and CA paths are required")
		}
		data, err := readClientPEM(clientFileLocation(path, file.path))
		if err != nil {
			return ClientMaterial{}, fmt.Errorf("read profile credentials: %w", err)
		}
		*file.data = data
	}
	return material, nil
}

func readClientPEM(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("profile credentials must be regular files")
	}
	data, err := io.ReadAll(io.LimitReader(file, clientPEMLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > clientPEMLimit {
		return nil, errors.New("profile credential exceeds 64 KiB")
	}
	return data, nil
}

func (material ClientMaterial) Load() (Client, error) {
	return material.clientSettings.load(func() (tls.Certificate, *x509.CertPool, error) {
		pair, err := tls.X509KeyPair(material.Certificate, material.Key)
		if err != nil {
			return tls.Certificate{}, nil, fmt.Errorf("load TLS certificate and key: %w", err)
		}
		roots, err := loadRoots(material.CA)
		return pair, roots, err
	})
}
