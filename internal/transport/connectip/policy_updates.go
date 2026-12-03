package connectip

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"adaptivevpn/internal/policy"
)

const policyInterval = 5 * time.Minute

var errPolicyUnauthorized = errors.New("policy server returned HTTP 403")

type ApplyPolicy func(ctx context.Context, current, next policy.Document, save func() error) error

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
		return policy.Document{}, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return policy.Decode(response.Body)
	case http.StatusForbidden:
		return policy.Document{}, errPolicyUnauthorized
	default:
		return policy.Document{}, fmt.Errorf("policy server returned HTTP %d", response.StatusCode)
	}
}

func watchPolicy(ctx context.Context, interval time.Duration, current policy.Document, cached bool, cachePath string,
	fetch func(context.Context) (policy.Document, error), apply ApplyPolicy, report func(policy.Document, error)) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var previousError string
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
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
