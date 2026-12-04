package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"adaptivevpn/internal/config"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	vpnServiceName = "AdaptiveVPN"
	controlPipe    = `\\.\pipe\AdaptiveVPN.Control`
	maxControlLine = 384 << 10
	connectWait    = 45 * time.Second
	disconnectWait = 30 * time.Second
)

type serviceRequest struct {
	Action   string                 `json:"action"`
	Profile  string                 `json:"profile,omitempty"`
	Material *config.ClientMaterial `json:"material,omitempty"`
}

type serviceReply struct {
	State   string `json:"state,omitempty"`
	Profile string `json:"profile,omitempty"`
	Failure string `json:"failure,omitempty"`
	Error   string `json:"error,omitempty"`
}

func readControlLine(reader *bufio.Reader, value any) error {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, value)
}

func serviceProcessID() (uint32, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(scm)
	service, err := windows.OpenService(scm, windows.StringToUTF16Ptr(vpnServiceName), windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(service)
	var status windows.SERVICE_STATUS_PROCESS
	var needed uint32
	err = windows.QueryServiceStatusEx(service, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&status)), uint32(unsafe.Sizeof(status)), &needed)
	if err != nil {
		return 0, err
	}
	if status.CurrentState != windows.SERVICE_RUNNING || status.ProcessId == 0 {
		return 0, errors.New("the AdaptiveVPN service is stopped")
	}
	return status.ProcessId, nil
}

func callService(request serviceRequest) (serviceReply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// FILE_WRITE_DATA permits writes without granting FILE_CREATE_PIPE_INSTANCE.
	conn, err := winio.DialPipeAccess(ctx, controlPipe, windows.GENERIC_READ|windows.FILE_WRITE_DATA)
	if err != nil {
		return serviceReply{}, fmt.Errorf("connect to the AdaptiveVPN Windows service: %w", err)
	}
	defer conn.Close()
	// Authenticate the server against SCM before sending profile credentials.
	handle, ok := conn.(interface{ Fd() uintptr })
	var pid uint32
	if !ok || windows.GetNamedPipeServerProcessId(windows.Handle(handle.Fd()), &pid) != nil {
		return serviceReply{}, errors.New("could not identify the AdaptiveVPN service")
	}
	expected, err := serviceProcessID()
	if err != nil {
		return serviceReply{}, fmt.Errorf("query the AdaptiveVPN Windows service: %w", err)
	}
	if pid != expected {
		return serviceReply{}, errors.New("the control pipe does not belong to the AdaptiveVPN service")
	}
	if err := conn.SetDeadline(time.Now().Add(connectWait + 5*time.Second)); err != nil {
		return serviceReply{}, err
	}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return serviceReply{}, err
	}
	var reply serviceReply
	if err := readControlLine(bufio.NewReaderSize(conn, maxControlLine), &reply); err != nil {
		return serviceReply{}, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func runServiceMode(args []string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return errors.New("the service must run as LocalSystem")
	}
	log.SetOutput(io.Discard)
	if len(args) == 1 && args[0] == "-service-worker" {
		return runServiceWorker()
	}
	if len(args) != 2 || args[0] != "-service" {
		return errors.New("invalid service arguments")
	}
	owner, err := windows.StringToSid(args[1])
	if err != nil {
		return fmt.Errorf("invalid service owner: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return svc.Run(vpnServiceName, &vpnService{exe: exe, owner: owner})
}

func runServiceWorker() error {
	if !stdinIsPipe() {
		return errors.New("missing service worker input")
	}
	input := bufio.NewReaderSize(os.Stdin, maxControlLine)
	var material config.ClientMaterial
	if err := readControlLine(input, &material); err != nil {
		return errors.New("invalid service worker profile")
	}
	profile, err := material.Load()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(exe), ".connection-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, input)
		cancel()
	}()
	if err := runNetwork(ctx, profile, filepath.Join(dir, "policy.json")); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

type serviceSession struct {
	reply serviceReply
	lease io.WriteCloser
	ready chan struct{}
	done  chan struct{}
}

type vpnService struct {
	exe   string
	owner *windows.SID

	mu      sync.Mutex
	active  *serviceSession
	last    serviceReply
	closing bool
}

func (s *vpnService) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	// The owner has generic read and data writes, but cannot create server instances.
	dacl := "D:P(A;;GA;;;SY)(A;;0x12008b;;;" + s.owner.String() + ")"
	listener, err := winio.ListenPipe(controlPipe, &winio.PipeConfig{SecurityDescriptor: dacl})
	if err != nil {
		return false, uint32(windows.ERROR_OPEN_FAILED)
	}
	defer listener.Close()
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()

	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	for {
		select {
		case request, ok := <-requests:
			if ok && request.Cmd == svc.Interrogate {
				status <- running
				continue
			}
			if !ok || request.Cmd == svc.Stop || request.Cmd == svc.Shutdown {
				listener.Close()
				return s.stop(status)
			}
		case <-acceptDone:
			return s.stop(status)
		}
	}
}

func (s *vpnService) stop(status chan<- svc.Status) (bool, uint32) {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	session := s.beginDisconnect()
	if session != nil {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for checkpoint := uint32(1); ; checkpoint++ {
			status <- svc.Status{State: svc.StopPending, CheckPoint: checkpoint, WaitHint: 20000}
			select {
			case <-session.done:
				return false, 0
			case <-ticker.C:
			}
		}
	}
	status <- svc.Status{State: svc.StopPending}
	return false, 0
}

func (s *vpnService) serve(conn net.Conn) {
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(connectWait + 5*time.Second)); err != nil {
		return
	}
	var request serviceRequest
	if err := readControlLine(bufio.NewReaderSize(conn, maxControlLine), &request); err != nil {
		_ = json.NewEncoder(conn).Encode(serviceReply{Error: "invalid service request"})
		return
	}
	var reply serviceReply
	switch request.Action {
	case "connect":
		reply = s.connect(request)
	case "status":
		reply = s.status()
	case "disconnect":
		reply = s.disconnect()
	default:
		reply.Error = "unknown service command"
	}
	_ = json.NewEncoder(conn).Encode(reply)
}

func (s *vpnService) status() serviceReply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		return s.active.reply
	}
	if s.last.State == "" {
		return serviceReply{State: "disconnected"}
	}
	return s.last
}

func (s *vpnService) connect(request serviceRequest) serviceReply {
	if request.Material == nil || request.Profile == "" {
		return serviceReply{Error: "a client profile is required"}
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return serviceReply{Error: "the AdaptiveVPN service is stopping"}
	}
	session := s.active
	if session == nil {
		var err error
		session, err = s.start(request)
		if err != nil {
			s.mu.Unlock()
			return serviceReply{Error: err.Error()}
		}
		s.active = session
	} else if !strings.EqualFold(session.reply.Profile, request.Profile) {
		s.mu.Unlock()
		return serviceReply{Error: "disconnect the current profile before connecting a different one"}
	}
	s.mu.Unlock()

	timeout := time.NewTimer(connectWait)
	defer timeout.Stop()
	select {
	case <-session.ready:
	case <-session.done:
	case <-timeout.C:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return session.reply
}

func (s *vpnService) start(request serviceRequest) (*serviceSession, error) {
	cmd := exec.Command(s.exe, "-service-worker")
	cmd.Dir = filepath.Dir(s.exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	lease, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		lease.Close()
		return nil, err
	}
	var failure workerFailure
	cmd.Stderr = &failure
	if err := cmd.Start(); err != nil {
		lease.Close()
		output.Close()
		return nil, err
	}

	session := &serviceSession{
		reply: serviceReply{State: "connecting", Profile: request.Profile},
		lease: lease, ready: make(chan struct{}), done: make(chan struct{}),
	}
	go s.monitor(session, cmd, output, &failure, request.Material)
	return session, nil
}

// workerFailure retains a bounded diagnostic for status after the worker exits.
type workerFailure struct {
	text []byte
}

func (f *workerFailure) Write(data []byte) (int, error) {
	const limit = 2048
	if len(data) >= limit {
		f.text = append(f.text[:0], data[len(data)-limit:]...)
	} else {
		if keep := limit - len(data); len(f.text) > keep {
			copy(f.text, f.text[len(f.text)-keep:])
			f.text = f.text[:keep]
		}
		f.text = append(f.text, data...)
	}
	return len(data), nil
}

func (s *vpnService) monitor(session *serviceSession, cmd *exec.Cmd, output io.ReadCloser, failure *workerFailure, material *config.ClientMaterial) {
	if err := json.NewEncoder(session.lease).Encode(material); err != nil {
		session.lease.Close()
	}
	lines := bufio.NewScanner(output)
	var firstReady sync.Once
	for lines.Scan() {
		line := lines.Text()
		s.mu.Lock()
		if session.reply.State != "disconnecting" {
			switch {
			case strings.HasPrefix(line, "AdaptiveVPN tunnel active,"):
				session.reply.State = "connected"
				firstReady.Do(func() { close(session.ready) })
			case strings.HasPrefix(line, "AdaptiveVPN reconnecting in "):
				session.reply.State = "reconnecting"
			}
		}
		s.mu.Unlock()
	}
	output.Close()
	err := cmd.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	session.reply.State = "disconnected"
	if err != nil {
		session.reply.State = "failed"
		session.reply.Failure = strings.TrimSpace(string(failure.text))
		if session.reply.Failure == "" {
			session.reply.Failure = err.Error()
		}
	}
	s.last = session.reply
	s.active = nil
	close(session.done)
}

func (s *vpnService) beginDisconnect() *serviceSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.active
	if session != nil && session.reply.State != "disconnecting" {
		session.reply.State = "disconnecting"
		session.lease.Close()
	}
	return session
}

func (s *vpnService) disconnect() serviceReply {
	session := s.beginDisconnect()
	if session == nil {
		return serviceReply{State: "disconnected"}
	}
	timeout := time.NewTimer(disconnectWait)
	defer timeout.Stop()
	select {
	case <-session.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return session.reply
	case <-timeout.C:
		return serviceReply{Error: "the VPN is still disconnecting; check avp-client status"}
	}
}
