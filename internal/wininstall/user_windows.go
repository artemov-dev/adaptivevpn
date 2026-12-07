package wininstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	userKey     = `Software\AdaptiveVPN\Client`
	autoValue   = "AutoConnect"
	legacyValue = "CleanLegacyUserInstall"
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runName     = "AdaptiveVPN"
)

func AutoConnectEnabled() (bool, error) {
	if operator, err := IsOperator(); err != nil || !operator {
		return false, err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, userKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue(autoValue)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return value == 1, err
}

func SetAutoConnect(enabled bool) error {
	operator, err := IsOperator()
	if err != nil {
		return err
	}
	if !operator {
		return errors.New("only the VPN operator can change auto-connect")
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, userKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	var value uint32
	if enabled {
		value = 1
	}
	return key.SetDWordValue(autoValue, value)
}

// MigrateUser runs in the operator's own session, including after an install
// performed by an administrator on behalf of another user.
func MigrateUser() error {
	if !IsInstalledExecutable() {
		return nil
	}
	if operator, err := IsOperator(); err != nil || !operator {
		return err
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return err
	}
	legacyUser := filepath.Join(local, LegacyDirectory, "WindowsClient")
	legacyMachine, err := ProgramDirectory(LegacyDirectory)
	if err != nil {
		return err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, userKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	// Retain the old opt-in on the first launch, before deleting its launcher.
	runUser, err := migrateRun(key, legacyUser, legacyMachine)
	if err != nil {
		return err
	}
	pathUser, err := migratePath(key, legacyUser, legacyMachine)
	if err != nil {
		return err
	}
	linkUser := removeLegacyShortcut(legacyUser, legacyMachine)
	pending, _, _ := key.GetIntegerValue(legacyValue)
	if runUser || pathUser || linkUser || pending == 1 {
		if err := removeUserFiles(legacyUser); err != nil {
			_ = key.SetDWordValue(legacyValue, 1)
			return err
		}
		_ = key.DeleteValue(legacyValue)
	}
	return nil
}

func migrateRun(settings registry.Key, user, machine string) (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(runName)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	args, err := windows.DecomposeCommandLine(value)
	if err != nil || len(args) != 2 || args[1] != "--auto-connect" {
		return false, nil
	}
	userMatch := SamePath(args[0], filepath.Join(user, "AdaptiveVPN.exe"))
	if !userMatch && !SamePath(args[0], filepath.Join(machine, "AdaptiveVPN.exe")) {
		return false, nil
	}
	if _, _, err := settings.GetIntegerValue(autoValue); errors.Is(err, registry.ErrNotExist) {
		if err := settings.SetDWordValue(autoValue, 1); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	if userMatch {
		if err := settings.SetDWordValue(legacyValue, 1); err != nil {
			return false, err
		}
	}
	err = key.DeleteValue(runName)
	if errors.Is(err, registry.ErrNotExist) {
		err = nil
	}
	return userMatch, err
}

func migratePath(settings registry.Key, user, machine string) (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	value, kind, err := key.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	updated, userMatch := withoutLegacyPath(value, kind == registry.EXPAND_SZ, user, machine)
	if updated == value {
		return false, nil
	}
	if userMatch {
		if err := settings.SetDWordValue(legacyValue, 1); err != nil {
			return false, err
		}
	}
	if updated == "" {
		err = key.DeleteValue("Path")
	} else if kind == registry.EXPAND_SZ {
		err = key.SetExpandStringValue("Path", updated)
	} else {
		err = key.SetStringValue("Path", updated)
	}
	if err == nil {
		procedure := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
		value := windows.StringToUTF16Ptr("Environment")
		var result uintptr
		procedure.Call(0xffff, 0x001a, 0, uintptr(unsafe.Pointer(value)), 2, 2000, uintptr(unsafe.Pointer(&result)))
	}
	return userMatch, err
}

func withoutLegacyPath(value string, expand bool, user, machine string) (string, bool) {
	entries := strings.Split(value, ";")
	kept := entries[:0]
	var userMatch bool
	for _, entry := range entries {
		path := strings.Trim(strings.TrimSpace(entry), `"`)
		if expand {
			if expanded, err := registry.ExpandString(path); err == nil {
				path = expanded
			}
		}
		if SamePath(path, user) {
			userMatch = true
		} else if !SamePath(path, machine) {
			kept = append(kept, entry)
		}
	}
	return strings.Join(kept, ";"), userMatch
}

func removeUserFiles(dir string) error {
	attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(dir))
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("unexpected legacy client directory")
	}
	for _, name := range []string{"AdaptiveVPN.exe", "AdaptiveVPN.ico", "avp-client.exe", "avp-admin.exe", "avp-setup.exe", "wintun.dll", "Wintun-LICENSE.txt"} {
		path := filepath.Join(dir, name)
		attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
		if err == nil && attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	_ = os.Remove(dir) // Keep profiles or unrelated files left in this directory.
	return nil
}
