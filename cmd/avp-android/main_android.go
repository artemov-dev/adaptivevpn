package main

/*
#include <stdlib.h>
#include "bridge_android.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"syscall"
	"unsafe"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
	"golang.org/x/sys/unix"
)

func main() {}

func init() {
	// The transport's packet parser can log addresses through this logger.
	log.SetOutput(io.Discard)
}

//export AvpRun
func AvpRun(callbacks *C.struct_avp_callbacks, profile, cache *C.char, stopFD C.int) *C.char {
	err := run(callbacks, C.GoString(profile), C.GoString(cache), int(stopFD))
	if err == nil || errors.Is(err, context.Canceled) {
		return nil
	}
	return C.CString(err.Error())
}

func openFD(fd int, label string) (*os.File, error) {
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), label), nil
}

func run(callbacks *C.struct_avp_callbacks, profilePath, cachePath string, stopFD int) error {
	stop, err := openFD(stopFD, "VPN stop signal")
	if err != nil {
		return err
	}
	defer stop.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		var signal [1]byte
		_, _ = stop.Read(signal[:])
		cancel()
	}()

	profile, err := config.LoadClient(profilePath)
	if err != nil {
		return fmt.Errorf("invalid client profile: %w", err)
	}
	candidate, cached, err := fetchPolicy(ctx, callbacks, profile, cachePath)
	if err != nil {
		return fmt.Errorf("load routing policy: %w", err)
	}
	socket, err := protectedSocket(ctx, callbacks)
	if err != nil {
		return err
	}
	defer socket.Close()
	session, err := connectip.Dial(ctx, profile, socket)
	if err != nil {
		return err
	}
	defer session.Close()
	if err := ctx.Err(); err != nil {
		return err
	}

	settings, err := json.Marshal(struct {
		Address  netip.Addr     `json:"address"`
		MTU      int            `json:"mtu"`
		DNS      []netip.Addr   `json:"dns"`
		Direct   []netip.Prefix `json:"direct"`
		Excluded []string       `json:"excluded"`
	}{session.Address.Addr(), profile.MTU, profile.IPv4DNSServers, candidate.RUIPv4, candidate.ExcludedApps})
	if err != nil {
		return err
	}
	serialized := C.CString(string(settings))
	fd := int(C.avp_establish(callbacks, serialized))
	C.free(unsafe.Pointer(serialized))
	if fd < 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Android did not apply the VPN network settings")
	}
	device, err := openFD(fd, "Android VPN interface")
	if err != nil {
		return err
	}
	defer device.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !cached {
		if err := policy.Write(cachePath, candidate); err != nil {
			return fmt.Errorf("save applied routing policy: %w", err)
		}
	}
	var offline C.int
	if cached {
		offline = 1
	}
	if C.avp_connected(callbacks, C.jlong(candidate.Revision), offline) == 0 {
		return errors.New("could not report VPN connection")
	}
	return tunnel.RunClient(ctx, device, session)
}

func fetchPolicy(ctx context.Context, callbacks *C.struct_avp_callbacks, profile config.Client, cachePath string) (policy.Document, bool, error) {
	socket, err := protectedSocket(ctx, callbacks)
	if err != nil {
		return policy.Document{}, false, err
	}
	defer socket.Close()
	return connectip.CheckPolicy(ctx, profile, cachePath, socket)
}

func protectedSocket(ctx context.Context, callbacks *C.struct_avp_callbacks) (net.PacketConn, error) {
	listener := net.ListenConfig{Control: func(_, _ string, conn syscall.RawConn) error {
		var protected bool
		if err := conn.Control(func(fd uintptr) { protected = C.avp_protect(callbacks, C.int(fd)) != 0 }); err != nil {
			return err
		}
		if !protected {
			return errors.New("Android could not protect an outbound VPN socket")
		}
		return nil
	}}
	return listener.ListenPacket(ctx, "udp4", "0.0.0.0:0")
}
