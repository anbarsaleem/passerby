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

	"github.com/anbarsaleem/passerby/internal/core"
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

func TestAnswersTypedAheadDoNotConfirm(t *testing.T) {
	for _, question := range []string{"confirm", "accessible", "revoke"} {
		keyboard, terminal := openPTY(t)
		shown := &tuiWatcher{}
		var e *usersEnv
		if question == "revoke" {
			e = newUsersEnv(t)
			e.guest(t, "sam")
		}
		deps := &Deps{In: terminal, Err: terminal, Out: terminal, IsTerminal: func(any) bool { return true }}
		if _, err := keyboard.WriteString("yes\nyes\n"); err != nil {
			t.Fatal(err)
		}
		go shown.read(keyboard)
		shown.wait(t, "yes\r\nyes\r\n") // The echo: the lines are waiting now.
		answered := make(chan string, 1)
		go func() {
			switch question {
			case "confirm":
				ok, err := confirm(t.Context(), deps, "Sure?")
				answered <- fmt.Sprint(ok, err)
			case "accessible":
				line, err := prompter{deps}.Fresh(t.Context(), "Sure? Type yes or no: ")
				answered <- fmt.Sprint(line == "yes", err)
			case "revoke":
				d := e.deps
				d.In, d.Err, d.Out, d.IsTerminal = terminal, terminal, terminal, deps.IsTerminal
				answered <- fmt.Sprint(Run(t.Context(), []string{"revoke", "sam"}, &d) == ExitOK, nil)
			}
		}()
		want := map[string]string{"confirm": "[y/N]", "accessible": "yes or no: ", "revoke": "continue: "}[question]
		shown.wait(t, want)
		select {
		case got := <-answered:
			t.Fatalf("%s: answered by what was typed before: %s", question, got)
		case <-time.After(200 * time.Millisecond):
		}
		if _, err := keyboard.WriteString("no\n"); err != nil {
			t.Fatal(err)
		}
		if got := <-answered; got != "false <nil>" {
			t.Errorf("%s: %s", question, got)
		}
	}
}
