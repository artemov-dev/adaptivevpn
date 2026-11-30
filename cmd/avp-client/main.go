package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/transport/connectip"
)

func main() {
	path := flag.String("config", "", "path to the client JSON profile")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	// The upstream packet parser can log tunneled addresses via the default logger.
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "avp-client:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path string) error {
	profile, err := config.LoadClient(path)
	if err != nil {
		return err
	}
	session, err := connectip.Dial(ctx, profile)
	if err != nil {
		return err
	}
	defer session.Close()
	fmt.Printf("CONNECT-IP session established, IPv4 %s\n", session.Address)
	err = session.Wait(ctx)
	if err == nil || ctx.Err() != nil {
		fmt.Println("CONNECT-IP session closed")
	}
	return err
}
