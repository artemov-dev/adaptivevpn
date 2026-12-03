package connectip

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"net/url"

	masque "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

const minimumQUICPacketSize = 1200

var defaultRoute = masque.IPRoute{StartIP: netip.IPv4Unspecified(), EndIP: netip.AddrFrom4([4]byte{255, 255, 255, 255})}
var errIdleTimeout = temporary(errors.New("CONNECT-IP session timed out waiting for the peer"))

type temporaryError struct{ error }

func (e temporaryError) Unwrap() error { return e.error }

func temporary(err error) error { return temporaryError{err} }

func IsTemporary(err error) bool {
	_, marked := errors.AsType[temporaryError](err)
	return marked || errors.Is(err, context.DeadlineExceeded)
}

type Session struct {
	Address netip.Prefix
	Remote  netip.AddrPort

	conn     *masque.Conn
	quic     *quic.Conn
	http     *http3.ClientConn
	endpoint url.URL
}

func (s *Session) ReadPacket(buf []byte) (int, error) {
	n, err := s.conn.ReadPacket(buf)
	if err != nil {
		return n, s.sessionError(err)
	}
	return n, nil
}

func (s *Session) WritePacket(buf []byte) error {
	icmp, err := s.conn.WritePacket(buf)
	if err != nil {
		return s.sessionError(err)
	}
	if len(icmp) != 0 {
		return errors.New("QUIC path MTU is too small for the tunnel packet")
	}
	return nil
}

func (s *Session) Wait(ctx context.Context) error {
	// This profile assigns a fixed address and does not use ADDRESS_REQUEST.
	_, err := s.conn.ReceiveAddressRequest(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	err = s.sessionError(err)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (s *Session) sessionError(err error) error {
	var idle *quic.IdleTimeoutError
	if errors.As(err, &idle) || (s.quic != nil && errors.As(context.Cause(s.quic.Context()), &idle)) {
		return errIdleTimeout
	}
	var closed *masque.CloseError
	var httpErr *http3.Error
	if errors.Is(err, io.EOF) || (errors.As(err, &closed) && closed.Unwrap() == nil) ||
		(errors.As(err, &httpErr) && httpErr.ErrorCode == http3.ErrCodeNoError) {
		return io.EOF
	}
	return temporary(errors.New("CONNECT-IP session interrupted"))
}

func (s *Session) Close() error {
	if s.conn != nil {
		_ = s.conn.Close()
	}
	if s.quic != nil {
		closeQUIC(s.quic)
		// A stream can report EOF before the closing QUIC connection publishes
		// its cause. CloseWithError waits for the connection to finish closing.
		if _, ok := errors.AsType[*quic.IdleTimeoutError](context.Cause(s.quic.Context())); ok {
			return errIdleTimeout
		}
	}
	return nil
}

func closeQUIC(conn *quic.Conn) {
	_ = conn.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeNoError), "")
}
