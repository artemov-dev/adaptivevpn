package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	idSSHTarget = 100
	idSSHPort   = 101
	idVPNPort   = 102
	idStatus    = 103
	idProfile   = 104

	idOK     = 1
	idCancel = 2

	wmClose        = 0x0010
	wmInitDialog   = 0x0110
	wmCommand      = 0x0111
	wmInstallEnded = 0x8001
)

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	dialogBox      = user32.NewProc("DialogBoxIndirectParamW")
	endDialog      = user32.NewProc("EndDialog")
	getDlgItem     = user32.NewProc("GetDlgItem")
	getDlgItemText = user32.NewProc("GetDlgItemTextW")
	setDlgItemText = user32.NewProc("SetDlgItemTextW")
	enableWindow   = user32.NewProc("EnableWindow")
	postMessage    = user32.NewProc("PostMessageW")
	sendMessage    = user32.NewProc("SendMessageW")
	messageBox     = user32.NewProc("MessageBoxW")
)

type wizard struct {
	installing bool
	profileDir string
	done       chan error
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	w := wizard{done: make(chan error, 1)}
	template := setupDialog()
	callback := windows.NewCallback(w.message)
	var module windows.Handle
	_ = windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &module)
	result, _, _ := dialogBox.Call(uintptr(module), uintptr(unsafe.Pointer(&template[0])), 0, callback, 0)
	runtime.KeepAlive(template)
	if result == ^uintptr(0) {
		messageBox.Call(0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Не удалось открыть мастер установки."))),
			uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("AdaptiveVPN"))), 0x10)
		os.Exit(1)
	}
}

func (w *wizard) message(hwnd windows.Handle, message, wParam, _ uintptr) uintptr {
	switch message {
	case wmInitDialog:
		control, _, _ := getDlgItem.Call(uintptr(hwnd), idSSHTarget)
		sendMessage.Call(control, 0x00c5, 253, 0) // EM_SETLIMITTEXT
		setText(hwnd, idVPNPort, "443")
		setEnabled(hwnd, idProfile, false)
		return 1
	case wmCommand:
		switch uint16(wParam) {
		case idOK:
			if !w.installing {
				w.start(hwnd)
			}
			return 1
		case idProfile:
			if !w.installing && w.profileDir != "" {
				if err := windows.ShellExecute(hwnd, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(w.profileDir), nil, nil, 1); err != nil {
					setText(hwnd, idStatus, "Каталог профиля: "+w.profileDir)
				}
			}
			return 1
		case idCancel:
			if !w.installing {
				endDialog.Call(uintptr(hwnd), 0)
			}
			return 1
		}
	case wmClose:
		if !w.installing {
			endDialog.Call(uintptr(hwnd), 0)
		}
		return 1
	case wmInstallEnded:
		w.installing = false
		w.enableInputs(hwnd, true)
		if err := <-w.done; err != nil {
			w.profileDir = ""
			setText(hwnd, idStatus, "Установка не завершена. Проверьте сообщение в окне SSH и повторите попытку.")
		} else {
			setText(hwnd, idStatus, "Проверка VPN прошла. Профиль готов.")
			setEnabled(hwnd, idProfile, true)
		}
		return 1
	}
	return 0
}

func (w *wizard) start(hwnd windows.Handle) {
	target := strings.TrimSpace(text(hwnd, idSSHTarget))
	if target == "" || strings.HasPrefix(target, "-") || strings.ContainsAny(target, " \t\r\n") {
		setText(hwnd, idStatus, "Укажите SSH-алиас или адрес в формате user@хост.")
		return
	}
	sshPort, ok := port(text(hwnd, idSSHPort), 0)
	if !ok {
		setText(hwnd, idStatus, "Укажите SSH-порт от 1 до 65535 или оставьте поле пустым.")
		return
	}
	vpnPort, ok := port(text(hwnd, idVPNPort), 443)
	if !ok {
		setText(hwnd, idStatus, "Укажите UDP-порт VPN от 1 до 65535.")
		return
	}

	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		setText(hwnd, idStatus, "Не удалось найти каталог текущего пользователя.")
		return
	}
	key := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", target, sshPort, vpnPort))
	dir := filepath.Join(local, "AdaptiveVPN", "OwnerProfiles", fmt.Sprintf("%x", key[:16]))
	exe, err := os.Executable()
	if err != nil {
		setText(hwnd, idStatus, "Не удалось определить путь к мастеру установки.")
		return
	}
	admin := filepath.Join(filepath.Dir(exe), "avp-admin.exe")
	if !regularFile(admin) {
		setText(hwnd, idStatus, "Поместите avp-admin.exe рядом с мастером установки.")
		return
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		setText(hwnd, idStatus, "Не удалось определить системный каталог Windows.")
		return
	}
	ssh := filepath.Join(system, "OpenSSH", "ssh.exe")
	if !regularFile(ssh) {
		setText(hwnd, idStatus, "Установите компонент Windows «Клиент OpenSSH» и повторите попытку.")
		return
	}

	args := []string{"setup", "-pause-on-error", "-ssh", ssh, "-port", strconv.Itoa(vpnPort), "-output", dir}
	if sshPort != 0 {
		args = append(args, "-ssh-port", strconv.Itoa(sshPort))
	}
	args = append(args, "--", target)
	process, err := startConsole(admin, args)
	if err != nil {
		setText(hwnd, idStatus, "Не удалось открыть окно установки: "+err.Error())
		return
	}
	w.profileDir = dir
	w.installing = true
	w.enableInputs(hwnd, false)
	setEnabled(hwnd, idProfile, false)
	setText(hwnd, idStatus, "Установка идёт в окне SSH. Там виден ход работы и запросы OpenSSH.")
	go func() {
		w.done <- waitConsole(process)
		postMessage.Call(uintptr(hwnd), wmInstallEnded, 0, 0)
	}()
}

func (w *wizard) enableInputs(hwnd windows.Handle, enabled bool) {
	for _, id := range []int{idSSHTarget, idSSHPort, idVPNPort, idOK, idCancel} {
		setEnabled(hwnd, id, enabled)
	}
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func port(text string, defaultPort int) (int, bool) {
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

func waitConsole(process windows.Handle) error {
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

func text(hwnd windows.Handle, id uintptr) string {
	var buffer [512]uint16
	getDlgItemText.Call(uintptr(hwnd), id, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return windows.UTF16ToString(buffer[:])
}

func setText(hwnd windows.Handle, id uintptr, value string) {
	setDlgItemText.Call(uintptr(hwnd), id, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(value))))
}

func setEnabled(hwnd windows.Handle, id int, enabled bool) {
	item, _, _ := getDlgItem.Call(uintptr(hwnd), uintptr(id))
	var value uintptr
	if enabled {
		value = 1
	}
	enableWindow.Call(item, value)
}
