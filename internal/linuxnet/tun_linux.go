package linuxnet

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	clientTUN = "avpc0"
	serverTUN = "avps0"
	outerMark = 0x415650
)

type Network struct {
	*os.File
	undo     []func() error
	once     sync.Once
	closeErr error
}

func openTUN(name string) (*Network, error) {
	request, err := unix.NewIfreq(name)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open TUN: %w", err)
	}
	request.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI | unix.IFF_TUN_EXCL)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, request); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("create %s: %w", name, err)
	}
	return &Network{File: os.NewFile(uintptr(fd), name)}, nil
}

func (n *Network) Close() error {
	n.once.Do(func() {
		for i := len(n.undo) - 1; i >= 0; i-- {
			n.closeErr = errors.Join(n.closeErr, n.undo[i]())
		}
		n.closeErr = errors.Join(n.closeErr, n.File.Close())
	})
	return n.closeErr
}

func OpenOuterSocket() (*net.UDPConn, error) {
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, err
	}
	raw, err := socket.SyscallConn()
	if err == nil {
		var setErr error
		err = raw.Control(func(fd uintptr) {
			setErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, outerMark)
		})
		err = errors.Join(err, setErr)
	}
	if err != nil {
		_ = socket.Close()
		return nil, fmt.Errorf("mark the QUIC socket: %w", err)
	}
	return socket, nil
}
