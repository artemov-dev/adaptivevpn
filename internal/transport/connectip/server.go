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
	"sync"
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
	active     sync.Map
	forward    func(context.Context, *Session)
	policyPath string
	enrollment Enrollment
}

type sessionLease struct {
	managed bool
	cancel  context.CancelFunc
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
			var active map[[sha256.Size]byte]context.CancelFunc
			s.active.Range(func(key, value any) bool {
				lease := value.(sessionLease)
				if lease.managed {
					if active == nil {
						active = make(map[[sha256.Size]byte]context.CancelFunc)
					}
					active[key.([sha256.Size]byte)] = lease.cancel
				}
				return true
			})
			if active == nil {
				continue
			}
			// Read after collecting the leases so a new grant cannot be checked against an older snapshot.
			addresses, err := s.enrollment.AuthorizedDevices()
			for id, cancel := range active {
				if _, ok := addresses[id]; err != nil || !ok {
					cancel()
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
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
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
	if _, active := s.active.LoadOrStore(fingerprint, sessionLease{managed: !configured, cancel: cancel}); active {
		w.WriteHeader(http.StatusConflict)
		return
	}
	defer s.active.Delete(fingerprint)
	if !configured {
		// Recheck after the lease becomes visible, so a revocation during setup
		// is observed either here or by the active session watcher.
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
	if s.forward == nil {
		_ = session.Wait(ctx)
		return
	}
	s.forward(ctx, session)
}
