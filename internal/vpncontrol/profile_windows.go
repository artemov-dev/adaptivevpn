package vpncontrol

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"golang.org/x/sys/windows"
)

func selectedProfilePath() (string, error) {
	folder, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "AdaptiveVPN", "selected-profile"), nil
}

func SelectedProfile() (string, error) {
	path, err := selectedProfilePath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

func SaveProfile(profile string, firstOnly bool) error {
	path, err := selectedProfilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".profile-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = fmt.Fprintln(temp, profile)
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	if !firstOnly {
		return os.Rename(temp.Name(), path)
	}
	err = os.Link(temp.Name(), path)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func ImportProfile(ctx context.Context, link string) (string, error) {
	folder, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", fmt.Errorf("locate the Windows user profile: %w", err)
	}
	return enrollment.Import(ctx, link, filepath.Join(folder, "AdaptiveVPN", "Profiles"))
}

var ErrInvalidProfile = errors.New("could not read the client profile")

func Connect(ctx context.Context, profile string) (Reply, error) {
	absolute, err := filepath.Abs(profile)
	if err != nil {
		return Reply{}, fmt.Errorf("%w: %w", ErrInvalidProfile, err)
	}
	material, err := config.ReadClientMaterial(absolute)
	if err != nil {
		return Reply{}, fmt.Errorf("%w: %w", ErrInvalidProfile, err)
	}
	return Call(ctx, Request{Action: "connect", Profile: absolute, Material: &material})
}
