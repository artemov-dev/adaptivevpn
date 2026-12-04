package main

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/setup"
	qrcode "github.com/skip2/go-qrcode"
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
	var policyCommand string
	var deviceCommand string
	var inviteCommand string
	switch action {
	case "setup", "status", "logs", "start", "stop", "restart", "update", "uninstall":
	case "target":
		return runTarget(args[1:])
	case "invite":
		if len(args) < 2 || (args[1] != "create" && args[1] != "enable") {
			usage()
			return 2
		}
		inviteCommand = args[1]
		args = args[1:]
	case "device":
		if len(args) < 2 || (args[1] != "list" && args[1] != "revoke") {
			usage()
			return 2
		}
		deviceCommand = args[1]
		args = args[1:]
	case "policy":
		if len(args) < 2 {
			usage()
			return 2
		}
		policyCommand = args[1]
		args = args[1:]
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
	var policyDate string
	var inviteName string
	var inviteQR string
	var enrollmentPool string
	var pauseOnError bool
	var deviceID string
	inviteTTL := enrollment.DefaultTTL
	flags.StringVar(&opts.Executable, "ssh", os.Getenv("AVP_SSH"), "SSH executable, defaults to ssh (use ssh.exe for Windows keys from WSL)")
	flags.IntVar(&opts.SSHPort, "ssh-port", 0, "SSH port override")
	flags.StringVar(&opts.IdentityFile, "identity", "", "SSH private key path override")
	flags.StringVar(&opts.KnownHosts, "known-hosts", "", "known_hosts file override")
	flags.BoolVar(&opts.Batch, "batch", false, "disable SSH prompts and use passwordless sudo")
	if action == "update" {
		flags.StringVar(&version, "version", "", "server release version, for example 0.1.1")
	}
	if policyCommand == "refresh-ru" {
		flags.StringVar(&policyDate, "date", "", "RU snapshot date (YYYY-MM-DD)")
	}
	if inviteCommand == "create" {
		flags.StringVar(&inviteName, "name", "", "device name")
		flags.DurationVar(&inviteTTL, "ttl", enrollment.DefaultTTL, "invitation validity")
		flags.StringVar(&inviteQR, "qr", "", "save the invitation as a new PNG file instead of printing it")
	}
	if inviteCommand == "enable" {
		flags.StringVar(&enrollmentPool, "pool", "10.73.1.0/29", "private IPv4 device pool")
		flags.StringVar(&opts.DNS, "dns", "9.9.9.9", "IPv4 DNS server for invited devices")
	}
	if deviceCommand == "revoke" {
		flags.StringVar(&deviceID, "id", "", "full certificate SHA-256 ID from device list")
	}
	if action == "setup" {
		flags.BoolVar(&pauseOnError, "pause-on-error", false, "wait for Enter on an installation error")
		flags.StringVar(&opts.Image, "image", releaseImage, "Docker image with an explicit tag or digest")
		flags.StringVar(&opts.VPNHost, "vpn-host", "", "public IPv4 address or name, defaults to the SSH HostName")
		flags.IntVar(&opts.VPNPort, "port", 443, "public UDP port for the VPN")
		flags.StringVar(&opts.Output, "output", "avp-profile", "local directory for the owner's profile and private key")
		flags.StringVar(&opts.DNS, "dns", "9.9.9.9", "IPv4 DNS server inside the tunnel")
	}
	_ = flags.Parse(args[1:])
	positional := flags.Args()
	policyArgument := policyDate
	switch policyCommand {
	case "add-app", "remove-app":
		if len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "avp-admin: specify the Android package name")
			return 2
		}
		policyArgument = positional[len(positional)-1]
		positional = positional[:len(positional)-1]
	case "refresh-ru":
		if len(positional) == 2 {
			if policyDate != "" {
				fmt.Fprintln(os.Stderr, "avp-admin: specify the RU snapshot date once")
				return 2
			}
			policyArgument = positional[1]
			positional = positional[:1]
		}
	}
	if len(positional) > 1 {
		flags.Usage()
		return 2
	}
	if len(positional) == 1 {
		opts.Destination = positional[0]
	} else {
		var err error
		opts.Destination, err = setup.DefaultTarget()
		if err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		if opts.Destination == "" {
			fmt.Fprintln(os.Stderr, "avp-admin: specify the VPS or set a default with avp-admin target set <host>")
			return 2
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if inviteCommand == "enable" {
		if err := setup.EnableEnrollment(ctx, opts.SSHOptions, enrollmentPool, opts.DNS, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		return 0
	}
	if inviteCommand == "create" {
		var captured bytes.Buffer
		var output io.Writer = os.Stdout
		if inviteQR != "" {
			output = &captured
		}
		if err := setup.CreateInvitation(ctx, opts.SSHOptions, inviteName, inviteTTL, os.Stdin, output, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		if inviteQR != "" {
			if err := saveInvitationQR(inviteQR, strings.TrimSpace(captured.String())); err != nil {
				fmt.Fprintln(os.Stderr, "avp-admin:", err)
				return 1
			}
			fmt.Fprintln(os.Stdout, "Invitation QR saved:", inviteQR)
		}
		return 0
	}
	if action == "policy" {
		if err := setup.ManagePolicy(ctx, opts.SSHOptions, policyCommand, policyArgument, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		return 0
	}
	if action == "device" {
		if err := setup.ManageDevices(ctx, opts.SSHOptions, deviceCommand, deviceID, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		return 0
	}
	if action != "setup" {
		if err := setup.Manage(ctx, opts.SSHOptions, action, version, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "avp-admin:", err)
			return 1
		}
		return 0
	}
	return runSetup(ctx, opts, pauseOnError)
}

func runTarget(args []string) int {
	var message string
	var err error
	switch {
	case len(args) == 2 && args[0] == "set":
		err = setup.SetDefaultTarget(args[1])
		message = "Default VPS: " + args[1]
	case len(args) == 1 && args[0] == "show":
		var target string
		target, err = setup.DefaultTarget()
		if target == "" {
			message = "No default VPS configured."
		} else {
			message = "Default VPS: " + target
		}
	case len(args) == 1 && args[0] == "clear":
		err = setup.ClearDefaultTarget()
		message = "Default VPS cleared."
	default:
		fmt.Fprintln(os.Stderr, "Usage: avp-admin target set <host> | target show | target clear")
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "avp-admin:", err)
		return 1
	}
	fmt.Println(message)
	return 0
}

func runSetup(ctx context.Context, opts setup.Options, pauseOnError bool) (code int) {
	if pauseOnError {
		defer func() {
			if code != 0 {
				fmt.Fprint(os.Stderr, "\nPress Enter to return to the setup wizard. ")
				_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
			}
		}()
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

func saveInvitationQR(path, link string) error {
	if !strings.HasPrefix(link, "adaptivevpn://invite#") || strings.ContainsAny(link, " \r\n\t") {
		return fmt.Errorf("server did not return an invitation link")
	}
	// An integer scale gives every module the same width, including in dense invitations.
	png, err := qrcode.Encode(link, qrcode.Low, -8)
	if err != nil {
		return fmt.Errorf("invitation is too long for QR; issue a link without -qr")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(png)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("could not save the invitation QR")
	}
	return nil
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: avp-admin target set <host> | target show | target clear")
	fmt.Fprintln(os.Stderr, "       avp-admin {setup|status|logs|start|stop|restart|update|uninstall} [options] [host]")
	fmt.Fprintln(os.Stderr, "       avp-admin policy {show|list-apps|refresh-status|enable-refresh|disable-refresh} [SSH options] [host]")
	fmt.Fprintln(os.Stderr, "       avp-admin policy refresh-ru [-date YYYY-MM-DD] [SSH options] [host]")
	fmt.Fprintln(os.Stderr, "       avp-admin policy {add-app|remove-app} [SSH options] [host] <package>")
	fmt.Fprintln(os.Stderr, "       avp-admin invite create -name <device> [-ttl 30m] [-qr invitation.png] [SSH options] [host]")
	fmt.Fprintln(os.Stderr, "       avp-admin invite enable [-pool 10.73.1.0/29] [-dns 9.9.9.9] [SSH options] [host]")
	fmt.Fprintln(os.Stderr, "       avp-admin device list [SSH options] [host]")
	fmt.Fprintln(os.Stderr, "       avp-admin device revoke -id <device ID> [SSH options] [host]")
	fmt.Fprintln(os.Stderr, "A host may be an SSH alias or [user@]host. Omit it to use the saved default VPS.")
}
