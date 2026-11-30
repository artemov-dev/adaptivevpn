package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/transport/connectip"
)

type Options struct {
	SSHOptions
	VPNHost string
	VPNPort int
	Image   string
	Output  string
	DNS     string
}

var (
	imagePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:@-]{0,254}$`)
	domainLabel  = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
)

func Run(ctx context.Context, opts Options, input io.Reader, progress io.Writer) (string, error) {
	if err := opts.validate(); err != nil {
		return "", err
	}
	if opts.VPNPort < 1 || opts.VPNPort > 65535 {
		return "", errors.New("invalid VPN port")
	}
	if !imagePattern.MatchString(opts.Image) || strings.HasSuffix(opts.Image, ":") || strings.LastIndex(opts.Image, ":") <= strings.LastIndex(opts.Image, "/") {
		return "", errors.New("specify a Docker image with an explicit version tag or digest")
	}
	dns, err := netip.ParseAddr(opts.DNS)
	if err != nil || !config.IsTunnelIPv4(dns) {
		return "", errors.New("-dns must be a usable IPv4 address")
	}
	host := opts.VPNHost
	if host == "" {
		host, err = opts.hostName(ctx)
		if err != nil {
			return "", err
		}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !validVPNHost(host) || host == dns.String() {
		return "", errors.New("the public VPN host must be an IPv4 address or a DNS name distinct from the resolver")
	}
	port := strconv.Itoa(opts.VPNPort)
	endpoint := "https://" + net.JoinHostPort(host, port) + config.TunnelPath
	owner, err := loadOwner(opts.Output, endpoint)
	if err != nil {
		return "", err
	}
	result, err := deploy(ctx, opts, host, port, owner.csr, input, progress)
	if err != nil {
		return "", err
	}
	path, err := owner.saveProfile(endpoint, dns, result)
	if err != nil {
		return "", err
	}
	profile, err := config.LoadClient(path)
	if err != nil {
		return "", fmt.Errorf("load the generated profile: %w", err)
	}
	fmt.Fprintln(progress, "Checking the VPN handshake from this computer")
	session, err := connectip.Dial(ctx, profile, nil)
	if err != nil {
		return path, fmt.Errorf("profile saved at %s. VPN handshake to %s UDP %d failed: %w. Check UDP reachability, including the provider firewall", path, host, opts.VPNPort, err)
	}
	return path, session.Close()
}

func validVPNHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is4() && ip.IsGlobalUnicast()
	}
	if len(host) == 0 || len(host) > 253 || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	return true
}
