package connectip_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"adaptivevpn/internal/config"
)

func TestCLI(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("exercises Linux command shutdown using SIGTERM")
	}
	dir := t.TempDir()
	build := exec.CommandContext(t.Context(), "go", "build", "-o", dir+string(os.PathSeparator), "./cmd/avp-client", "./cmd/avp-server")
	build.Dir = filepath.Join("..", "..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI commands: %v\n%s", err, out)
	}
	clientBin := filepath.Join(dir, "avp-client")
	serverBin := filepath.Join(dir, "avp-server")
	serverProfile := filepath.Join(dir, "server.json")

	serverCA := newTestCA(t, "CLI server CA")
	clientCA := newTestCA(t, "CLI client CA")
	writePEM(t, filepath.Join(dir, "server-ca.pem"), "CERTIFICATE", serverCA.cert.Raw)
	writePEM(t, filepath.Join(dir, "client-ca.pem"), "CERTIFICATE", clientCA.cert.Raw)
	writeIdentity(t, dir, "server", serverCA.issue(t, x509.ExtKeyUsageServerAuth, "127.0.0.1"))
	target := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	retained := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	unknown := clientCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	foreign := serverCA.issue(t, x509.ExtKeyUsageClientAuth, "")
	writeIdentity(t, dir, "target", target)
	writeIdentity(t, dir, "retained", retained)
	writeIdentity(t, dir, "unknown", unknown)
	writeIdentity(t, dir, "foreign", foreign)

	reservation, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reservation.Close() })
	listen := reservation.LocalAddr().String()
	endpoint := "https://" + listen + config.TunnelPath

	device := func(cert tls.Certificate, ip string) map[string]string {
		digest := sha256.Sum256(cert.Certificate[0])
		return map[string]string{"certificate_sha256": hex.EncodeToString(digest[:]), "ipv4": ip}
	}
	writeServer := func(devices ...map[string]string) {
		writeProfile(t, serverProfile, map[string]any{
			"schema_version":   1,
			"listen":           listen,
			"endpoint":         endpoint,
			"server_cert_file": "server.pem",
			"server_key_file":  "server.key",
			"client_ca_file":   "client-ca.pem",
			"devices":          devices,
		})
	}
	writeClient := func(name, identity, ca string) string {
		path := filepath.Join(dir, name+".json")
		writeProfile(t, path, map[string]any{
			"schema_version":   1,
			"endpoint":         endpoint,
			"server_ca_file":   ca,
			"client_cert_file": identity + ".pem",
			"client_key_file":  identity + ".key",
			"ipv4_dns_servers": []string{"192.0.2.53"},
		})
		return path
	}
	targetProfile := writeClient("target", "target", "server-ca.pem")
	retainedProfile := writeClient("retained", "retained", "server-ca.pem")
	unknownProfile := writeClient("unknown", "unknown", "server-ca.pem")
	foreignProfile := writeClient("foreign", "foreign", "server-ca.pem")
	wrongCAProfile := writeClient("wrong-ca", "target", "client-ca.pem")
	retainedDevice := device(retained, "192.0.2.3")
	writeServer(device(target, "192.0.2.3"), retainedDevice)
	expectCLIRejection(t, serverBin, serverProfile, "duplicate IPv4 address")
	writeServer(device(target, "192.0.2.2"), retainedDevice)
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}

	server := startCLI(t, serverBin, serverProfile, "AdaptiveVPN listening on "+listen)
	active := startCLI(t, clientBin, targetProfile, "CONNECT-IP session established, IPv4 192.0.2.2/32")
	expectCLIRejection(t, clientBin, targetProfile, "HTTP 409")
	expectCLIRejection(t, clientBin, unknownProfile, "HTTP 403")
	expectCLIRejection(t, clientBin, foreignProfile, "TLS authentication failed")
	expectCLIRejection(t, clientBin, wrongCAProfile, "server certificate verification failed")

	// Revocation reloads the allowlist and ends sessions on the previous server.
	writeServer(retainedDevice)
	server.stop(t)
	active.wait(t)
	server = startCLI(t, serverBin, serverProfile, "AdaptiveVPN listening on "+listen)
	expectCLIRejection(t, clientBin, targetProfile, "HTTP 403")
	active = startCLI(t, clientBin, retainedProfile, "CONNECT-IP session established, IPv4 192.0.2.3/32")
	active.stop(t)
	active = startCLI(t, clientBin, retainedProfile, "CONNECT-IP session established, IPv4 192.0.2.3/32")
	active.stop(t)
	server.stop(t)
}

func writeProfile(t *testing.T, path string, content map[string]any) {
	t.Helper()
	data, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeIdentity(t *testing.T, dir, name string, cert tls.Certificate) {
	t.Helper()
	writePEM(t, filepath.Join(dir, name+".pem"), "CERTIFICATE", cert.Certificate[0])
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	writePEM(t, filepath.Join(dir, name+".key"), "PRIVATE KEY", key)
}

func writePEM(t *testing.T, path, kind string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func expectCLIRejection(t *testing.T, exe, profile, message string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "-session-only", "-config", profile).CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || !bytes.Contains(out, []byte(message)) {
		t.Fatalf("expected exit 1 with %q, got %v\n%s", message, err, out)
	}
}

type cliProcess struct {
	cmd    *exec.Cmd
	done   chan struct{}
	stderr bytes.Buffer
	err    error
}

func startCLI(t *testing.T, exe, profile, marker string) *cliProcess {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	p := &cliProcess{cmd: exec.CommandContext(ctx, exe, "-session-only", "-config", profile), done: make(chan struct{})}
	p.cmd.Stderr = &p.stderr
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		<-p.done
	})
	ready := make(chan struct{}, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), marker) {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
		}
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	select {
	case <-ready:
		return p
	case <-p.done:
		t.Fatalf("%s stopped before %q: %v\n%s", filepath.Base(exe), marker, p.err, &p.stderr)
	case <-time.After(12 * time.Second):
		t.Fatalf("%s did not report %q", filepath.Base(exe), marker)
	}
	return nil
}

func (p *cliProcess) stop(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	p.wait(t)
}

func (p *cliProcess) wait(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		if p.err != nil {
			t.Fatalf("%s failed: %v\n%s", filepath.Base(p.cmd.Path), p.err, &p.stderr)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not shut down", filepath.Base(p.cmd.Path))
	}
}
