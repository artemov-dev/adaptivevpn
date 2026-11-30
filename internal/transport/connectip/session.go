package connectip

import (
	"context"
	"errors"
	"net/netip"

	masque "github.com/quic-go/connect-ip-go"
)

var defaultRoute = masque.IPRoute{StartIP: netip.IPv4Unspecified(), EndIP: netip.AddrFrom4([4]byte{255, 255, 255, 255})}

func waitForPeer(ctx context.Context, conn *masque.Conn) error {
	// This profile assigns a fixed address and does not use ADDRESS_REQUEST.
	if _, err := conn.ReceiveAddressRequest(ctx); err != nil {
		return err
	}
	return errors.New("peer requested an address change")
}
