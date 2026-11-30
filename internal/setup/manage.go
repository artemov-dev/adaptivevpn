package setup

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"adaptivevpn/deployments"
)

var releaseVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// Manage operates on the Compose project installed by Run, using the same
// remote lock so it cannot change the service during setup.
func Manage(ctx context.Context, opts SSHOptions, action, version string, input io.Reader, output, progress io.Writer) error {
	if err := opts.validate(); err != nil {
		return err
	}
	arguments := action
	switch action {
	case "status", "logs", "start", "stop", "restart":
	case "update":
		version = strings.TrimPrefix(version, "v")
		if !releaseVersionPattern.MatchString(version) {
			return fmt.Errorf("specify -version with a release version such as 0.1.1")
		}
		arguments += " " + version
	default:
		return fmt.Errorf("unknown server command %q", action)
	}
	quoted := "'" + strings.ReplaceAll(deployments.Manage, "'", "'\"'\"'") + "'"
	remote := `if [ "$(id -u)" -eq 0 ]; then set --; else set -- ` + opts.sudo() + `; fi
exec "$@" sh -c ` + quoted + " avp-admin " + arguments
	cmd := opts.remoteCommand(ctx, remote)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, progress
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("SSH %s failed: %w", action, err)
	}
	return nil
}
