package linuxnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"adaptivevpn/internal/config"
	"golang.org/x/sys/unix"
)

const (
	clientTable      = "42421"
	localTable       = "255"
	mainRulePriority = 32766
)

type route struct {
	Destination string `json:"dst"`
	Device      string `json:"dev"`
	Gateway     string `json:"gateway"`
	Table       string `json:"table"`
	Metric      int    `json:"metric"`
}

func ActivateClient(profile config.Client, address netip.Prefix, remote netip.AddrPort, outerPort uint16) (*Network, error) {
	return activate(clientTUN, networkSetup{
		Client: true, Address: address, Remote: remote, OuterPort: outerPort, DNS: profile.IPv4DNSServers, MTU: profile.MTU,
	})
}

func (n *networkChanges) configureClient(setup networkSetup) error {
	priority, err := clientRulePriority()
	if err != nil {
		return err
	}
	if err := checkAddressRoute(setup.Address.Addr(), true); err != nil {
		return err
	}
	if err := ip("-4", "addr", "add", setup.Address.String(), "dev", clientTUN); err != nil {
		return err
	}
	if err := bringUp(clientTUN, setup.MTU); err != nil {
		return err
	}
	// The transport owns its wildcard-bound UDP port for the lifetime of the
	// firewall rules. A packet mark can be absent on WSL's mirrored interface.
	if err := n.installFirewall("avp_client", fmt.Sprintf(`
add chain inet avp_client output { type filter hook output priority 50; policy accept; }
add rule inet avp_client output oifname "lo" accept
add rule inet avp_client output meta nfproto ipv4 oifname %q accept
add rule inet avp_client output meta skuid %d ip daddr %s udp sport %d udp dport %d accept
add rule inet avp_client output drop
`, clientTUN, os.Geteuid(), setup.Remote.Addr(), setup.OuterPort, setup.Remote.Port())); err != nil {
		return err
	}
	if err := ip("-4", "route", "add", "default", "dev", clientTUN, "src", setup.Address.Addr().String(), "table", clientTable); err != nil {
		return err
	}
	// Keep the endpoint on the original route, including strict reverse-path checks.
	selector := []string{"priority", strconv.Itoa(priority), "not", "to", setup.Remote.Addr().String() + "/32", "table", clientTable}
	if err := ip(append([]string{"-4", "rule", "add"}, selector...)...); err != nil {
		return err
	}
	n.undo = append(n.undo, func() error {
		return ip(append([]string{"-4", "rule", "del"}, selector...)...)
	})
	for _, resolver := range setup.DNS {
		for _, protocol := range []int{unix.IPPROTO_UDP, unix.IPPROTO_TCP} {
			var routes []route
			if err := ipJSON(&routes, "-4", "route", "get", resolver.String(), "ipproto", strconv.Itoa(protocol), "dport", "53"); err != nil {
				return err
			}
			if len(routes) == 0 || routes[0].Device != clientTUN {
				return fmt.Errorf("IPv4 routing policy prevents DNS to %s over the AVP tunnel", resolver)
			}
		}
	}
	return n.configureDNS(setup.DNS)
}

func ActivateServer(profile config.Server) (*Network, error) {
	devices := make([]netip.Addr, 0, len(profile.Devices))
	for _, address := range profile.Devices {
		devices = append(devices, address)
	}
	setup := networkSetup{Devices: devices}
	if profile.Enrollment != nil {
		setup.Pool = profile.Enrollment.IPv4Pool
	}
	return activate(serverTUN, setup)
}

func (n *networkChanges) configureServer(setup networkSetup) error {
	forwarding, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(forwarding)) != "1" {
		return errors.New("IPv4 forwarding must be enabled in the server network namespace")
	}
	var routes []route
	if err := ipJSON(&routes, "-4", "route", "show", "default"); err != nil {
		return err
	}
	if len(routes) == 0 {
		return errors.New("the VPN server needs an IPv4 default route with an egress interface")
	}
	egress := slices.MinFunc(routes, func(a, b route) int {
		return a.Metric - b.Metric
	}).Device
	if egress == "" {
		return errors.New("the IPv4 default route must identify one egress interface")
	}
	for _, addr := range setup.Devices {
		if err := checkAddressRoute(addr, false); err != nil {
			return err
		}
	}
	if setup.Pool.IsValid() {
		if err := checkPoolRoute(setup.Pool); err != nil {
			return err
		}
	}
	if err := bringUp(serverTUN, config.DefaultMTU); err != nil {
		return err
	}
	// These rules affect only traffic crossing the AVP device. Existing firewall
	// chains still make their own decisions about this traffic.
	if err := n.installFirewall("avp_server", fmt.Sprintf(`
add chain inet avp_server input { type filter hook input priority -10; policy accept; }
add chain inet avp_server forward { type filter hook forward priority -10; policy accept; }
add chain inet avp_server postrouting { type nat hook postrouting priority srcnat; policy accept; }
add rule inet avp_server input iifname %q drop
add rule inet avp_server forward iifname %q ip daddr { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 198.18.0.0/15, 224.0.0.0/3 } drop
add rule inet avp_server forward meta nfproto ipv4 iifname %q oifname %q accept
add rule inet avp_server forward iifname %q drop
add rule inet avp_server forward meta nfproto ipv4 iifname %q oifname %q ct state established,related accept
add rule inet avp_server forward oifname %q drop
add rule inet avp_server postrouting meta nfproto ipv4 iifname %q oifname %q masquerade
`, serverTUN, serverTUN, serverTUN, egress, serverTUN, egress, serverTUN, serverTUN, serverTUN, egress)); err != nil {
		return err
	}
	for _, addr := range setup.Devices {
		if err := ip("-4", "route", "add", addr.String()+"/32", "dev", serverTUN); err != nil {
			return err
		}
	}
	if setup.Pool.IsValid() {
		return ip("-4", "route", "add", setup.Pool.String(), "dev", serverTUN)
	}
	return nil
}

func checkPoolRoute(pool netip.Prefix) error {
	var routes []route
	if err := ipJSON(&routes, "-4", "route", "show", "table", "all"); err != nil {
		return err
	}
	for _, row := range routes {
		if row.Destination == "default" {
			continue
		}
		prefix, err := netip.ParsePrefix(row.Destination)
		if err != nil {
			address, err := netip.ParseAddr(row.Destination)
			if err != nil || !address.Is4() {
				return errors.New("could not check for existing routes to the enrollment pool")
			}
			prefix = netip.PrefixFrom(address, 32)
		}
		if pool.Overlaps(prefix) {
			return fmt.Errorf("enrollment pool %s overlaps an existing IPv4 route", pool)
		}
	}
	return nil
}

func checkAddressRoute(addr netip.Addr, allowRoutedPrefix bool) error {
	var routes []route
	if err := ipJSON(&routes, "-4", "route", "show", "table", "all", "match", addr.String()+"/32"); err != nil {
		return err
	}
	for _, r := range routes {
		if r.Destination == "default" {
			continue
		}
		// A client /32 can coexist with a broader indirect route. An exact route
		// or an on-link subnet may already use the address on the local network.
		if allowRoutedPrefix && r.Gateway != "" {
			if prefix, err := netip.ParsePrefix(r.Destination); err == nil && prefix.Bits() < 32 {
				continue
			}
		}
		return fmt.Errorf("tunnel address %s overlaps an existing IPv4 route", addr)
	}
	return nil
}

func clientRulePriority() (int, error) {
	var routes []route
	if err := ipJSON(&routes, "-4", "route", "show", "table", "all"); err != nil {
		return 0, err
	}
	for _, r := range routes {
		if r.Table == clientTable {
			return 0, errors.New("AVP routing table is already in use")
		}
	}
	var rules []struct {
		Priority int    `json:"priority"`
		Table    string `json:"table"`
	}
	if err := ipJSON(&rules, "-4", "rule", "show"); err != nil {
		return 0, err
	}
	priority := 1
	used := make(map[int]bool, len(rules))
	for _, rule := range rules {
		if rule.Table == clientTable || (rule.Priority == 0 && rule.Table != localTable) {
			return 0, errors.New("an existing IPv4 routing rule conflicts with AVP")
		}
		used[rule.Priority] = true
		// Keep local delivery ahead of the tunnel, including WSL mirrored networking.
		if rule.Table == localTable && rule.Priority >= priority {
			priority = rule.Priority + 1
		}
	}
	for ; priority < mainRulePriority; priority++ {
		if !used[priority] {
			return priority, nil
		}
	}
	return 0, errors.New("no free IPv4 routing rule priority between the local and main tables")
}

func bringUp(name string, mtu int) error {
	return ip("link", "set", "dev", name, "mtu", strconv.Itoa(mtu), "up")
}

func (n *networkChanges) installFirewall(name, rules string) error {
	if _, err := command("create table inet "+name+"\n"+rules, "nft", "-f", "-"); err != nil {
		return err
	}
	n.undo = append(n.undo, func() error {
		_, err := command("", "nft", "delete", "table", "inet", name)
		return err
	})
	return nil
}

func ip(args ...string) error {
	_, err := command("", "ip", args...)
	return err
}

func ipJSON(target any, args ...string) error {
	out, err := command("", "ip", append([]string{"-N", "-j"}, args...)...)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, target)
}

func command(stdin, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) != 0 {
			return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out, nil
}
