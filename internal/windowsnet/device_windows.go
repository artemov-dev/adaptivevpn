package windowsnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

const adapterName = "AdaptiveVPN"

type Device struct {
	adapter   *wintun.Adapter
	session   wintun.Session
	stop      windows.Handle
	closeOnce sync.Once
	closeErr  error
}

func Lock() (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(`Global\AdaptiveVPN-Network`)
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(handle)
		return 0, errors.New("an AdaptiveVPN network worker is already running")
	}
	return handle, err
}

func Open(ctx context.Context) (*Device, error) {
	if existing, err := wintun.OpenAdapter(adapterName); err == nil {
		existing.Close()
		return nil, errors.New("an adapter named AdaptiveVPN already exists")
	}
	adapter, err := createAdapter(ctx)
	if err != nil {
		return nil, fmt.Errorf("create the Wintun adapter: %w", err)
	}
	session, err := adapter.StartSession(2 * 1024 * 1024)
	if err != nil {
		return nil, errors.Join(err, adapter.Close())
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		session.End()
		return nil, errors.Join(err, adapter.Close())
	}
	return &Device{adapter: adapter, session: session, stop: stop}, nil
}

func createAdapter(ctx context.Context) (*wintun.Adapter, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		adapter, err := wintun.CreateAdapter(adapterName, adapterName, nil)
		if !errors.Is(err, windows.ERROR_NOT_READY) || attempt == 3 {
			return adapter, err
		}
		// The driver can be temporarily unavailable while Windows initializes it.
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (d *Device) luid() winipcfg.LUID {
	return winipcfg.LUID(d.adapter.LUID())
}

func (d *Device) Read(buffer []byte) (int, error) {
	events := []windows.Handle{d.stop, d.session.ReadWaitEvent()}
	for {
		if err := d.checkOpen(); err != nil {
			return 0, err
		}
		packet, err := d.session.ReceivePacket()
		switch {
		case err == nil:
			if len(packet) > len(buffer) {
				d.session.ReleaseReceivePacket(packet)
				continue
			}
			n := copy(buffer, packet)
			d.session.ReleaseReceivePacket(packet)
			return n, nil
		case errors.Is(err, windows.ERROR_NO_MORE_ITEMS):
			event, err := windows.WaitForMultipleObjects(events, false, windows.INFINITE)
			if err != nil {
				return 0, err
			}
			if event == windows.WAIT_OBJECT_0 {
				return 0, net.ErrClosed
			}
		default:
			return 0, err
		}
	}
}

func (d *Device) Write(data []byte) (int, error) {
	if err := d.checkOpen(); err != nil {
		return 0, err
	}
	packet, err := d.session.AllocateSendPacket(len(data))
	if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
		return len(data), nil
	}
	if err != nil {
		return 0, err
	}
	copy(packet, data)
	d.session.SendPacket(packet)
	return len(data), nil
}

func (d *Device) checkOpen() error {
	event, err := windows.WaitForSingleObject(d.stop, 0)
	if event == windows.WAIT_OBJECT_0 {
		return net.ErrClosed
	}
	return err
}

// Close wakes the relay. Destroy releases the handles after both relay loops exit.
func (d *Device) Close() error {
	d.closeOnce.Do(func() { d.closeErr = windows.SetEvent(d.stop) })
	return d.closeErr
}

func (d *Device) Destroy() error {
	d.session.End()
	return errors.Join(windows.CloseHandle(d.stop), d.adapter.Close())
}
