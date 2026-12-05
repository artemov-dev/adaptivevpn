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

func Dial(ctx context.Context, profile config.Client, socket net.PacketConn) (*Session, error) {
	return DialWithLookup(ctx, profile, socket, nil)
}

// DialWithLookup allows the endpoint DNS query to use the same network as socket.
func DialWithLookup(ctx context.Context, profile config.Client, socket net.PacketConn, lookup EndpointLookup) (*Session, error) {
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint, err := uritemplate.New(profile.Endpoint.String())
	if err != nil {
		return nil, errors.New("invalid CONNECT-IP endpoint")
	}
	remote, err := resolveEndpoint(setup, profile.Endpoint, socket != nil, lookup)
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
	if socket == nil {
		qconn, err = quic.DialAddr(setup, remote.String(), tlsConfig, quicConfig)
	} else {
		qconn, err = quic.Dial(setup, socket, net.UDPAddrFromAddrPort(remote), tlsConfig, quicConfig)
	}
	if err != nil {
		return nil, setupError(setup, nil, err)
	}
	stop := context.AfterFunc(setup, func() { closeQUIC(qconn) })
	defer stop()
	session := &Session{quic: qconn, Remote: remote}
	var ready bool
	defer func() {
		if !ready {
			session.Close()
		}
	}()

	datagrams := qconn.ConnectionState().SupportsDatagrams
	if !datagrams.Local || !datagrams.Remote {
		return nil, errors.New("server did not negotiate QUIC datagrams")
	}
	httpTransport := &http3.Transport{EnableDatagrams: true}
	session.http = httpTransport.NewClientConn(qconn)
	session.endpoint = *profile.Endpoint
	client := masque.NewClientConn(session.http)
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
			return temporary(errors.New("device already has an active session (HTTP 409)"))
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
