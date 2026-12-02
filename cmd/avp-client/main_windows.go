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
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
	"adaptivevpn/internal/windowsnet"
	"golang.org/x/sys/windows"
)

func main() {
	path := flag.String("config", "", "path to the client JSON profile")
	sessionOnly := flag.Bool("session-only", false, "test CONNECT-IP without configuring the network")
	policyCache := flag.String("policy-cache", "", "check policy delivery using a cache file dedicated to this profile")
	worker := len(os.Args) > 1 && os.Args[1] == "-network-worker"
	args := os.Args[1:]
	if worker {
		args = args[1:]
	}
	flag.CommandLine.Parse(args)
	if *path == "" || flag.NArg() != 0 || (*sessionOnly && *policyCache != "") ||
		(worker && (*sessionOnly || *policyCache != "" || !stdinIsPipe())) {
		flag.Usage()
		os.Exit(2)
	}
	log.SetOutput(io.Discard)
	if err := run(*path, *sessionOnly, *policyCache, worker); err != nil {
		fmt.Fprintln(os.Stderr, "avp-client:", err)
		os.Exit(1)
	}
}

func run(path string, sessionOnly bool, policyCache string, worker bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if policyCache == "" && stdinIsPipe() {
		go func() {
			io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}

	var err error
	switch {
	case sessionOnly || policyCache != "":
		err = runDiagnostic(ctx, path, policyCache)
	case !windows.GetCurrentProcessToken().IsElevated():
		err = errors.New("open an elevated PowerShell or Command Prompt to start the Windows tunnel")
	case worker:
		err = runWorker(ctx, path)
	default:
		err = supervise(ctx, path)
	}
	if err == context.Canceled {
		return nil
	}
	return err
}

func stdinIsPipe() bool {
	kind, err := windows.GetFileType(windows.Handle(os.Stdin.Fd()))
	return err == nil && kind == windows.FILE_TYPE_PIPE
}

func supervise(ctx context.Context, path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	child := exec.Command(executable, "-network-worker", "-config", path)
	child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	lease, err := child.StdinPipe()
	if err != nil {
		return err
	}
	defer lease.Close()
	if err := child.Start(); err != nil {
		return fmt.Errorf("start the Windows network worker: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		lease.Close()
		return <-done
	}
}

func runWorker(ctx context.Context, path string) (err error) {
	lock, err := windowsnet.Lock()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	profile, err := config.LoadClient(path)
	if err != nil {
		return err
	}
	cache := path + ".policy.json"
	doc, cached, err := connectip.CheckPolicy(ctx, profile, cache, nil)
	if err != nil {
		return err
	}
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return fmt.Errorf("open the QUIC socket: %w", err)
	}
	defer socket.Close()
	session, err := connectip.Dial(ctx, profile, socket)
	if err != nil {
		return err
	}
	defer session.Close()
	device, err := windowsnet.Open()
	if err != nil {
		return err
	}
	defer func() { joinCleanup(&err, device.Destroy()) }()
	network, err := device.Configure(ctx, profile, doc, session.Address, session.Remote.Addr())
	if err != nil {
		return err
	}
	defer func() { joinCleanup(&err, network.Close()) }()
	if !cached {
		if err := policy.Write(cache, doc); err != nil {
			return fmt.Errorf("save the applied policy: %w", err)
		}
	}
	printPolicy(doc, cached)
	fmt.Printf("AdaptiveVPN tunnel active, IPv4 %s\n", session.Address)
	return tunnel.RunClient(ctx, device, session)
}

func joinCleanup(err *error, cleanup error) {
	if cleanup == nil {
		return
	}
	*err = errors.Join(*err, cleanup)
}

func runDiagnostic(ctx context.Context, path string, policyCache string) error {
	profile, err := config.LoadClient(path)
	if err != nil {
		return err
	}
	if policyCache != "" {
		doc, cached, err := connectip.RefreshPolicy(ctx, profile, policyCache)
		if err == nil {
			printPolicy(doc, cached)
		}
		return err
	}
	session, err := connectip.Dial(ctx, profile, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	fmt.Printf("CONNECT-IP session established, IPv4 %s\n", session.Address)
	err = session.Wait(ctx)
	if closeErr := session.Close(); closeErr != nil && ctx.Err() == nil {
		return closeErr
	}
	return err
}

func printPolicy(doc policy.Document, cached bool) {
	source := "server"
	if cached {
		source = "cache"
	}
	fmt.Printf("Policy revision %d from %s, %d IPv4 prefixes, %d excluded Android packages\n",
		doc.Revision, source, len(doc.RUIPv4), len(doc.ExcludedApps))
}
