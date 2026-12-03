//go:build !windows

package enrollment

import (
	"errors"
	"os"
)

func syncClientDir(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
