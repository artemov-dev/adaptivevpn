package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"adaptivevpn/internal/vpncontrol"
)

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
	ctx := context.Background()
	var reply vpncontrol.Reply
	var err error
	if action == "connect" {
		if profile == "" {
			profile, err = vpncontrol.SelectedProfile()
			if err != nil {
				return err
			}
			if profile == "" {
				return errors.New("pass -config with a client profile or run avp-client enroll first")
			}
		}
		reply, err = vpncontrol.Connect(ctx, profile)
	} else {
		reply, err = vpncontrol.Call(ctx, vpncontrol.Request{Action: action})
	}
	if err != nil {
		return err
	}
	if action == "connect" && reply.State == "connected" {
		if err := vpncontrol.SaveProfile(reply.Profile, false); err != nil {
			fmt.Fprintln(os.Stderr, "avp-client: could not remember the profile:", err)
		}
	}
	if action == "status" && reply.Profile == "" {
		reply.Profile, _ = vpncontrol.SelectedProfile()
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
