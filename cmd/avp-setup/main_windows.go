package main

import (
	"os"
	"runtime"
	"strings"
	"unsafe"

	"adaptivevpn/internal/setup"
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
	sshPort, ok := setup.DesktopPort(text(hwnd, idSSHPort), 0)
	if !ok {
		setText(hwnd, idStatus, "Укажите SSH-порт от 1 до 65535 или оставьте поле пустым.")
		return
	}
	vpnPort, ok := setup.DesktopPort(text(hwnd, idVPNPort), 443)
	if !ok {
		setText(hwnd, idStatus, "Укажите UDP-порт VPN от 1 до 65535.")
		return
	}

	dir, process, err := setup.StartDesktopInstall(target, sshPort, vpnPort)
	if err != nil {
		setText(hwnd, idStatus, err.Error())
		return
	}
	w.profileDir = dir
	w.installing = true
	w.enableInputs(hwnd, false)
	setEnabled(hwnd, idProfile, false)
	setText(hwnd, idStatus, "Установка идёт в окне SSH. Там виден ход работы и запросы OpenSSH.")
	go func() {
		w.done <- setup.WaitDesktopInstall(process)
		postMessage.Call(uintptr(hwnd), wmInstallEnded, 0, 0)
	}()
}

func (w *wizard) enableInputs(hwnd windows.Handle, enabled bool) {
	for _, id := range []int{idSSHTarget, idSSHPort, idVPNPort, idOK, idCancel} {
		setEnabled(hwnd, id, enabled)
	}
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
