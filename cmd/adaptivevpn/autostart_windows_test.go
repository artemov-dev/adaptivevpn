package main

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestAutoConnectRegistration(t *testing.T) {
	// Redirect HKCU in this test process so it cannot change the user's Run key.
	branch := fmt.Sprintf(`Software\AdaptiveVPN\StartupTest-%d`, os.Getpid())
	root, _, err := registry.CreateKey(registry.CURRENT_USER, branch, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, branch)
	defer root.Close()
	advapi := windows.NewLazySystemDLL("advapi32.dll")
	override := advapi.NewProc("RegOverridePredefKey")
	deleteTree := advapi.NewProc("RegDeleteTreeW")
	rootID := uint32(registry.CURRENT_USER)
	currentUser := uintptr(int32(rootID))
	if code, _, _ := override.Call(currentUser, uintptr(root)); code != 0 {
		t.Fatalf("redirect HKCU for test: %d", code)
	}
	defer func() {
		if code, _, _ := override.Call(currentUser, 0); code != 0 {
			t.Errorf("restore HKCU after test: %d", code)
		}
		if code, _, _ := deleteTree.Call(uintptr(root), 0); code != 0 {
			t.Errorf("remove temporary registry data: %d", code)
		}
	}()

	check := func(want bool) {
		t.Helper()
		enabled, err := autoConnectEnabled()
		if err != nil || enabled != want {
			t.Fatalf("autostart = %t, want %t (error %v)", enabled, want, err)
		}
	}
	check(false)
	if err := setAutoConnect(true); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := setAutoConnect(false); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := setAutoConnect(false); err != nil {
		t.Fatal(err)
	}
}
