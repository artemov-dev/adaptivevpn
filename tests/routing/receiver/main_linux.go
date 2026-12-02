package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/unix"
)

type endpoint struct {
	line      string
	device    string
	address   netip.Addr
	peer      netip.Addr
	dnsAnswer netip.Addr
}

func main() {
	if len(os.Args) != 3 || os.Args[1] == os.Args[2] {
		log.Fatal("usage: receiver DIRECT_INTERFACE TUNNEL_INTERFACE")
	}
	for _, target := range []endpoint{
		{"direct", os.Args[1], netip.MustParseAddr("2.56.24.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.1")},
		{"tunnel", os.Args[2], netip.MustParseAddr("203.0.113.53"), netip.MustParseAddr("198.51.100.2"), netip.MustParseAddr("198.51.100.1")},
	} {
		target.listen()
	}
	select {}
}

func (target endpoint) listen() {
	config := net.ListenConfig{Control: func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		if err := conn.Control(func(fd uintptr) {
			bindErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, target.device)
		}); err != nil {
			return err
		}
		return bindErr
	}}
	ctx := context.Background()
	service := netip.AddrPortFrom(target.address, 8080).String()
	tcp, err := config.Listen(ctx, "tcp4", service)
	if err != nil {
		log.Fatal(err)
	}
	udp, err := config.ListenPacket(ctx, "udp4", service)
	if err != nil {
		log.Fatal(err)
	}
	dns, err := config.ListenPacket(ctx, "udp4", netip.AddrPortFrom(target.address, 53).String())
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{
		ReadHeaderTimeout: 4 * time.Second,
		WriteTimeout:      4 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !target.fromPeer(r.RemoteAddr) || r.Method != http.MethodGet || r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			log.Printf("%s %s TCP %s GET /", target.line, target.device, r.RemoteAddr)
			_, _ = io.WriteString(w, target.line+"\n")
		}),
	}
	go func() { log.Fatal(server.Serve(tcp)) }()
	go target.servePackets(udp, "UDP", func(data []byte) []byte {
		if string(data) != "probe-"+target.line {
			return nil
		}
		return []byte(target.line)
	})
	go target.servePackets(dns, "DNS", target.answerDNS)
	log.Printf("ready %s %s %s", target.line, target.device, target.address)
}

func (target endpoint) fromPeer(address string) bool {
	remote, err := netip.ParseAddrPort(address)
	return err == nil && remote.Addr() == target.peer
}

func (target endpoint) servePackets(conn net.PacketConn, protocol string, respond func([]byte) []byte) {
	buffer := make([]byte, 2048)
	for {
		n, peer, err := conn.ReadFrom(buffer)
		if err != nil {
			log.Fatal(err)
		}
		if !target.fromPeer(peer.String()) {
			continue
		}
		if reply := respond(buffer[:n]); len(reply) > 0 {
			if _, err := conn.WriteTo(reply, peer); err != nil {
				log.Printf("write %s on %s: %v", protocol, target.device, err)
				continue
			}
			log.Printf("%s %s %s %s", target.line, target.device, protocol, peer)
		}
	}
}

func (target endpoint) answerDNS(data []byte) []byte {
	var message dnsmessage.Message
	if err := message.Unpack(data); err != nil || message.Response || len(message.Questions) != 1 {
		return nil
	}
	query := message.Questions[0]
	if query.Name.String() != target.line+".avp.test." || query.Type != dnsmessage.TypeA || query.Class != dnsmessage.ClassINET {
		return nil
	}
	response := dnsmessage.Message{
		Header: dnsmessage.Header{
			ID: message.ID, Response: true, Authoritative: true, RecursionDesired: message.RecursionDesired,
		},
		Questions: message.Questions,
		Answers: []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: query.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
			Body:   &dnsmessage.AResource{A: target.dnsAnswer.As4()},
		}},
	}
	answer, err := response.Pack()
	if err != nil {
		log.Printf("pack DNS answer: %v", err)
		return nil
	}
	return answer
}
