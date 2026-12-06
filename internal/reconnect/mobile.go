package reconnect

import (
	"context"
	"time"
)

// MobilePath is an eligible Android network. Equal priorities preserve the current path.
type MobilePath struct {
	Handle   uint64
	Priority int
	Cellular bool
}

// BackOffMobilePath records a failed check only while its session is active.
func BackOffMobilePath(ctx context.Context, retryAt map[uint64]time.Time, handle uint64, until time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if handle != 0 {
		retryAt[handle] = until
	}
	return nil
}

// ChooseMobilePath selects a candidate and reports when a backed-off candidate next becomes eligible.
func ChooseMobilePath(paths []MobilePath, current MobilePath, healthy bool, retryAt map[uint64]time.Time, now time.Time) (MobilePath, time.Time) {
	var best MobilePath
	var next time.Time
	for _, candidate := range paths {
		if candidate.Handle == current.Handle || (healthy && candidate.Priority <= current.Priority) {
			continue
		}
		if until := retryAt[candidate.Handle]; until.After(now) {
			if next.IsZero() || until.Before(next) {
				next = until
			}
			continue
		}
		if best.Handle == 0 || candidate.Priority > best.Priority ||
			(candidate.Priority == best.Priority && candidate.Handle < best.Handle) {
			best = candidate
		}
	}
	return best, next
}
