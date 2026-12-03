package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func defaultTargetPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate the user configuration directory: %w", err)
	}
	return filepath.Join(dir, "adaptivevpn", "admin-target"), nil
}

func DefaultTarget() (string, error) {
	path, err := defaultTargetPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the default VPS: %w", err)
	}
	target := strings.TrimSpace(string(data))
	if err := (SSHOptions{Destination: target}).validate(); err != nil {
		return "", fmt.Errorf("invalid saved VPS; run avp-admin target set again: %w", err)
	}
	return target, nil
}

func SetDefaultTarget(target string) error {
	if err := (SSHOptions{Destination: target}).validate(); err != nil {
		return err
	}
	path, err := defaultTargetPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create the user configuration directory: %w", err)
	}
	if err := writeFile(dir, filepath.Base(path), []byte(target+"\n")); err != nil {
		return fmt.Errorf("save the default VPS: %w", err)
	}
	return nil
}

func ClearDefaultTarget() error {
	path, err := defaultTargetPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear the default VPS: %w", err)
	}
	return nil
}
