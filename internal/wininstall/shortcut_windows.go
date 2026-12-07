package wininstall

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func removeLegacyShortcut(user, machine string) bool {
	desktop, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0)
	if err != nil {
		return false
	}
	path := filepath.Join(desktop, "AdaptiveVPN.lnk")
	attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
	if err != nil || attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return false
	}
	target := shortcutTarget(path)
	userMatch := SamePath(target, filepath.Join(user, "AdaptiveVPN.exe"))
	if userMatch || SamePath(target, filepath.Join(machine, "AdaptiveVPN.exe")) {
		_ = os.Remove(path)
	}
	return userMatch
}

// Use the shell link and persistence interfaces to inspect a shortcut without
// launching its target or resolving it through the network.
func shortcutTarget(path string) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := windows.NewLazySystemDLL("ole32.dll")
	if result, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2); int32(result) < 0 {
		return ""
	}
	defer ole.NewProc("CoUninitialize").Call()
	shellLink, _ := windows.GUIDFromString("{00021401-0000-0000-C000-000000000046}")
	linkInterface, _ := windows.GUIDFromString("{000214F9-0000-0000-C000-000000000046}")
	persistInterface, _ := windows.GUIDFromString("{0000010B-0000-0000-C000-000000000046}")
	var link, persist *comObject
	result, _, _ := ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&shellLink)), 0, 1,
		uintptr(unsafe.Pointer(&linkInterface)), uintptr(unsafe.Pointer(&link)))
	if int32(result) < 0 {
		return ""
	}
	defer link.call(2) // Release
	if int32(link.call(0, uintptr(unsafe.Pointer(&persistInterface)), uintptr(unsafe.Pointer(&persist)))) < 0 {
		return ""
	}
	defer persist.call(2)
	if int32(persist.call(5, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(path))), 0)) < 0 { // IPersistFile.Load
		return ""
	}
	var buffer [32768]uint16
	if int32(link.call(3, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 0, 4)) < 0 { // GetPath, SLGP_RAWPATH
		return ""
	}
	return windows.UTF16ToString(buffer[:])
}

type comObject struct{ methods *[6]uintptr }

func (object *comObject) call(index int, args ...uintptr) uintptr {
	result, _, _ := syscall.SyscallN(object.methods[index], append([]uintptr{uintptr(unsafe.Pointer(object))}, args...)...)
	return result
}
