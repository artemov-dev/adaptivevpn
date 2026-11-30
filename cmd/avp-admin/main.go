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
	if len(os.Args) < 2 || os.Args[1] != "setup" {
		fmt.Fprintln(os.Stderr, "Usage: avp-admin setup [options] [user@]host")
		os.Exit(2)
	}
	flags := flag.NewFlagSet("avp-admin setup", flag.ExitOnError)
	var opts setup.Options
	flags.StringVar(&opts.Image, "image", releaseImage, "Docker image with an explicit tag or digest")
	flags.StringVar(&opts.VPNHost, "vpn-host", "", "public IPv4 address or name, defaults to the SSH HostName")
	flags.IntVar(&opts.VPNPort, "port", 443, "public UDP port for the VPN")
	flags.IntVar(&opts.SSHPort, "ssh-port", 0, "SSH port override")
	flags.StringVar(&opts.IdentityFile, "identity", "", "SSH private key path override")
	flags.StringVar(&opts.KnownHosts, "known-hosts", "", "known_hosts file override")
	flags.StringVar(&opts.Output, "output", "avp-profile", "local directory for the owner's profile and private key")
	flags.StringVar(&opts.DNS, "dns", "9.9.9.9", "IPv4 DNS server inside the tunnel")
	flags.BoolVar(&opts.Batch, "batch", false, "disable SSH prompts and use passwordless sudo")
	_ = flags.Parse(os.Args[2:])
	if flags.NArg() != 1 {
		flags.Usage()
		os.Exit(2)
	}
	if opts.Image == "" {
		fmt.Fprintln(os.Stderr, "avp-admin: specify -image when building from source")
		os.Exit(2)
	}
	opts.Destination = flags.Arg(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	profile, err := setup.Run(ctx, opts, os.Stdin, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "avp-admin:", err)
		os.Exit(1)
	}
	fmt.Println("Setup complete. Owner profile:", profile)
}
