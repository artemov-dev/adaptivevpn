#!/bin/sh
set -eu
umask 077

state=/var/lib/adaptivevpn
die() { printf 'AdaptiveVPN: %s\n' "$*" >&2; exit 1; }
missing() { die 'AdaptiveVPN is not installed on this VPS. Run avp-admin setup first.'; }
already_removed() { printf 'AdaptiveVPN is already removed.\n'; exit 0; }

if [ "$1" = uninstall ]; then
    [ ! -L "$state" ] || die 'The state directory must not be a symbolic link'
    [ -e "$state" ] || already_removed
fi
[ -f "$state/.lock" ] || missing
exec 9<"$state/.lock"
flock -x 9
if [ "$1" = uninstall ] && [ ! -e "$state/compose.yaml" ] && [ ! -e "$state/.env" ] && [ ! -e "$state/data" ]; then
    already_removed
fi
[ -f "$state/compose.yaml" ] && [ -f "$state/.env" ] || missing
unset DOCKER_HOST DOCKER_CONTEXT COMPOSE_FILE COMPOSE_PROJECT_NAME COMPOSE_PROFILES COMPOSE_ENV_FILES AVP_IMAGE AVP_PORT

compose_with() {
    env_file=$1
    shift
    docker compose --project-directory "$state" --env-file "$env_file" -f "$state/compose.yaml" "$@" 9>&-
}
compose() { compose_with "$state/.env" "$@"; }
start() {
    config=$1
    shift
    compose_with "$config" up -d --no-deps --pull never --wait --wait-timeout 40 "$@" avp-server
}

image_version() {
    version=$(docker image inspect --format '{{with index .Config.Labels "org.opencontainers.image.version"}}{{.}}{{end}}' "$1" 9>&-)
    if [ -z "$version" ]; then
        case "$2" in
            ghcr.io/artemov-dev/avp-server@sha256:0b0f8c3cb22c5ec9611ecd8a73fa89fa6e53a4f36c2f8810e334aec41ef78bbc|\
            ghcr.io/artemov-dev/avp-server@sha256:e2eb51f199e398e1db317b3a4da33cc3e707777292e058916935b049fd5371ae|\
            ghcr.io/artemov-dev/avp-server@sha256:897e6bbeef5159f05451dc85e2bc5b263cfbaae27fe1a9b318fab989aa7406ea) version=0.1.0 ;;
            ghcr.io/artemov-dev/avp-server@sha256:24be834abb4a4f7629067711177373686316328a41402ac43183a5fb4ad8b5ad|\
            ghcr.io/artemov-dev/avp-server@sha256:734b8495df0c8dc5d020200959306608516f9512a6671ddbf2cc67e5e2dd4ba4|\
            ghcr.io/artemov-dev/avp-server@sha256:67b919a668ec3d8910ab3528f461552a106cef20018a4183c76c7869eab3d7ea) version=0.1.1 ;;
            *@*) ;;
            *:[0-9]*.[0-9]*.[0-9]*) version=${2##*:} ;;
        esac
    fi
    printf '%s\n' "$version"
}

status() {
    container=$(compose ps --all -q avp-server)
    if [ -n "$container" ]; then
        image_id=$(docker container inspect --format '{{.Image}}' "$container" 9>&-)
        image_ref=$(docker container inspect --format '{{.Config.Image}}' "$container" 9>&-)
        installed=$(image_version "$image_id" "$image_ref")
        printf 'AdaptiveVPN server version: %s\n' "${installed:-unknown}"
    else
        printf '%s\n' 'AdaptiveVPN server version: unknown (container absent)'
    fi
    compose ps --all avp-server
}

write_image() {
    printf 'AVP_IMAGE=%s\n' "$1"
    sed '/^AVP_IMAGE=/d' "$state/.env"
}

clean_update() {
    result=$?
    trap - EXIT
    if [ -f "$candidate" ] && [ "$switching" = yes ]; then
        printf '%s\n' 'AdaptiveVPN: restoring the previous server image' >&2
        if [ -n "$running" ]; then
            if ! start "$state/.env"; then
                printf '%s\n' 'AdaptiveVPN: the previous server failed to restart' >&2
                result=1
            fi
        else
            if ! compose up --no-start --no-deps --pull never avp-server; then
                printf '%s\n' 'AdaptiveVPN: the previous server container could not be restored' >&2
                result=1
            fi
        fi
    fi
    rm -f -- "$candidate"
    exit "$result"
}

update() {
    requested=$1
    original=$(sed -n 's/^AVP_IMAGE=//p' "$state/.env")
    repository=${original%%@*}
    case "${repository##*/}" in *:*) repository=${repository%:*} ;; esac
    case "$repository" in ''|-*|*[!A-Za-z0-9._/:\-]*) die 'The installed image repository is invalid' ;; esac

    tag="$repository:$requested"
    running=$(compose ps --status running -q avp-server)
    candidate=$(mktemp "$state/.update.XXXXXXXX")
    switching=no
    trap clean_update EXIT
    trap 'exit 1' HUP INT TERM
    if [ "$original" = "$tag" ]; then
        # Pulling the same mutable tag would otherwise invalidate rollback.
        container=$(compose ps --all -q avp-server)
        previous_image=$original
        if [ -n "$container" ]; then
            previous_image=$(docker container inspect --format '{{.Image}}' "$container" 9>&-)
        fi
        references=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$previous_image" 9>&-)
        previous=$(printf '%s\n' "$references" | while IFS= read -r ref; do
            case "$ref" in "$repository"@sha256:*) printf '%s\n' "$ref"; break ;; esac
        done)
        [ -n "$previous" ] || die 'The installed image has no repository digest for rollback'
        write_image "$previous" > "$candidate"
        mv -- "$candidate" "$state/.env"
    fi

    printf 'AdaptiveVPN: downloading %s\n' "$tag" >&2
    if ! pulled=$(docker image pull "$tag" 9>&-); then
        die "Could not pull $tag"
    fi
    digest=$(printf '%s\n' "$pulled" | sed -n 's/^Digest: //p')
    printf '%s\n' "$digest" | grep -Eq '^sha256:[0-9a-f]{64}$' || die 'Docker did not return a valid image digest'
    pinned="$repository@$digest"
    actual=$(image_version "$pinned" "$pinned")
    [ -z "$actual" ] || [ "$actual" = "$requested" ] || die "The downloaded image reports version $actual"

    write_image "$pinned" > "$candidate"
    switching=yes
    start "$candidate" || die "Version $requested did not become healthy"
    mv -- "$candidate" "$state/.env"
    printf 'AdaptiveVPN updated to %s (%s)\n' "$requested" "$digest"
}

policy_command() {
    network=none
    [ "$1" != refresh-ru ] || network=bridge
    policy_dir="$state/data/server/policy"
    [ -d "$state/data/server" ] && [ ! -L "$state/data/server" ] && [ ! -L "$policy_dir" ] ||
        die 'Invalid server policy directory'
    install -d -m 0700 "$policy_dir"
    container=$(compose ps --all -q avp-server)
    if [ -n "$container" ]; then
        image=$(docker container inspect --format '{{.Image}}' "$container" 9>&-)
    else
        image=$(sed -n 's/^AVP_IMAGE=//p' "$state/.env")
    fi
    case "$image" in ''|-*|*[!A-Za-z0-9._/:@-]*) die 'The installed image reference is invalid' ;; esac
    docker run --rm --pull=never --read-only --cap-drop=ALL --security-opt=no-new-privileges \
        --network "$network" --mount "type=bind,source=$policy_dir,target=/policy" \
        "$image" policy -dir /policy "$@" 9>&-
}

check_refresh_file() {
    target=$1
    if [ -e "$target" ] || [ -L "$target" ]; then
        [ -f "$target" ] && [ ! -L "$target" ] && grep -qx '# Managed by avp-admin policy' "$target" ||
            die "Refresh file already exists: $target"
    fi
}

install_refresh_file() {
    target=$1
    mode=$2
    check_refresh_file "$target"
    temporary=$(mktemp "$target.XXXXXXXX")
    if ! { cat > "$temporary" && chmod "$mode" "$temporary" && mv -- "$temporary" "$target"; }; then
        rm -f -- "$temporary"
        die "Could not install $target"
    fi
}

enable_policy_refresh() {
    [ -d /run/systemd/system ] || die 'Automatic policy refresh requires systemd'
    printf '%s\n%s\n' '# Managed by avp-admin policy' "$1" |
        install_refresh_file "$state/policy-refresh.sh" 0700
    install_refresh_file /etc/systemd/system/adaptivevpn-policy-refresh.service 0644 <<'EOF'
# Managed by avp-admin policy
[Unit]
Description=Refresh the AdaptiveVPN RU prefix list
Wants=network-online.target
After=network-online.target docker.service
Requires=docker.service

[Service]
Type=oneshot
ExecStart=/bin/sh /var/lib/adaptivevpn/policy-refresh.sh policy refresh-ru
EOF
    install_refresh_file /etc/systemd/system/adaptivevpn-policy-refresh.timer 0644 <<'EOF'
# Managed by avp-admin policy
[Unit]
Description=Refresh the AdaptiveVPN RU prefix list daily

[Timer]
OnCalendar=daily
RandomizedDelaySec=1h
Persistent=true

[Install]
WantedBy=timers.target
EOF
    systemctl daemon-reload 9>&-
    systemctl enable --now adaptivevpn-policy-refresh.timer 9>&-
}

policy_refresh_status() {
    if [ ! -d /run/systemd/system ]; then
        printf 'unavailable\n'
    elif [ ! -f /etc/systemd/system/adaptivevpn-policy-refresh.timer ]; then
        printf 'disabled\n'
    elif systemctl is-active --quiet adaptivevpn-policy-refresh.timer 9>&-; then
        printf 'enabled\n'
    else
        printf 'disabled\n'
    fi
}

uninstall() {
    services=$(compose --project-name adaptivevpn config --services)
    [ "$services" = avp-server ] || die 'Expected a Compose project with only the avp-server service'
    timer=/etc/systemd/system/adaptivevpn-policy-refresh.timer
    service=/etc/systemd/system/adaptivevpn-policy-refresh.service
    check_refresh_file "$timer"
    check_refresh_file "$service"

    backup=$(mktemp -d /var/lib/adaptivevpn-backup.XXXXXXXX)
    mkdir -- "$backup/adaptivevpn" "$backup/systemd"
    install -m 0600 /dev/null "$backup/adaptivevpn/.lock"
    printf 'AdaptiveVPN backup directory: %s\n' "$backup"

    # Keep the live lock in place so pending management and setup calls still serialize.
    set --
    for path in "$state"/* "$state"/.[!.]* "$state"/..?*; do
        [ "$path" != "$state/.lock" ] || continue
        if [ -e "$path" ] || [ -L "$path" ]; then
            set -- "$@" "$path"
        fi
    done
    compose --project-name adaptivevpn down --rmi all

    if [ -f "$timer" ]; then
        systemctl disable --now adaptivevpn-policy-refresh.timer 9>&-
    fi
    if [ -f "$service" ]; then
        systemctl stop adaptivevpn-policy-refresh.service 9>&-
    fi
    for unit in "$timer" "$service"; do
        if [ -f "$unit" ]; then
            mv -- "$unit" "$backup/systemd/"
        fi
    done
    if [ -d /run/systemd/system ]; then
        systemctl daemon-reload 9>&-
    fi

    if ! mv -t "$backup/adaptivevpn" -- "$@"; then
        for path in "$backup/adaptivevpn"/* "$backup/adaptivevpn"/.[!.]* "$backup/adaptivevpn"/..?*; do
            [ "$path" != "$backup/adaptivevpn/.lock" ] || continue
            if [ -e "$path" ] || [ -L "$path" ]; then
                mv -- "$path" "$state/" || die "Could not restore files. Check $backup and $state"
            fi
        done
        die "Could not move server data. Check $backup and $state"
    fi
    printf 'AdaptiveVPN removed. Server data: %s/adaptivevpn\n' "$backup"
}

case "$1" in
    status) status ;;
    logs) compose logs --tail 80 --no-color avp-server ;;
    start) start "$state/.env" ;;
    stop) compose stop avp-server ;;
    restart) compose restart avp-server; start "$state/.env" --no-recreate ;;
    update) update "$2" ;;
    uninstall) uninstall ;;
    invite-enable)
        command -v python3 >/dev/null 2>&1 || die 'Install Python 3 on the VPS to use invite enable'
        python3 -c "$2" "$state" "$3" "$4" ;;
    invite) compose exec -T avp-server avp-server invite -name "$2" -ttl "$3" ;;
    device) shift; compose exec -T avp-server avp-server device "$@" ;;
    policy)
        shift
        case "$1" in
            show|list-apps|refresh-ru|add-app|remove-app) policy_command "$@" ;;
            refresh-status) policy_refresh_status ;;
            enable-refresh) enable_policy_refresh "$2" ;;
            disable-refresh) systemctl disable --now adaptivevpn-policy-refresh.timer 9>&- ;;
            *) die 'Unknown policy command' ;;
        esac ;;
    *) die 'Unknown server command' ;;
esac
