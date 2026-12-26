//go:build unix

package main

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

func TestMain(m *testing.M) {
	if os.Getenv("JELLYTTL_TEST_RUN_MAIN") != "" {
		main()
	}
	os.Exit(m.Run())
}

var shownCode = regexp.MustCompile(`code: (\d{6})$`)

// addServer runs "server add" in a child process, approves its code and returns
// the exit code. The shell command may prepare the process first.
func addServer(t *testing.T, fake *fakejellyfin.Server, prepare string, during func(*os.Process, io.Closer)) int {
	t.Helper()
	admin := fake.AddUser("alex", "pw", true)
	cmd := exec.Command("sh", "-c", prepare+` exec "$0" "$@"`, os.Args[0], "server", "add", "home", "--url", fake.URL())
	cmd.Env = append(os.Environ(), "JELLYTTL_TEST_RUN_MAIN=1", "JELLYTTL_CONFIG_DIR="+filepath.Join(t.TempDir(), "config"))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() }).Stop()
	fake.Before("GET", "/Auth/Providers", func() { during(cmd.Process, stderr) })

	for lines := bufio.NewScanner(stderr); lines.Scan(); {
		if m := shownCode.FindStringSubmatch(lines.Text()); m != nil {
			fake.ApproveQuickConnect(m[1], admin)
		}
	}
	err = cmd.Wait()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode() // -1 if a signal killed it.
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

func hangUp(p *os.Process) {
	_ = p.Signal(syscall.SIGHUP)
	time.Sleep(300 * time.Millisecond) // Let it arrive before the answer does.
}

// A closing terminal sends SIGHUP, often twice, and takes standard error away.
func TestAClosedTerminalStillSignsOut(t *testing.T) {
	fake := fakejellyfin.New(t)
	code := addServer(t, fake, "", func(p *os.Process, stderr io.Closer) {
		_ = stderr.Close()
		fake.Before("POST", "/Sessions/Logout", func() { hangUp(p) })
		hangUp(p)
	})
	if code != 130 || len(fake.Sessions()) != 0 {
		t.Errorf("exit code %d, %d tokens are still valid", code, len(fake.Sessions()))
	}
}

func TestNohupIsRespected(t *testing.T) {
	fake := fakejellyfin.New(t)
	code := addServer(t, fake, `trap "" HUP;`, func(p *os.Process, _ io.Closer) { hangUp(p) })
	if code != 0 || len(fake.Sessions()) != 1 {
		t.Errorf("exit code %d, %d sessions", code, len(fake.Sessions()))
	}
}
