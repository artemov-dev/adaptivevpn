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

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/linuxnet"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
)

func main() {
	linuxnet.HandleWorker()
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

func run(ctx context.Context, path string, sessionOnly bool) error {
	profile, err := config.LoadServer(path)
	if err != nil {
		return err
	}
	socket, err := net.ListenPacket("udp", profile.Listen)
	if err != nil {
		return err
	}
	defer socket.Close()
	if sessionOnly {
		fmt.Printf("AdaptiveVPN listening on %s/UDP\n", socket.LocalAddr())
		return connectip.Serve(ctx, socket, profile, nil)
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
	serveErr := connectip.Serve(ctx, socket, profile, router.Forward)
	cleanupErr := network.Close()
	dispatchErr := <-dispatch
	if errors.Is(dispatchErr, os.ErrClosed) {
		dispatchErr = nil
	}
	return errors.Join(serveErr, dispatchErr, cleanupErr)
}
