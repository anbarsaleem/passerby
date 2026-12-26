package config

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const (
	maxFile  = 1 << 20
	lockName = ".lock"
)

// accessRule says what others may do with a file or folder.
type accessRule int

const (
	// ownerWrites lets others read. The owner may also be root.
	ownerWrites accessRule = iota
	// ownerOnly lets others do nothing.
	ownerOnly
)

// openDir opens the settings folder and checks who can access it.
func openDir(dir string, rule accessRule) (*os.Root, error) {
	root, err := openRoot(dir)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err == nil {
		err = checkAccess(info, dir, rule)
	}
	if err != nil {
		closeQuietly(root)
		return nil, err
	}
	return root, nil
}

// readFile reads a regular file, never through a symlink, and checks the access
// rule on the file it opened.
func readFile(root *os.Root, name string, rule accessRule) ([]byte, error) {
	f, info, err := openRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(f)
	path := pathOf(root, name)
	if err := checkAccess(info, path, rule); err != nil {
		return nil, err
	}
	return readLimited(f, path, maxFile)
}

func openRegular(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	// Another process may replace the file between the two calls, so try again.
	for range 100 {
		before, err := root.Lstat(name)
		if err != nil {
			return nil, nil, err
		}
		if !before.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("%s is a symlink or not a regular file: replace it with a regular file", pathOf(root, name))
		}
		f, err := root.OpenFile(name, os.O_RDONLY|openNonblock, 0)
		if err != nil {
			return nil, nil, err
		}
		info, err := f.Stat()
		if err == nil && os.SameFile(before, info) {
			return f, info, nil
		}
		closeQuietly(f)
		if err != nil {
			return nil, nil, err
		}
	}
	return nil, nil, fmt.Errorf("%s keeps changing, try again", pathOf(root, name))
}

var errTooLarge = errors.New("is too large")

func readLimited(r io.Reader, path string, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s %w", path, errTooLarge)
	}
	return data, nil
}

// replaceFile swaps in new content so that a crash leaves the old or the new
// file. Call it with the lock held.
func replaceFile(root *os.Root, name string, data []byte) (err error) {
	temp := tempPrefix(name) + rand.Text() + tempSuffix
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = root.Remove(temp)
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = root.Rename(temp, name); err != nil {
		return err
	}
	return syncDir(root)
}

const tempSuffix = ".tmp"

func tempPrefix(name string) string { return "." + name + "." }

// removeStaleTemps deletes what a crashed save left behind, which may include
// tokens. With the lock held, no live save owns such a file.
func removeStaleTemps(root *os.Root) {
	dir, err := root.Open(".")
	if err != nil {
		return
	}
	defer closeQuietly(dir)
	names, _ := dir.Readdirnames(-1)
	for _, name := range names {
		if strings.HasSuffix(name, tempSuffix) &&
			(strings.HasPrefix(name, tempPrefix(settingsFile)) || strings.HasPrefix(name, tempPrefix(credentialsFile))) {
			_ = root.Remove(name)
		}
	}
}

// acquireLock waits for the lock between processes. The operating system frees
// it when its holder exits, so the lock file is never deleted.
func acquireLock(root *os.Root, wait time.Duration) (unlock func(), err error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, busy, err := tryLock(root)
		if err != nil {
			return nil, fmt.Errorf("lock the settings folder: %w", err)
		}
		if !busy {
			return unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("another jellyttl process is saving settings, try again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func closeQuietly(c io.Closer) { _ = c.Close() }
