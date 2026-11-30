package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/transport/connectip"
)

func main() {
	path := flag.String("config", "", "path to the server JSON configuration")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	// The upstream packet parser can log tunneled addresses via the default logger.
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path); err != nil {
		fmt.Fprintln(os.Stderr, "avp-server:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path string) error {
	profile, err := config.LoadServer(path)
	if err != nil {
		return err
	}
	socket, err := net.ListenPacket("udp", profile.Listen)
	if err != nil {
		return err
	}
	defer socket.Close()
	fmt.Printf("AdaptiveVPN listening on %s/UDP\n", socket.LocalAddr())
	return connectip.Serve(ctx, socket, profile)
}
