package connectip

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// RefreshPolicy reads the authenticated policy and maintains a cache dedicated
// to this profile. A temporary outage may use a valid cached copy.
func RefreshPolicy(ctx context.Context, profile config.Client, cachePath string) (policy.Document, bool, error) {
	return checkPolicy(ctx, profile, cachePath, nil, true)
}

// CheckPolicy validates the next policy against the applied cache. The caller
// can commit the candidate after its platform accepts the network settings.
func CheckPolicy(ctx context.Context, profile config.Client, cachePath string, socket net.PacketConn) (policy.Document, bool, error) {
	return checkPolicy(ctx, profile, cachePath, socket, false)
}

func checkPolicy(ctx context.Context, profile config.Client, cachePath string, socket net.PacketConn, save bool) (policy.Document, bool, error) {
	cached, cacheErr := policy.Read(cachePath)
	fallback := func(err error) (policy.Document, bool, error) {
		if ctx.Err() != nil {
			return policy.Document{}, false, ctx.Err()
		}
		if cacheErr != nil {
			return policy.Document{}, false, fmt.Errorf("policy unavailable and no valid cache: %w", errors.Join(err, cacheErr))
		}
		return cached, true, nil
	}

	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint := *profile.Endpoint
	endpoint.Path, endpoint.RawPath = policy.Path, ""
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return policy.Document{}, false, err
	}
	transport := &http3.Transport{
		TLSClientConfig: profile.TLS.Clone(),
		QUICConfig:      &quic.Config{InitialPacketSize: minimumQUICPacketSize},
	}
	if socket != nil {
		transport.Dial = func(ctx context.Context, _ string, tlsConfig *tls.Config, quicConfig *quic.Config) (*quic.Conn, error) {
			remote, err := resolveEndpoint(ctx, &endpoint, true)
			if err != nil {
				return nil, err
			}
			return quic.Dial(ctx, socket, net.UDPAddrFromAddrPort(remote), tlsConfig, quicConfig)
		}
	}
	defer transport.Close()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		var verification *tls.CertificateVerificationError
		var alert tls.AlertError
		var transportErr *quic.TransportError
		if errors.As(err, &verification) || errors.As(err, &alert) ||
			(errors.As(err, &transportErr) && transportErr.ErrorCode.IsCryptoError()) {
			return policy.Document{}, false, fmt.Errorf("policy authentication failed: %w", err)
		}
		var networkErr net.Error
		var requestErr *url.Error
		cause := err
		if errors.As(err, &requestErr) {
			cause = requestErr.Err
		}
		if errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, io.EOF) ||
			errors.As(cause, &networkErr) {
			return fallback(err)
		}
		return policy.Document{}, false, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		err := fmt.Errorf("policy server returned HTTP %d", response.StatusCode)
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
			return fallback(err)
		}
		return policy.Document{}, false, err
	}
	doc, err := policy.Decode(response.Body)
	if err != nil {
		return policy.Document{}, false, err
	}
	if cacheErr == nil {
		if doc.Revision < cached.Revision || (doc.Revision == cached.Revision && !doc.SameRules(cached)) {
			return policy.Document{}, false, errors.New("policy server returned an older or conflicting revision")
		}
		if doc.Revision == cached.Revision {
			return doc, false, nil
		}
	}
	if save {
		if err := policy.Write(cachePath, doc); err != nil {
			return policy.Document{}, false, fmt.Errorf("save policy cache: %w", err)
		}
	}
	return doc, false, nil
}
