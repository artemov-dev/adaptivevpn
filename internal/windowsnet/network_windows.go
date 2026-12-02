package windowsnet

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"slices"
	"syscall"
	"unsafe"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/policy"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

var (
	getBestRoute2 = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetBestRoute2")
	tunnelRoutes  = [...]netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/1"),
		netip.MustParsePrefix("128.0.0.0/1"),
	}
)

type Network struct {
	routes []winipcfg.MibIPforwardRow2
}

func (d *Device) Configure(ctx context.Context, profile config.Client, rules policy.Document, assigned netip.Prefix, endpoint netip.Addr) (_ *Network, err error) {
	physical, err := defaultIPv4Route()
	if err != nil {
		return nil, err
	}
	outer, err := bestRoute(endpoint)
	if err != nil {
		return nil, fmt.Errorf("find the route to the VPN endpoint: %w", err)
	}

	luid := d.luid()
	link, err := luid.IPInterface(windows.AF_INET)
	if err != nil {
		return nil, fmt.Errorf("read the Wintun IPv4 interface: %w", err)
	}
	link.NLMTU = uint32(profile.MTU)
	link.UseAutomaticMetric = false
	link.Metric = 5
	link.DadTransmits = 0
	if err := link.Set(); err != nil {
		return nil, fmt.Errorf("set the Wintun IPv4 interface: %w", err)
	}
	if err := luid.AddIPAddress(assigned); err != nil {
		return nil, fmt.Errorf("assign the Wintun IPv4 address: %w", err)
	}

	network := &Network{}
	defer func() {
		if err != nil {
			err = errors.Join(err, network.Close())
		}
	}()
	outerHost := netip.PrefixFrom(endpoint, 32)
	if err := network.addRoute(outerHost, outer.InterfaceLUID, outer.NextHop.Addr(), outer.Metric); err != nil {
		return nil, fmt.Errorf("pin the VPN endpoint: %w", err)
	}
	for _, resolver := range profile.IPv4DNSServers {
		if resolver == endpoint {
			return nil, errors.New("the VPN endpoint and tunnel DNS server must have different IPv4 addresses")
		}
		if err := network.addRoute(netip.PrefixFrom(resolver, 32), luid, netip.IPv4Unspecified(), 0); err != nil {
			return nil, fmt.Errorf("route the tunnel DNS server: %w", err)
		}
	}

	for _, prefix := range rules.RUIPv4 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if prefix == outerHost || (prefix.Bits() == 32 && slices.Contains(profile.IPv4DNSServers, prefix.Addr())) {
			continue
		}
		if err := network.addRoute(prefix, physical.InterfaceLUID, physical.NextHop.Addr(), 0); err != nil {
			return nil, fmt.Errorf("route an RU prefix: %w", err)
		}
	}
	for _, prefix := range tunnelRoutes {
		if err := network.addRoute(prefix, luid, netip.IPv4Unspecified(), 0); err != nil {
			return nil, fmt.Errorf("route IPv4 through Wintun: %w", err)
		}
	}
	if err := requireRoute(endpoint, outer.InterfaceLUID); err != nil {
		return nil, fmt.Errorf("verify the VPN endpoint route: %w", err)
	}
	for _, resolver := range profile.IPv4DNSServers {
		if err := requireRoute(resolver, luid); err != nil {
			return nil, fmt.Errorf("verify the tunnel DNS route: %w", err)
		}
	}
	if len(profile.IPv4DNSServers) > 0 {
		if err := luid.SetDNS(windows.AF_INET, profile.IPv4DNSServers, nil); err != nil {
			return nil, fmt.Errorf("set the Wintun DNS servers: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return network, nil
}

func (n *Network) addRoute(prefix netip.Prefix, luid winipcfg.LUID, nextHop netip.Addr, metric uint32) error {
	var row winipcfg.MibIPforwardRow2
	row.Init()
	row.InterfaceLUID = luid
	row.Metric = metric
	row.Protocol = winipcfg.RouteProtocolNetMgmt
	if err := row.DestinationPrefix.SetPrefix(prefix); err != nil {
		return err
	}
	if err := row.NextHop.SetAddr(nextHop); err != nil {
		return err
	}
	err := row.Create()
	if errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil
	}
	if err != nil {
		return err
	}
	n.routes = append(n.routes, row)
	return nil
}

func (n *Network) Close() error {
	var failures []error
	for i := len(n.routes) - 1; i >= 0; i-- {
		if err := n.routes[i].Delete(); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("remove %d AdaptiveVPN routes: %w", len(failures), failures[0])
	}
	return nil
}

func defaultIPv4Route() (winipcfg.MibIPforwardRow2, error) {
	rows, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return winipcfg.MibIPforwardRow2{}, fmt.Errorf("read the IPv4 routing table: %w", err)
	}
	var selected winipcfg.MibIPforwardRow2
	var lowest uint64
	for _, row := range rows {
		if row.DestinationPrefix.Prefix().Bits() != 0 {
			continue
		}
		link, err := row.InterfaceLUID.IPInterface(windows.AF_INET)
		if err != nil || !link.Connected {
			continue
		}
		metric := uint64(link.Metric) + uint64(row.Metric)
		if selected.InterfaceLUID == 0 || metric < lowest {
			selected, lowest = row, metric
		}
	}
	if selected.InterfaceLUID == 0 {
		return selected, errors.New("no connected IPv4 default route for direct traffic")
	}
	return selected, nil
}

func requireRoute(address netip.Addr, luid winipcfg.LUID) error {
	route, err := bestRoute(address)
	if err != nil {
		return err
	}
	if route.InterfaceLUID != luid {
		return errors.New("an existing route takes precedence over the AdaptiveVPN route")
	}
	return nil
}

func bestRoute(address netip.Addr) (winipcfg.MibIPforwardRow2, error) {
	var destination, source winipcfg.RawSockaddrInet
	var route winipcfg.MibIPforwardRow2
	if err := destination.SetAddr(address); err != nil {
		return route, err
	}
	if err := getBestRoute2.Find(); err != nil {
		return route, err
	}
	status, _, _ := getBestRoute2.Call(0, 0, 0, uintptr(unsafe.Pointer(&destination)), 0,
		uintptr(unsafe.Pointer(&route)), uintptr(unsafe.Pointer(&source)))
	runtime.KeepAlive(&destination)
	runtime.KeepAlive(&route)
	runtime.KeepAlive(&source)
	if status != 0 {
		return route, syscall.Errno(status)
	}
	return route, nil
}
