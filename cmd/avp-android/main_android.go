package main

/*
#cgo LDFLAGS: -landroid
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
	"path/filepath"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/reconnect"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/tunnel"
	"golang.org/x/sys/unix"
)

func main() {}

const cachedPolicyTimeout = 750 * time.Millisecond

func init() {
	// The transport's packet parser can log addresses through this logger.
	log.SetOutput(io.Discard)
}

//export AvpEnroll
func AvpEnroll(link, storage *C.char) *C.char {
	path, err := enrollment.Import(context.Background(), C.GoString(link), C.GoString(storage))
	var result string
	switch {
	case err == nil:
		result = filepath.Base(filepath.Dir(path))
	case errors.Is(err, enrollment.ErrInvalidInvitation):
		result = "invalid"
	case errors.Is(err, enrollment.ErrExpiredInvitation):
		result = "expired"
	case errors.Is(err, enrollment.ErrInvitationDenied):
		result = "denied"
	case errors.Is(err, enrollment.ErrUntrustedServer):
		result = "untrusted"
	case errors.Is(err, enrollment.ErrServerUnavailable):
		result = "unavailable"
	default:
		result = "failed"
	}
	return C.CString(result)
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
	return reconnect.RunPersistent(ctx, func(ctx context.Context, ready func()) error {
		network := C.avp_await_network(callbacks)
		if network < 0 {
			return errors.New("could not read the Android network state")
		}
		if network == 0 {
			return context.Canceled
		}
		attempt, stop := reconnect.WatchNetwork(ctx, func() bool { return C.avp_network(callbacks) != network })
		defer stop()
		err := runAttempt(attempt, callbacks, network, profile, cachePath, ready)
		if (err == nil || errors.Is(err, context.Canceled) || connectip.IsTemporary(err)) &&
			(errors.Is(context.Cause(attempt), reconnect.ErrNetworkChanged) || C.avp_network(callbacks) != network) {
			return reconnect.ErrNetworkChanged
		}
		return err
	}, func(time.Duration) { C.avp_reconnecting(callbacks) })
}

func runAttempt(ctx context.Context, callbacks *C.struct_avp_callbacks, network C.jlong, profile config.Client, cachePath string, ready func()) error {
	lookup := func(ctx context.Context, host string) ([]netip.Addr, error) {
		return lookupOnNetwork(ctx, network, host)
	}
	socket, err := protectedSocket(ctx, callbacks, network)
	if err != nil {
		return err
	}
	defer socket.Close()
	session, err := connectip.DialWithLookup(ctx, profile, socket, lookup)
	if err != nil {
		return err
	}
	defer session.Close()
	candidate, cached, err := session.InitialPolicy(ctx, cachePath, cachedPolicyTimeout)
	if err != nil {
		return fmt.Errorf("load routing policy: %w", err)
	}

	initial, _, err := establish(callbacks, network, profile, session.Address.Addr(), candidate)
	if err != nil {
		return err
	}
	device := tunnel.NewDevice(initial)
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
	ready()

	replace := func(doc policy.Document) (bool, error) {
		var installed bool
		err := device.Replace(func() (io.ReadWriteCloser, error) {
			file, active, err := establish(callbacks, network, profile, session.Address.Addr(), doc)
			installed = active
			return file, err
		})
		return installed, err
	}
	apply := func(ctx context.Context, current, next policy.Document, save func() error) error {
		if slices.Equal(current.RUIPv4, next.RUIPv4) && slices.Equal(current.ExcludedApps, next.ExcludedApps) {
			return save()
		}
		installed, err := replace(next)
		if err == nil {
			err = save()
		}
		if err != nil && installed && ctx.Err() == nil {
			if _, rollback := replace(current); rollback != nil {
				return errors.Join(err, policy.ErrRollback, rollback)
			}
		}
		return err
	}
	relay, stopPolicy := session.WatchPolicy(ctx, candidate, cached, cachePath, apply, func(active policy.Document, err error) {
		var failed C.int
		if err != nil {
			failed = 1
		}
		C.avp_policy_updated(callbacks, C.jlong(active.Revision), failed)
	})
	err = tunnel.RunClient(relay, device, session)
	if policyErr := stopPolicy(); policyErr != nil {
		return policyErr
	}
	return err
}

func establish(callbacks *C.struct_avp_callbacks, network C.jlong, profile config.Client, address netip.Addr, doc policy.Document) (*os.File, bool, error) {
	settings, err := json.Marshal(struct {
		Address  netip.Addr     `json:"address"`
		MTU      int            `json:"mtu"`
		DNS      []netip.Addr   `json:"dns"`
		Direct   []netip.Prefix `json:"direct"`
		Excluded []string       `json:"excluded"`
	}{address, profile.MTU, profile.IPv4DNSServers, doc.RUIPv4, doc.ExcludedApps})
	if err != nil {
		return nil, false, err
	}
	serialized := C.CString(string(settings))
	fd := int(C.avp_establish(callbacks, serialized, network))
	C.free(unsafe.Pointer(serialized))
	if fd == -3 {
		return nil, false, reconnect.ErrNetworkChanged
	}
	if fd < 0 {
		// -2 means Android activated a new interface but could not pass its descriptor.
		return nil, fd == -2, errors.New("could not use the requested Android VPN interface")
	}
	file, err := openFD(fd, "Android VPN interface")
	return file, true, err
}

func lookupOnNetwork(ctx context.Context, network C.jlong, host string) ([]netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Android's blocking resolver owns its timeout. A network change can end
	// the Go attempt while that DNS query is still finishing in the system.
	result := make(chan netip.Addr, 1)
	go func() {
		name := C.CString(host)
		defer C.free(unsafe.Pointer(name))
		var address [4]byte
		if C.avp_resolve_ipv4(C.uint64_t(network), name, (*C.uchar)(&address[0])) != 0 {
			result <- netip.Addr{}
			return
		}
		result <- netip.AddrFrom4(address)
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case address := <-result:
		if !address.IsValid() {
			return nil, errors.New("Android could not resolve the VPN server on the selected network")
		}
		return []netip.Addr{address}, nil
	}
}

func protectedSocket(ctx context.Context, callbacks *C.struct_avp_callbacks, network C.jlong) (net.PacketConn, error) {
	listener := net.ListenConfig{Control: func(_, _ string, conn syscall.RawConn) error {
		var result C.int
		if err := conn.Control(func(fd uintptr) { result = C.avp_protect(callbacks, C.int(fd), network) }); err != nil {
			return err
		}
		if result < 0 {
			return reconnect.ErrNetworkChanged
		}
		if result == 0 {
			return errors.New("Android could not protect an outbound VPN socket")
		}
		return nil
	}}
	return listener.ListenPacket(ctx, "udp4", "0.0.0.0:0")
}
