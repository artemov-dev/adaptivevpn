package enrollment

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"adaptivevpn/internal/config"
)

type Registry struct {
	store store
}

type RegisteredDevice struct {
	ID        string
	Name      string
	IPv4      netip.Addr
	RevokedAt *time.Time
}

func OpenRegistry(settings *config.Enrollment) (*Registry, error) {
	if settings == nil {
		return nil, errors.New("enrollment is disabled")
	}
	info, err := os.Stat(settings.StateDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("enrollment state requires a private directory")
	}
	registry := &Registry{store: store{dir: settings.StateDir, pool: settings.IPv4Pool}}
	if _, err := registry.store.load(); err != nil {
		return nil, err
	}
	return registry, nil
}

func (r *Registry) List() ([]RegisteredDevice, error) {
	state, err := r.store.load()
	if err != nil {
		return nil, err
	}
	var devices []RegisteredDevice
	for _, invite := range state.Invitations {
		if invite.Device != nil {
			devices = append(devices, invite.registeredDevice())
		}
	}
	slices.SortFunc(devices, func(a, b RegisteredDevice) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return devices, nil
}

func (r *Registry) Revoke(ctx context.Context, id string) (RegisteredDevice, error) {
	if !ValidDeviceID(id) {
		return RegisteredDevice{}, errors.New("specify the full 64-digit device ID from device list")
	}
	id = strings.ToLower(id)
	var revoked RegisteredDevice
	err := r.store.update(ctx, func(state ledger) (bool, error) {
		for _, invite := range state.Invitations {
			d := invite.Device
			if d == nil || d.CertificateHash != id {
				continue
			}
			changed := d.RevokedAt == nil
			if changed {
				now := time.Now().UTC()
				d.RevokedAt = &now
			}
			revoked = invite.registeredDevice()
			return changed, nil
		}
		return false, errors.New("registered device not found")
	})
	return revoked, err
}

func (r *Registry) AuthorizedDevices() (map[[sha256.Size]byte]netip.Addr, error) {
	state, err := r.store.load()
	if err != nil {
		return nil, err
	}
	devices := make(map[[sha256.Size]byte]netip.Addr)
	for _, invite := range state.Invitations {
		if d := invite.Device; d != nil && d.RevokedAt == nil {
			digest, _ := hex.DecodeString(d.CertificateHash) // Validated by store.load.
			devices[[sha256.Size]byte(digest)] = d.IPv4
		}
	}
	return devices, nil
}

func (i invitation) registeredDevice() RegisteredDevice {
	return RegisteredDevice{ID: i.Device.CertificateHash, Name: i.Name, IPv4: i.Device.IPv4, RevokedAt: i.Device.RevokedAt}
}
