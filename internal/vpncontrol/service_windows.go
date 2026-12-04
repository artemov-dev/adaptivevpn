package vpncontrol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unsafe"

	"adaptivevpn/internal/config"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	ServiceName = "AdaptiveVPN"
	PipeName    = `\\.\pipe\AdaptiveVPN.Control`
	MaxMessage  = 384 << 10
	ConnectWait = 45 * time.Second
)

type Request struct {
	Action   string                 `json:"action"`
	Profile  string                 `json:"profile,omitempty"`
	Material *config.ClientMaterial `json:"material,omitempty"`
}

type Reply struct {
	State   string `json:"state,omitempty"`
	Profile string `json:"profile,omitempty"`
	Failure string `json:"failure,omitempty"`
	Error   string `json:"error,omitempty"`
}

func ReadMessage(reader *bufio.Reader, value any) error {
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
	service, err := windows.OpenService(scm, windows.StringToUTF16Ptr(ServiceName), windows.SERVICE_QUERY_STATUS)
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

func Call(ctx context.Context, request Request) (Reply, error) {
	dial, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// FILE_WRITE_DATA permits writes without granting FILE_CREATE_PIPE_INSTANCE.
	conn, err := winio.DialPipeAccess(dial, PipeName, windows.GENERIC_READ|windows.FILE_WRITE_DATA)
	if err != nil {
		return Reply{}, fmt.Errorf("connect to the AdaptiveVPN Windows service: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	// Authenticate the server against SCM before sending profile credentials.
	handle, ok := conn.(interface{ Fd() uintptr })
	var pid uint32
	if !ok || windows.GetNamedPipeServerProcessId(windows.Handle(handle.Fd()), &pid) != nil {
		return Reply{}, errors.New("could not identify the AdaptiveVPN service")
	}
	expected, err := serviceProcessID()
	if err != nil {
		return Reply{}, fmt.Errorf("query the AdaptiveVPN Windows service: %w", err)
	}
	if pid != expected {
		return Reply{}, errors.New("the control pipe does not belong to the AdaptiveVPN service")
	}
	if err := conn.SetDeadline(time.Now().Add(ConnectWait + 5*time.Second)); err != nil {
		return Reply{}, err
	}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return Reply{}, err
	}
	var reply Reply
	if err := ReadMessage(bufio.NewReaderSize(conn, MaxMessage), &reply); err != nil {
		return Reply{}, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}
