//go:build !windows

package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

func TestModes(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	dir, _ := saved(t, "home")
	for path, want := range map[string]os.FileMode{
		dir:                                 0o700,
		filepath.Join(dir, settingsFile):    0o600,
		filepath.Join(dir, credentialsFile): 0o600,
		filepath.Join(dir, lockName):        0o600,
	} {
		info, err := os.Stat(path)
		must(t, err)
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %o", path, info.Mode().Perm())
		}
	}
}

func TestLooseAccessIsRefused(t *testing.T) {
	for _, tt := range []struct {
		file    string
		mode    os.FileMode
		opens   bool
		message string
	}{
		{credentialsFile, 0o640, true, "chmod go-rwx"},
		{credentialsFile, 0o604, true, "chmod go-rwx"},
		{"", 0o750, true, "chmod go-rwx"},
		{"", 0o770, false, "chmod go-w"},
		{settingsFile, 0o644, true, ""},
		{settingsFile, 0o620, false, "chmod go-w"},
	} {
		dir, s := saved(t, "home")
		must(t, os.Chmod(filepath.Join(dir, tt.file), tt.mode))
		_, err := Open(envFor(dir))
		if (err == nil) != tt.opens {
			t.Errorf("%q %o: Open = %v", tt.file, tt.mode, err)
		}
		if err == nil {
			_, _, err = s.Load("home")
		}
		if tt.message == "" {
			must(t, err)
			must(t, s.SetDefault("home"))
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tt.message) {
			t.Errorf("%q %o: err = %v", tt.file, tt.mode, err)
		}
		if err := s.Save(testServer("two"), testCredential()); err == nil {
			t.Errorf("%q %o: Save must refuse too", tt.file, tt.mode)
		}
	}
}

func TestCheckModeOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	must(t, os.WriteFile(path, nil, 0o600))
	info, err := os.Stat(path)
	must(t, err)
	for _, tt := range []struct {
		owner, self int
		rule        accessRule
		ok          bool
	}{
		{1000, 1000, ownerOnly, true},
		{1001, 1000, ownerOnly, false},
		{0, 1000, ownerOnly, false},
		{1000, 0, ownerOnly, false},
		{0, 1000, ownerWrites, true},
		{1001, 1000, ownerWrites, false},
	} {
		if err := checkMode(info, tt.owner, tt.self, path, tt.rule); (err == nil) != tt.ok {
			t.Errorf("%+v: err = %v", tt, err)
		}
	}
}

func TestSymlinksAreRefused(t *testing.T) {
	for _, file := range []string{settingsFile, credentialsFile} {
		dir, s := saved(t, "home")
		path := filepath.Join(dir, file)
		// Inside the folder, where os.Root alone would follow it.
		must(t, os.Rename(path, path+".real"))
		must(t, os.Symlink(file+".real", path))
		var err error
		if file == settingsFile {
			_, err = Open(envFor(dir))
		} else {
			_, _, err = s.Load("home")
		}
		for _, err := range []error{err, s.Save(testServer("two"), testCredential())} {
			if err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Errorf("%s: err = %v", file, err)
			}
		}
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s was replaced", file)
		}
	}
}

func TestReadCredentialFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	for _, tt := range []struct {
		content string
		mode    os.FileMode
		ok      bool
	}{
		{token, 0o600, true},
		{token + "\n", 0o400, true},
		{token + "\r\n", 0o600, true},
		{token + "\n\n", 0o600, false},
		{" " + token, 0o600, false},
		{"\n", 0o600, false},
		{strings.Repeat("a", maxToken) + "\r\n", 0o600, true},
		{strings.Repeat("a", maxToken+1), 0o600, false},
		{strings.Repeat(token, 1000), 0o600, false},
		{token, 0o640, false},
		{token, 0o444, false},
	} {
		_ = os.Remove(path)
		must(t, os.WriteFile(path, []byte(tt.content), 0o600))
		must(t, os.Chmod(path, tt.mode))
		c, err := ReadCredentialFile(path, core.CredentialAPIKey)
		if (err == nil) != tt.ok {
			t.Errorf("%.40q %o: err = %v", tt.content, tt.mode, err)
			continue
		}
		if err != nil {
			assertNoToken(t, "error", err.Error())
		} else if c.Kind != core.CredentialAPIKey || c.Token.Reveal() != strings.TrimRight(tt.content, "\r\n") {
			t.Errorf("%.40q: wrong credential", tt.content)
		}
	}

	must(t, os.WriteFile(filepath.Join(dir, "real"), []byte(token), 0o600))
	link := filepath.Join(dir, "link")
	must(t, os.Symlink("real", link))
	if _, err := ReadCredentialFile(link, core.CredentialAPIKey); err != nil {
		t.Errorf("a symlink to a good file: %v", err)
	}
	pipe := filepath.Join(dir, "pipe")
	must(t, syscall.Mkfifo(pipe, 0o600))
	for _, path := range []string{pipe, dir, filepath.Join(dir, "missing")} {
		if _, err := ReadCredentialFile(path, core.CredentialAPIKey); err == nil {
			t.Errorf("%s was accepted", path)
		}
	}
	if _, err := ReadCredentialFile(link, "other"); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

func TestReadPasswordFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hunter2")
	for _, tt := range []struct {
		content string
		mode    os.FileMode
		want    string
	}{
		{"correct horse, größer", 0o600, "correct horse, größer"},
		{" spaces count \n", 0o400, " spaces count "},
		{"windows\r\n", 0o600, "windows"},
		{"", 0o600, ""},
		{"\n", 0o600, ""},
		{"two\nlines", 0o600, ""},
		{"tab\tbed", 0o600, ""},
		{"\xff\xfe", 0o600, ""},
		{strings.Repeat("a", maxToken+3), 0o600, ""},
		{"open to others", 0o644, ""},
	} {
		_ = os.Remove(path)
		must(t, os.WriteFile(path, []byte(tt.content), 0o600))
		must(t, os.Chmod(path, tt.mode))
		password, err := ReadPasswordFile(path)
		if (err == nil) != (tt.want != "") || password.Reveal() != tt.want {
			t.Errorf("%.40q %o: %v", tt.content, tt.mode, err)
		}
		if err != nil && (strings.Contains(err.Error(), "hunter2") || tt.content != "" && strings.Contains(err.Error(), tt.content)) {
			t.Errorf("the error shows too much: %v", err)
		}
	}
	if _, err := ReadPasswordFile(path + "-missing"); !errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("missing file: %v", err)
	}
}

func TestCheckWritable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	s, err := Open(envFor(dir))
	must(t, err)
	must(t, s.CheckWritable())
	if len(s.Servers()) != 0 {
		t.Error("it saved something")
	}
	must(t, os.Remove(filepath.Join(dir, lockName)))
	must(t, os.Chmod(dir, 0o500))
	if os.Geteuid() != 0 && s.CheckWritable() == nil {
		t.Error("a read-only folder counts as writable")
	}
	must(t, os.Chmod(dir, 0o700))
}

func TestCredentialFileErrorsHideThePath(t *testing.T) {
	dir := t.TempDir()
	loose := filepath.Join(dir, "loose-hunter2")
	must(t, os.WriteFile(loose, []byte(token), 0o600))
	must(t, os.Chmod(loose, 0o644))
	big := filepath.Join(dir, "big-hunter2")
	must(t, os.WriteFile(big, make([]byte, 2*maxToken), 0o600))
	folder := filepath.Join(dir, "folder-hunter2")
	must(t, os.Mkdir(folder, 0o700))
	for _, path := range []string{token, loose, big, folder, token + "\x00"} {
		_, err := ReadCredentialFile(path, core.CredentialAPIKey)
		if err == nil {
			t.Fatalf("%q was accepted", path)
		}
		assertNoToken(t, "error", err.Error())
	}
	if _, err := ReadCredentialFile(token, core.CredentialAPIKey); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cause is lost: %v", err)
	}
}

func TestPipesDoNotBlock(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	must(t, syscall.Mkfifo(pipe, 0o600))
	dir, _ := saved(t, "home")
	must(t, os.Remove(filepath.Join(dir, settingsFile)))
	must(t, syscall.Mkfifo(filepath.Join(dir, settingsFile), 0o600))
	for what, open := range map[string]func() error{
		"folder":          func() error { _, err := Open(envFor(pipe)); return err },
		"settings":        func() error { _, err := Open(envFor(dir)); return err },
		"credential file": func() error { _, err := ReadCredentialFile(pipe, core.CredentialAPIKey); return err },
	} {
		done := make(chan error, 1)
		go func() { done <- open() }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: a pipe was accepted", what)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: opening a pipe blocks", what)
		}
	}
}
