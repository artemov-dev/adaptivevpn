#!/bin/sh
set -eu
umask 077

die() { printf 'AdaptiveVPN: %s\n' "$*" >&2; exit 1; }
say() { printf 'AdaptiveVPN: %s\n' "$*" >&2; }

stage=$1
state=/var/lib/adaptivevpn
host=$(cat "$stage/host")
port=$(cat "$stage/port")
image=$(cat "$stage/image")
case "$host" in ''|*[!A-Za-z0-9.-]*) die 'Invalid VPN host' ;; esac
case "$port" in ''|*[!0-9]*) die 'Invalid UDP port' ;; esac
[ "$port" -ge 1 ] && [ "$port" -le 65535 ] || die 'Invalid UDP port'
case "$image" in ''|*[!A-Za-z0-9._/:@-]*) die 'Invalid image reference' ;; esac
endpoint="https://$host:$port/avp/v1/connect-ip"

[ "$(id -u)" = 0 ] || die 'Run the installer with root privileges'
[ -c /dev/net/tun ] || die '/dev/net/tun is unavailable on the VPS'
[ -r /etc/os-release ] || die 'Unsupported VPS operating system'
. /etc/os-release
case "$ID" in debian|ubuntu) ;; *) die 'The installer supports Debian and Ubuntu' ;; esac
arch=$(dpkg --print-architecture)
case "$arch" in amd64|arm64) ;; *) die 'The installer supports AMD64 and ARM64' ;; esac
codename=${UBUNTU_CODENAME:-${VERSION_CODENAME:-}}
case "$codename" in ''|*[!a-z0-9]*) die 'The release codename is unavailable' ;; esac

[ ! -L "$state" ] || die 'The state directory must not be a symbolic link'
install -d -m 0700 "$state"
exec 9>"$state/.lock"
flock -x 9
unset DOCKER_HOST DOCKER_CONTEXT COMPOSE_FILE COMPOSE_PROJECT_NAME COMPOSE_PROFILES COMPOSE_ENV_FILES AVP_IMAGE AVP_PORT
export DEBIAN_FRONTEND=noninteractive

docker_ready=no
if command -v docker >/dev/null && docker compose version >/dev/null 2>&1; then
    docker_ready=yes
fi
if ! command -v openssl >/dev/null || { [ "$docker_ready" = no ] && { ! command -v curl >/dev/null || [ ! -s /etc/ssl/certs/ca-certificates.crt ]; }; }; then
    apt-get update
    apt-get install -y --no-install-recommends ca-certificates openssl curl 9>&-
fi
if [ "$docker_ready" = no ]; then
    if command -v docker >/dev/null && ! dpkg-query -W -f='${db:Status-Abbrev}' docker-ce-cli 2>/dev/null | grep -q '^ii'; then
        die 'The existing Docker installation needs a compatible Compose v2 plugin'
    fi
    say 'Installing Docker Engine and Compose'
    install -d -m 0755 /etc/apt/keyrings
    curl -fsSL --retry 2 "https://download.docker.com/linux/$ID/gpg" -o "$stage/docker.asc"
    install -m 0644 "$stage/docker.asc" /etc/apt/keyrings/adaptivevpn-docker.asc
    printf 'deb [arch=%s signed-by=/etc/apt/keyrings/adaptivevpn-docker.asc] https://download.docker.com/linux/%s %s stable\n' \
        "$arch" "$ID" "$codename" > "$stage/docker.list"
    install -m 0644 "$stage/docker.list" /etc/apt/sources.list.d/adaptivevpn-docker.list
    apt-get update
    apt-get install -y --no-install-recommends docker-ce docker-ce-cli containerd.io docker-compose-plugin 9>&-
fi
if ! docker info --format '{{.ServerVersion}}' >/dev/null 2>&1; then
    # A daemon started by the installer must not inherit the setup lock.
    if [ -d /run/systemd/system ]; then
        systemctl enable --now docker 9>&-
    else
        service docker start 9>&-
    fi
fi
attempt=0
until docker info --format '{{.ServerVersion}}' >/dev/null 2>&1; do
    attempt=$((attempt + 1))
    [ "$attempt" -lt 15 ] || die 'The Docker daemon did not become ready'
    sleep 1
done

data=$state/data
staging=
cleanup() {
    if [ -n "$staging" ]; then
        # This directory is created by this invocation and never contains live state.
        rm -rf -- "$staging"
    fi
}
trap cleanup EXIT

new_ca() {
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$1.key"
    openssl req -x509 -new -key "$1.key" -days 3650 -subj "$2" \
        -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' -out "$1.pem"
}

if [ -e "$data" ]; then
    [ -f "$data/endpoint" ] && [ "$(cat "$data/endpoint")" = "$endpoint" ] || die 'Existing installation uses another VPN endpoint'
    openssl req -in "$stage/owner.csr" -pubkey -noout > "$stage/requested.pub"
    openssl x509 -in "$data/pki/owner.pem" -pubkey -noout > "$stage/installed.pub"
    cmp -s "$stage/requested.pub" "$stage/installed.pub" || die 'Use the original local profile directory to keep the existing owner identity'
else
    say 'Creating the server identity and owner profile'
    staging=$(mktemp -d "$state/.initialize.XXXXXXXX")
    mkdir "$staging/server" "$staging/pki"
    new_ca "$staging/pki/server-ca" '/CN=AdaptiveVPN server CA'
    new_ca "$staging/pki/client-ca" '/CN=AdaptiveVPN client CA'
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$staging/server/server.key"
    openssl req -new -key "$staging/server/server.key" -subj "/CN=$host" -out "$stage/server.csr"
    case "$host" in *[!0-9.]*) san="DNS:$host" ;; *) san="IP:$host" ;; esac
    printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\n' "$san" > "$stage/server.ext"
    openssl x509 -req -in "$stage/server.csr" -CA "$staging/pki/server-ca.pem" -CAkey "$staging/pki/server-ca.key" \
        -CAcreateserial -days 365 -extfile "$stage/server.ext" -out "$staging/server/server.pem"
    printf '%s\n' 'extendedKeyUsage=clientAuth' > "$stage/owner.ext"
    openssl x509 -req -in "$stage/owner.csr" -CA "$staging/pki/client-ca.pem" -CAkey "$staging/pki/client-ca.key" \
        -CAcreateserial -days 365 -extfile "$stage/owner.ext" -out "$staging/pki/owner.pem"
    install -m 0644 "$staging/pki/client-ca.pem" "$staging/server/client-ca.pem"
    openssl x509 -in "$staging/pki/owner.pem" -outform DER -out "$stage/owner.der"
    fingerprint=$(openssl dgst -sha256 -r "$stage/owner.der" | cut -d ' ' -f 1)
    printf '%s\n' "$endpoint" > "$staging/endpoint"
    cat > "$staging/server/config.json" <<EOF
{
  "schema_version": 1,
  "endpoint": "$endpoint",
  "listen": "0.0.0.0:8443",
  "server_cert_file": "server.pem",
  "server_key_file": "server.key",
  "client_ca_file": "client-ca.pem",
  "devices": [{"certificate_sha256": "$fingerprint", "ipv4": "10.73.0.2"}]
}
EOF
    mv -- "$staging" "$data"
    staging=
fi

if [ ! -f "$state/compose.yaml" ]; then
    existing=$(docker ps -a --filter label=com.docker.compose.project=adaptivevpn --format '{{.ID}}')
    [ -z "$existing" ] || die 'The adaptivevpn Compose project exists outside this installation'
fi
printf 'AVP_IMAGE=%s\nAVP_PORT=%s\n' "$image" "$port" > "$stage/avp.env"
candidate() {
    docker compose --project-directory "$state" --env-file "$stage/avp.env" -f "$stage/compose.yaml" "$@"
}
installed() {
    docker compose --project-directory "$state" --env-file "$state/.env" -f "$state/compose.yaml" "$@"
}
say "Downloading $image and starting Compose on UDP $port"
candidate pull --policy missing
if [ -f "$state/compose.yaml" ] && [ -f "$state/.env" ]; then
    cp -- "$state/compose.yaml" "$stage/compose.previous"
    cp -- "$state/.env" "$stage/env.previous"
fi
install -m 0600 "$stage/compose.yaml" "$state/.compose.next"
install -m 0600 "$stage/avp.env" "$state/.env.next"
mv -- "$state/.compose.next" "$state/compose.yaml"
mv -- "$state/.env.next" "$state/.env"
if ! installed up -d --pull never --wait --wait-timeout 40; then
    if [ -f "$stage/compose.previous" ]; then
        say 'Restoring the previous Compose deployment'
        install -m 0600 "$stage/compose.previous" "$state/.compose.next"
        install -m 0600 "$stage/env.previous" "$state/.env.next"
        mv -- "$state/.compose.next" "$state/compose.yaml"
        mv -- "$state/.env.next" "$state/.env"
        installed up -d --pull never
    else
        candidate down
    fi
    die 'The server container failed to start'
fi

printf '\nAVP-RESULT-v1 %s %s\n' \
    "$(base64 -w 0 "$data/pki/server-ca.pem")" "$(base64 -w 0 "$data/pki/owner.pem")"
