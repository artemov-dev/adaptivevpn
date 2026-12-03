package enrollment

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

func makeClientDir(dir string) error {
	if err := os.Mkdir(dir, 0700); errors.Is(err, os.ErrNotExist) {
		if err := makeClientDir(filepath.Dir(dir)); err != nil {
			return err
		}
		return makeClientDir(dir)
	} else if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("registration storage is not a directory")
	}
	return syncClientDir(filepath.Dir(dir))
}

func saveClientFile(path string, contents []byte) error {
	err := publishClientFile(path, contents)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(stored, contents) {
		return errors.New("existing registration file does not match the response")
	}
	return syncClientDir(filepath.Dir(path))
}

func publishClientFile(path string, contents []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".registration-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(contents)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := moveClientFile(file.Name(), path); err != nil {
		return err
	}
	return syncClientDir(dir)
}
