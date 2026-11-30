package linuxnet

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const resolvConf = "/etc/resolv.conf"

func (n *networkChanges) configureDNS(servers []netip.Addr) error {
	if target, err := os.Readlink(resolvConf); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(resolvConf), target)
		}
		if filepath.Clean(target) == "/run/systemd/resolve/stub-resolv.conf" {
			n.undo = append(n.undo, func() error {
				// resolved removes per-link settings when the kernel removes the TUN.
				if _, err := net.InterfaceByName(clientTUN); err != nil {
					return nil
				}
				_, err := command("", "resolvectl", "revert", clientTUN)
				return err
			})
			args := []string{"dns", clientTUN}
			for _, addr := range servers {
				args = append(args, addr.String())
			}
			if _, err := command("", "resolvectl", args...); err != nil {
				return err
			}
			_, err := command("", "resolvectl", "domain", clientTUN, "~.")
			return err
		}
	}
	var data strings.Builder
	for _, addr := range servers {
		fmt.Fprintf(&data, "nameserver %s\n", addr)
	}
	restore, err := replaceResolverFile(resolvConf, []byte(data.String()))
	if err != nil {
		return err
	}
	n.undo = append(n.undo, restore)
	return nil
}

func replaceResolverFile(path string, data []byte) (func() error, error) {
	original, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !original.Mode().IsRegular() && original.Mode()&os.ModeSymlink == 0 {
		return nil, errors.New("resolver configuration must be a regular file or a symbolic link")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".avp-resolver-*")
	if err != nil {
		return nil, err
	}
	backup := file.Name()
	var installed bool
	defer func() {
		if !installed {
			_ = file.Close()
			_ = os.Remove(backup)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return nil, err
	}
	if err := file.Chmod(0o644); err != nil {
		return nil, err
	}
	own, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	exchange := func() error {
		return unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, backup, unix.RENAME_EXCHANGE)
	}
	if err := exchange(); err != nil {
		return nil, fmt.Errorf("switch resolver configuration: %w", err)
	}
	installed = true
	return func() error {
		current, err := os.Lstat(path)
		if err != nil || !os.SameFile(own, current) {
			return fmt.Errorf("resolver configuration changed externally, original saved at %s", backup)
		}
		contents, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, contents) {
			return fmt.Errorf("resolver configuration changed externally, original saved at %s", backup)
		}
		if err := exchange(); err != nil {
			return fmt.Errorf("restore resolver configuration from %s: %w", backup, err)
		}
		return os.Remove(backup)
	}, nil
}
