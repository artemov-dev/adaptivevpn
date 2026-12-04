package main

import (
	"bufio"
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
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/reconnect"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
	"adaptivevpn/internal/windowsnet"
	"golang.org/x/sys/windows"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "connect", "status", "disconnect":
			os.Exit(runServiceCommand(os.Args[1], os.Args[2:]))
		case "-service", "-service-worker":
			if err := runServiceMode(os.Args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, "avp-client:", err)
				os.Exit(1)
			}
			return
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "enroll" {
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "Usage: avp-client enroll (reads the invitation from the console or standard input)")
			os.Exit(2)
		}
		if err := enroll(); err != nil {
			fmt.Fprintln(os.Stderr, "avp-client:", err)
			os.Exit(1)
		}
		return
	}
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

func enroll() error {
	folder, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return fmt.Errorf("locate the Windows user profile: %w", err)
	}
	link, err := readInvitation()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	path, err := enrollment.Import(ctx, link, filepath.Join(folder, "AdaptiveVPN", "Profiles"))
	if err != nil {
		return err
	}
	fmt.Printf("Profile ready: %s\n", path)
	if err := rememberFirstProfile(path); err != nil {
		fmt.Fprintln(os.Stderr, "avp-client:", err)
	}
	fmt.Printf("Connect with the Windows service: avp-client connect -config \"%s\"\n", path)
	fmt.Printf("Connect in an administrator terminal: avp-client -config \"%s\"\n", path)
	return nil
}

func readInvitation() (string, error) {
	handle := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if windows.GetConsoleMode(handle, &mode) == nil {
		if err := windows.SetConsoleMode(handle, mode&^windows.ENABLE_ECHO_INPUT); err != nil {
			return "", errors.New("cannot hide the invitation in the console")
		}
		defer windows.SetConsoleMode(handle, mode)
		fmt.Fprint(os.Stderr, "Paste the AdaptiveVPN invitation and press Enter: ")
		defer fmt.Fprintln(os.Stderr)
	}
	reader := bufio.NewReader(io.LimitReader(os.Stdin, enrollment.MaxLinkLength+3))
	link, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", errors.New("could not read the invitation")
	}
	return link, nil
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
	profile, err := config.LoadClient(path)
	if err != nil {
		return err
	}
	return runNetwork(ctx, profile, path+".policy.json")
}

func runNetwork(ctx context.Context, profile config.Client, cache string) (err error) {
	lock, err := windowsnet.Lock()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	guard, err := windowsnet.BlockOutboundIPv6()
	if err != nil {
		return err
	}
	defer func() {
		if cleanup := guard.Close(); cleanup != nil {
			err = fmt.Errorf("release the IPv6 firewall session: %w", cleanup)
		}
	}()
	return reconnect.Run(ctx, func(ctx context.Context, ready func()) error {
		return runAttempt(ctx, profile, cache, ready)
	}, func(delay time.Duration) {
		fmt.Printf("AdaptiveVPN reconnecting in %s\n", delay)
	})
}

func runAttempt(ctx context.Context, profile config.Client, cache string, ready func()) (err error) {
	policySocket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return fmt.Errorf("open the routing policy socket: %w", err)
	}
	doc, cached, err := connectip.CheckPolicy(ctx, profile, cache, policySocket)
	policySocket.Close()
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
	device, err := windowsnet.Open(ctx)
	if err != nil {
		return err
	}
	network, err := device.Configure(ctx, profile, doc, session.Address, session.Remote.Addr())
	defer func() {
		var routeErr error
		if network != nil {
			routeErr = network.Close()
		}
		if cleanup := errors.Join(routeErr, device.Destroy()); cleanup != nil {
			err = fmt.Errorf("restore Windows networking: %w", cleanup)
		}
	}()
	if err != nil {
		return err
	}
	if !cached {
		if err := policy.Write(cache, doc); err != nil {
			return fmt.Errorf("save the applied policy: %w", err)
		}
	}
	printPolicy(doc, cached)
	fmt.Printf("AdaptiveVPN tunnel active, IPv4 %s\n", session.Address)
	ready()
	attempt, stop := reconnect.WatchNetwork(ctx, network.Changed)
	defer stop()
	relay, stopPolicy := session.WatchPolicy(attempt, doc, cached, cache, network.ApplyPolicy, func(active policy.Document, err error) {
		if err != nil {
			fmt.Fprintf(os.Stderr, "AdaptiveVPN kept policy revision %d: %v\n", active.Revision, err)
			return
		}
		printPolicy(active, false)
	})
	err = tunnel.RunClient(relay, device, session)
	if policyErr := stopPolicy(); policyErr != nil {
		return policyErr
	}
	if err == nil && errors.Is(context.Cause(attempt), reconnect.ErrNetworkChanged) {
		return reconnect.ErrNetworkChanged
	}
	return err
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
