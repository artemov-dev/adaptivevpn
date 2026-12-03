package enrollment

import "golang.org/x/sys/unix"

func moveClientFile(source, target string) error {
	// Android app processes can rename their private files, but cannot create hard links.
	return unix.Renameat2(unix.AT_FDCWD, source, unix.AT_FDCWD, target, unix.RENAME_NOREPLACE)
}
