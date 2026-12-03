//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/linuxnet"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
)

func main() {
	linuxnet.HandleWorker()
	if len(os.Args) > 1 && os.Args[1] == "invite" {
		if err := createInvite(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "avp-server invite:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "device" {
		if err := manageDevices(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "avp-server device:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "policy" {
		flags := flag.NewFlagSet("avp-server policy", flag.ExitOnError)
		dir := flags.String("dir", "/etc/adaptivevpn/policy", "directory for the routing policy")
		_ = flags.Parse(os.Args[2:])
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := policy.Admin(ctx, *dir, flags.Args(), os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "avp-server policy:", err)
			os.Exit(1)
		}
		return
	}
	path := flag.String("config", "", "path to the server JSON configuration")
	sessionOnly := flag.Bool("session-only", false, "test CONNECT-IP without configuring the network")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	// The upstream packet parser can log tunneled addresses via the default logger.
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path, *sessionOnly); err != nil {
		fmt.Fprintln(os.Stderr, "avp-server:", err)
		os.Exit(1)
	}
}

func createInvite(args []string) error {
	flags := flag.NewFlagSet("avp-server invite", flag.ContinueOnError)
	path := flags.String("config", "/etc/adaptivevpn/config.json", "path to the server JSON configuration")
	name := flags.String("name", "", "device name")
	ttl := flags.Duration("ttl", enrollment.DefaultTTL, "invitation validity")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected invitation arguments")
	}
	profile, err := config.LoadServer(*path)
	if err != nil {
		return err
	}
	service, err := enrollment.Open(profile)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	link, err := service.Create(ctx, *name, *ttl)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, link)
	return err
}

func manageDevices(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("avp-server device", flag.ContinueOnError)
	path := flags.String("config", "/etc/adaptivevpn/config.json", "path to the server JSON configuration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	action := flags.Arg(0)
	if (action != "list" || flags.NArg() != 1) && (action != "revoke" || flags.NArg() != 2) {
		return errors.New("use device [-config path] list or device [-config path] revoke <device ID>")
	}
	profile, err := config.LoadServer(*path)
	if err != nil {
		return err
	}
	registry, err := enrollment.OpenRegistry(profile.Enrollment)
	if err != nil {
		return err
	}
	if action == "revoke" {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		device, err := registry.Revoke(ctx, flags.Arg(1))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(output, "Device %s revoked at %s\n", device.ID, device.RevokedAt.Format(time.RFC3339))
		return err
	}
	devices, err := registry.List()
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(output, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tIPV4\tSTATE\tREVOKED_AT_UTC")
	for _, device := range devices {
		state, revoked := "registered", "-"
		if device.RevokedAt != nil {
			state, revoked = "revoked", device.RevokedAt.Format(time.RFC3339)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", device.ID, device.Name, device.IPv4, state, revoked)
	}
	return table.Flush()
}

func run(ctx context.Context, path string, sessionOnly bool) error {
	profile, err := config.LoadServer(path)
	if err != nil {
		return err
	}
	var registration connectip.Enrollment
	if profile.Enrollment != nil {
		service, err := enrollment.Open(profile)
		if err != nil {
			return err
		}
		registration = service
	}
	socket, err := net.ListenPacket("udp", profile.Listen)
	if err != nil {
		return err
	}
	defer socket.Close()
	if sessionOnly {
		fmt.Printf("AdaptiveVPN listening on %s/UDP\n", socket.LocalAddr())
		return connectip.ServeWithEnrollment(ctx, socket, profile, nil, registration)
	}
	network, err := linuxnet.ActivateServer(profile)
	if err != nil {
		return err
	}
	ctx, cancel := network.Context(ctx)
	defer cancel()
	router := tunnel.NewRouter(network)
	dispatch := make(chan error, 1)
	go func() {
		dispatch <- router.Dispatch()
		cancel()
	}()

	fmt.Printf("AdaptiveVPN listening on %s/UDP\n", socket.LocalAddr())
	serveErr := connectip.ServeWithEnrollment(ctx, socket, profile, router.Forward, registration)
	cleanupErr := network.Close()
	dispatchErr := <-dispatch
	if errors.Is(dispatchErr, os.ErrClosed) {
		dispatchErr = nil
	}
	return errors.Join(serveErr, dispatchErr, cleanupErr)
}
