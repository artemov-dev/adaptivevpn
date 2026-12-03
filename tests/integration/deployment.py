"""Verify SSH bootstrap, registry pull and TUN traffic in disposable Docker containers."""

from contextlib import ExitStack
from pathlib import Path
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import uuid


ROOT = Path(__file__).resolve().parents[2]
FIXTURE = "avp-pass5-fixture:local"
SUBNET = "203.0.113.224/28"
VPS_IP, REGISTRY_IP, OUTSIDE_IP = "203.0.113.226", "203.0.113.227", "203.0.113.228"
VPN_PORT = "18443"
STATE = "/var/lib/adaptivevpn"
PROFILE_FILES = ("client.json", "device.key", "device.pem", "server-ca.pem")

FIXTURE_DOCKERFILE = """\
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \\
    openssh-server ca-certificates curl openssl iproute2 nftables sudo python3 \\
    && rm -rf /var/lib/apt/lists/*
"""

OBSERVER = """\
from http.server import BaseHTTPRequestHandler, HTTPServer
class Observer(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(self.client_address[0].encode() + b'\\n')
HTTPServer(('0.0.0.0', 8080), Observer).serve_forever()
"""

CLIENT = """\
set -eu
mkdir /tmp/avp-etc
cp /etc/hosts /tmp/avp-etc/hosts
printf '%s\\n' 'hosts: files dns' > /tmp/avp-etc/nsswitch.conf
printf '%s\\n' 'nameserver 192.0.2.1' > /tmp/avp-etc/resolv.conf
mount --bind /tmp/avp-etc /etc
/avp-client -config /profile/client.json >/tmp/avp-client.log 2>&1 &
client=$!
trap 'kill -TERM "$client" 2>/dev/null || true; wait "$client" || true' EXIT
for step in $(seq 1 100); do
    if grep -q 'AdaptiveVPN tunnel active' /tmp/avp-client.log; then break; fi
    if ! kill -0 "$client"; then cat /tmp/avp-client.log >&2; exit 1; fi
    sleep .1
done
grep -q 'AdaptiveVPN tunnel active' /tmp/avp-client.log || { cat /tmp/avp-client.log >&2; exit 1; }
curl --noproxy '*' --max-time 10 -fsS "http://$1:8080/"
kill -TERM "$client"
wait "$client"
trap - EXIT
grep -qx 'nameserver 192.0.2.1' /etc/resolv.conf
"""


def run(*args, timeout=60, **kwargs):
    result = subprocess.run(args, capture_output=True, text=True, timeout=timeout, **kwargs)
    if result.returncode:
        raise RuntimeError(f"{args[:4]} returned {result.returncode}\n{result.stdout}\n{result.stderr}")
    return result.stdout


def wait_tcp(host, port):
    for _ in range(50):
        try:
            with socket.create_connection((host, port), 0.3):
                return
        except OSError:
            time.sleep(0.2)
    raise RuntimeError(f"test service at {host}:{port} did not start")


def snapshot(profile):
    return {name: (profile / name).read_bytes() for name in PROFILE_FILES}


def check_traffic(network, work, profile):
    result = run("docker", "run", "--rm", "--privileged", "--network", network,
                 "--mount", f"type=bind,source={work / 'avp-client'},target=/avp-client,readonly",
                 "--mount", f"type=bind,source={profile},target=/profile,readonly", FIXTURE,
                 "unshare", "--mount", "--propagation", "private", "sh", "-c", CLIENT, "test", OUTSIDE_IP)
    assert result.strip() == VPS_IP, result


def exercise(image, work):
    suffix = uuid.uuid4().hex[:10]
    network, registry, vps, observer = (f"avp-pass5-{role}-{suffix}" for role in ("net", "registry", "vps", "observer"))
    producer = "adaptivevpn/avp-server:0.1.0"
    identity = work / "fixture-ssh"
    profile = work / "profile"
    run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", identity)
    run("go", "build", "-o", str(work) + "/", "./cmd/avp-admin", "./cmd/avp-client", cwd=ROOT, timeout=180)

    with ExitStack() as stack:
        run("docker", "network", "create", "--subnet", SUBNET, network)
        stack.callback(run, "docker", "network", "rm", network)
        run("docker", "run", "-d", "--name", registry, "--network", network, "--ip", REGISTRY_IP,
            "-p", "127.0.0.1::5000", "registry:3")
        stack.callback(run, "docker", "rm", "-f", registry)
        registry_address = run("docker", "port", registry, "5000/tcp").strip()
        wait_tcp("127.0.0.1", int(registry_address.rsplit(":", 1)[1]))
        published = registry_address + "/" + producer
        run("docker", "tag", image, published)
        stack.callback(run, "docker", "image", "rm", published)
        run("docker", "push", published, timeout=180)

        run("docker", "run", "-d", "--name", observer, "--network", network, "--ip", OUTSIDE_IP, FIXTURE,
            "python3", "-u", "-c", OBSERVER)
        stack.callback(run, "docker", "rm", "-f", observer)
        wait_tcp(OUTSIDE_IP, 8080)
        run("docker", "run", "-d", "--name", vps, "--privileged", "--network", network, "--ip", VPS_IP,
            FIXTURE, "sleep", "infinity")
        stack.callback(run, "docker", "rm", "-f", vps)

        run("docker", "exec", "-i", vps, "sh", "-ec", """
            if command -v docker; then exit 1; fi
            mkdir -p /run/sshd /etc/docker
            useradd -m -s /bin/sh avp-test
            passwd -d avp-test >/dev/null
            printf '%s\\n' 'avp-test ALL=(ALL) NOPASSWD: ALL' >/etc/sudoers.d/avp-test
            chmod 0440 /etc/sudoers.d/avp-test
            install -d -m 0700 -o avp-test -g avp-test /home/avp-test/.ssh
            cat >/home/avp-test/.ssh/authorized_keys
            chown avp-test:avp-test /home/avp-test/.ssh/authorized_keys
            chmod 0600 /home/avp-test/.ssh/authorized_keys
            ssh-keygen -q -t ed25519 -N '' -f /run/avp-host-key
        """, input=identity.with_suffix(".pub").read_text())
        run("docker", "exec", "-i", vps, "tee", "/etc/docker/daemon.json",
            input=json.dumps({"storage-driver": "vfs", "insecure-registries": [REGISTRY_IP + ":5000"]}))
        run("docker", "exec", "-d", vps, "/usr/sbin/sshd", "-D", "-h", "/run/avp-host-key",
            "-o", "PasswordAuthentication=no", "-o", "UsePAM=no")
        wait_tcp(VPS_IP, 22)
        known_hosts = work / "known_hosts"
        host_pub = run("docker", "exec", vps, "cat", "/run/avp-host-key.pub").split()[:2]
        known_hosts.write_text(f"{VPS_IP} {' '.join(host_pub)}\n")

        remote_image = REGISTRY_IP + ":5000/" + producer
        ssh_args = ["-batch", "-identity", identity, "-known-hosts", known_hosts]
        target = f"avp-test@{VPS_IP}"
        args = [work / "avp-admin", "setup", *ssh_args,
                "-image", remote_image, "-port", VPN_PORT, "-output", profile, target]
        print("Testing SSH bootstrap on Debian without Docker packages", flush=True)
        run(*args, timeout=600)
        state = snapshot(profile)
        assert (profile / "device.key").stat().st_mode & 0o077 == 0
        check_traffic(network, work, profile)
        print("Traffic passed through the SSH-deployed container", flush=True)

        interactive = [arg for arg in args if arg != "-batch"]
        run(*interactive, input="", timeout=100)
        assert snapshot(profile) == state, "rerunning setup changed the owner profile"
        compose = ["docker", "exec", vps, "docker", "compose", "--project-directory", STATE,
                   "--env-file", f"{STATE}/.env", "-f", f"{STATE}/compose.yaml"]
        first = run(*compose, "ps", "-q").strip()
        run(*compose, "up", "-d", "--force-recreate", "--wait", timeout=70)
        second = run(*compose, "ps", "-q").strip()
        assert first and second and first != second
        check_traffic(network, work, profile)
        assert snapshot(profile) == state
        print("Repeat installation, container recreation and the original VPN profile passed", flush=True)

        def manage(action, *flags):
            return run(work / "avp-admin", action, *ssh_args, *flags, target, timeout=100,
                       env={**os.environ, "AVP_SSH": shutil.which("ssh")})

        def policy_command(action, *arguments):
            return run(work / "avp-admin", "policy", action, *ssh_args, target, *arguments)

        admin_env = {**os.environ, "XDG_CONFIG_HOME": str(work / "admin-config"), "AVP_SSH": shutil.which("ssh")}

        def admin(*arguments):
            return run(work / "avp-admin", *arguments, env=admin_env, timeout=100)

        admin("target", "set", "unused.invalid")
        assert "healthy" in admin("status", *ssh_args, target)
        assert admin("target", "show").strip() == "Default VPS: unused.invalid"
        admin("target", "set", target)
        assert "healthy" in admin("status", *ssh_args)
        print("Saved VPS and explicit SSH destination override passed", flush=True)

        policy_date = os.environ.get("AVP_TEST_POLICY_DATE")
        if policy_date:
            policy_path = f"{STATE}/data/server/policy"
            cache_path = work / "policy-cache.json"
            package = "dev.adaptivevpn.routing.excluded"
            def sync_policy():
                return run(work / "avp-client", "-config", profile / "client.json", "-policy-cache", cache_path)

            policy_command("refresh-ru", policy_date)
            first_policy = json.loads(policy_command("show"))
            assert first_policy["revision"] == 1 and first_policy["ru_date"] == policy_date
            assert first_policy["ru_ipv4"] and first_policy["android_excluded_packages"] == []
            assert "revision 1 from server" in sync_policy()
            policy_command("add-app", package)
            assert "revision 2 from server" in sync_policy()
            published_policy = cache_path.read_bytes()
            assert json.loads(published_policy)["android_excluded_packages"] == [package]
            assert "revision 2" in policy_command("refresh-ru", policy_date)
            rejected = subprocess.run(
                ["docker", "exec", vps, "docker", "run", "--rm", "--pull=never", "--network", "none",
                 "--mount", f"type=bind,source={policy_path},target=/policy", remote_image,
                 "policy", "-dir", "/policy", "refresh-ru", policy_date],
                capture_output=True, text=True, timeout=40)
            assert rejected.returncode == 1 and "query RIPEstat" in rejected.stderr, rejected.stderr
            assert "revision 2 from server" in sync_policy() and cache_path.read_bytes() == published_policy
            assert run(*compose, "ps", "-q").strip() == second
            check_traffic(network, work, profile)
            print(f"Policy imported {len(first_policy['ru_ipv4'])} prefixes, refreshed without interruption, "
                  "and survived an upstream outage", flush=True)

        assert "healthy" in manage("status", "-ssh", shutil.which("ssh"))
        assert "AdaptiveVPN listening" in manage("logs")
        manage("stop")
        assert "Exited" in manage("status")
        if policy_date:
            assert "revision 2 from cache" in sync_policy()
            assert cache_path.read_bytes() == published_policy
        manage("start")
        assert "healthy" in manage("status")
        if policy_date:
            assert "revision 2 from server" in sync_policy()
            assert "revision 3" in policy_command("remove-app", package)
            assert "revision 3 from server" in sync_policy()
            assert json.loads(cache_path.read_bytes())["android_excluded_packages"] == []
            print("Policy client cache survived an API outage; policy survived container restart", flush=True)
        manage("restart")
        assert "healthy" in manage("status")
        check_traffic(network, work, profile)
        assert snapshot(profile) == state
        print("SSH status, logs, stop, start and restart passed with the original profile", flush=True)

        versioned_image = published.rsplit(":", 1)[0] + ":0.1.1"
        dockerfile = f"FROM {image}\nLABEL org.opencontainers.image.version=0.1.1\n"
        run("docker", "build", "-t", versioned_image, "-", input=dockerfile, timeout=100)
        stack.callback(run, "docker", "image", "rm", versioned_image)
        run("docker", "push", versioned_image, timeout=180)

        assert "AdaptiveVPN server version: 0.1.0" in manage("status")
        assert "AdaptiveVPN updated to 0.1.1" in manage("update", "-version", "0.1.1")
        assert "AdaptiveVPN server version: 0.1.1" in manage("status")
        updated_env = run("docker", "exec", vps, "cat", f"{STATE}/.env")
        assert f"AVP_PORT={VPN_PORT}\n" in updated_env
        assert "AVP_IMAGE=" + remote_image.rsplit(":", 1)[0] + "@sha256:" in updated_env
        check_traffic(network, work, profile)

        # Older installations may still use the tag, even after it was moved.
        installed_repository = remote_image.rsplit(":", 1)[0]
        run("docker", "exec", "-i", vps, "tee", f"{STATE}/.env",
            input=f"AVP_IMAGE={installed_repository}:0.1.1\nAVP_PORT={VPN_PORT}\n")
        bad_dockerfile = dockerfile + 'ENTRYPOINT ["/bin/false"]\n'
        run("docker", "build", "-t", versioned_image, "-", input=bad_dockerfile, timeout=100)
        run("docker", "push", versioned_image, timeout=180)

        failed = subprocess.run([work / "avp-admin", "update", *ssh_args, "-version", "0.1.1", target],
                                capture_output=True, text=True, timeout=100)
        assert failed.returncode == 1 and "restoring the previous server image" in failed.stderr, failed.stderr
        assert run("docker", "exec", vps, "cat", f"{STATE}/.env") == updated_env
        status = manage("status")
        assert "AdaptiveVPN server version: 0.1.1" in status and "healthy" in status
        check_traffic(network, work, profile)
        assert snapshot(profile) == state
        print("SSH upgrade, version reporting, rollback and the original VPN profile passed", flush=True)

        before_config = run("docker", "exec", vps, "cat", f"{STATE}/data/server/config.json")
        before_compose = run("docker", "exec", vps, "cat", f"{STATE}/compose.yaml")
        command = [work / "avp-admin", "invite", "enable", *ssh_args]
        conflict = subprocess.run([*command, "-pool", "10.73.0.0/29", target],
                                  capture_output=True, text=True, timeout=30)
        assert conflict.returncode == 1 and "overlaps a configured device" in conflict.stderr, conflict.stderr

        # Fail only the restart of the candidate, so the real Compose rollback still runs.
        wrapper = "/usr/local/bin/docker"
        run("docker", "exec", "-i", vps, "sh", "-ec",
            f"test ! -e {wrapper}; cat > {wrapper}; chmod 0755 {wrapper}", input="""#!/bin/sh
case " $* " in
    *' up '*--force-recreate*)
        if grep -q '"enrollment"' /var/lib/adaptivevpn/data/server/config.json; then
            exit 47
        fi ;;
esac
exec /usr/bin/docker "$@"
""")
        try:
            failed = subprocess.run([*command, target], capture_output=True, text=True, timeout=100)
        finally:
            run("docker", "exec", vps, "unlink", wrapper)
        assert failed.returncode == 1 and "Restoring the previous enrollment configuration" in failed.stderr, failed.stderr
        assert run("docker", "exec", vps, "cat", f"{STATE}/data/server/config.json") == before_config
        assert run("docker", "exec", vps, "cat", f"{STATE}/compose.yaml") == before_compose
        assert "healthy" in manage("status")

        assert "Enrollment enabled" in run(*command, target, timeout=100)
        enrolled_container = run(*compose, "ps", "-q").strip()
        assert "Enrollment is already enabled" in run(*command, target, timeout=30)
        assert run(*compose, "ps", "-q").strip() == enrolled_container
        invite = run(work / "avp-admin", "invite", "create", *ssh_args, "-name", "test-Linux", target)
        assert invite.strip().startswith("adaptivevpn://invite#")
        user_config = work / "linux-config"
        environment = {**os.environ, "XDG_CONFIG_HOME": str(user_config)}
        result = run(work / "avp-client", "enroll", input=invite, env=environment)
        enrolled_profile = Path(result.strip().removeprefix("Profile ready: "))
        assert enrolled_profile.is_relative_to(user_config / "adaptivevpn" / "profiles")
        assert enrolled_profile.is_file() and (enrolled_profile.parent / "device.key").stat().st_mode & 0o077 == 0
        assert run(work / "avp-client", "enroll", input=invite, env=environment) == result
        check_traffic(network, work, enrolled_profile.parent)
        assert run("docker", "exec", vps, "cat", f"{STATE}/.env") == updated_env
        check_traffic(network, work, profile)
        assert snapshot(profile) == state
        print("SSH enrollment activation, rollback, invitation import and VPN traffic in Linux passed", flush=True)

        if not policy_date:
            policy_path = f"{STATE}/data/server/policy"
            initial_policy = {"schema_version": 1, "revision": 1, "ru_date": "2026-11-29",
                              "ru_ipv4": ["2.56.24.0/23"], "android_excluded_packages": []}
            run("docker", "exec", "-i", vps, "sh", "-ec",
                'mkdir -p "$1"; cat >"$1/current.json"', "test", policy_path,
                input=json.dumps(initial_policy))
        package = "dev.adaptivevpn.routing.excluded"
        assert admin("policy", "list-apps", *ssh_args) == ""
        admin("policy", "add-app", *ssh_args, package)
        assert admin("policy", "list-apps", *ssh_args).splitlines() == [package]
        assert json.loads(policy_command("show"))["android_excluded_packages"] == [package]
        policy_command("remove-app", package)
        assert policy_command("list-apps") == ""
        print("SSH Android exclusions listing, addition and removal passed", flush=True)

        # Record the systemd operations in the disposable VPS without starting systemd.
        systemctl = "/usr/local/bin/systemctl"
        run("docker", "exec", "-i", vps, "sh", "-ec",
            f"mkdir -p /run/systemd/system /etc/systemd/system; cat > {systemctl}; chmod 0755 {systemctl}",
            input='#!/bin/sh\nprintf "%s\\n" "$*" >> /run/avp-systemctl.log\n')
        run(work / "avp-admin", "policy", "enable-refresh", *ssh_args, target)
        timer = "adaptivevpn-policy-refresh.timer"
        service = "adaptivevpn-policy-refresh.service"
        before_config = run("docker", "exec", vps, "cat", f"{STATE}/data/server/config.json")

        # A foreign unit with a reserved name must be left intact.
        unit = f"/etc/systemd/system/{timer}"
        run("docker", "exec", "-i", vps, "tee", unit, input="foreign unit\n")
        failed = subprocess.run([work / "avp-admin", "uninstall", *ssh_args, target],
                                capture_output=True, text=True, timeout=30)
        assert failed.returncode == 1 and "Refresh file already exists" in failed.stderr, failed.stderr
        assert "healthy" in manage("status")
        assert run("docker", "exec", vps, "cat", unit) == "foreign unit\n"
        run("docker", "exec", vps, "unlink", unit)
        run(work / "avp-admin", "policy", "enable-refresh", *ssh_args, target)

        result = manage("uninstall")
        backup = result.strip().splitlines()[-1].removeprefix("AdaptiveVPN removed. Server data: ")
        assert backup.startswith(f"{STATE}-backup.") and backup.endswith("/adaptivevpn"), result
        assert run("docker", "exec", vps, "stat", "-c", "%a", str(Path(backup).parent)).strip() == "700"
        assert run("docker", "exec", vps, "cat", f"{backup}/data/server/config.json") == before_config
        assert run("docker", "exec", vps, "cat", f"{backup}/.env") == updated_env
        assert run("docker", "exec", vps, "sha256sum", f"{backup}/data/pki/client-ca.key")
        assert run("docker", "exec", vps, "docker", "ps", "-aq", "--filter",
                   "label=com.docker.compose.project=adaptivevpn") == ""
        assert run("docker", "exec", vps, "ls", "-A", STATE).splitlines() == [".lock"]
        log = run("docker", "exec", vps, "cat", "/run/avp-systemctl.log")
        assert f"disable --now {timer}" in log and f"stop {service}" in log, log
        for name in (timer, service):
            run("docker", "exec", vps, "test", "!", "-e", f"/etc/systemd/system/{name}")
            run("docker", "exec", vps, "test", "-f", f"{Path(backup).parent}/systemd/{name}")
        assert "already removed" in manage("uninstall")
        assert snapshot(profile) == state
        print("SSH uninstall, backup, policy timer cleanup and repeat uninstall passed", flush=True)


def main():
    if not __debug__:
        raise SystemExit("tests require Python assertions")
    if len(sys.argv) != 2:
        raise SystemExit("usage: python3 tests/integration/deployment.py LOCAL_SERVER_IMAGE")
    run("docker", "build", "-t", FIXTURE, "-", input=FIXTURE_DOCKERFILE, timeout=600)
    with tempfile.TemporaryDirectory(prefix="avp-deployment-") as tmp:
        exercise(sys.argv[1], Path(tmp))


if __name__ == "__main__":
    main()
