package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"adaptivevpn/internal/config"
	"golang.org/x/sys/windows"
)

func selectedProfilePath() (string, error) {
	folder, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "AdaptiveVPN", "selected-profile"), nil
}

func selectedProfile() (string, error) {
	path, err := selectedProfilePath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

func rememberProfile(profile string, firstOnly bool) error {
	path, err := selectedProfilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".profile-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = fmt.Fprintln(temp, profile)
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	if !firstOnly {
		return os.Rename(temp.Name(), path)
	}
	err = os.Link(temp.Name(), path)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func rememberFirstProfile(profile string) error {
	return rememberProfile(profile, true)
}

func runServiceCommand(action string, args []string) int {
	flags := flag.NewFlagSet("avp-client "+action, flag.ContinueOnError)
	var profile string
	if action == "connect" {
		flags.StringVar(&profile, "config", "", "path to the client JSON profile")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	if err := controlVPN(action, profile); err != nil {
		fmt.Fprintln(os.Stderr, "avp-client:", err)
		return 1
	}
	return 0
}

func controlVPN(action, profile string) error {
	request := serviceRequest{Action: action}
	if action == "connect" {
		if profile == "" {
			var err error
			profile, err = selectedProfile()
			if err != nil {
				return err
			}
			if profile == "" {
				return errors.New("pass -config with a client profile or run avp-client enroll first")
			}
		}
		absolute, err := filepath.Abs(profile)
		if err != nil {
			return err
		}
		material, err := config.ReadClientMaterial(absolute)
		if err != nil {
			return err
		}
		request.Profile = absolute
		request.Material = &material
	}
	reply, err := callService(request)
	if err != nil {
		return err
	}
	if action == "connect" && reply.State == "connected" {
		if err := rememberProfile(request.Profile, false); err != nil {
			fmt.Fprintln(os.Stderr, "avp-client: could not remember the profile:", err)
		}
	}
	if action == "status" && reply.Profile == "" {
		reply.Profile, _ = selectedProfile()
	}
	fmt.Println("VPN:", reply.State)
	if reply.Profile != "" {
		fmt.Println("Profile:", reply.Profile)
	}
	if reply.Failure != "" {
		if action != "status" {
			return errors.New(reply.Failure)
		}
		fmt.Println("Last error:", reply.Failure)
	}
	return nil
}
