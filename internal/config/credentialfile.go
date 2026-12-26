package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// ReadCredentialFile reads a token from a file, such as a secret mounted into a
// container. Symlinks are followed, since container platforms use them, and the
// file they lead to is checked.
func ReadCredentialFile(path string, kind core.CredentialKind) (core.Credential, error) {
	// Opening a pipe would wait forever, so look first.
	if info, err := os.Stat(path); err != nil {
		return core.Credential{}, err
	} else if !info.Mode().IsRegular() {
		return core.Credential{}, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path) //nolint:gosec // G304: the admin chooses the file.
	if err != nil {
		return core.Credential{}, err
	}
	defer closeQuietly(f)
	info, err := f.Stat()
	if err != nil {
		return core.Credential{}, err
	}
	if !info.Mode().IsRegular() {
		return core.Credential{}, fmt.Errorf("%s is not a regular file", path)
	}
	if err := checkSecretAccess(f, info, path); err != nil {
		return core.Credential{}, err
	}
	data, err := readLimited(f, path, maxToken+2)
	if err != nil {
		return core.Credential{}, err
	}
	token := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	credential := core.Credential{Kind: kind, Token: core.NewSecret(token)}
	if err := checkCredential(credential); err != nil {
		return core.Credential{}, fmt.Errorf("%s: %w", path, err)
	}
	return credential, nil
}

// checkSecretAccess also accepts a file that others can read if it is root's and
// on a read-only mount, which is how container platforms provide secrets.
func checkSecretAccess(f *os.File, info os.FileInfo, path string) error {
	if ownedByRoot(info) && onReadOnlyMount(f) {
		return checkAccess(info, path, ownerWrites)
	}
	return checkAccess(info, path, ownerOnly)
}
