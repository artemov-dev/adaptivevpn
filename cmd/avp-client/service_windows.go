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

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/vpncontrol"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const disconnectWait = 30 * time.Second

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
	return svc.Run(vpncontrol.ServiceName, &vpnService{exe: exe, owner: owner})
}

func runServiceWorker() error {
	if !stdinIsPipe() {
		return errors.New("missing service worker input")
	}
	input := bufio.NewReaderSize(os.Stdin, vpncontrol.MaxMessage)
	var material config.ClientMaterial
	if err := vpncontrol.ReadMessage(input, &material); err != nil {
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
	reply vpncontrol.Reply
	lease io.WriteCloser
	ready chan struct{}
	done  chan struct{}
}

type vpnService struct {
	exe   string
	owner *windows.SID

	mu      sync.Mutex
	active  *serviceSession
	last    vpncontrol.Reply
	closing bool
}

func (s *vpnService) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	// The owner has generic read and data writes, but cannot create server instances.
	dacl := "D:P(A;;GA;;;SY)(A;;0x12008b;;;" + s.owner.String() + ")"
	listener, err := winio.ListenPipe(vpncontrol.PipeName, &winio.PipeConfig{SecurityDescriptor: dacl})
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
	if err := conn.SetDeadline(time.Now().Add(vpncontrol.ConnectWait + 5*time.Second)); err != nil {
		return
	}
	var request vpncontrol.Request
	if err := vpncontrol.ReadMessage(bufio.NewReaderSize(conn, vpncontrol.MaxMessage), &request); err != nil {
		_ = json.NewEncoder(conn).Encode(vpncontrol.Reply{Error: "invalid service request"})
		return
	}
	var reply vpncontrol.Reply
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

func (s *vpnService) status() vpncontrol.Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		return s.active.reply
	}
	if s.last.State == "" {
		return vpncontrol.Reply{State: "disconnected"}
	}
	return s.last
}

func (s *vpnService) connect(request vpncontrol.Request) vpncontrol.Reply {
	if request.Material == nil || request.Profile == "" {
		return vpncontrol.Reply{Error: "a client profile is required"}
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return vpncontrol.Reply{Error: "the AdaptiveVPN service is stopping"}
	}
	session := s.active
	if session == nil {
		var err error
		session, err = s.start(request)
		if err != nil {
			s.mu.Unlock()
			return vpncontrol.Reply{Error: err.Error()}
		}
		s.active = session
	} else if !strings.EqualFold(session.reply.Profile, request.Profile) {
		s.mu.Unlock()
		return vpncontrol.Reply{Error: "disconnect the current profile before connecting a different one"}
	}
	s.mu.Unlock()

	timeout := time.NewTimer(vpncontrol.ConnectWait)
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

func (s *vpnService) start(request vpncontrol.Request) (*serviceSession, error) {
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
		reply: vpncontrol.Reply{State: "connecting", Profile: request.Profile},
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

func (s *vpnService) disconnect() vpncontrol.Reply {
	session := s.beginDisconnect()
	if session == nil {
		return vpncontrol.Reply{State: "disconnected"}
	}
	timeout := time.NewTimer(disconnectWait)
	defer timeout.Stop()
	select {
	case <-session.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return session.reply
	case <-timeout.C:
		return vpncontrol.Reply{Error: "the VPN is still disconnecting; check avp-client status"}
	}
}
