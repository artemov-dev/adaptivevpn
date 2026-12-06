package connectip

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	masque "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/yosida95/uritemplate/v3"
)

func Serve(ctx context.Context, socket net.PacketConn, profile config.Server, forward func(context.Context, *Session)) error {
	return ServeWithEnrollment(ctx, socket, profile, forward, nil)
}

type Enrollment interface {
	http.Handler
	AuthorizedDevices() (map[[sha256.Size]byte]netip.Addr, error)
}

func ServeWithEnrollment(ctx context.Context, socket net.PacketConn, profile config.Server, forward func(context.Context, *Session), enrollment Enrollment) error {
	endpoint, err := uritemplate.New(profile.Endpoint.String())
	if err != nil {
		return errors.New("invalid CONNECT-IP endpoint")
	}
	handler := &serverHandler{endpoint: endpoint, devices: profile.Devices, forward: forward, policyPath: profile.PolicyPath, enrollment: enrollment}
	tlsConfig := profile.TLS
	if enrollment != nil {
		tlsConfig = tlsConfig.Clone()
		tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
		watch, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			handler.watchDevices(watch)
		}()
		defer func() {
			cancel()
			<-done
		}()
	}
	server := &http3.Server{
		TLSConfig: tlsConfig,
		QUICConfig: &quic.Config{
			MaxIdleTimeout:     45 * time.Second,
			MaxIncomingStreams: 4,
			InitialPacketSize:  minimumQUICPacketSize,
		},
		EnableDatagrams:   true,
		MaxHeaderBytes:    8 << 10,
		ReadHeaderTimeout: 5 * time.Second,
		Handler:           handler,
		Logger:            slog.New(slog.DiscardHandler),
	}
	closed := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { closed <- server.Close() })
	serveErr := server.Serve(socket)
	var closeErr error
	if stop() {
		closeErr = server.Close()
	} else {
		closeErr = <-closed
	}
	if ctx.Err() != nil && errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, closeErr)
}

type serverHandler struct {
	endpoint   *uritemplate.Template
	devices    map[[sha256.Size]byte]netip.Addr
	sessions   sessionRegistry
	forward    func(context.Context, *Session)
	policyPath string
	enrollment Enrollment
}

const deviceCheckInterval = 500 * time.Millisecond

func (s *serverHandler) watchDevices(ctx context.Context) {
	ticker := time.NewTicker(deviceCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			leases := s.sessions.managed()
			if len(leases) == 0 {
				continue
			}
			// Read after collecting the leases so a new grant cannot be checked against an older snapshot.
			addresses, err := s.enrollment.AuthorizedDevices()
			for lease, id := range leases {
				if _, ok := addresses[id]; err != nil || !ok {
					lease.cancel()
				}
			}
		}
	}
}

func (s *serverHandler) enrolledAddress(w http.ResponseWriter, fingerprint [sha256.Size]byte) (netip.Addr, bool) {
	if s.enrollment != nil {
		addresses, err := s.enrollment.AuthorizedDevices()
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return netip.Addr{}, false
		}
		if ip, ok := addresses[fingerprint]; ok {
			return ip, true
		}
	}
	w.WriteHeader(http.StatusForbidden)
	return netip.Addr{}, false
}

func (s *serverHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// quic-go constructs the request URL from :path for Extended CONNECT.
	path := r.URL.EscapedPath()
	if path == config.EnrollPath && s.enrollment != nil && !r.URL.ForceQuery && r.URL.RawQuery == "" {
		s.enrollment.ServeHTTP(w, r)
		return
	}
	if (path != config.TunnelPath && path != policy.Path) || r.URL.ForceQuery || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fingerprint := sha256.Sum256(r.TLS.VerifiedChains[0][0].Raw)
	ip, configured := s.devices[fingerprint]
	if !configured {
		var allowed bool
		ip, allowed = s.enrolledAddress(w, fingerprint)
		if !allowed {
			return
		}
	}
	if path == policy.Path {
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		doc, err := policy.Read(s.policyPath)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
		return
	}
	req, err := masque.ParseProxyRequest(r, s.endpoint)
	if err != nil {
		var parseErr *masque.ProxyRequestParseError
		if errors.As(err, &parseErr) {
			w.WriteHeader(parseErr.HTTPStatus)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	replace := hasReplacementVersion(r.Header)
	lease := &sessionLease{managed: !configured, cancel: cancel, done: make(chan struct{})}
	previous, reserved := s.sessions.reserve(fingerprint, lease, replace)
	if !reserved {
		w.WriteHeader(http.StatusConflict)
		return
	}
	defer s.sessions.release(fingerprint, lease)
	if !configured {
		// The watcher can now revoke this lease while setup is in progress.
		var allowed bool
		ip, allowed = s.enrolledAddress(w, fingerprint)
		if !allowed {
			return
		}
		if ctx.Err() != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	}
	if replace {
		w.Header().Set(replaceSessionHeader, replaceSessionVersion)
	}
	proxy := &masque.Proxy{}
	conn, err := proxy.Proxy(w, req)
	if err != nil {
		return
	}
	session := &Session{Address: netip.PrefixFrom(ip, 32), conn: conn}
	defer session.Close()
	if err := conn.AssignAddresses([]netip.Prefix{session.Address}); err != nil {
		return
	}
	if err := conn.AdvertiseRoute([]masque.IPRoute{defaultRoute}); err != nil {
		return
	}
	if replace {
		if !s.replaceSession(ctx, fingerprint, lease, previous, session) {
			return
		}
	} else if !s.sessions.promote(ctx, fingerprint, lease) {
		return
	}
	if s.forward == nil {
		_ = session.Wait(ctx)
		return
	}
	s.forward(ctx, session)
}

func (s *serverHandler) replaceSession(ctx context.Context, id [sha256.Size]byte, lease, previous *sessionLease, session *Session) bool {
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := session.conn.ReceiveAddressRequest(setup)
	if err != nil {
		return false
	}
	if len(request.Prefixes) != 1 || request.Prefixes[0] != session.Address {
		// Keep the stream open while the peer receives the queued rejection.
		if err := request.Respond(make([]netip.Prefix, len(request.Prefixes)), nil); err == nil {
			_ = session.Wait(setup)
		}
		return false
	}
	if !s.replacementAuthorized(setup, id, lease, session.Address.Addr()) {
		return false
	}
	if previous != nil {
		previous.cancel()
		// The old handler closes done after its relay and TUN route have been released.
		select {
		case <-previous.done:
		case <-setup.Done():
			return false
		}
		if !s.replacementAuthorized(setup, id, lease, session.Address.Addr()) {
			return false
		}
	}
	if !s.sessions.promote(setup, id, lease) {
		return false
	}
	return request.Respond([]netip.Prefix{session.Address}, nil) == nil
}

func (s *serverHandler) replacementAuthorized(ctx context.Context, id [sha256.Size]byte, lease *sessionLease, ip netip.Addr) bool {
	if lease.managed {
		addresses, err := s.enrollment.AuthorizedDevices()
		if err != nil || addresses[id] != ip {
			return false
		}
	}
	return ctx.Err() == nil
}
