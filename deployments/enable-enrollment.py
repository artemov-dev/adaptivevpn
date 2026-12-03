"""Enable invitations on a Compose VPS under the avp-admin deployment lock."""

import ipaddress
import json
from pathlib import Path
import os
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile


SERVER_MOUNT = "- ./data/server:/etc/adaptivevpn:ro"
STATE_MOUNT = "/var/lib/adaptivevpn/enrollment"
ISSUER_FILES = ("enrollment.key", "enrollment.pem", "server-ca.pem")


def compose(state, config, *args, **kwargs):
    return subprocess.run(
        ["docker", "compose", "--project-directory", state, "--env-file", state / ".env",
         "-f", config, *args],
        **kwargs,
    )


def start(state):
    compose(state, state / "compose.yaml", "up", "-d", "--no-deps", "--pull", "never",
            "--force-recreate", "--wait", "--wait-timeout", "40", "avp-server", check=True)


def copy_atomically(source, destination):
    with tempfile.TemporaryDirectory(dir=destination.parent) as work:
        staged = Path(work) / destination.name
        shutil.copy2(source, staged)
        staged.replace(destination)


def restore(state, pending):
    server = state / "data/server"
    copy_atomically(pending / "previous-compose.yaml", state / "compose.yaml")
    copy_atomically(pending / "previous-config.json", server / "config.json")
    start(state)
    for name in ISSUER_FILES:
        (server / name).unlink(missing_ok=True)
    directory = state / "data/enrollment"
    if directory.exists() and not any(directory.iterdir()):
        directory.rmdir()
    shutil.rmtree(pending)


def check_pool(config, pool, dns):
    if any(ipaddress.ip_address(device["ipv4"]) in pool for device in config.get("devices") or ()):
        raise ValueError(f"Device pool {pool} overlaps a configured device; select another -pool")
    routes = subprocess.check_output(["ip", "-j", "-4", "route", "show", "table", "all"])
    for route in json.loads(routes):
        destination = route.get("dst", "default")
        if destination in ("default", "0.0.0.0/0"):
            continue
        if pool.overlaps(ipaddress.ip_network(destination)):
            raise ValueError(f"Device pool {pool} overlaps VPS route {destination}; select another -pool")
    return {
        "state_dir": STATE_MOUNT,
        "issuer_cert_file": "enrollment.pem",
        "issuer_key_file": "enrollment.key",
        "server_ca_file": "server-ca.pem",
        "ipv4_pool": str(pool),
        "ipv4_dns_servers": [str(dns)],
    }


def stage_compose(state, original, candidate):
    contents = original.read_text()
    lines = contents.splitlines(keepends=True)
    indices = [index for index, line in enumerate(lines) if line.strip() == SERVER_MOUNT]
    if len(indices) != 1:
        raise ValueError("The Compose file has no unique standard AdaptiveVPN server volume")
    index = indices[0]
    indent = lines[index][:-len(lines[index].lstrip())]
    lines.insert(index + 1, f"{indent}- ./data/enrollment:{STATE_MOUNT}:rw\n")
    candidate.write_text("".join(lines))

    before = json.loads(compose(state, original, "config", "--format", "json",
                                stdout=subprocess.PIPE, check=True).stdout)
    after = json.loads(compose(state, candidate, "config", "--format", "json",
                               stdout=subprocess.PIPE, check=True).stdout)
    volumes = after["services"]["avp-server"]["volumes"]
    matches = [volume for volume in volumes if volume["target"] == STATE_MOUNT]
    if (len(matches) != 1 or matches[0].get("type") != "bind" or matches[0].get("read_only")
            or matches[0].get("source") != str(state / "data/enrollment")):
        raise ValueError("The enrollment directory is not mounted as a writable bind volume")
    volumes.remove(matches[0])
    if before != after:
        raise ValueError("The Compose change would affect settings besides the enrollment mount")


def stage_issuer(pki, work):
    key = work / "enrollment.key"
    request = work / "issuer.csr"
    extensions = work / "issuer.ext"
    extensions.write_text("basicConstraints=critical,CA:TRUE,pathlen:0\n"
                          "keyUsage=critical,keyCertSign,cRLSign\nextendedKeyUsage=clientAuth\n")
    subprocess.run(["openssl", "genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-256",
                    "-out", key], check=True)
    subprocess.run(["openssl", "req", "-new", "-key", key, "-subj", "/CN=AdaptiveVPN enrollment issuer",
                    "-out", request], check=True)
    subprocess.run(["openssl", "x509", "-req", "-in", request, "-extfile", extensions,
                    "-CA", pki / "client-ca.pem", "-CAkey", pki / "client-ca.key",
                    "-set_serial", "0x" + secrets.token_hex(16), "-days", "365",
                    "-out", work / "enrollment.pem"], check=True)
    shutil.copyfile(pki / "server-ca.pem", work / "server-ca.pem")
    request.unlink()
    extensions.unlink()


def enable(state, pool, dns):
    server = state / "data/server"
    pending = state / ".enrollment-pending"
    compose_path = state / "compose.yaml"
    config_path = server / "config.json"
    directory = state / "data/enrollment"
    if pending.exists():
        print("Restoring the previous enrollment configuration", file=sys.stderr, flush=True)
        restore(state, pending)

    config = json.loads(config_path.read_text())
    probe = compose(state, compose_path, "exec", "-T", "avp-server", "avp-server", "device", "list",
                    capture_output=True, text=True)
    if config.get("enrollment") is not None:
        if probe.returncode:
            raise ValueError("Enrollment is configured, but the running server cannot list devices: " + probe.stderr.strip())
        print("Enrollment is already enabled")
        return
    if probe.returncode == 0 or "enrollment is disabled" not in probe.stderr:
        raise ValueError("Start a compatible AdaptiveVPN server (v0.1.4 or newer): " + probe.stderr.strip())
    if directory.exists() or directory.is_symlink() or any(
        (server / name).exists() or (server / name).is_symlink() for name in ISSUER_FILES
    ):
        raise ValueError("Enrollment files already exist; review or restore their configuration before enabling")

    config["enrollment"] = check_pool(config, pool, dns)
    with tempfile.TemporaryDirectory(prefix="enrollment-backup-", dir=state) as name:
        work = Path(name)
        shutil.copy2(config_path, work / "previous-config.json")
        shutil.copy2(compose_path, work / "previous-compose.yaml")
        stage_compose(state, compose_path, work / "compose.yaml")
        stage_issuer(state / "data/pki", work)
        (work / "config.json").write_text(json.dumps(config, indent=2) + "\n")
        work.rename(pending)

    try:
        directory.mkdir(mode=0o700)
        for name in ISSUER_FILES:
            (pending / name).rename(server / name)
        (pending / "config.json").replace(config_path)
        (pending / "compose.yaml").replace(compose_path)
        start(state)
        pending.rename(work)
    except Exception:
        print("Restoring the previous enrollment configuration", file=sys.stderr, flush=True)
        restore(state, pending)
        raise

    # Keep the protected backup after the temporary directory has been closed.
    print(f"Enrollment enabled. Backup: {work}")


def interrupted(signum, _frame):
    raise InterruptedError(f"Interrupted by signal {signum}")


if __name__ == "__main__":
    os.umask(0o077)
    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, interrupted)
    try:
        enable(Path(sys.argv[1]), ipaddress.IPv4Network(sys.argv[2]), ipaddress.IPv4Address(sys.argv[3]))
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        sys.exit(f"AdaptiveVPN: {error}")
