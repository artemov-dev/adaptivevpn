package connectip

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"adaptivevpn/internal/config"
	masque "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/yosida95/uritemplate/v3"
)

type Session struct {
	Address netip.Prefix

	conn *masque.Conn
	quic *quic.Conn
}

func Dial(ctx context.Context, profile config.Client) (*Session, error) {
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint, err := uritemplate.New(profile.Endpoint.String())
	if err != nil {
		return nil, errors.New("invalid CONNECT-IP endpoint")
	}
	port := profile.Endpoint.Port()
	if port == "" {
		port = "443"
	}
	// Resolve before opening a QUIC socket so DNS uses the setup deadline too.
	addresses, err := net.DefaultResolver.LookupNetIP(setup, "ip", profile.Endpoint.Hostname())
	if err != nil || len(addresses) == 0 {
		if setup.Err() != nil {
			return nil, setup.Err()
		}
		return nil, errors.New("could not resolve the VPN server address")
	}
	ip := addresses[0].Unmap()
	for _, candidate := range addresses {
		if candidate.Unmap().Is4() {
			ip = candidate.Unmap()
			break
		}
	}
	addr := net.JoinHostPort(ip.String(), port)
	tlsConfig := profile.TLS.Clone()
	tlsConfig.NextProtos = []string{http3.NextProtoH3}
	qconn, err := quic.DialAddr(setup, addr, tlsConfig, &quic.Config{
		EnableDatagrams: true,
		MaxIdleTimeout:  45 * time.Second,
		KeepAlivePeriod: 15 * time.Second,
	})
	if err != nil {
		return nil, setupError(setup, nil, err)
	}
	stop := context.AfterFunc(setup, func() { closeQUIC(qconn) })
	defer stop()
	session := &Session{quic: qconn}
	var ready bool
	defer func() {
		if !ready {
			session.Close()
		}
	}()

	transport := &masque.Transport{}
	client, err := transport.NewClientConn(qconn)
	if err != nil {
		return nil, errors.New("server did not negotiate QUIC datagrams")
	}
	req, err := masque.NewRequest(setup, endpoint)
	if err != nil {
		return nil, errors.New("cannot create CONNECT-IP request")
	}
	conn, response, err := client.Dial(req)
	if err != nil {
		return nil, setupError(setup, response, err)
	}
	session.conn = conn
	capsule := response.Header.Values(http3.CapsuleProtocolHeader)
	if len(capsule) != 1 || strings.TrimSpace(capsule[0]) != "?1" {
		return nil, errors.New("server did not agree to the Capsule Protocol")
	}
	assigned, err := conn.ReceiveAddressAssignment(setup)
	if err != nil {
		return nil, setupError(setup, nil, err)
	}
	if len(assigned) != 1 || assigned[0].RequestID != 0 || assigned[0].IPPrefix.Bits() != 32 ||
		!config.IsTunnelIPv4(assigned[0].IPPrefix.Addr()) {
		return nil, errors.New("server must assign one valid IPv4 /32")
	}
	routes, err := conn.Routes(setup)
	if err != nil {
		return nil, setupError(setup, nil, err)
	}
	if len(routes) != 1 || routes[0] != defaultRoute {
		return nil, errors.New("server must advertise the default IPv4 route")
	}
	if !stop() {
		return nil, setup.Err()
	}
	session.Address = assigned[0].IPPrefix
	ready = true
	return session, nil
}

func (s *Session) Wait(ctx context.Context) error {
	err := waitForPeer(ctx, s.conn)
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
	closeQUIC(s.quic)
}

func closeQUIC(conn *quic.Conn) {
	_ = conn.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeNoError), "")
}

func setupError(ctx context.Context, resp *http.Response, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if resp != nil {
		switch resp.StatusCode {
		case http.StatusForbidden:
			return errors.New("device is not authorized (HTTP 403)")
		case http.StatusConflict:
			return errors.New("device already has an active session (HTTP 409)")
		default:
			return fmt.Errorf("server rejected CONNECT-IP (HTTP %d)", resp.StatusCode)
		}
	}
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) {
		return errors.New("server certificate verification failed")
	}
	var transport *quic.TransportError
	if errors.As(err, &transport) && transport.ErrorCode.IsCryptoError() {
		return errors.New("TLS authentication failed")
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return errors.New("QUIC connection timed out")
	}
	return errors.New("could not establish the CONNECT-IP session")
}
