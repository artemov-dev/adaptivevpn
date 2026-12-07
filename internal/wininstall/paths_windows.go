package wininstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	Directory       = "AdaptiveVPN Client"
	LegacyDirectory = "AdaptiveVPN"
	MachineKey      = `Software\AdaptiveVPN\Installer`
)

const OwnerValue = "OperatorSid"

func ProgramDirectory(name string) (string, error) {
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(programFiles, name), nil
}

func IsInstalledExecutable() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	dir, err := ProgramDirectory(Directory)
	return err == nil && SamePath(exe, filepath.Join(dir, "AdaptiveVPN.exe"))
}

func SamePath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func Owner(key registry.Key) (string, error) {
	value, _, err := key.GetStringValue(OwnerValue)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return value, err
}

func IsOperator() (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, MachineKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	owner, err := Owner(key)
	if err != nil {
		return false, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false, err
	}
	return user.User.Sid.String() == owner, nil
}
