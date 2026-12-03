package windowsnet

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"

	"adaptivevpn/internal/policy"
)

// directRoutes records whether each selected route was created by this client.
type directRoutes struct {
	routes map[netip.Prefix]bool
	add    func(netip.Prefix) (bool, error)
	remove func(netip.Prefix) error
}

func (r directRoutes) replace(ctx context.Context, prefixes []netip.Prefix, save func() error) (err error) {
	want := make(map[netip.Prefix]bool, len(prefixes))
	for _, prefix := range prefixes {
		want[prefix] = true
	}

	var removed, added []netip.Prefix
	defer func() {
		if err == nil {
			return
		}
		if rollback := r.restore(removed, added); rollback != nil {
			err = errors.Join(err, policy.ErrRollback, rollback)
		}
	}()

	for _, prefix := range slices.SortedFunc(maps.Keys(r.routes), netip.Prefix.Compare) {
		if want[prefix] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		created := r.routes[prefix]
		if created {
			if err := r.remove(prefix); err != nil {
				return fmt.Errorf("remove an obsolete direct route: %w", err)
			}
			removed = append(removed, prefix)
			delete(r.routes, prefix)
		}
	}
	for _, prefix := range prefixes {
		if _, exists := r.routes[prefix]; exists {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		created, err := r.add(prefix)
		if err != nil {
			return fmt.Errorf("add a direct route: %w", err)
		}
		r.routes[prefix] = created
		added = append(added, prefix)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := save(); err != nil {
		return err
	}
	for prefix := range r.routes {
		if !want[prefix] {
			delete(r.routes, prefix)
		}
	}
	return nil
}

func (r directRoutes) restore(removed, added []netip.Prefix) error {
	var failures []error
	for i := len(added) - 1; i >= 0; i-- {
		prefix := added[i]
		if r.routes[prefix] {
			if err := r.remove(prefix); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		delete(r.routes, prefix)
	}
	for _, prefix := range removed {
		created, err := r.add(prefix)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		r.routes[prefix] = created
	}
	return errors.Join(failures...)
}
