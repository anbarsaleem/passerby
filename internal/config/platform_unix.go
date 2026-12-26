//go:build !windows

package config

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func checkAccess(info os.FileInfo, path string, rule accessRule) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot tell who owns %s", path)
	}
	return checkMode(info, int(stat.Uid), os.Geteuid(), path, rule)
}

func checkMode(info os.FileInfo, owner, self int, path string, rule accessRule) error {
	if owner != self && (rule == ownerOnly || owner != 0) {
		return fmt.Errorf("%s belongs to another user (ID %d): run jellyttl as that user, or change the owner to user ID %d", path, owner, self)
	}
	forbidden, fix, problem := os.FileMode(0o022), "go-w", "changed"
	if rule == ownerOnly {
		forbidden, fix, problem = 0o077, "go-rwx", "accessed"
	}
	if info.Mode().Perm()&forbidden != 0 {
		return fmt.Errorf("%s can be %s by other users: run chmod %s %q", path, problem, fix, path)
	}
	return nil
}

func tryLock(root *os.Root) (unlock func(), busy bool, err error) {
	f, err := root.OpenFile(lockName, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		closeQuietly(f)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() { closeQuietly(f) }, false, nil
}

// syncDir makes a rename survive a power cut.
func syncDir(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer closeQuietly(dir)
	// Some network and container file systems cannot sync a folder.
	if err := dir.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}
