package setup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"adaptivevpn/deployments"
)

type certificates struct {
	serverCA []byte
	owner    []byte
}

func sshArgs(opts Options) []string {
	args := []string{
		"-o", "StrictHostKeyChecking=ask",
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
	}
	if opts.Batch {
		args = append(args, "-o", "BatchMode=yes")
	}
	if opts.SSHPort != 0 {
		args = append(args, "-p", strconv.Itoa(opts.SSHPort))
	}
	if opts.IdentityFile != "" {
		args = append(args, "-i", opts.IdentityFile, "-o", "IdentitiesOnly=yes")
	}
	if opts.KnownHosts != "" {
		args = append(args, "-o", "UserKnownHostsFile="+strconv.Quote(opts.KnownHosts))
	}
	return args
}

func sshHostName(ctx context.Context, opts Options) (string, error) {
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, "ssh", append(sshArgs(opts), "-G", "-T", "--", opts.Destination)...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read OpenSSH configuration: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if host, ok := strings.CutPrefix(line, "hostname "); ok {
			return strings.TrimSpace(host), nil
		}
	}
	return "", errors.New("OpenSSH did not report a host for this destination")
}

func deploy(ctx context.Context, opts Options, host, port string, csr []byte, input io.Reader, progress io.Writer) (certificates, error) {
	archive, err := bundle(host, port, opts.Image, csr)
	if err != nil {
		return certificates{}, err
	}
	tty, sudo := "-tt", "sudo -H"
	if opts.Batch {
		tty, sudo = "-T", "sudo -n -H"
	}
	// The archive contains a public certificate request and release assets only.
	// Sending it as an argument leaves the terminal available for SSH and sudo.
	remote := `set -eu
umask 077
stage=$(mktemp -d /tmp/adaptivevpn.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT
trap 'exit 1' HUP INT TERM
printf '%s' '` + base64.StdEncoding.EncodeToString(archive) + `' | base64 -d | tar -xf - -C "$stage"
if [ "$(id -u)" -eq 0 ]; then
    sh "$stage/bootstrap.sh" "$stage"
else
    ` + sudo + ` sh "$stage/bootstrap.sh" "$stage"
fi`
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(opts), tty, "--", opts.Destination, remote)...)
	var output replyTail
	cmd.Stdin, cmd.Stderr = input, progress
	if opts.Batch {
		cmd.Stdout = &output
	} else {
		cmd.Stdout = io.MultiWriter(progress, &output)
	}
	if err := cmd.Run(); err != nil {
		if opts.Batch && len(output.data) != 0 {
			_, _ = progress.Write(output.data)
		}
		return certificates{}, fmt.Errorf("SSH installation failed: %w", err)
	}
	return output.certificates()
}

func bundle(host, port, image string, csr []byte) ([]byte, error) {
	var buf bytes.Buffer
	archive := tar.NewWriter(&buf)
	files := []struct {
		name string
		data []byte
	}{
		{"bootstrap.sh", deployments.Bootstrap}, {"compose.yaml", deployments.Compose},
		{"host", []byte(host)}, {"port", []byte(port)}, {"image", []byte(image)}, {"owner.csr", csr},
	}
	for _, file := range files {
		if err := archive.WriteHeader(&tar.Header{Name: file.name, Size: int64(len(file.data)), Mode: 0o600}); err != nil {
			return nil, err
		}
		if _, err := archive.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// replyTail bounds memory use even when package installation is verbose.
type replyTail struct{ data []byte }

func (r *replyTail) Write(p []byte) (int, error) {
	const limit = 16384
	n := len(p)
	if n >= limit {
		r.data = append(r.data[:0], p[n-limit:]...)
	} else {
		if overflow := len(r.data) + n - limit; overflow > 0 {
			r.data = r.data[:copy(r.data, r.data[overflow:])]
		}
		r.data = append(r.data, p...)
	}
	return n, nil
}

func (r *replyTail) certificates() (certificates, error) {
	for _, line := range strings.Split(string(r.data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != "AVP-RESULT-v1" {
			continue
		}
		ca, caErr := base64.StdEncoding.DecodeString(fields[1])
		owner, ownerErr := base64.StdEncoding.DecodeString(fields[2])
		if caErr == nil && ownerErr == nil {
			return certificates{serverCA: ca, owner: owner}, nil
		}
	}
	return certificates{}, errors.New("the VPS did not return the expected certificate reply")
}
