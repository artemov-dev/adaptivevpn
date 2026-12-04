package setup

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartDesktopInstall launches the packaged administrator tool in an interactive console.
func StartDesktopInstall(target string, sshPort, vpnPort int) (string, windows.Handle, error) {
	if err := (SSHOptions{Destination: target, SSHPort: sshPort}).validate(); err != nil {
		return "", 0, errors.New("укажите SSH-алиас или адрес в формате user@хост")
	}
	if vpnPort < 1 || vpnPort > 65535 {
		return "", 0, errors.New("укажите UDP-порт VPN от 1 до 65535")
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", 0, fmt.Errorf("не удалось найти каталог текущего пользователя: %w", err)
	}
	key := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", target, sshPort, vpnPort))
	dir := filepath.Join(local, "AdaptiveVPN", "OwnerProfiles", fmt.Sprintf("%x", key[:16]))
	exe, err := os.Executable()
	if err != nil {
		return "", 0, fmt.Errorf("не удалось определить путь к программе: %w", err)
	}
	admin := filepath.Join(filepath.Dir(exe), "avp-admin.exe")
	if !regularFile(admin) {
		return "", 0, errors.New("поместите avp-admin.exe рядом с программой")
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", 0, fmt.Errorf("не удалось определить системный каталог Windows: %w", err)
	}
	ssh := filepath.Join(system, "OpenSSH", "ssh.exe")
	if override := os.Getenv("AVP_SSH"); override != "" {
		ssh, err = exec.LookPath(override)
		if err != nil {
			return "", 0, fmt.Errorf("не удалось найти OpenSSH по указанному пути: %w", err)
		}
	}
	if !regularFile(ssh) {
		return "", 0, errors.New("установите компонент Windows «Клиент OpenSSH»")
	}

	args := []string{"setup", "-pause-on-error", "-ssh", ssh, "-port", strconv.Itoa(vpnPort), "-output", dir}
	if sshPort != 0 {
		args = append(args, "-ssh-port", strconv.Itoa(sshPort))
	}
	args = append(args, "--", target)
	process, err := startConsole(admin, args)
	if err != nil {
		return "", 0, fmt.Errorf("не удалось открыть окно установки: %w", err)
	}
	return dir, process, nil
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func DesktopPort(text string, defaultPort int) (int, bool) {
	if value := strings.TrimSpace(text); value != "" {
		port, err := strconv.ParseUint(value, 10, 16)
		return int(port), err == nil && port > 0
	}
	return defaultPort, true
}

func startConsole(exe string, args []string) (windows.Handle, error) {
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	command, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return 0, err
	}
	start := windows.StartupInfo{}
	start.Cb = uint32(unsafe.Sizeof(start))
	var process windows.ProcessInformation
	// The console process gets its own standard handles so OpenSSH can prompt normally.
	if err := windows.CreateProcess(app, &command[0], nil, nil, false, windows.CREATE_NEW_CONSOLE,
		nil, nil, &start, &process); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(process.Thread)
	return process.Process, nil
}

func WaitDesktopInstall(process windows.Handle) error {
	defer windows.CloseHandle(process)
	if _, err := windows.WaitForSingleObject(process, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("installer exited with code %d", code)
	}
	return nil
}
