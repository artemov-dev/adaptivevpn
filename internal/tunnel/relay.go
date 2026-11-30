package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/transport/connectip"
)

const packetBuffer = config.DefaultMTU + 1

func RunClient(ctx context.Context, device io.ReadWriteCloser, session *connectip.Session) error {
	address := session.Address.Addr()
	return relay(ctx, session,
		func(context.Context) error { return copyPackets(session.ReadPacket, device.Write, address, false) },
		func(context.Context) error {
			return copyPackets(device.Read, transportWriter(session), address, true)
		}, device.Close)
}

func relay(ctx context.Context, session *connectip.Session, receive, send func(context.Context) error, closeDevice func() error) error {
	child, cancel := context.WithCancel(ctx)
	results := make(chan error, 3)
	go func() { results <- receive(child) }()
	go func() { results <- send(child) }()
	go func() { results <- session.Wait(child) }()
	err := <-results
	// Closing the network also stops its worker and may cancel ctx.
	canceled := ctx.Err() != nil
	cancel()
	closeErr := session.Close()
	var cleanup error
	if closeDevice != nil {
		cleanup = closeDevice()
	}
	<-results
	<-results
	if canceled {
		return cleanup
	}
	if closeErr != nil {
		err = closeErr
	} else if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
		err = nil
	}
	return errors.Join(err, cleanup)
}

func copyPackets(read func([]byte) (int, error), write func([]byte) (int, error), address netip.Addr, matchSource bool) error {
	buf := make([]byte, packetBuffer)
	for {
		n, err := read(buf)
		if err != nil {
			return err
		}
		packet := buf[:n]
		src, dst, valid := ipv4Endpoints(packet)
		if !valid || (matchSource && src != address) || (!matchSource && dst != address) {
			continue
		}
		if n, err := write(packet); err != nil {
			return err
		} else if n != len(packet) {
			return io.ErrShortWrite
		}
	}
}

func transportWriter(session *connectip.Session) func([]byte) (int, error) {
	return func(packet []byte) (int, error) {
		return len(packet), session.WritePacket(packet)
	}
}

func ipv4Endpoints(packet []byte) (src, dst netip.Addr, valid bool) {
	if len(packet) < 20 || len(packet) > config.DefaultMTU || packet[0]>>4 != 4 {
		return src, dst, false
	}
	headerLen := int(packet[0]&0x0f) * 4
	if headerLen < 20 || headerLen > len(packet) || int(binary.BigEndian.Uint16(packet[2:4])) != len(packet) {
		return src, dst, false
	}
	return netip.AddrFrom4([4]byte(packet[12:16])), netip.AddrFrom4([4]byte(packet[16:20])), true
}
