package setup

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Manage operates on the Compose project installed by Run, using the same
// remote lock so it cannot change the service during setup.
func Manage(ctx context.Context, opts SSHOptions, action string, input io.Reader, output, progress io.Writer) error {
	if err := opts.validate(); err != nil {
		return err
	}
	var command string
	switch action {
	case "status":
		command = "compose ps --all avp-server"
	case "logs":
		command = "compose logs --tail 80 --no-color avp-server"
	case "start":
		command = "start"
	case "stop":
		command = "compose stop avp-server"
	case "restart":
		command = "compose restart avp-server\nstart --no-recreate"
	default:
		return fmt.Errorf("unknown server command %q", action)
	}
	script := `set -eu
state=/var/lib/adaptivevpn
missing() {
    printf '%s\n' 'AdaptiveVPN is not installed on this VPS. Run avp-admin setup first.' >&2
    exit 1
}
[ -f "$state/.lock" ] || missing
exec 9<"$state/.lock"
flock -x 9
[ -f "$state/compose.yaml" ] && [ -f "$state/.env" ] || missing
unset DOCKER_HOST DOCKER_CONTEXT COMPOSE_FILE COMPOSE_PROJECT_NAME COMPOSE_PROFILES COMPOSE_ENV_FILES AVP_IMAGE AVP_PORT
compose() {
    docker compose --project-directory "$state" --env-file "$state/.env" -f "$state/compose.yaml" "$@" 9>&-
}
start() {
    compose up -d --no-deps --pull never --wait --wait-timeout 40 "$@" avp-server
}
` + command
	quoted := "'" + strings.ReplaceAll(script, "'", "'\"'\"'") + "'"
	remote := `if [ "$(id -u)" -eq 0 ]; then set --; else set -- ` + opts.sudo() + `; fi
exec "$@" sh -c ` + quoted
	cmd := opts.remoteCommand(ctx, remote)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, progress
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("SSH %s failed: %w", action, err)
	}
	return nil
}
