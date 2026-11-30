"""Run the Linux tunnel through three disposable network namespaces."""

from contextlib import ExitStack, contextmanager
from pathlib import Path
import hashlib
import http.server
import json
import os
import select
import socket
import socketserver
import struct
import subprocess
import sys
import tempfile
import threading


SCRIPT = Path(__file__).resolve()
ROOT = SCRIPT.parents[2]
PYTHON = sys.executable
ENDPOINT = "https://198.51.100.1:8443/avp/v1/connect-ip"
OUTSIDE, NAT_ADDRESS = "203.0.113.2", "203.0.113.1"
TEST_NAME = "avp-check.test"


def run(*args, timeout=20, **kwargs):
    return subprocess.run(args, text=True, capture_output=True, check=True, timeout=timeout, **kwargs).stdout


def credentials(work):
    for role, usage, name in (("server", "serverAuth", "198.51.100.1"), ("client", "clientAuth", None)):
        run("openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
            "-days", "1", "-subj", f"/CN=AVP test {role} CA", "-keyout", f"{role}-ca.key", "-out", f"{role}-ca.pem", cwd=work)
        run("openssl", "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
            "-subj", f"/CN=AVP test {role}", "-keyout", f"{role}.key", "-out", f"{role}.csr", cwd=work)
        extensions = f"extendedKeyUsage={usage}\n"
        if name:
            extensions += f"subjectAltName=IP:{name}\n"
        (work / f"{role}.ext").write_text(extensions)
        run("openssl", "x509", "-req", "-in", f"{role}.csr", "-CA", f"{role}-ca.pem", "-CAkey", f"{role}-ca.key",
            "-CAcreateserial", "-days", "1", "-extfile", f"{role}.ext", "-out", f"{role}.pem", cwd=work)
    cert = subprocess.check_output(["openssl", "x509", "-in", work / "client.pem", "-outform", "DER"], timeout=10)
    server = dict(schema_version=1, endpoint=ENDPOINT, listen="198.51.100.1:8443", server_cert_file="server.pem",
                  server_key_file="server.key", client_ca_file="client-ca.pem",
                  devices=[dict(certificate_sha256=hashlib.sha256(cert).hexdigest(), ipv4="10.73.0.2")])
    client = dict(schema_version=1, endpoint=ENDPOINT, server_ca_file="server-ca.pem", client_cert_file="client.pem",
                  client_key_file="client.key", ipv4_dns_servers=[OUTSIDE])
    for role, profile in (("server", server), ("client", client)):
        (work / f"{role}.json").write_text(json.dumps(profile))


@contextmanager
def process(*args, ready):
    child = subprocess.Popen(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    try:
        if not select.select([child.stdout], [], [], 15)[0]:
            raise AssertionError(f"timed out waiting for {ready}")
        line = child.stdout.readline().strip()
        if ready not in line:
            try:
                tail, _ = child.communicate(timeout=2)
            except subprocess.TimeoutExpired as err:
                tail = err.output or ""
            raise AssertionError((args, line, tail))
        yield child
    finally:
        if child.poll() is None:
            child.terminate()
        try:
            child.communicate(timeout=6)
        except subprocess.TimeoutExpired:
            child.kill()
            child.communicate(timeout=5)
            raise


def enter(anchor, *args, mounts=False):
    options = ["-n", "-m"] if mounts else ["-n"]
    return ["nsenter", "-t", str(anchor.pid), *options, "--", *args]


def connect_ipv6(client):
    command = "import socket; socket.create_connection(('2001:db8:1::1', 8806), 1).close()"
    return subprocess.run(enter(client, PYTHON, "-c", command), capture_output=True, timeout=4).returncode == 0


def network_snapshot(anchor):
    return tuple(run(*enter(anchor, *cmd)) for cmd in (
        ("ip", "-j", "-4", "rule", "show"), ("ip", "-j", "-4", "route", "show", "table", "all"),
        ("nft", "list", "tables"), ("ip", "-j", "link", "show")))


def assert_restored(client, snapshot, resolver):
    assert resolver.is_symlink() and resolver.read_text() == "nameserver 192.0.2.99\n"
    assert network_snapshot(client) == snapshot
    assert connect_ipv6(client), "ordinary IPv6 did not return after disconnect"


def exercise(work, original_net, original_mount):
    if (os.geteuid() != 0 or os.stat("/proc/self/ns/net").st_ino == original_net
            or os.stat("/proc/self/ns/mnt").st_ino == original_mount):
        raise RuntimeError("network and mount namespaces must be isolated before testing")
    fake_etc = work / "client-etc"
    fake_etc.mkdir()
    (fake_etc / "nsswitch.conf").write_text("hosts: files dns\n")
    (fake_etc / "hosts").write_text("127.0.0.1 localhost\n")
    (fake_etc / "original-resolver").write_text("nameserver 192.0.2.99\n")
    resolver = fake_etc / "resolv.conf"
    resolver.symlink_to("original-resolver")

    with ExitStack() as stack:
        server = stack.enter_context(process("unshare", "--net", "sh", "-ec", "echo ready; exec sleep infinity", ready="ready"))
        outside = stack.enter_context(process("unshare", "--net", "sh", "-ec", "echo ready; exec sleep infinity", ready="ready"))
        client = stack.enter_context(process("unshare", "--net", "--mount", "--propagation", "private", "sh", "-ec",
                                            'mount --bind "$1" /etc; echo ready; exec sleep infinity', "lab", fake_etc, ready="ready"))
        run("ip", "link", "add", "vclient", "type", "veth", "peer", "name", "vserver")
        run("ip", "link", "add", "vforward", "type", "veth", "peer", "name", "voutside")
        for device, anchor, address, mtu in (
            ("vclient", client, "198.51.100.2/24", "1280"), ("vserver", server, "198.51.100.1/24", "1280"),
            ("vforward", server, NAT_ADDRESS + "/24", "1500"), ("voutside", outside, OUTSIDE + "/24", "1500"),
        ):
            run("ip", "link", "set", device, "netns", str(anchor.pid))
            run(*enter(anchor, "ip", "addr", "add", address, "dev", device))
            run(*enter(anchor, "ip", "link", "set", device, "mtu", mtu, "up"))
            run(*enter(anchor, "ip", "link", "set", "lo", "up"))
        run(*enter(client, "ip", "-6", "addr", "add", "2001:db8:1::2/64", "dev", "vclient", "nodad"))
        run(*enter(server, "ip", "-6", "addr", "add", "2001:db8:1::1/64", "dev", "vserver", "nodad"))
        run(*enter(client, "ip", "route", "add", "default", "via", "198.51.100.1"))
        run(*enter(server, "ip", "route", "add", "default", "via", OUTSIDE))
        run(*enter(client, "sysctl", "-w", "net.ipv4.conf.all.rp_filter=1"))
        run(*enter(server, "sysctl", "-w", "net.ipv4.ip_forward=1"))
        run(*enter(server, "nft", "add", "table", "inet", "unrelated"))
        before_server, before_client = network_snapshot(server), network_snapshot(client)
        stack.enter_context(process(*enter(server, PYTHON, SCRIPT, "ipv6"), ready="probe ready"))
        stack.enter_context(process(*enter(outside, PYTHON, SCRIPT, "outside"), ready="probe ready"))
        assert connect_ipv6(client), "the IPv6 control connection must succeed before enabling the tunnel"

        with process(*enter(server, work / "avp-server", "-config", work / "server.json"), ready="AdaptiveVPN listening") as avp_server:
            client_cmd = enter(client, work / "avp-client", "-config", work / "client.json", mounts=True)
            with process(*client_cmd, ready="AdaptiveVPN tunnel active") as avp_client:
                assert not connect_ipv6(client), "IPv6 bypassed the active tunnel"
                assert resolver.read_text() == f"nameserver {OUTSIDE}\n"
                assert run(*enter(client, "getent", "ahostsv4", TEST_NAME, mounts=True)).split()[0] == OUTSIDE
                body = run(*enter(client, "curl", "--noproxy", "*", "--max-time", "5", "-fsS",
                                  f"http://{TEST_NAME}:8080/", mounts=True))
                assert body == NAT_ADDRESS + "\n" + "x" * 16384
                run(*enter(client, PYTHON, SCRIPT, "udp"))
                avp_client.terminate()
                out, _ = avp_client.communicate(timeout=8)
                assert avp_client.returncode == 0, out
            assert_restored(client, before_client, resolver)

            resolver.unlink()
            resolver.mkdir()
            failed = subprocess.run(client_cmd, capture_output=True, text=True, timeout=12)
            assert failed.returncode == 1 and "resolver configuration" in failed.stderr, failed.stderr
            assert network_snapshot(client) == before_client, "partly applied network policy survived setup failure"
            resolver.rmdir()
            resolver.symlink_to("original-resolver")

            with process(*client_cmd, ready="AdaptiveVPN tunnel active") as avp_client:
                avp_server.terminate()
                server_output, _ = avp_server.communicate(timeout=8)
                assert avp_server.returncode == 0, server_output
                avp_client.communicate(timeout=8)
            assert_restored(client, before_client, resolver)
        assert network_snapshot(server) == before_server, "server networking did not return to its original state"
    print("TCP, UDP, DNS, NAT, IPv6 blocking, and network rollback passed")


class HTTPProbe(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write((self.client_address[0] + "\n" + "x" * 16384).encode())

    def log_message(self, *args):
        pass


class IPv6Probe(socketserver.TCPServer):
    address_family = socket.AF_INET6


def serve_probes():
    dns = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    dns.bind((OUTSIDE, 53))
    udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    udp.bind((OUTSIDE, 8081))

    def echo():
        while True:
            payload, source = udp.recvfrom(2048)
            if source[0] == NAT_ADDRESS:
                udp.sendto(payload, source)

    wire_name = b"\x09avp-check\x04test\x00"

    def answer_dns():
        while True:
            payload, source = dns.recvfrom(2048)
            question = payload[12:12 + len(wire_name) + 4]
            if source[0] == NAT_ADDRESS and question.startswith(wire_name):
                has_answer = question.endswith(b"\x00\x01\x00\x01")
                header = struct.pack("!HHHHH", 0x8180, 1, int(has_answer), 0, 0)
                answer = b""
                if has_answer:
                    answer = b"\xc0\x0c" + struct.pack("!HHIH", 1, 1, 1, 4) + socket.inet_aton(OUTSIDE)
                dns.sendto(payload[:2] + header + question + answer, source)

    with http.server.ThreadingHTTPServer((OUTSIDE, 8080), HTTPProbe) as server:
        threading.Thread(target=echo, daemon=True).start()
        threading.Thread(target=answer_dns, daemon=True).start()
        print("probe ready", flush=True)
        server.serve_forever()


def main():
    if not __debug__:
        raise RuntimeError("test assertions require Python without optimizations")
    match sys.argv[1:]:
        case ["inside", work, original_net, original_mount]:
            exercise(Path(work), int(original_net), int(original_mount))
        case ["ipv6"]:
            with IPv6Probe(("2001:db8:1::1", 8806), socketserver.BaseRequestHandler) as probe:
                print("probe ready", flush=True)
                probe.serve_forever()
        case ["outside"]:
            serve_probes()
        case ["udp"]:
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
                udp.settimeout(4)
                payload = b"u" * 1122
                udp.sendto(payload, (OUTSIDE, 8081))
                assert udp.recv(2048) == payload
        case []:
            with tempfile.TemporaryDirectory(prefix="avp-net-") as tmp:
                os.umask(0o077)
                work = Path(tmp)
                run("go", "build", "-o", tmp + "/", "./cmd/avp-server", "./cmd/avp-client", cwd=ROOT, timeout=180)
                credentials(work)
                original = [str(os.stat(f"/proc/self/ns/{ns}").st_ino) for ns in ("net", "mnt")]
                subprocess.run(["unshare", "--user", "--map-root-user", "--net", "--mount", "--propagation", "private", PYTHON,
                                SCRIPT, "inside", work, *original], check=True, timeout=120)
        case _:
            raise SystemExit("usage: python3 tests/integration/network.py")


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as err:
        if err.stderr:
            print(err.stderr, file=sys.stderr, end="")
        raise
