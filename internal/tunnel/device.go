package tunnel

import (
	"io"
	"net"
	"sync"
)

// Device allows the VPN interface to be replaced without ending the packet relay.
type Device struct {
	mu      sync.Mutex
	current *deviceHandle
}

type deviceHandle struct {
	io.ReadWriteCloser
}

func NewDevice(device io.ReadWriteCloser) *Device {
	return &Device{current: &deviceHandle{device}}
}

func (d *Device) Replace(open func() (io.ReadWriteCloser, error)) error {
	d.mu.Lock()
	previous := d.current
	if previous == nil {
		d.mu.Unlock()
		return net.ErrClosed
	}
	next, err := open()
	if err != nil {
		d.mu.Unlock()
		return err
	}
	d.current = &deviceHandle{next}
	d.mu.Unlock()
	// Wake the relay if it is waiting for a packet on the previous interface.
	_ = previous.Close()
	return nil
}

func (d *Device) handle() *deviceHandle {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.current
}

func (d *Device) Read(buffer []byte) (int, error) {
	for {
		current := d.handle()
		if current == nil {
			return 0, net.ErrClosed
		}
		n, err := current.Read(buffer)
		if current == d.handle() {
			return n, err
		}
	}
}

func (d *Device) Write(buffer []byte) (int, error) {
	for {
		current := d.handle()
		if current == nil {
			return 0, net.ErrClosed
		}
		n, err := current.Write(buffer)
		if n != 0 || err == nil || current == d.handle() {
			return n, err
		}
	}
}

func (d *Device) Close() error {
	d.mu.Lock()
	current := d.current
	d.current = nil
	d.mu.Unlock()
	if current == nil {
		return nil
	}
	return current.Close()
}
