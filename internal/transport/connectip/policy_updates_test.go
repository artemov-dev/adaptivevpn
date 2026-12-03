package connectip

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"reflect"
	"testing"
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
