package reconnect

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRunRecoversThenStopsOnRejection(t *testing.T) {
	denied := errors.New("device is not authorized")
	var delays []time.Duration
	attempts := 0
	err := run(t.Context(), func(_ context.Context, ready func()) error {
		attempts++
		switch attempts {
		case 1:
			ready()
			return ErrNetworkChanged
		case 2:
			return context.DeadlineExceeded
		case 3:
			ready()
			return nil // An established transport can close cleanly without a local stop.
		default:
			return denied
		}
	}, func(delay time.Duration) { delays = append(delays, delay) }, time.Millisecond, maxRetries)
	if !errors.Is(err, denied) || attempts != 4 {
		t.Fatalf("got %d attempts with error %v", attempts, err)
	}
	want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}
	if !reflect.DeepEqual(delays, want) {
		t.Fatalf("delays %v, want %v", delays, want)
	}
}

func TestRunDoesNotRetryAnUnconnectedProfile(t *testing.T) {
	err := run(t.Context(), func(context.Context, func()) error {
		return context.DeadlineExceeded
	}, func(time.Duration) { t.Fatal("retried the initial connection") }, time.Millisecond, maxRetries)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestRunCapsRepeatedShortSessions(t *testing.T) {
	attempts := 0
	err := run(t.Context(), func(_ context.Context, ready func()) error {
		attempts++
		ready()
		return nil
	}, func(time.Duration) {}, time.Microsecond, maxRetries)
	if attempts != maxRetries+1 || err == nil || !strings.Contains(err.Error(), "recovery exhausted") {
		t.Fatalf("got %d attempts with error %v", attempts, err)
	}
}

func TestRunRestartsBackoffWhenARecoveredSessionChangesNetwork(t *testing.T) {
	var delays []time.Duration
	rejected := errors.New("profile rejected")
	attempts := 0
	err := run(t.Context(), func(_ context.Context, ready func()) error {
		attempts++
		switch attempts {
		case 1, maxRetries + 1:
			ready()
			return ErrNetworkChanged
		case maxRetries + 2:
			return rejected
		default:
			return context.DeadlineExceeded
		}
	}, func(delay time.Duration) { delays = append(delays, delay) }, time.Microsecond, maxRetries)
	if !errors.Is(err, rejected) || len(delays) != maxRetries+1 {
		t.Fatalf("got %d retries with error %v", len(delays), err)
	}
	if delay := delays[len(delays)-1]; delay != time.Microsecond {
		t.Fatalf("retry after switching networks waited %v", delay)
	}
}

func TestRunCancelsBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	err := run(ctx, func(_ context.Context, ready func()) error {
		attempts++
		ready()
		return ErrNetworkChanged
	}, func(time.Duration) { cancel() }, time.Second, maxRetries)
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %d attempts with error %v", attempts, err)
	}
}

func TestPersistentRecoverySurvivesLongOutageAndStopsOnRejection(t *testing.T) {
	rejected := errors.New("profile rejected")
	attempts := 0
	err := run(t.Context(), func(_ context.Context, ready func()) error {
		attempts++
		switch attempts {
		case 1:
			return ErrNetworkChanged
		case 2:
			ready()
			return ErrNetworkChanged
		case maxRetries + 4:
			ready()
			return rejected
		default:
			return context.DeadlineExceeded
		}
	}, func(time.Duration) {}, time.Microsecond, -1)
	if !errors.Is(err, rejected) || attempts != maxRetries+4 {
		t.Fatalf("got %d attempts with error %v", attempts, err)
	}
}
