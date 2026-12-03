package tunnel

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

type observedConn struct {
	net.Conn
	reading chan struct{}
}

func (c observedConn) Read(buffer []byte) (int, error) {
	close(c.reading)
	return c.Conn.Read(buffer)
}

func TestDeviceResumesBlockedReadOnReplacement(t *testing.T) {
	old, oldPeer := net.Pipe()
	defer oldPeer.Close()
	replacement, peer := net.Pipe()
	defer peer.Close()
	reading := make(chan struct{})
	device := NewDevice(observedConn{Conn: old, reading: reading})
	defer device.Close()
	data := make(chan byte, 1)
	failures := make(chan error, 1)
	go func() {
		var buffer [1]byte
		_, err := device.Read(buffer[:])
		if err != nil {
			failures <- err
			return
		}
		data <- buffer[0]
	}()
	select {
	case <-reading:
	case <-time.After(time.Second):
		t.Fatal("relay did not start reading the old interface")
	}
	if err := device.Replace(func() (io.ReadWriteCloser, error) { return replacement, nil }); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = peer.Write([]byte{7}) }()
	select {
	case value := <-data:
		if value != 7 {
			t.Fatalf("unexpected payload %d", value)
		}
	case err := <-failures:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("relay remained blocked on the old interface")
	}
	refused := errors.New("could not create interface")
	if err := device.Replace(func() (io.ReadWriteCloser, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Fatalf("replacement error: %v", err)
	}
	if err := device.Close(); err != nil {
		t.Fatal(err)
	}
	if err := device.Replace(func() (io.ReadWriteCloser, error) {
		t.Fatal("opened an interface after stopping the relay")
		return nil, nil
	}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected a closed device, got %v", err)
	}
}
