package setup

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"adaptivevpn/deployments"
	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/policy"
)

var releaseVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func EnableEnrollment(ctx context.Context, opts SSHOptions, pool, dns string, input io.Reader, output, progress io.Writer) error {
	prefix, err := netip.ParsePrefix(pool)
	if err != nil || !config.ValidEnrollmentPool(prefix) {
		return fmt.Errorf("specify a private IPv4 pool with a prefix between /24 and /30")
	}
	resolver, err := netip.ParseAddr(dns)
	if err != nil || !config.IsTunnelIPv4(resolver) || prefix.Contains(resolver) {
		return fmt.Errorf("specify a usable IPv4 DNS server outside the device pool")
	}
	return runManagement(ctx, opts, []string{"invite-enable", deployments.EnableEnrollment, prefix.String(), resolver.String()}, input, output, progress)
}

func CreateInvitation(ctx context.Context, opts SSHOptions, name string, ttl time.Duration, input io.Reader, output, progress io.Writer) error {
	if !enrollment.ValidName(name) || ttl < time.Second || ttl > enrollment.MaxTTL {
		return fmt.Errorf("specify a printable device name and a lifetime between 1 second and 24 hours")
	}
	return runManagement(ctx, opts, []string{"invite", name, ttl.String()}, input, output, progress)
}

func ManageDevices(ctx context.Context, opts SSHOptions, action, id string, input io.Reader, output, progress io.Writer) error {
	args := []string{"device", action}
	switch action {
	case "list":
	case "revoke":
		if !enrollment.ValidDeviceID(id) {
			return fmt.Errorf("specify the full 64-digit device ID from device list")
		}
		args = append(args, id)
	default:
		return fmt.Errorf("unknown device command %q", action)
	}
	return runManagement(ctx, opts, args, input, output, progress)
}

// Manage operates on the Compose project installed by Run, using the same
// remote lock so it cannot change the service during setup.
func Manage(ctx context.Context, opts SSHOptions, action, version string, input io.Reader, output, progress io.Writer) error {
	arguments := []string{action}
	switch action {
	case "status", "logs", "start", "stop", "restart", "uninstall":
	case "update":
		version = strings.TrimPrefix(version, "v")
		if !releaseVersionPattern.MatchString(version) {
			return fmt.Errorf("specify -version with a release version such as 0.1.1")
		}
		arguments = append(arguments, version)
	default:
		return fmt.Errorf("unknown server command %q", action)
	}
	return runManagement(ctx, opts, arguments, input, output, progress)
}

func ManagePolicy(ctx context.Context, opts SSHOptions, action, argument string, input io.Reader, output, progress io.Writer) error {
	args := []string{"policy", action}
	switch action {
	case "show", "list-apps", "refresh-status", "enable-refresh", "disable-refresh":
		if argument != "" {
			return fmt.Errorf("%s takes no additional argument", action)
		}
	case "refresh-ru":
		if argument != "" {
			if _, err := time.Parse("2006-01-02", argument); err != nil {
				return fmt.Errorf("specify an RU snapshot date in YYYY-MM-DD format")
			}
			args = append(args, argument)
		}
	case "add-app", "remove-app":
		if !policy.ValidPackageName(argument) {
			return fmt.Errorf("specify a valid Android package name")
		}
		args = append(args, argument)
	default:
		return fmt.Errorf("unknown policy command %q", action)
	}
	if action == "enable-refresh" {
		args = append(args, deployments.Manage)
	}
	return runManagement(ctx, opts, args, input, output, progress)
}

func runManagement(ctx context.Context, opts SSHOptions, args []string, input io.Reader, output, progress io.Writer) error {
	if err := opts.validate(); err != nil {
		return err
	}
	shellQuote := func(arg string) string { return "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'" }
	remote := `if [ "$(id -u)" -eq 0 ]; then set --; else set -- ` + opts.sudo() + `; fi
exec "$@" sh -c ` + shellQuote(deployments.Manage) + " avp-admin"
	for _, arg := range args {
		remote += " " + shellQuote(arg)
	}
	cmd := opts.remoteCommand(ctx, remote)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, progress
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("SSH %s failed: %w", args[0], err)
	}
	return nil
}
