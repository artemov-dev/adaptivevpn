package reconnect

import (
	"context"
	"errors"
	"fmt"
	"time"

	"adaptivevpn/internal/transport/connectip"
)

var ErrNetworkChanged = errors.New("the underlying network changed")

const (
	stableSession = 30 * time.Second
	maxRetries    = 8
	firstDelay    = time.Second
	maxDelay      = 8 * time.Second
	networkPoll   = time.Second
)

// Run retries a lost session after the first connection. The attempt calls ready
// after its network settings are active and releases them before returning.
func Run(ctx context.Context, attempt func(context.Context, func()) error, waiting func(time.Duration)) error {
	return run(ctx, attempt, waiting, firstDelay)
}

func run(ctx context.Context, attempt func(context.Context, func()) error, waiting func(time.Duration), initialDelay time.Duration) error {
	connected := false
	retries := 0
	delay := initialDelay
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var readyAt time.Time
		err := attempt(ctx, func() { readyAt = time.Now() })
		if !readyAt.IsZero() {
			connected = true
			// A new network starts a new recovery after a working tunnel.
			if time.Since(readyAt) >= stableSession || errors.Is(err, ErrNetworkChanged) {
				retries, delay = 0, initialDelay
			}
		}
		if ctx.Err() != nil {
			if err != nil && !errors.Is(err, ctx.Err()) {
				return err
			}
			return ctx.Err()
		}
		if !connected || (err != nil && !connectip.IsTemporary(err) && !errors.Is(err, ErrNetworkChanged)) {
			return err
		}
		if retries == maxRetries {
			if err == nil {
				return errors.New("automatic VPN recovery exhausted")
			}
			return fmt.Errorf("automatic VPN recovery exhausted: %w", err)
		}
		waiting(delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		retries++
		delay = min(2*delay, maxDelay)
	}
}

// WatchNetwork ties one attempt to an underlying network. Stop waits for the
// monitor to leave, including any platform call already in progress.
func WatchNetwork(ctx context.Context, changed func() bool) (context.Context, func()) {
	child, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(networkPoll)
		defer ticker.Stop()
		for {
			if changed() {
				cancel(ErrNetworkChanged)
				return
			}
			select {
			case <-child.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return child, func() {
		cancel(context.Canceled)
		<-done
	}
}
