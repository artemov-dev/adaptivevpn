package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxRequest = 8 << 10

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	digest := tokenDigest(token)
	if !ok || digest == "" || len(r.Header.Values("Authorization")) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case s.inProgress <- struct{}{}:
		defer func() { <-s.inProgress }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}

	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second))
	body := http.MaxBytesReader(w, r.Body, maxRequest)
	defer body.Close()
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	var req Request
	err := decoder.Decode(&req)
	if err == nil {
		err = decoder.Decode(new(json.RawMessage))
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	case err != io.EOF || req.CSR == "":
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	reply, err := s.redeem(ctx, digest, req.CSR)
	switch {
	case errors.Is(err, errDenied):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, errCSR):
		w.WriteHeader(http.StatusBadRequest)
	case err != nil:
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}
}
