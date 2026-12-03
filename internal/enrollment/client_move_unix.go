//go:build !linux && !windows

package enrollment

import "os"

func moveClientFile(source, target string) error {
	return os.Link(source, target)
}
