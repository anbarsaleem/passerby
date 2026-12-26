//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package cli

import "golang.org/x/sys/unix"

func flushInput(fd uintptr) error {
	const read = 1 // FREAD: only the input.
	return unix.IoctlSetPointerInt(int(fd), unix.TIOCFLUSH, read)
}
