package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/term"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// openPTY returns the keyboard side and the program's side of a terminal.
func openPTY(t *testing.T) (keyboard, terminal *os.File) {
	t.Helper()
	keyboard, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	t.Cleanup(func() { _ = keyboard.Close() })
	var unlock, number int32
	for request, arg := range map[uintptr]*int32{syscall.TIOCSPTLCK: &unlock, syscall.TIOCGPTN: &number} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, keyboard.Fd(), request, uintptr(unsafe.Pointer(arg))); errno != 0 {
			t.Fatal(errno)
		}
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	return keyboard, terminal
}

func terminalState(t *testing.T, f *os.File) *term.State {
	t.Helper()
	state, err := term.GetState(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestPromptSecretRestoresTheTerminal(t *testing.T) {
	type answer struct {
		secret core.Secret
		err    error
	}
	for _, how := range []string{"typed", "cancelled", "cancelled at once"} {
		keyboard, terminal := openPTY(t)
		before := terminalState(t, terminal)
		ctx, cancel := context.WithCancel(t.Context())
		if how == "cancelled at once" {
			cancel()
		}
		var shown bytes.Buffer
		done := make(chan answer, 1)
		go func() {
			secret, err := promptSecret(ctx, &Deps{In: terminal, Err: &shown}, "Password: ")
			done <- answer{secret, err}
		}()
		if how != "cancelled at once" {
			for limit := time.Now().Add(5 * time.Second); reflect.DeepEqual(terminalState(t, terminal), before); {
				if time.Now().After(limit) {
					t.Fatal("the echo was never turned off")
				}
				time.Sleep(time.Millisecond)
			}
		}
		if how == "typed" {
			_, _ = keyboard.WriteString("hunter2\n")
		} else {
			cancel()
		}
		select {
		case got := <-done:
			if how == "typed" && (got.err != nil || got.secret.Reveal() != "hunter2") {
				t.Errorf("%s: %v", how, got.err)
			}
			if how != "typed" && !errors.Is(got.err, context.Canceled) {
				t.Errorf("%s: %v", how, got.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the prompt hangs", how)
		}
		// An abandoned read must not turn the echo off again later.
		time.Sleep(20 * time.Millisecond)
		if !reflect.DeepEqual(terminalState(t, terminal), before) {
			t.Errorf("%s: the terminal was not restored", how)
		}
		if strings.Contains(shown.String(), "hunter2") {
			t.Errorf("%s: the password was shown", how)
		}
		_, _ = keyboard.WriteString("\n") // Ends the abandoned read.
		cancel()
	}
}
