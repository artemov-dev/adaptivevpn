package connectip

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"adaptivevpn/internal/policy"
)

func TestWatchPolicyKeepsAppliedRevisionUntilUpdateSucceeds(t *testing.T) {
	current := policy.Document{SchemaVersion: 1, Revision: 7, RUDate: "2026-11-29",
		RUIPv4: []netip.Prefix{netip.MustParsePrefix("2.56.24.0/23")}, ExcludedApps: []string{}}
	next := current
	next.Revision++
	next.ExcludedApps = []string{"com.example.app"}
	conflicting := next
	conflicting.Revision = current.Revision
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := policy.Write(path, current); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	fetches, attempts := 0, 0
	var reports []uint64
	err := watchPolicy(ctx, time.Millisecond, current, false, path, func(context.Context) (policy.Document, error) {
		fetches++
		switch fetches {
		case 1:
			return policy.Document{}, errors.New("HTTP 503")
		case 2:
			return conflicting, nil
		case 3, 4:
			return next, nil
		case 5:
			return current, nil
		default:
			return policy.Document{}, errPolicyUnauthorized
		}
	}, func(_ context.Context, old, candidate policy.Document, save func() error) error {
		attempts++
		if old.Revision != current.Revision || candidate.Revision != next.Revision {
			t.Fatalf("unexpected application from %d to %d", old.Revision, candidate.Revision)
		}
		if attempts == 1 {
			return errors.New("the platform rejected an update")
		}
		return save()
	}, func(applied policy.Document, err error) {
		reports = append(reports, applied.Revision)
		onDisk, readErr := policy.Read(path)
		if readErr != nil || onDisk.Revision != applied.Revision {
			t.Fatalf("reported revision %d with cache %d: %v", applied.Revision, onDisk.Revision, readErr)
		}
	})
	if !errors.Is(err, errPolicyUnauthorized) || attempts != 2 || !reflect.DeepEqual(reports, []uint64{7, 7, 7, 8, 8}) {
		t.Fatalf("attempts %d, reports %v, error %v", attempts, reports, err)
	}
}

func TestWatchPolicyChecksImmediatelyAfterCachedStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	current := policy.Document{SchemaVersion: 1, Revision: 7, RUDate: "2026-11-29",
		RUIPv4: []netip.Prefix{netip.MustParsePrefix("2.56.24.0/23")}, ExcludedApps: []string{}}
	reports := 0
	err := watchPolicy(ctx, policyInterval, current, true, "", func(context.Context) (policy.Document, error) {
		return current, nil
	}, func(context.Context, policy.Document, policy.Document, func() error) error {
		t.Fatal("unchanged policy should not be reapplied")
		return nil
	}, func(applied policy.Document, err error) {
		reports++
		if applied.Revision != current.Revision || err != nil {
			t.Fatalf("unexpected policy confirmation: revision %d, %v", applied.Revision, err)
		}
		cancel()
	})
	if err != nil || reports != 1 {
		t.Fatalf("expected immediate confirmation of the cached policy, got %d reports and %v", reports, err)
	}
}

func TestWatchPolicyWaitsSixHoursAfterFreshStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		err := watchPolicy(t.Context(), policyInterval, policy.Document{}, false, "", func(context.Context) (policy.Document, error) {
			return policy.Document{}, errPolicyUnauthorized
		}, nil, nil)
		if elapsed := time.Since(started); elapsed != 6*time.Hour || !errors.Is(err, errPolicyUnauthorized) {
			t.Fatalf("first scheduled check after %v, error %v", elapsed, err)
		}
	})
}
