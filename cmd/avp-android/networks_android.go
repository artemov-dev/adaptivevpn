package main

/*
#include <stdlib.h>
#include "bridge_android.h"
*/
import "C"

import (
	"context"
	"errors"
	"sync"
	"time"
	"unsafe"

	"adaptivevpn/internal/reconnect"
)

type networkFeed struct {
	mu      sync.Mutex
	paths   []reconnect.MobilePath
	changed chan struct{}
	err     error
	done    chan struct{}
}

func watchNetworks(ctx context.Context, callbacks *C.struct_avp_callbacks) *networkFeed {
	f := &networkFeed{changed: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(f.done)
		revision := C.jlong(-1)
		for ctx.Err() == nil {
			var encoded *C.jlong
			count := int(C.avp_await_networks(callbacks, revision, &encoded))
			if count == 0 {
				f.publish(nil, context.Canceled)
				return
			}
			if count < 0 || (count-1)%3 != 0 {
				C.free(unsafe.Pointer(encoded))
				f.publish(nil, errors.New("could not read the Android network state"))
				return
			}
			values := unsafe.Slice(encoded, count)
			if revision != values[0] {
				revision = values[0]
				paths := make([]reconnect.MobilePath, 0, (count-1)/3)
				for i := 1; i < count; i += 3 {
					paths = append(paths, reconnect.MobilePath{
						Handle: uint64(values[i]), Priority: int(values[i+1]), Cellular: values[i+2] != 0,
					})
				}
				f.publish(paths, nil)
			}
			C.free(unsafe.Pointer(encoded))
		}
	}()
	return f
}

func (f *networkFeed) publish(paths []reconnect.MobilePath, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths, f.err = paths, err
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *networkFeed) snapshot() ([]reconnect.MobilePath, <-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paths, f.changed, f.err
}

func findNetwork(paths []reconnect.MobilePath, handle uint64) reconnect.MobilePath {
	for _, path := range paths {
		if path.Handle == handle {
			return path
		}
	}
	return reconnect.MobilePath{}
}

// bindAttempt cancels setup if Android removes the selected network before negotiation completes.
func (f *networkFeed) bindAttempt(ctx context.Context, handle uint64) (context.Context, func()) {
	setup, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for setup.Err() == nil {
			paths, changed, err := f.snapshot()
			if err != nil {
				cancel(err)
				return
			}
			if findNetwork(paths, handle).Handle == 0 {
				cancel(reconnect.ErrNetworkChanged)
				return
			}
			select {
			case <-setup.Done():
			case <-changed:
			}
		}
	}()
	return setup, func() {
		cancel(context.Canceled)
		<-done
	}
}

func waitNetworkEvent(ctx context.Context, changed <-chan struct{}, deadline time.Time) error {
	var alarm <-chan time.Time
	if !deadline.IsZero() {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		alarm = timer.C
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-changed:
	case <-alarm:
	}
	return nil
}
