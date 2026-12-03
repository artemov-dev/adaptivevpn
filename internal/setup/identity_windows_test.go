package setup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsOwnerIdentityPersistsInPrivateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "owner")
	first, err := loadOwner(dir, "https://vpn.example.test")
	if err != nil {
		t.Fatal(err)
	}
	second, err := loadOwner(dir, "https://vpn.example.test")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.key, second.key) {
		t.Fatal("repeated setup changed the owner's private key")
	}
	if _, err := loadOwner(dir, "https://other.example.test"); err == nil {
		t.Fatal("setup reused a profile bound to another endpoint")
	}
}

func TestWindowsOwnerRejectsDirectoryWithOtherAccounts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOwner(dir, "https://vpn.example.test"); err == nil || !strings.Contains(err.Error(), "grants access to other Windows accounts") {
		t.Fatalf("shared profile directory was not rejected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "device.key")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected key lookup after rejecting the directory: %v", err)
	}
}
