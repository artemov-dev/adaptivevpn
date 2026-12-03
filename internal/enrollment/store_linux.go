package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	stateFilename  = "enrollment.json"
	maxStateBytes  = 2 << 20
	maxInvitations = 1024
)

type store struct {
	dir  string
	pool netip.Prefix
}

type ledger struct {
	Version     int                   `json:"version"`
	Pool        netip.Prefix          `json:"pool"`
	Invitations map[string]invitation `json:"invitations"`
}

type invitation struct {
	Name      string    `json:"name"`
	ExpiresAt time.Time `json:"expires_at"`
	Device    *device   `json:"device,omitempty"`
}

type device struct {
	PublicKeyHash   string     `json:"public_key_sha256"`
	CertificateHash string     `json:"certificate_sha256"`
	Certificate     string     `json:"certificate_pem"`
	IPv4            netip.Addr `json:"ipv4"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
}

func (s store) load() (ledger, error) {
	file, err := os.Open(filepath.Join(s.dir, stateFilename))
	if errors.Is(err, os.ErrNotExist) {
		return ledger{Version: 1, Pool: s.pool, Invitations: make(map[string]invitation)}, nil
	}
	if err != nil {
		return ledger{}, err
	}
	defer file.Close()
	size := &io.LimitedReader{R: file, N: maxStateBytes + 1}
	decoder := json.NewDecoder(size)
	decoder.DisallowUnknownFields()
	var state ledger
	if err := decoder.Decode(&state); err != nil {
		return ledger{}, errors.New("invalid enrollment state")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || size.N == 0 {
		return ledger{}, errors.New("invalid enrollment state size or trailing data")
	}
	if state.Version != 1 || state.Pool != s.pool || state.Invitations == nil || len(state.Invitations) > maxInvitations {
		return ledger{}, errors.New("enrollment state version, IPv4 pool or invitations are invalid")
	}
	addresses := make(map[netip.Addr]bool)
	certs := make(map[string]bool)
	for digest, invite := range state.Invitations {
		if !validDigest(digest) || !ValidName(invite.Name) || invite.ExpiresAt.IsZero() {
			return ledger{}, errors.New("invalid saved invitation")
		}
		if d := invite.Device; d != nil {
			if !usable(s.pool, d.IPv4) || addresses[d.IPv4] ||
				!validDigest(d.PublicKeyHash) || !validDigest(d.CertificateHash) || certs[d.CertificateHash] || d.Certificate == "" ||
				(d.RevokedAt != nil && d.RevokedAt.IsZero()) {
				return ledger{}, errors.New("invalid or duplicate enrolled device")
			}
			addresses[d.IPv4] = true
			certs[d.CertificateHash] = true
		}
	}
	return state, nil
}

func validDigest(value string) bool {
	return ValidDeviceID(value) && strings.ToLower(value) == value
}

func usable(pool netip.Prefix, addr netip.Addr) bool {
	return addr != pool.Addr() && pool.Contains(addr) && pool.Contains(addr.Next())
}

func (s store) save(state ledger) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data)+1 > maxStateBytes {
		return errors.New("enrollment state exceeds its size limit")
	}
	file, err := os.CreateTemp(s.dir, ".enrollment-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(append(data, '\n'))
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(s.dir, stateFilename)); err != nil {
		return err
	}
	return s.syncDirectory()
}

func (s store) syncDirectory() error {
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (s store) update(ctx context.Context, change func(ledger) (bool, error)) error {
	lock, err := os.OpenFile(filepath.Join(s.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	state, err := s.load()
	if err != nil {
		return err
	}
	write, err := change(state)
	if err != nil {
		return err
	}
	if write {
		return s.save(state)
	}
	// A previous attempt may have renamed the file but failed to sync the directory.
	return s.syncDirectory()
}
