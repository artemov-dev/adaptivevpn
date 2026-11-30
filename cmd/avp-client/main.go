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
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
)

func main() {
	linuxnet.HandleWorker()
	path := flag.String("config", "", "path to the client JSON profile")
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
	if err := run(ctx, *path, *sessionOnly); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "avp-client:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path string, sessionOnly bool) error {
	profile, err := config.LoadClient(path)
	if err != nil {
		return err
	}
	var socket net.PacketConn
	var outerPort uint16
	if !sessionOnly {
		outer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
		if err != nil {
			return fmt.Errorf("open the QUIC socket: %w", err)
		}
		defer outer.Close()
		socket = outer
		outerPort = outer.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	}
	session, err := connectip.Dial(ctx, profile, socket)
	if err != nil {
		return err
	}
	defer session.Close()
	if sessionOnly {
		fmt.Printf("CONNECT-IP session established, IPv4 %s\n", session.Address)
		err = session.Wait(ctx)
		if closeErr := session.Close(); closeErr != nil && ctx.Err() == nil {
			err = closeErr
		}
	} else {
		network, err := linuxnet.ActivateClient(profile, session.Address, session.Remote, outerPort)
		if err != nil {
			return err
		}
		ctx, cancel := network.Context(ctx)
		defer cancel()
		fmt.Printf("AdaptiveVPN tunnel active, IPv4 %s\n", session.Address)
		if err := tunnel.RunClient(ctx, network, session); err != nil {
			return err
		}
	}
	if err == nil || ctx.Err() != nil {
		fmt.Println("CONNECT-IP session closed")
	}
	return err
}
