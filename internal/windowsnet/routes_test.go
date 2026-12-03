package windowsnet

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"testing"

	"adaptivevpn/internal/policy"
)

func TestDirectPolicyRollsBackOwnedRoutes(t *testing.T) {
	old := netip.MustParsePrefix("2.56.24.0/23")
	existing := netip.MustParsePrefix("2.57.0.0/24")
	next := netip.MustParsePrefix("2.58.0.0/24")
	present := map[netip.Prefix]bool{old: true, existing: true}
	unwritable := errors.New("policy cache is unwritable")
	failRemoval := false
	r := directRoutes{
		routes: map[netip.Prefix]bool{old: true, existing: false},
		add: func(prefix netip.Prefix) (bool, error) {
			if present[prefix] {
				return false, nil
			}
			present[prefix] = true
			return true, nil
		},
		remove: func(prefix netip.Prefix) error {
			if failRemoval && prefix == next {
				return errors.New("cannot remove candidate route")
			}
			delete(present, prefix)
			return nil
		},
	}
	save := func() error { return unwritable }
	err := r.replace(t.Context(), []netip.Prefix{next}, save)
	if !errors.Is(err, unwritable) || errors.Is(err, policy.ErrRollback) ||
		!maps.Equal(present, map[netip.Prefix]bool{old: true, existing: true}) ||
		!maps.Equal(r.routes, map[netip.Prefix]bool{old: true, existing: false}) {
		t.Fatalf("rollback left routes %v, ownership %v, error %v", present, r.routes, err)
	}
	failRemoval = true
	err = r.replace(t.Context(), []netip.Prefix{next}, save)
	if !errors.Is(err, policy.ErrRollback) || !r.routes[next] {
		t.Fatalf("failed rollback lost ownership of the candidate: %v, %v", r.routes, err)
	}
}

func TestDirectPolicyLeavesExistingSystemRoute(t *testing.T) {
	old := netip.MustParsePrefix("2.56.24.0/23")
	existing := netip.MustParsePrefix("2.57.0.0/24")
	next := netip.MustParsePrefix("2.58.0.0/24")
	r := directRoutes{
		routes: map[netip.Prefix]bool{old: true, existing: false},
		add: func(prefix netip.Prefix) (bool, error) {
			if prefix != next {
				t.Fatalf("unexpected addition of %s", prefix)
			}
			return true, nil
		},
		remove: func(prefix netip.Prefix) error {
			if prefix != old {
				t.Fatalf("unexpected removal of %s", prefix)
			}
			return nil
		},
	}
	if err := r.replace(context.Background(), []netip.Prefix{next}, func() error { return nil }); err != nil ||
		!maps.Equal(r.routes, map[netip.Prefix]bool{next: true}) {
		t.Fatalf("replacement left ownership %v, error %v", r.routes, err)
	}
}
