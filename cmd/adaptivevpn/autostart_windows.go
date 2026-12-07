package main

import (
	"context"
	"errors"
	"os"
	"time"

	"adaptivevpn/internal/vpncontrol"
	"adaptivevpn/internal/wininstall"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKey          = `Software\Microsoft\Windows\CurrentVersion\Run`
	runEntry        = "AdaptiveVPN"
	autoConnectFlag = "--auto-connect"
)

func startupCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	command := `"` + exe + `" ` + autoConnectFlag
	utf16, err := windows.UTF16FromString(command)
	if err != nil || len(utf16) > 261 {
		return "", errors.New("путь к приложению слишком длинный для автозапуска")
	}
	return command, nil
}

func autoConnectEnabled() (bool, error) {
	if wininstall.IsInstalledExecutable() {
		return wininstall.AutoConnectEnabled()
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	entry, _, err := key.GetStringValue(runEntry)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	command, err := startupCommand()
	return entry == command, err
}

func setAutoConnect(enabled bool) error {
	if wininstall.IsInstalledExecutable() {
		return wininstall.SetAutoConnect(enabled)
	}
	if enabled {
		command, err := startupCommand()
		if err != nil {
			return err
		}
		key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer key.Close()
		return key.SetStringValue(runEntry, command)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.DeleteValue(runEntry); !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func connectAtLogon() error {
	enabled, err := autoConnectEnabled()
	if err != nil || !enabled {
		return err
	}
	profile, err := vpncontrol.SelectedProfile()
	if err != nil || profile == "" {
		return err
	}
	wait, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		status, err := vpncontrol.Call(wait, vpncontrol.Request{Action: "status"})
		if err == nil {
			if status.State != "disconnected" && status.State != "failed" {
				return nil
			}
			reply, err := vpncontrol.Connect(context.Background(), profile)
			if err == nil && reply.Failure != "" {
				return errors.New(reply.Failure)
			}
			return err
		}
		select {
		case <-wait.Done():
			return err
		case <-ticker.C:
		}
	}
}
