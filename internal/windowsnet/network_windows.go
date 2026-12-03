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
	routes         []winipcfg.MibIPforwardRow2
	direct         directRoutes
	resolvers      []netip.Addr
	physical       winipcfg.MibIPforwardRow2
	outerInterface winipcfg.LUID
	endpoint       netip.Addr
	source         netip.Addr
}

func (d *Device) Configure(ctx context.Context, profile config.Client, rules policy.Document, assigned netip.Prefix, endpoint netip.Addr) (_ *Network, err error) {
	physical, err := defaultIPv4Route()
	if err != nil {
		return nil, err
	}
	outer, source, err := routeAndSource(endpoint)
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

	network := &Network{physical: physical, outerInterface: outer.InterfaceLUID, endpoint: endpoint, source: source, resolvers: profile.IPv4DNSServers}
	network.direct = directRoutes{
		routes: make(map[netip.Prefix]bool),
		add: func(prefix netip.Prefix) (bool, error) {
			return createRoute(directRoute(physical, prefix))
		},
		remove: func(prefix netip.Prefix) error {
			return deleteRoute(directRoute(physical, prefix))
		},
	}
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

	if err := network.ApplyPolicy(ctx, policy.Document{}, rules, func() error { return nil }); err != nil {
		return nil, err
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

func (n *Network) ApplyPolicy(ctx context.Context, _ policy.Document, next policy.Document, save func() error) error {
	prefixes := make([]netip.Prefix, 0, len(next.RUIPv4))
	for _, prefix := range next.RUIPv4 {
		if prefix.Bits() == 32 && (prefix.Addr() == n.endpoint || slices.Contains(n.resolvers, prefix.Addr())) {
			continue
		}
		prefixes = append(prefixes, prefix)
	}
	return n.direct.replace(ctx, prefixes, save)
}

func (n *Network) Changed() bool {
	physical, err := defaultIPv4Route()
	if err != nil || physical.InterfaceLUID != n.physical.InterfaceLUID || physical.NextHop.Addr() != n.physical.NextHop.Addr() {
		return true
	}
	outer, source, err := routeAndSource(n.endpoint)
	return err != nil || outer.InterfaceLUID != n.outerInterface || source != n.source
}

func (n *Network) addRoute(prefix netip.Prefix, luid winipcfg.LUID, nextHop netip.Addr, metric uint32) error {
	row, err := routeRow(prefix, luid, nextHop, metric)
	if err != nil {
		return err
	}
	created, err := createRoute(row)
	if created {
		n.routes = append(n.routes, row)
	}
	return err
}

func directRoute(physical winipcfg.MibIPforwardRow2, prefix netip.Prefix) winipcfg.MibIPforwardRow2 {
	// Prefixes and the IPv4 gateway have already been validated.
	row, _ := routeRow(prefix, physical.InterfaceLUID, physical.NextHop.Addr(), 0)
	return row
}

func routeRow(prefix netip.Prefix, luid winipcfg.LUID, nextHop netip.Addr, metric uint32) (winipcfg.MibIPforwardRow2, error) {
	var row winipcfg.MibIPforwardRow2
	row.Init()
	row.InterfaceLUID = luid
	row.Metric = metric
	row.Protocol = winipcfg.RouteProtocolNetMgmt
	if err := row.DestinationPrefix.SetPrefix(prefix); err != nil {
		return row, err
	}
	if err := row.NextHop.SetAddr(nextHop); err != nil {
		return row, err
	}
	return row, nil
}

func createRoute(row winipcfg.MibIPforwardRow2) (bool, error) {
	err := row.Create()
	if errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return false, nil
	}
	return err == nil, err
}

func deleteRoute(row winipcfg.MibIPforwardRow2) error {
	err := row.Delete()
	if errors.Is(err, windows.ERROR_NOT_FOUND) {
		return nil
	}
	return err
}

func (n *Network) Close() error {
	var failures []error
	for i := len(n.routes) - 1; i >= 0; i-- {
		if err := deleteRoute(n.routes[i]); err != nil {
			failures = append(failures, err)
		}
	}
	for prefix, created := range n.direct.routes {
		if created {
			if err := n.direct.remove(prefix); err != nil {
				failures = append(failures, err)
			}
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
	route, _, err := routeAndSource(address)
	return route, err
}

func routeAndSource(address netip.Addr) (winipcfg.MibIPforwardRow2, netip.Addr, error) {
	var destination, source winipcfg.RawSockaddrInet
	var route winipcfg.MibIPforwardRow2
	if err := destination.SetAddr(address); err != nil {
		return route, netip.Addr{}, err
	}
	if err := getBestRoute2.Find(); err != nil {
		return route, netip.Addr{}, err
	}
	status, _, _ := getBestRoute2.Call(0, 0, 0, uintptr(unsafe.Pointer(&destination)), 0,
		uintptr(unsafe.Pointer(&route)), uintptr(unsafe.Pointer(&source)))
	runtime.KeepAlive(&destination)
	runtime.KeepAlive(&route)
	runtime.KeepAlive(&source)
	if status != 0 {
		return route, netip.Addr{}, syscall.Errno(status)
	}
	return route, source.Addr(), nil
}
