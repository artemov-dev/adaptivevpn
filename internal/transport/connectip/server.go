package connectip

import (
	"context"
	"crypto/sha256"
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
	endpoint, err := uritemplate.New(profile.Endpoint.String())
	if err != nil {
		return errors.New("invalid CONNECT-IP endpoint")
	}
	handler := &serverHandler{endpoint: endpoint, devices: profile.Devices, forward: forward, policyPath: profile.PolicyPath}
	server := &http3.Server{
		TLSConfig: profile.TLS,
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
}

func (s *serverHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// quic-go constructs the request URL from :path for Extended CONNECT.
	path := r.URL.EscapedPath()
	if (path != config.TunnelPath && path != policy.Path) || r.URL.ForceQuery || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fingerprint := sha256.Sum256(r.TLS.VerifiedChains[0][0].Raw)
	ip, allowed := s.devices[fingerprint]
	if !allowed {
		w.WriteHeader(http.StatusForbidden)
		return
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
	if _, active := s.active.LoadOrStore(fingerprint, struct{}{}); active {
		w.WriteHeader(http.StatusConflict)
		return
	}
	defer s.active.Delete(fingerprint)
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
		_ = session.Wait(r.Context())
		return
	}
	s.forward(r.Context(), session)
}
