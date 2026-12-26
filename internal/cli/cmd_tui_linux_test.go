package cli

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

// tuiWatcher collects what a terminal shows.
type tuiWatcher struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (w *tuiWatcher) read(keyboard *os.File) {
	buf := make([]byte, 4096)
	for {
		n, err := keyboard.Read(buf)
		w.mu.Lock()
		w.text.Write(buf[:n])
		w.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (w *tuiWatcher) wait(t *testing.T, want string) {
	t.Helper()
	for limit := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		text := w.text.String()
		w.mu.Unlock()
		if strings.Contains(text, want) {
			return
		}
		if time.Now().After(limit) {
			t.Fatalf("the terminal never showed %q: %q", want, text)
		}
	}
}

func setSize(t *testing.T, terminal *os.File, rows, columns uint16) {
	t.Helper()
	size := [4]uint16{rows, columns}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, terminal.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&size))); errno != 0 {
		t.Fatal(errno)
	}
}

func TestTUIRestoresTheTerminal(t *testing.T) {
	for _, how := range []string{"ctrl+c", "end of the context"} {
		t.Run(how, func(t *testing.T) {
			fake := fakejellyfin.New(t)
			keyboard, terminal := openPTY(t)
			setSize(t, terminal, 24, 80)
			before := terminalState(t, terminal)
			dir := t.TempDir() + "/config"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var errOut bytes.Buffer
			deps := &Deps{
				In: terminal, Out: terminal, Err: &errOut, Clock: core.RealClock{}, Version: VersionInfo{Version: "v1"},
				Getenv: func(name string) string {
					return map[string]string{"JELLYTTL_CONFIG_DIR": dir, "NO_COLOR": "yes", "TERM": "xterm-256color"}[name]
				},
				IsTerminal: func(stream any) bool { return stream == any(terminal) },
			}
			shown := &tuiWatcher{}
			go shown.read(keyboard)
			done := make(chan int, 1)
			go func() { done <- Run(ctx, nil, deps) }()

			shown.wait(t, "Welcome!")
			_, _ = keyboard.WriteString(fake.URL())
			for range 3 {
				_, _ = keyboard.WriteString("\r")
			}
			shown.wait(t, "How do you want to sign in?")
			want := ExitOK
			if how == "ctrl+c" {
				_, _ = keyboard.WriteString("\x03")
			} else {
				cancel()
				want = ExitInterrupted
			}
			select {
			case code := <-done:
				if code != want {
					t.Errorf("exit code %d: %s", code, errOut.String())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("it does not end")
			}
			if !reflect.DeepEqual(terminalState(t, terminal), before) {
				t.Error("the terminal was not restored")
			}
			shown.wait(t, "\x1b[?1049l") // The normal screen is back.
			shown.mu.Lock()
			text := shown.text.String()
			shown.mu.Unlock()
			for _, color := range []string{"\x1b[31", "\x1b[32", "\x1b[33", "\x1b[1;31", "\x1b[38"} {
				if strings.Contains(text, color) {
					t.Errorf("NO_COLOR is set, but there is %q", color)
				}
			}
		})
	}
}

func TestAccessibleInterface(t *testing.T) {
	for _, way := range []string{"--accessible", "ACCESSIBLE=1", "TERM=dumb"} {
		dir := t.TempDir() + "/config"
		var out, errOut bytes.Buffer
		args := []string{"tui"}
		if way == "--accessible" {
			args = append(args, way)
		}
		code := Run(t.Context(), args, &Deps{
			In: strings.NewReader("b\n"), Out: &out, Err: &errOut, Clock: core.RealClock{},
			Getenv: func(name string) string {
				if name == "JELLYTTL_CONFIG_DIR" {
					return dir
				}
				if value, ok := strings.CutPrefix(way, name+"="); ok {
					return value
				}
				return ""
			},
			IsTerminal: func(any) bool { return true },
		})
		if code != ExitOK || !strings.Contains(out.String(), "Welcome!") || !strings.Contains(errOut.String(), "Address of the server") {
			t.Errorf("%s: code %d, %q, %q", way, code, out.String(), errOut.String())
		}
	}
}
