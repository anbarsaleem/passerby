package config

import (
	"os"
	"testing"
)

// Uses whatever read-only kernel mount the machine has, since mounting needs root.
func TestSecretOnReadOnlyMount(t *testing.T) {
	for _, path := range []string{"/sys/kernel/notes", "/sys/kernel/mm/transparent_hugepage/enabled", "/proc/sys/kernel/ostype"} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		defer closeQuietly(f)
		info, err := f.Stat()
		must(t, err)
		if !ownedByRoot(info) || !onReadOnlyMount(f) || info.Mode().Perm()&0o022 != 0 {
			continue
		}
		if err := checkSecretAccess(f, info, path); err != nil {
			t.Error(err)
		}
		return
	}
	t.Skip("no read-only mount to test with")
}

func TestWritableMountIsNotReadOnly(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "")
	must(t, err)
	defer closeQuietly(f)
	if onReadOnlyMount(f) {
		t.Error("a file that was just written is not on a read-only mount")
	}
}
