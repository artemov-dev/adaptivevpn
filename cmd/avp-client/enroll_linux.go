package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"adaptivevpn/internal/enrollment"
	"golang.org/x/sys/unix"
)

func enroll(ctx context.Context) error {
	folder, err := os.UserConfigDir()
	if err != nil {
		return fmt.Errorf("locate the user configuration directory: %w", err)
	}
	link, err := readInvitation(ctx)
	if err != nil {
		return err
	}
	path, err := enrollment.Import(ctx, link, filepath.Join(folder, "adaptivevpn", "profiles"))
	if err != nil {
		return err
	}
	fmt.Printf("Profile ready: %s\n", path)
	return nil
}

func readInvitation(ctx context.Context) (string, error) {
	fd := int(os.Stdin.Fd())
	original, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	terminal := err == nil
	if !terminal && !errors.Is(err, unix.ENOTTY) {
		return "", fmt.Errorf("read terminal settings: %w", err)
	}
	if terminal {
		// Noncanonical mode avoids the kernel's 4096-byte line limit on pasted links.
		hidden := *original
		hidden.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON
		hidden.Cc[unix.VMIN] = 1
		hidden.Cc[unix.VTIME] = 0
		if err := unix.IoctlSetTermios(fd, unix.TCSETS, &hidden); err != nil {
			return "", errors.New("cannot hide the invitation in the terminal")
		}
		defer unix.IoctlSetTermios(fd, unix.TCSETS, original)
		fmt.Fprint(os.Stderr, "Paste the AdaptiveVPN invitation and press Enter: ")
		defer fmt.Fprintln(os.Stderr)
	}

	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	var link []byte
	var buffer [512]byte
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		ready, err := unix.Poll(poll, 100)
		if errors.Is(err, unix.EINTR) || (err == nil && ready == 0) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("wait for the invitation: %w", err)
		}
		n, err := unix.Read(fd, buffer[:])
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return "", errors.New("could not read the invitation")
		}
		if n == 0 {
			return string(link), nil
		}
		for _, b := range buffer[:n] {
			if b == '\n' {
				return string(link), nil
			}
			if terminal {
				switch b {
				case '\r', 0x04:
					return string(link), nil
				case 0x03:
					return "", context.Canceled
				case '\b', 0x7f:
					if len(link) != 0 {
						link = link[:len(link)-1]
					}
					continue
				}
			}
			if len(link) == enrollment.MaxLinkLength+2 {
				return "", enrollment.ErrInvalidInvitation
			}
			link = append(link, b)
		}
	}
}
