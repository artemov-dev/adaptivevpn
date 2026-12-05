package connectip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"adaptivevpn/internal/policy"
)

const policyInterval = 6 * time.Hour

var errPolicyUnauthorized = errors.New("policy server returned HTTP 403")

type ApplyPolicy func(ctx context.Context, current, next policy.Document, save func() error) error

// InitialPolicy checks the routing rules on the authenticated tunnel connection.
// A valid cache permits a shorter startup deadline and fallback on transient failures.
func (s *Session) InitialPolicy(ctx context.Context, cachePath string, cachedTimeout time.Duration) (policy.Document, bool, error) {
	cached, cacheErr := policy.Read(cachePath)
	request := ctx
	if cacheErr == nil {
		var cancel context.CancelFunc
		request, cancel = context.WithTimeout(ctx, cachedTimeout)
		defer cancel()
	}
	next, err := s.fetchPolicy(request)
	if ctx.Err() != nil {
		return policy.Document{}, false, ctx.Err()
	}
	if cacheErr == nil {
		if IsTemporary(err) && s.quic.Context().Err() == nil {
			return cached, true, nil
		}
		if err == nil {
			err = validatePolicyAdvance(cached, next)
		}
	}
	return next, false, err
}

// WatchPolicy checks the server on the existing authenticated HTTP/3 connection.
// apply must restore the previous network settings if it or save fails.
func (s *Session) WatchPolicy(ctx context.Context, initial policy.Document, cached bool, cachePath string, apply ApplyPolicy, report func(policy.Document, error)) (context.Context, func() error) {
	child, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		err := watchPolicy(child, policyInterval, initial, cached, cachePath, s.fetchPolicy, apply, report)
		cancel()
		done <- err
	}()
	return child, func() error {
		cancel()
		return <-done
	}
}

func (s *Session) fetchPolicy(ctx context.Context) (policy.Document, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := policyRequest(requestCtx, s.endpoint)
	if err != nil {
		return policy.Document{}, err
	}
	response, err := s.http.RoundTrip(req)
	if err != nil {
		if requestCtx.Err() != nil {
			return policy.Document{}, requestCtx.Err()
		}
		var networkErr net.Error
		if errors.Is(err, io.EOF) || errors.As(err, &networkErr) {
			err = temporary(err)
		}
		return policy.Document{}, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		doc, err := policy.Decode(response.Body)
		if err != nil && requestCtx.Err() != nil {
			return policy.Document{}, requestCtx.Err()
		}
		return doc, err
	case http.StatusForbidden:
		return policy.Document{}, errPolicyUnauthorized
	default:
		err := fmt.Errorf("policy server returned HTTP %d", response.StatusCode)
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
			err = temporary(err)
		}
		return policy.Document{}, err
	}
}

func watchPolicy(ctx context.Context, interval time.Duration, current policy.Document, cached bool, cachePath string,
	fetch func(context.Context) (policy.Document, error), apply ApplyPolicy, report func(policy.Document, error)) error {
	delay := interval
	if cached {
		delay = 0
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var previousError string
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		timer.Reset(interval)
		next, err := fetch(ctx)
		if err == nil {
			err = validatePolicyAdvance(current, next)
		}
		changed := err == nil && next.Revision != current.Revision
		if changed && ctx.Err() == nil {
			err = apply(ctx, current, next, func() error {
				if err := policy.Write(cachePath, next); err != nil {
					return fmt.Errorf("save routing policy: %w", err)
				}
				return nil
			})
		}
		if errors.Is(err, policy.ErrRollback) || errors.Is(err, errPolicyUnauthorized) {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if message := err.Error(); message != previousError {
				previousError = message
				report(current, err)
			}
			continue
		}
		if changed {
			current = next
		}
		if changed || cached || previousError != "" {
			report(current, nil)
		}
		cached, previousError = false, ""
	}
}
