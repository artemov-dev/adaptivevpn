"""Measure CONNECT-IP recovery between two isolated Linux network paths."""

from contextlib import ExitStack, contextmanager
import json
import os
from pathlib import Path
import select
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time

from network import NAT_ADDRESS, OUTSIDE, PYTHON, ROOT, credentials, enter, network_snapshot, process, run, stop


SCRIPT = Path(__file__).resolve()
PROBE = struct.Struct("!QQ")
PROBE_INTERVAL = 0.1
PATHS = {
    "A": ("198.51.100.5", "198.51.100.6"),
    "B": ("198.51.100.9", "198.51.100.10"),
}


def now():
    return time.monotonic_ns()


def event(name, **fields):
    print(json.dumps({"event": name, "monotonic_ns": now(), **fields}), flush=True)


def probe():
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
        target = (OUTSIDE, 8081)
        sequence = 0
        while True:
            sequence += 1
            sent_at = now()
            packet = PROBE.pack(sequence, sent_at)
            try:
                udp.sendto(packet, target)
            except OSError:
                pass
            while (remaining := (sent_at - now()) / 1e9 + PROBE_INTERVAL) > 0:
                if not select.select([udp], [], [], remaining)[0]:
                    break
                try:
                    response, peer = udp.recvfrom(PROBE.size + 1)
                except OSError:
                    continue
                if peer == target and len(response) == PROBE.size:
                    echoed_sequence, echoed_at = PROBE.unpack(response)
                    event("udp_echo", sequence=echoed_sequence, sent_ns=echoed_at)


def echo():
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
        udp.bind((OUTSIDE, 8081))
        print("echo ready", flush=True)
        while True:
            packet, peer = udp.recvfrom(PROBE.size + 1)
            if peer[0] == NAT_ADDRESS and len(packet) == PROBE.size:
                udp.sendto(packet, peer)


class ProbeStream:
    def __init__(self, stack, client, path, direction):
        self.samples = []
        self.changed = threading.Condition()
        self.child = subprocess.Popen(enter(client, PYTHON, SCRIPT, "probe", mounts=True),
                                      stdout=subprocess.PIPE, text=True)
        stack.callback(self.close)
        self.reader = threading.Thread(target=self.read, args=(path, direction), daemon=True)
        self.reader.start()

    def read(self, path, direction):
        with self.child.stdout:
            for line in self.child.stdout:
                sample = json.loads(line)
                print(json.dumps(dict(sample, path=path, direction=direction)), flush=True)
                with self.changed:
                    self.samples.append(sample)
                    self.changed.notify_all()

    def wait(self, since, timeout=7):
        with self.changed:
            if not self.changed.wait_for(lambda: any(s["sent_ns"] >= since for s in self.samples), timeout=timeout):
                raise AssertionError("no UDP reply through the tunnel after the requested timestamp")
            return next(s for s in self.samples if s["sent_ns"] >= since)

    def last_before(self, timestamp):
        with self.changed:
            return max((s for s in self.samples if s["monotonic_ns"] < timestamp), key=lambda s: s["monotonic_ns"])

    def close(self):
        if self.child.poll() is None:
            self.child.terminate()
        self.child.wait(timeout=5)
        self.reader.join(timeout=5)


@contextmanager
def blackhole(client, server, path):
    with ExitStack() as stack:
        for namespace, link in ((client, "outer"), (server, "link" + path)):
            run(*enter(namespace, "tc", "qdisc", "add", "dev", link, "root", "netem", "loss", "100%"))
            stack.callback(run, *enter(namespace, "tc", "qdisc", "del", "dev", link, "root"))
        yield now()


@contextmanager
def connect_after_conflicts(command, path, since):
    conflicts = 0
    while now() - since < 60_000_000_000:
        with subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) as child:
            try:
                if not select.select([child.stdout], [], [], 12)[0]:
                    raise AssertionError("CONNECT-IP attempt timed out")
                line = child.stdout.readline()
                if "HTTP 409" in line:
                    conflicts += 1
                    event("http_409", path=path, attempt=conflicts)
                    assert child.wait(timeout=5) == 1
                elif "AdaptiveVPN tunnel active" in line:
                    connected = now()
                    event("connect_ip_ready", path=path, conflicts=conflicts)
                    yield child, connected, conflicts
                    return
                else:
                    raise AssertionError("CONNECT-IP attempt failed before reaching the conflict or ready state")
            finally:
                if child.poll() is None:
                    child.terminate()
                    child.communicate(timeout=6)
        time.sleep(0.5)
    raise AssertionError("the spare path could not open a tunnel within 60 seconds")


def measure(server, clients, work, source, target, replace):
    old, spare = clients[source], clients[target]
    direction = source + "-" + target

    def client_command(client, *flags):
        return enter(client, work / "avp-client", "-config", work / "client.json", *flags, mounts=True)

    old_snapshot, spare_snapshot = network_snapshot(old), network_snapshot(spare)
    with ExitStack() as stack:
        old_client = stack.enter_context(process(*client_command(old), ready="AdaptiveVPN tunnel active"))
        current = ProbeStream(stack, old, source, direction)
        candidate = ProbeStream(stack, spare, target, direction)
        current.wait(now())
        with blackhole(old, server, source) as loss_at:
            event("short_loss_started", path=source, drop_ns=loss_at)
            time.sleep(1)
        restored = now()
        short_reply = current.wait(restored)
        before_loss = current.last_before(loss_at)
        assert short_reply["sequence"] > before_loss["sequence"] + 1
        assert old_client.poll() is None
        event("short_loss_recovered", path=source, session_preserved=True,
              lost_probes=short_reply["sequence"] - before_loss["sequence"] - 1,
              gap_ms=(short_reply["monotonic_ns"] - before_loss["monotonic_ns"]) / 1e6,
              recovery_ms=(short_reply["monotonic_ns"] - restored) / 1e6)

        cache = work / f"policy-{target}.json"
        response = run(*client_command(spare, "-policy-cache", cache))
        assert "Policy revision 1 from server" in response
        event("spare_path_verified", path=target, policy_revision=1)

        with blackhole(old, server, source) as loss_at:
            event("old_path_lost", path=source, spare=target, drop_ns=loss_at)
            stop(old_client)
            event("old_client_stopped", path=source)
            flags = ("-replace-session",) if replace else ()
            with connect_after_conflicts(client_command(spare, *flags), target, loss_at) as (new_client, connected, conflicts):
                reply = candidate.wait(loss_at)
                last_old = current.last_before(loss_at)["monotonic_ns"]
                if replace:
                    assert conflicts == 0, "the replacement request was rejected while the old session was active"
                    assert reply["monotonic_ns"] - loss_at < 5_000_000_000, "replacement did not recover within five seconds"
                else:
                    assert conflicts > 0, "expected the active server session to reject the spare path"
                event("handoff_recovered", source=source, target=target, conflicts=conflicts,
                      connect_ms=(connected - loss_at) / 1e6, recovery_ms=(reply["monotonic_ns"] - loss_at) / 1e6,
                      gap_ms=(reply["monotonic_ns"] - last_old) / 1e6)
                stop(new_client)
    assert network_snapshot(old) == old_snapshot
    assert network_snapshot(spare) == spare_snapshot
    for path in (source, target):
        resolver = work / f"etc-{path}" / "resolv.conf"
        assert resolver.is_symlink() and resolver.read_text() == "nameserver 192.0.2.99\n"


def add_link(server, peer, left, right, server_ip, peer_ip, prefix):
    run("ip", "link", "add", left, "type", "veth", "peer", "name", right)
    for namespace, link, address in ((server, left, server_ip), (peer, right, peer_ip)):
        run("ip", "link", "set", link, "netns", str(namespace.pid))
        run(*enter(namespace, "ip", "addr", "add", f"{address}/{prefix}", "dev", link))
        run(*enter(namespace, "ip", "link", "set", link, "up"))
        run(*enter(namespace, "ip", "link", "set", "lo", "up"))


def lab(work, original_net, original_mount, replace):
    if os.geteuid() != 0 or any(os.stat(f"/proc/self/ns/{ns}").st_ino == original
                                for ns, original in (("net", original_net), ("mnt", original_mount))):
        raise RuntimeError("network and mount namespaces must be isolated before testing")

    with ExitStack() as stack:
        def namespace():
            return stack.enter_context(process("unshare", "--net", "sh", "-ec",
                                               "echo ready; exec sleep infinity", ready="ready"))

        server = namespace()
        receiver = namespace()
        add_link(server, receiver, "egress", "outside", NAT_ADDRESS, OUTSIDE, 24)
        run(*enter(server, "ip", "addr", "add", "198.51.100.1/32", "dev", "lo"))
        run(*enter(server, "ip", "route", "add", "default", "via", OUTSIDE))
        run(*enter(server, "sysctl", "-w", "net.ipv4.ip_forward=1"))
        clients = {}
        for path, (gateway, address) in PATHS.items():
            etc = work / f"etc-{path}"
            etc.mkdir()
            (etc / "hosts").write_text("127.0.0.1 localhost\n")
            (etc / "nsswitch.conf").write_text("hosts: files dns\n")
            (etc / "original-resolver").write_text("nameserver 192.0.2.99\n")
            (etc / "resolv.conf").symlink_to("original-resolver")
            clients[path] = stack.enter_context(process("unshare", "--net", "--mount", "--propagation", "private",
                                                        "sh", "-ec", 'mount --bind "$1" /etc; echo ready; exec sleep infinity',
                                                        "lab", etc, ready="ready"))
            temporary_link = "peer" + path
            add_link(server, clients[path], "link" + path, temporary_link, gateway, address, 30)
            run(*enter(clients[path], "ip", "link", "set", temporary_link, "name", "outer"))
            run(*enter(clients[path], "ip", "route", "add", "default", "via", gateway))

        before = network_snapshot(server)
        stack.enter_context(process(*enter(receiver, PYTHON, SCRIPT, "echo"), ready="echo ready"))
        with process(*enter(server, work / "avp-server", "-config", work / "server.json"),
                     ready="AdaptiveVPN listening") as server_process:
            measure(server, clients, work, "A", "B", replace)
            measure(server, clients, work, "B", "A", replace)
            stop(server_process)
        assert network_snapshot(server) == before
    event("rollback_verified")


def main():
    if not __debug__:
        raise RuntimeError("test assertions require Python without optimizations")
    match sys.argv[1:]:
        case ["probe"]:
            probe()
        case ["echo"]:
            echo()
        case ["inside", work, original_net, original_mount, mode]:
            lab(Path(work), int(original_net), int(original_mount), mode == "replace")
        case [] | ["--replace-session"]:
            mode = "replace" if len(sys.argv) > 1 else "baseline"
            with tempfile.TemporaryDirectory(prefix="avp-handoff-") as temp:
                work = Path(temp)
                os.umask(0o077)
                run("go", "build", "-o", temp + "/", "./cmd/avp-server", "./cmd/avp-client", cwd=ROOT, timeout=180)
                credentials(work)
                (work / "policy").mkdir()
                (work / "policy" / "current.json").write_text(json.dumps({
                    "schema_version": 1, "revision": 1, "ru_date": "2026-01-01",
                    "ru_ipv4": ["2.56.24.0/23"], "android_excluded_packages": [],
                }))
                original = [str(os.stat(f"/proc/self/ns/{ns}").st_ino) for ns in ("net", "mnt")]
                subprocess.run(["unshare", "--user", "--map-root-user", "--net", "--mount", "--propagation", "private",
                                PYTHON, SCRIPT, "inside", work, *original, mode], timeout=160, check=True)
        case _:
            raise SystemExit("usage: python3 tests/integration/handoff.py [--replace-session]")


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as err:
        if err.stderr:
            print(err.stderr, file=sys.stderr, end="")
        raise
