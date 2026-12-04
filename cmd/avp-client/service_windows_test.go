package main

import (
	"io"
	"testing"
	"time"

	"adaptivevpn/internal/vpncontrol"
)

func TestServiceDisconnectWaitsForWorkerCleanup(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	session := &serviceSession{reply: vpncontrol.Reply{State: "connected"}, lease: writer, done: make(chan struct{})}
	service := &vpnService{active: session}
	disconnected := make(chan vpncontrol.Reply, 1)
	go func() { disconnected <- service.disconnect() }()

	eof := make(chan error, 1)
	go func() {
		_, err := reader.Read(make([]byte, 1))
		eof <- err
	}()
	select {
	case err := <-eof:
		if err != io.EOF {
			t.Fatalf("worker lease was not closed cleanly: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker lease was not closed")
	}
	if state := service.status().State; state != "disconnecting" {
		t.Fatalf("state during cleanup = %q", state)
	}
	select {
	case reply := <-disconnected:
		t.Fatalf("disconnect returned before cleanup: %+v", reply)
	default:
	}

	service.mu.Lock()
	session.reply.State = "disconnected"
	close(session.done)
	service.mu.Unlock()
	select {
	case reply := <-disconnected:
		if reply.State != "disconnected" {
			t.Fatalf("state after cleanup = %q", reply.State)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect did not return after cleanup")
	}
}
