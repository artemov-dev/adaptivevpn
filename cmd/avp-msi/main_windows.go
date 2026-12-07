package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"adaptivevpn/internal/vpncontrol"
	"adaptivevpn/internal/wininstall"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var serviceName = vpncontrol.ServiceName

const (
	journalValue = "PendingTransaction"
	directoryACL = "O:SYG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)(A;OICI;0x120089;;;OW)"
)

type transaction struct {
	Product       string
	Owner         string
	PreviousOwner string
	Previous      *mgr.Config
	WasRunning    bool
	Legacy        bool
	Remove        bool
	NewDirectory  bool
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 || len(args) != 2 && (len(args) != 5 || args[0] != "prepare") {
		return errors.New("invalid installer arguments")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return errors.New("installer action requires LocalSystem")
	}
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, wininstall.MachineKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	product := args[1]
	dir, err := wininstall.ProgramDirectory(wininstall.Directory)
	if err != nil {
		return err
	}
	legacy, err := wininstall.ProgramDirectory(wininstall.LegacyDirectory)
	if err != nil {
		return err
	}
	tx, err := readTransaction(key)
	if err != nil {
		return err
	}
	switch args[0] {
	case "prepare", "prepare-remove":
		if tx != nil {
			return errors.New("another AdaptiveVPN installer transaction is pending")
		}
		newTx := transaction{Product: product, Remove: args[0] == "prepare-remove"}
		var caller, requested string
		if !newTx.Remove {
			if len(args) != 5 || !wininstall.SamePath(args[4], dir) {
				return errors.New("unexpected AdaptiveVPN package destination")
			}
			caller, requested = args[2], args[3]
		}
		return newTx.prepare(manager, key, dir, legacy, caller, requested)
	case "rollback", "rollback-stop", "finish", "commit":
		if tx == nil && args[0] != "finish" {
			return nil
		}
		if tx == nil || tx.Product != product {
			return errors.New("missing transaction for this AdaptiveVPN package")
		}
		switch args[0] {
		case "finish":
			return tx.finish(manager, key, dir)
		case "rollback-stop":
			service, err := openService(manager)
			if err != nil || service == nil {
				return err
			}
			defer service.Close()
			return stopService(service)
		case "rollback":
			if err := tx.rollback(manager, key, dir); err != nil {
				return err
			}
		case "commit":
			if tx.Remove {
				// Windows Installer can leave the directory after removing its
				// last file. Remove only an empty directory we verified in prepare.
				_ = os.Remove(dir)
			} else if tx.Legacy {
				removeLegacyFiles(legacy)
			}
		}
		return deleteValue(key, journalValue)
	default:
		return errors.New("unknown installer action")
	}
}

func readTransaction(key registry.Key) (*transaction, error) {
	data, _, err := key.GetBinaryValue(journalValue)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tx transaction
	if err := json.Unmarshal(data, &tx); err != nil {
		return nil, errors.New("invalid AdaptiveVPN installer transaction")
	}
	return &tx, nil
}

func (tx *transaction) prepare(manager *mgr.Mgr, key registry.Key, dir, legacy, caller, requested string) error {
	previousOwner, err := wininstall.Owner(key)
	if err != nil {
		return err
	}
	tx.PreviousOwner, tx.Owner = previousOwner, previousOwner
	service, err := openService(manager)
	if err != nil {
		return err
	}
	if service != nil {
		defer service.Close()
		config, err := service.Config()
		if err != nil {
			return err
		}
		owner, legacyService, err := recognizeService(config, dir, legacy, previousOwner)
		if err != nil || legacyService && tx.Remove {
			return errors.New("the AdaptiveVPN service belongs to another installation")
		}
		tx.Owner, tx.Legacy, tx.Previous = owner, legacyService, &config
		status, err := service.Query()
		if err != nil {
			return err
		}
		tx.WasRunning = status.State != svc.Stopped
	}
	if !tx.Remove {
		if tx.Owner == "" {
			tx.Owner, err = operatorSID(caller, requested)
			if err != nil {
				return err
			}
		} else if strings.TrimSpace(requested) != "" {
			sid, err := operatorSID(caller, requested)
			if err != nil || sid != tx.Owner {
				return errors.New("updating AdaptiveVPN requires retaining its current operator")
			}
		}
	}
	exists, err := checkInstallDirectory(dir, previousOwner != "")
	if err != nil {
		return err
	}
	tx.NewDirectory = !tx.Remove && !exists
	data, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	if err := key.SetBinaryValue(journalValue, data); err != nil {
		return err
	}
	if service != nil {
		if err := stopService(service); err != nil {
			return err
		}
	}
	if tx.NewDirectory {
		return createProtectedDirectory(dir)
	}
	return nil
}

func recognizeService(config mgr.Config, dir, legacy, previousOwner string) (string, bool, error) {
	unknown := errors.New("unrecognized AdaptiveVPN service configuration")
	args, err := windows.DecomposeCommandLine(config.BinaryPathName)
	if err != nil || len(args) != 3 || args[1] != "-service" || config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS ||
		!strings.EqualFold(config.ServiceStartName, "LocalSystem") {
		return "", false, unknown
	}
	owner, err := windows.StringToSid(args[2])
	if err != nil {
		return "", false, unknown
	}
	if previousOwner != "" && owner.String() == previousOwner && wininstall.SamePath(args[0], filepath.Join(dir, "avp-client.exe")) {
		return owner.String(), false, nil
	}
	if previousOwner == "" && wininstall.SamePath(args[0], filepath.Join(legacy, "avp-client.exe")) {
		return owner.String(), true, nil
	}
	return "", false, unknown
}

func operatorSID(caller, requested string) (string, error) {
	name := strings.TrimSpace(requested)
	if name == "" {
		name = caller
	}
	sid, err := windows.StringToSid(name)
	if err == nil {
		_, _, kind, lookupErr := sid.LookupAccount("")
		if lookupErr == nil && kind == windows.SidTypeUser && isOperatorSID(sid) {
			return sid.String(), nil
		}
	} else if sid, _, kind, lookupErr := windows.LookupSID("", name); lookupErr == nil && kind == windows.SidTypeUser && isOperatorSID(sid) {
		return sid.String(), nil
	}
	return "", errors.New("select an existing Windows user account as operator")
}

func isOperatorSID(sid *windows.SID) bool {
	return !sid.IsWellKnown(windows.WinLocalSystemSid) &&
		!sid.IsWellKnown(windows.WinLocalServiceSid) &&
		!sid.IsWellKnown(windows.WinNetworkServiceSid)
}

func checkInstallDirectory(dir string, registered bool) (bool, error) {
	attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(dir))
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !registered || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, errors.New("unexpected existing AdaptiveVPN installation directory")
	}
	security, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	expected, err := windows.SecurityDescriptorFromString(directoryACL)
	if err != nil {
		return false, err
	}
	if normalizeACL(security.String()) != normalizeACL(expected.String()) {
		return false, errors.New("unexpected permissions on the AdaptiveVPN installation directory")
	}
	return true, nil
}

func normalizeACL(value string) string {
	prefix, entries, _ := strings.Cut(value, "(")
	return strings.NewReplacer("AR", "", "AI", "").Replace(prefix) + "(" + entries
}

func createProtectedDirectory(dir string) error {
	security, err := windows.SecurityDescriptorFromString(directoryACL)
	if err != nil {
		return err
	}
	attrs := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: security}
	return windows.CreateDirectory(windows.StringToUTF16Ptr(dir), &attrs)
}

func (tx *transaction) finish(manager *mgr.Mgr, key registry.Key, dir string) error {
	if tx.Remove {
		if err := deleteService(manager); err != nil {
			return err
		}
		return deleteValue(key, wininstall.OwnerValue)
	}
	config := mgr.Config{
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal, ServiceStartName: "LocalSystem", DisplayName: serviceName,
		BinaryPathName: windows.ComposeCommandLine([]string{filepath.Join(dir, "avp-client.exe"), "-service", tx.Owner}),
	}
	if err := configureService(manager, config, true); err != nil {
		return err
	}
	return key.SetStringValue(wininstall.OwnerValue, tx.Owner)
}

func (tx *transaction) rollback(manager *mgr.Mgr, key registry.Key, dir string) error {
	var err error
	if tx.Previous == nil {
		err = deleteService(manager)
	} else {
		err = configureService(manager, *tx.Previous, tx.WasRunning)
	}
	if tx.PreviousOwner == "" {
		err = errors.Join(err, deleteValue(key, wininstall.OwnerValue))
	} else {
		err = errors.Join(err, key.SetStringValue(wininstall.OwnerValue, tx.PreviousOwner))
	}
	if tx.NewDirectory {
		if removeErr := os.Remove(dir); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}

func deleteValue(key registry.Key, name string) error {
	err := key.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

func openService(manager *mgr.Mgr) (*mgr.Service, error) {
	service, err := manager.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil, nil
	}
	return service, err
}

func deleteService(manager *mgr.Mgr) error {
	service, err := openService(manager)
	if service == nil || err != nil {
		return err
	}
	defer service.Close()
	if err := stopService(service); err != nil {
		return err
	}
	return service.Delete()
}

func configureService(manager *mgr.Mgr, config mgr.Config, start bool) error {
	service, err := openService(manager)
	if err != nil {
		return err
	}
	if service == nil {
		args, err := windows.DecomposeCommandLine(config.BinaryPathName)
		if err != nil || len(args) == 0 {
			return errors.New("invalid service image path")
		}
		service, err = manager.CreateService(serviceName, args[0], config, args[1:]...)
		if err != nil {
			return err
		}
		defer service.Close()
	} else {
		defer service.Close()
		if err := stopService(service); err != nil {
			return err
		}
		if err := service.UpdateConfig(config); err != nil {
			return err
		}
	}
	if !start {
		return nil
	}
	if err := service.Start(); err != nil {
		return err
	}
	return waitService(service, svc.Running)
}

func stopService(service *mgr.Service) error {
	status, err := service.Query()
	if err != nil || status.State == svc.Stopped {
		return err
	}
	var process windows.Handle
	if status.ProcessId != 0 {
		process, err = windows.OpenProcess(windows.SYNCHRONIZE, false, status.ProcessId)
		if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return err
		}
		if process != 0 {
			defer windows.CloseHandle(process)
		}
	}
	if status.State != svc.StopPending {
		if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
	}
	if err := waitService(service, svc.Stopped); err != nil {
		return err
	}
	if process != 0 {
		result, err := windows.WaitForSingleObject(process, 30000)
		if err != nil || result != windows.WAIT_OBJECT_0 {
			return errors.New("the AdaptiveVPN service process did not exit")
		}
	}
	return nil
}

func waitService(service *mgr.Service, expected svc.State) error {
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		status, err := service.Query()
		if err != nil || status.State == expected {
			return err
		}
		if expected == svc.Running && status.State == svc.Stopped {
			break
		}
	}
	return fmt.Errorf("AdaptiveVPN did not reach service state %d", expected)
}

func removeLegacyFiles(dir string) {
	attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(dir))
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return
	}
	for _, name := range []string{"AdaptiveVPN.exe", "AdaptiveVPN.ico", "avp-client.exe", "avp-admin.exe", "avp-setup.exe", "wintun.dll", "Wintun-LICENSE.txt"} {
		path := filepath.Join(dir, name)
		attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
		if err == nil && attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 {
			_ = os.Remove(path)
		}
	}
	_ = os.Remove(dir)
}
