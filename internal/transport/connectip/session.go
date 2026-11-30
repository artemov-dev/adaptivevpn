package connectip

import (
	"context"
	"errors"
	"net/netip"

	masque "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

var defaultRoute = masque.IPRoute{StartIP: netip.IPv4Unspecified(), EndIP: netip.AddrFrom4([4]byte{255, 255, 255, 255})}

type Session struct {
	Address netip.Prefix
	Remote  netip.AddrPort

	conn *masque.Conn
	quic *quic.Conn
}

func (s *Session) ReadPacket(buf []byte) (int, error) {
	return s.conn.ReadPacket(buf)
}

func (s *Session) WritePacket(buf []byte) error {
	icmp, err := s.conn.WritePacket(buf)
	if err == nil && len(icmp) != 0 {
		return errors.New("QUIC path MTU is too small for the tunnel packet")
	}
	return err
}

func (s *Session) Wait(ctx context.Context) error {
	// This profile assigns a fixed address and does not use ADDRESS_REQUEST.
	_, err := s.conn.ReceiveAddressRequest(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var closed *masque.CloseError
	if errors.As(err, &closed) && closed.Unwrap() == nil {
		return nil
	}
	return errors.New("CONNECT-IP session interrupted")
}

func (s *Session) Close() {
	if s.conn != nil {
		_ = s.conn.Close()
	}
	if s.quic != nil {
		closeQUIC(s.quic)
	}
}

func closeQUIC(conn *quic.Conn) {
	_ = conn.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeNoError), "")
}
