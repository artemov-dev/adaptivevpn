package connectip

import (
	"context"
	"errors"
	"net/http"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	"github.com/quic-go/quic-go"
)

var ErrPathEndpointChanged = errors.New("the VPN server address changed on the candidate network")

// MatchPathEndpoint checks whether the existing QUIC peer is the address selected on the new network.
func (s *Session) MatchPathEndpoint(ctx context.Context, lookup EndpointLookup) error {
	remote, err := resolveEndpoint(ctx, &s.endpoint, true, lookup)
	if err == nil && remote != s.Remote {
		return ErrPathEndpointChanged
	}
	return err
}

// AddPath registers a candidate transport. The caller retains the transport until the session closes.
func (s *Session) AddPath(transport *quic.Transport) (*quic.Path, error) {
	return s.quic.AddPath(transport)
}

// CheckEndpoint verifies TLS and authorization without opening a CONNECT-IP stream.
func CheckEndpoint(ctx context.Context, profile config.Client, options DialOptions) error {
	session, err := dialHTTP3(ctx, profile, nil, options)
	if err != nil {
		return err
	}
	defer session.Close()
	return session.CheckPath(ctx)
}

// CheckPath uses a bodyless request on the authenticated HTTP/3 connection.
func (s *Session) CheckPath(ctx context.Context) error {
	endpoint := s.endpoint
	endpoint.Path, endpoint.RawPath = policy.Path, ""
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint.String(), nil)
	if err != nil {
		return err
	}
	response, err := s.http.RoundTrip(request)
	if err != nil {
		return setupError(ctx, nil, err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent, http.StatusOK, http.StatusMethodNotAllowed:
		// Older servers check authorization before rejecting HEAD.
		return nil
	default:
		return setupError(ctx, response, nil)
	}
}
