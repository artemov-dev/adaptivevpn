package connectip

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"adaptivevpn/internal/config"
	masque "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/yosida95/uritemplate/v3"
)

type EndpointLookup func(context.Context, string) ([]netip.Addr, error)

type DialOptions struct {
	Lookup         EndpointLookup
	ReplaceSession bool
	Transport      *quic.Transport
}

const (
	replaceSessionHeader  = "AdaptiveVPN-Session-Replace"
	replaceSessionVersion = "1"
)

var ErrSessionConflict = temporary(errors.New("device already has an active session (HTTP 409)"))

func hasReplacementVersion(header http.Header) bool {
	values := header.Values(replaceSessionHeader)
	return len(values) == 1 && values[0] == replaceSessionVersion
}

func Dial(ctx context.Context, profile config.Client, socket net.PacketConn) (*Session, error) {
	return DialWithOptions(ctx, profile, socket, DialOptions{})
}

// DialWithOptions can request replacement of an existing session for this certificate.
func DialWithOptions(ctx context.Context, profile config.Client, socket net.PacketConn, options DialOptions) (*Session, error) {
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint, err := uritemplate.New(profile.Endpoint.String())
	if err != nil {
		return nil, errors.New("invalid CONNECT-IP endpoint")
	}
	session, err := dialHTTP3(setup, profile, socket, options)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(setup, func() { closeQUIC(session.quic) })
	defer stop()
	var ready bool
	defer func() {
		if !ready {
			session.Close()
		}
	}()

	client := masque.NewClientConn(session.http)
	req, err := masque.NewRequest(setup, endpoint)
	if err != nil {
		return nil, errors.New("cannot create CONNECT-IP request")
	}
	if options.ReplaceSession {
		req.Header().Set(replaceSessionHeader, replaceSessionVersion)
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
	session.Address = assigned[0].IPPrefix
	if options.ReplaceSession && hasReplacementVersion(response.Header) {
		if err := confirmReplacement(setup, conn, session.Address); err != nil {
			return nil, err
		}
	}
	if !stop() {
		return nil, setup.Err()
	}
	ready = true
	return session, nil
}

func dialHTTP3(ctx context.Context, profile config.Client, socket net.PacketConn, options DialOptions) (*Session, error) {
	remote, err := resolveEndpoint(ctx, profile.Endpoint, socket != nil || options.Transport != nil, options.Lookup)
	if err != nil {
		return nil, err
	}
	tlsConfig := profile.TLS.Clone()
	tlsConfig.NextProtos = []string{http3.NextProtoH3}
	quicConfig := &quic.Config{
		EnableDatagrams:   true,
		MaxIdleTimeout:    45 * time.Second,
		KeepAlivePeriod:   15 * time.Second,
		InitialPacketSize: minimumQUICPacketSize,
	}
	var qconn *quic.Conn
	switch {
	case options.Transport != nil:
		qconn, err = options.Transport.Dial(ctx, net.UDPAddrFromAddrPort(remote), tlsConfig, quicConfig)
	case socket != nil:
		qconn, err = quic.Dial(ctx, socket, net.UDPAddrFromAddrPort(remote), tlsConfig, quicConfig)
	default:
		qconn, err = quic.DialAddr(ctx, remote.String(), tlsConfig, quicConfig)
	}
	if err != nil {
		return nil, setupError(ctx, nil, err)
	}
	datagrams := qconn.ConnectionState().SupportsDatagrams
	if !datagrams.Local || !datagrams.Remote {
		closeQUIC(qconn)
		return nil, errors.New("server did not negotiate QUIC datagrams")
	}
	httpTransport := &http3.Transport{EnableDatagrams: true}
	return &Session{quic: qconn, http: httpTransport.NewClientConn(qconn), Remote: remote, endpoint: *profile.Endpoint}, nil
}

func confirmReplacement(ctx context.Context, conn *masque.Conn, address netip.Prefix) error {
	ids, err := conn.RequestAddresses([]netip.Prefix{address})
	if err != nil {
		return setupError(ctx, nil, err)
	}
	confirmed, err := conn.ReceiveAddressAssignment(ctx)
	if err != nil {
		return setupError(ctx, nil, err)
	}
	if len(confirmed) != 1 || confirmed[0].RequestID != ids[0] || confirmed[0].IPPrefix != address {
		return errors.New("server did not confirm the replaced CONNECT-IP session")
	}
	return nil
}

func resolveEndpoint(ctx context.Context, endpoint *url.URL, ipv4Only bool, lookup EndpointLookup) (netip.AddrPort, error) {
	port := endpoint.Port()
	if port == "" {
		port = "443"
	}
	// Resolve before opening a QUIC socket so DNS uses the setup deadline too.
	var addresses []netip.Addr
	var err error
	if lookup == nil {
		addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip", endpoint.Hostname())
	} else {
		addresses, err = lookup(ctx, endpoint.Hostname())
	}
	if err != nil || len(addresses) == 0 {
		if ctx.Err() != nil {
			return netip.AddrPort{}, ctx.Err()
		}
		return netip.AddrPort{}, temporary(errors.New("could not resolve the VPN server address"))
	}
	ip := addresses[0].Unmap()
	for _, candidate := range addresses {
		if candidate.Unmap().Is4() {
			ip = candidate.Unmap()
			break
		}
	}
	if ipv4Only && !ip.Is4() {
		return netip.AddrPort{}, errors.New("the IPv4 tunnel requires an IPv4 address for the VPN server")
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return netip.AddrPort{}, errors.New("invalid VPN server port")
	}
	return netip.AddrPortFrom(ip, uint16(portNumber)), nil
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
			return ErrSessionConflict
		default:
			err := fmt.Errorf("server rejected CONNECT-IP (HTTP %d)", resp.StatusCode)
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				return temporary(err)
			}
			return err
		}
	}
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) {
		return errors.New("server certificate verification failed")
	}
	var alert tls.AlertError
	var transport *quic.TransportError
	if errors.As(err, &alert) || (errors.As(err, &transport) && transport.ErrorCode.IsCryptoError()) {
		return errors.New("TLS authentication failed")
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return temporary(errors.New("QUIC connection timed out"))
	}
	return temporary(errors.New("could not establish the CONNECT-IP session"))
}
