package config

import (
	"errors"
	"os"
	"syscall"
)

// Windows has no named pipes in ordinary folders.
const openNonblock = 0

func openRoot(dir string) (*os.Root, error) { return os.OpenRoot(dir) }

// checkAccess does nothing: Windows has no mode bits, and the access list of
// the user's AppData folder already keeps other users out.
func checkAccess(os.FileInfo, string, accessRule) error { return nil }

const errSharingViolation syscall.Errno = 32

// tryLock opens the lock file without sharing, so a second open fails.
func tryLock(root *os.Root) (unlock func(), busy bool, err error) {
	path, err := syscall.UTF16PtrFromString(pathOf(root, lockName))
	if err != nil {
		return nil, false, err
	}
	h, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, errSharingViolation) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return func() { _ = syscall.CloseHandle(h) }, false, nil
}

// syncDir does nothing: Windows cannot sync a folder.
func syncDir(*os.Root) error { return nil }
