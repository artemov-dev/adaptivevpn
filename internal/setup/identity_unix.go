//go:build !windows

package setup

import (
	"errors"
	"os"
)

func prepareOwnerDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return errors.New("-output must be a directory writable only by its owner")
	}
	return nil
}

func checkOwnerKey(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("device.key must be a private regular file")
	}
	return nil
}
