package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"adaptivevpn/internal/setup"
)

// The release workflow sets the default to the immutable GHCR image reference.
var releaseImage string

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	action := args[0]
	switch action {
	case "setup", "status", "logs", "start", "stop", "restart", "update":
	case "-h", "-help", "--help":
		usage()
		return 0
	default:
		usage()
		return 2
	}
	flags := flag.NewFlagSet("avp-admin "+action, flag.ExitOnError)
	var opts setup.Options
	var version string
	flags.StringVar(&opts.Executable, "ssh", os.Getenv("AVP_SSH"), "SSH executable, defaults to ssh (use ssh.exe for Windows keys from WSL)")
	flags.IntVar(&opts.SSHPort, "ssh-port", 0, "SSH port override")
	flags.StringVar(&opts.IdentityFile, "identity", "", "SSH private key path override")
	flags.StringVar(&opts.KnownHosts, "known-hosts", "", "known_hosts file override")
	flags.BoolVar(&opts.Batch, "batch", false, "disable SSH prompts and use passwordless sudo")
	if action == "update" {
		flags.StringVar(&version, "version", "", "server release version, for example 0.1.1")
	}
	if action == "setup" {
		flags.StringVar(&opts.Image, "image", releaseImage, "Docker image with an explicit tag or digest")
		flags.StringVar(&opts.VPNHost, "vpn-host", "", "public IPv4 address or name, defaults to the SSH HostName")
		flags.IntVar(&opts.VPNPort, "port", 443, "public UDP port for the VPN")
		flags.StringVar(&opts.Output, "output", "avp-profile", "local directory for the owner's profile and private key")
		flags.StringVar(&opts.DNS, "dns", "9.9.9.9", "IPv4 DNS server inside the tunnel")
	}
	_ = flags.Parse(args[1:])
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	opts.Destination = flags.Arg(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if action != "setup" {
		if err := setup.Manage(ctx, opts.SSHOptions, action, version, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		return 0
	}
	if opts.Image == "" {
		fmt.Fprintln(os.Stderr, "avp-admin: specify -image when building from source")
		return 2
	}
	profile, err := setup.Run(ctx, opts, os.Stdin, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "avp-admin:", err)
		return 1
	}
	fmt.Println("Setup complete. Owner profile:", profile)
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: avp-admin {setup|status|logs|start|stop|restart|update} [options] [user@]host")
}
