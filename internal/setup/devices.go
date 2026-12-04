package setup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
)

// RegisteredDevice is a device listed by the existing VPS management command.
type RegisteredDevice struct {
	ID      string
	Name    string
	IPv4    netip.Addr
	Revoked bool
}

func ListRegisteredDevices(ctx context.Context, opts SSHOptions) ([]RegisteredDevice, error) {
	opts.Batch = true
	var output bytes.Buffer
	if err := ManageDevices(ctx, opts, "list", "", nil, &output, io.Discard); err != nil {
		return nil, err
	}
	return parseDeviceTable(&output)
}

func parseDeviceTable(input io.Reader) ([]RegisteredDevice, error) {
	invalid := errors.New("the server returned an invalid device list")
	scanner := bufio.NewScanner(input)
	if !scanner.Scan() || !slices.Equal(strings.Fields(scanner.Text()), []string{"ID", "NAME", "IPV4", "STATE", "REVOKED_AT_UTC"}) {
		return nil, invalid
	}
	var devices []RegisteredDevice
	seen := make(map[string]bool)
	for scanner.Scan() {
		id, rest, ok := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
		if !ok || !enrollment.ValidDeviceID(id) || seen[id] {
			return nil, invalid
		}
		// Read fixed columns from the right so names keep their Unicode and spaces.
		rest, revokedAt := splitLastColumn(rest)
		rest, state := splitLastColumn(rest)
		name, address := splitLastColumn(rest)
		ip, err := netip.ParseAddr(address)
		if err != nil || !config.IsTunnelIPv4(ip) || !enrollment.ValidName(name) {
			return nil, invalid
		}
		revoked := state == "revoked"
		switch state {
		case "registered":
			if revokedAt != "-" {
				return nil, invalid
			}
		case "revoked":
			if _, err := time.Parse(time.RFC3339, revokedAt); err != nil {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
		devices = append(devices, RegisteredDevice{ID: id, Name: name, IPv4: ip, Revoked: revoked})
		seen[id] = true
	}
	return devices, scanner.Err()
}

func splitLastColumn(row string) (string, string) {
	row = strings.TrimSpace(row)
	index := strings.LastIndexByte(row, ' ')
	if index < 0 {
		return "", row
	}
	return strings.TrimSpace(row[:index]), row[index+1:]
}

// IssueInvitation is the noninteractive variant used by the desktop window.
// The link stays in memory instead of going to the application's diagnostics.
func IssueInvitation(ctx context.Context, opts SSHOptions, name string, ttl time.Duration) (string, time.Time, error) {
	opts.Batch = true
	var output bytes.Buffer
	if err := CreateInvitation(ctx, opts, name, ttl, nil, &output, io.Discard); err != nil {
		return "", time.Time{}, err
	}
	link := strings.TrimSpace(output.String())
	expiresAt, err := enrollment.InvitationExpiry(link)
	if err != nil {
		return "", time.Time{}, err
	}
	return link, expiresAt, nil
}
