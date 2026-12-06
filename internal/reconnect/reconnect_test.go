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

func TestPersistentRestartsBackoffAfterLiveMigration(t *testing.T) {
	rejected := errors.New("profile rejected")
	var delays []time.Duration
	attempts := 0
	err := run(t.Context(), func(_ context.Context, ready func()) error {
		attempts++
		switch attempts {
		case 1, 2:
			ready()
			return context.DeadlineExceeded
		case 3:
			ready()
			ready() // The established tunnel moved to another network.
			return context.DeadlineExceeded
		default:
			return rejected
		}
	}, func(delay time.Duration) { delays = append(delays, delay) }, time.Millisecond, -1)
	want := []time.Duration{time.Millisecond, 2 * time.Millisecond, time.Millisecond}
	if !errors.Is(err, rejected) || !reflect.DeepEqual(delays, want) {
		t.Fatalf("delays %v and error %v, want delays %v and error %v", delays, err, want, rejected)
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

func TestPersistentRetriesTemporaryInitialSetupButStopsOnRejection(t *testing.T) {
	denied := errors.New("device is not authorized")
	var delays []time.Duration
	attempts := 0
	err := run(t.Context(), func(context.Context, func()) error {
		attempts++
		if attempts < 3 {
			return context.DeadlineExceeded
		}
		return denied
	}, func(delay time.Duration) { delays = append(delays, delay) }, time.Microsecond, -1)
	if !errors.Is(err, denied) || attempts != 3 || !reflect.DeepEqual(delays, []time.Duration{time.Microsecond, 2 * time.Microsecond}) {
		t.Fatalf("attempts %d, delays %v, error %v", attempts, delays, err)
	}
}

func TestChooseMobilePathRespectsHealthAndCooldown(t *testing.T) {
	wifi := MobilePath{Handle: 1, Priority: 2}
	cell := MobilePath{Handle: 2, Priority: 1, Cellular: true}
	now := time.Now()
	paths := []MobilePath{cell, wifi}
	tests := []struct {
		name    string
		current MobilePath
		healthy bool
		failed  map[uint64]time.Time
		want    MobilePath
	}{
		{name: "first connection prefers validated Wi-Fi", want: wifi},
		{name: "working Wi-Fi stays", current: wifi, healthy: true},
		{name: "failed validated Wi-Fi yields to cellular", current: wifi, want: cell},
		{name: "validated Wi-Fi can be probed while cellular works", current: cell, healthy: true, want: wifi},
		{name: "failed Wi-Fi stays in cooldown", current: cell, healthy: true, failed: map[uint64]time.Time{1: now.Add(time.Second)}},
		{name: "Wi-Fi becomes eligible again", current: cell, healthy: true, failed: map[uint64]time.Time{1: now}, want: wifi},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, next := ChooseMobilePath(paths, test.current, test.healthy, test.failed, now)
			if got != test.want {
				t.Fatalf("candidate %+v, want %+v", got, test.want)
			}
			if retryAt := test.failed[1]; retryAt.After(now) && next != retryAt {
				t.Fatalf("retry at %v, want %v", next, retryAt)
			}
		})
	}
}

func TestMobilePathBackoffDistinguishesSessionCancellationFromProbeTimeout(t *testing.T) {
	cell := MobilePath{Handle: 2, Priority: 1, Cellular: true}
	now := time.Now()
	until := now.Add(5 * time.Second)
	retryAt := make(map[uint64]time.Time)

	session, cancel := context.WithCancel(t.Context())
	probe, stopProbe := context.WithTimeout(session, time.Second)
	defer stopProbe()
	cancel()
	if err := probe.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("probe returned %v after its session closed", err)
	}
	if err := BackOffMobilePath(session, retryAt, cell.Handle, until); !errors.Is(err, context.Canceled) {
		t.Fatalf("backoff returned %v after its session closed", err)
	}
	if candidate, next := ChooseMobilePath([]MobilePath{cell}, MobilePath{}, false, retryAt, now); candidate != cell || !next.IsZero() {
		t.Fatalf("canceled probe left candidate %+v with retry time %v", candidate, next)
	}

	probe, stopTimeout := context.WithDeadline(t.Context(), now.Add(-time.Second))
	defer stopTimeout()
	if err := probe.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired probe returned %v", err)
	}
	if err := BackOffMobilePath(t.Context(), retryAt, cell.Handle, until); err != nil {
		t.Fatal(err)
	}
	if candidate, next := ChooseMobilePath([]MobilePath{cell}, MobilePath{}, false, retryAt, now); candidate.Handle != 0 || !next.Equal(until) {
		t.Fatalf("timed-out probe left candidate %+v with retry time %v, want %v", candidate, next, until)
	}
}
