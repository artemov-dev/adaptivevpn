package windowsnet

import (
	"net/netip"
	"testing"
)

func TestBestRouteLoopback(t *testing.T) {
	address := netip.MustParseAddr("127.0.0.1")
	route, err := bestRoute(address)
	if err != nil {
		t.Fatal(err)
	}
	if route.InterfaceLUID == 0 || !route.DestinationPrefix.Prefix().Contains(address) {
		t.Fatalf("Windows returned an invalid IPv4 loopback route: %+v", route)
	}
}
