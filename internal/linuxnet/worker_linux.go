package linuxnet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"syscall"

	"adaptivevpn/internal/config"
	"golang.org/x/sys/unix"
)

const workerArgument = "-internal-network-worker"

type networkSetup struct {
	Client    bool
	Address   netip.Prefix
	Remote    netip.AddrPort
	OuterPort uint16
	DNS       []netip.Addr
	MTU       int
	Devices   []netip.Addr
	Pool      netip.Prefix
}

func (s networkSetup) validate() error {
	if !s.Client {
		if s.Pool.IsValid() && !config.ValidEnrollmentPool(s.Pool) {
			return errors.New("invalid server enrollment IPv4 pool")
		}
		for _, address := range s.Devices {
			if !config.IsTunnelIPv4(address) {
				return errors.New("invalid server device address")
			}
		}
		return nil
	}
	if s.Address.Bits() != 32 || !config.IsTunnelIPv4(s.Address.Addr()) || s.MTU < 576 || s.MTU > config.DefaultMTU {
		return errors.New("invalid IPv4 tunnel address or MTU")
	}
	if !s.Remote.Addr().Is4() || s.Remote.Addr().IsLoopback() || s.Remote.Port() == 0 {
		return errors.New("tunnel mode requires a non-loopback IPv4 VPN endpoint")
	}
	if s.OuterPort == 0 {
		return errors.New("tunnel mode requires a reserved local UDP port")
	}
	if s.Address.Addr() == s.Remote.Addr() {
		return errors.New("the tunnel address must be distinct from the VPN endpoint")
	}
	if len(s.DNS) == 0 {
		return errors.New("ipv4_dns_servers must specify at least one resolver for tunnel mode")
	}
	if slices.Contains(s.DNS, s.Remote.Addr()) {
		return errors.New("the IPv4 DNS resolver must use an address distinct from the VPN endpoint")
	}
	for _, address := range s.DNS {
		if !config.IsTunnelIPv4(address) {
			return errors.New("invalid IPv4 resolver address")
		}
	}
	return nil
}

type networkChanges struct {
	undo []func() error
}

func (n *networkChanges) rollback() error {
	var err error
	for i := len(n.undo) - 1; i >= 0; i-- {
		err = errors.Join(err, n.undo[i]())
	}
	return err
}

type networkWorker struct {
	control *os.File
	done    chan struct{}
	err     error
}

type setupResult struct{ Error string }

func activate(name string, setup networkSetup) (*Network, error) {
	if err := setup.validate(); err != nil {
		return nil, err
	}
	lock, err := lockNetwork(name)
	if err != nil {
		return nil, err
	}
	tun, err := openTUN(name)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	worker, err := startWorker(lock, setup)
	if err != nil {
		return nil, errors.Join(err, tun.Close(), lock.Close())
	}
	return &Network{File: tun, lock: lock, worker: worker}, nil
}

func lockNetwork(name string) (*os.File, error) {
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "@adaptivevpn-" + name}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("reserve %s while an AVP instance may still be running or restoring its settings: %w", name, err)
	}
	return os.NewFile(uintptr(fd), name+"-lock"), nil
}

func startWorker(lock *os.File, setup networkSetup) (*networkWorker, error) {
	sockets, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	control := os.NewFile(uintptr(sockets[0]), "network-control")
	child := os.NewFile(uintptr(sockets[1]), "network-worker")
	defer child.Close()
	cmd := exec.Command("/proc/self/exe", workerArgument)
	cmd.ExtraFiles = []*os.File{lock, child}
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, control.Close())
	}
	// The parent must hold only its end of the control socket.
	_ = child.Close()
	worker := &networkWorker{control: control, done: make(chan struct{})}
	go func() {
		worker.err = cmd.Wait()
		close(worker.done)
	}()
	if err := json.NewEncoder(control).Encode(setup); err != nil {
		return nil, errors.Join(err, worker.Close())
	}
	var result setupResult
	if err := json.NewDecoder(control).Decode(&result); err != nil {
		return nil, errors.Join(fmt.Errorf("network worker did not report readiness: %w", err), worker.Close())
	}
	if result.Error != "" {
		return nil, errors.Join(errors.New(result.Error), worker.Close())
	}
	return worker, nil
}

func (w *networkWorker) Close() error {
	err := w.control.Close()
	<-w.done
	return errors.Join(err, w.err)
}

// HandleWorker is the private entry point for the re-executed network worker.
func HandleWorker() {
	if len(os.Args) != 2 || os.Args[1] != workerArgument {
		return
	}
	// The parent handles interruption and releases the control socket, including
	// when both processes receive SIGTERM from a service manager.
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	if err := runWorker(); err != nil {
		fmt.Fprintln(os.Stderr, "AVP network worker:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runWorker() error {
	const lockFD, controlFD = 3, 4
	unix.CloseOnExec(lockFD)
	unix.CloseOnExec(controlFD)
	lock := os.NewFile(lockFD, "network-worker-lock")
	defer lock.Close()
	control := os.NewFile(controlFD, "network-worker-control")
	defer control.Close()
	var setup networkSetup
	if err := json.NewDecoder(control).Decode(&setup); err != nil {
		return err
	}
	if err := setup.validate(); err != nil {
		return json.NewEncoder(control).Encode(setupResult{Error: err.Error()})
	}
	var changes networkChanges
	var err error
	if setup.Client {
		err = changes.configureClient(setup)
	} else {
		err = changes.configureServer(setup)
	}
	if err != nil {
		err = errors.Join(err, changes.rollback())
		return json.NewEncoder(control).Encode(setupResult{Error: err.Error()})
	}
	if err := json.NewEncoder(control).Encode(setupResult{}); err != nil {
		return errors.Join(err, changes.rollback())
	}
	// EOF is delivered by the kernel on normal close or SIGKILL of the parent.
	_, err = io.Copy(io.Discard, control)
	return errors.Join(err, changes.rollback())
}
