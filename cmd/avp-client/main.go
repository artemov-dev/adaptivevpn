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
	if len(os.Args) > 1 && os.Args[1] == "enroll" {
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "Usage: avp-client enroll (reads the invitation from the terminal or standard input)")
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := enroll(ctx)
		stop()
		if err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "avp-client:", err)
			os.Exit(1)
		}
		return
	}
	path := flag.String("config", "", "path to the client JSON profile")
	sessionOnly := flag.Bool("session-only", false, "test CONNECT-IP without configuring the network")
	replaceSession := flag.Bool("replace-session", false, "request replacement of the CONNECT-IP session for this device")
	policyCache := flag.String("policy-cache", "", "check policy delivery using a cache file dedicated to this profile")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 || (*policyCache != "" && (*sessionOnly || *replaceSession)) {
		flag.Usage()
		os.Exit(2)
	}
	// The upstream packet parser can log tunneled addresses via the default logger.
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path, *sessionOnly, *replaceSession, *policyCache); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "avp-client:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path string, sessionOnly, replaceSession bool, policyCache string) error {
	profile, err := config.LoadClient(path)
	if err != nil {
		return err
	}
	if policyCache != "" {
		doc, cached, err := connectip.RefreshPolicy(ctx, profile, policyCache)
		if err != nil {
			return err
		}
		source := "server"
		if cached {
			source = "cache"
		}
		fmt.Printf("Policy revision %d from %s, %d IPv4 prefixes, %d excluded Android packages\n",
			doc.Revision, source, len(doc.RUIPv4), len(doc.ExcludedApps))
		return nil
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
	session, err := connectip.DialWithOptions(ctx, profile, socket, connectip.DialOptions{ReplaceSession: replaceSession})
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
