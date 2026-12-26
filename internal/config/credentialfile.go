package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// fileLabel stands in for the path in errors, because someone may pass the
// token itself by mistake.
const fileLabel = "the credential file"

// ErrInvalidToken means that a credential file can be read but holds no token.
var ErrInvalidToken = errors.New("its content is not valid")

// ReadCredentialFile reads a token from a file, such as a secret mounted into a
// container. Symlinks are followed, since container platforms use them, and the
// file they lead to is checked. Errors do not contain the path.
func ReadCredentialFile(path string, kind core.CredentialKind) (core.Credential, error) {
	token, err := readToken(path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = fmt.Errorf("cannot read %s: %w", fileLabel, pathErr.Err)
		}
		return core.Credential{}, err
	}
	credential := core.Credential{Kind: kind, Token: token}
	if err := checkCredential(credential); err != nil {
		return core.Credential{}, fmt.Errorf("%s: %w: %w", fileLabel, ErrInvalidToken, err)
	}
	return credential, nil
}

func readToken(path string) (core.Secret, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0) //nolint:gosec // G304: the admin chooses the file.
	if err != nil {
		return core.Secret{}, err
	}
	defer closeQuietly(f)
	info, err := f.Stat()
	if err != nil {
		return core.Secret{}, err
	}
	if !info.Mode().IsRegular() {
		return core.Secret{}, fmt.Errorf("%s is not a regular file", fileLabel)
	}
	if err := checkSecretAccess(f, info); err != nil {
		return core.Secret{}, err
	}
	data, err := readLimited(f, fileLabel, maxToken+2)
	if errors.Is(err, errTooLarge) {
		return core.Secret{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	if err != nil {
		return core.Secret{}, err
	}
	return core.NewSecret(strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")), nil
}

// checkSecretAccess also accepts a file that others can read if it is root's and
// on a read-only mount, which is how container platforms provide secrets.
func checkSecretAccess(f *os.File, info os.FileInfo) error {
	if ownedByRoot(info) && onReadOnlyMount(f) {
		return checkAccess(info, fileLabel, ownerWrites)
	}
	return checkAccess(info, fileLabel, ownerOnly)
}
