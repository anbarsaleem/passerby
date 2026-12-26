package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	maxLine = 4 << 10
	// maxPipedSecret leaves room for a line break after the longest token.
	maxPipedSecret = 4<<10 + 2
)

var errNoInput = errors.New("nothing was entered")

// canPrompt reports whether someone can see a question and answer it.
func canPrompt(deps *Deps) bool { return deps.IsTerminal(deps.In) && deps.IsTerminal(deps.Err) }

// promptLine asks for one line. Check canPrompt first.
func promptLine(ctx context.Context, deps *Deps, label string) (string, error) {
	_, _ = fmt.Fprint(deps.Err, label)
	return typedLine(ctx, deps)
}

// promptFresh is promptLine for a question that matters: what was typed before
// the question was there does not answer it.
func promptFresh(ctx context.Context, deps *Deps, label string) (string, error) {
	_, _ = fmt.Fprint(deps.Err, label)
	dropTyped(deps.In)
	return typedLine(ctx, deps)
}

// dropTyped forgets what waits in a terminal. It cannot do that for a pipe.
func dropTyped(in io.Reader) {
	if file, ok := in.(interface{ Fd() uintptr }); ok && term.IsTerminal(int(file.Fd())) {
		_ = flushInput(file.Fd()) // The question is still asked.
	}
}

func typedLine(ctx context.Context, deps *Deps) (string, error) {
	line, err := await(ctx, func() (string, error) { return readLine(deps.In) })
	if err != nil {
		_, _ = fmt.Fprintln(deps.Err)
	}
	return strings.TrimSpace(line), err
}

// promptSecret asks for one line without showing it. Check canPrompt first.
func promptSecret(ctx context.Context, deps *Deps, label string) (core.Secret, error) {
	_, _ = fmt.Fprint(deps.Err, label)
	defer func() { _, _ = fmt.Fprintln(deps.Err) }()
	file, ok := deps.In.(interface{ Fd() uintptr })
	if !ok { // Only in tests: a real terminal is a file.
		line, err := await(ctx, func() (string, error) { return readLine(deps.In) })
		return core.NewSecret(line), err
	}
	return readHidden(ctx, int(file.Fd()))
}

// readHidden restores the terminal even if ctx ends while it waits.
func readHidden(ctx context.Context, fd int) (core.Secret, error) {
	before, err := term.GetState(fd)
	if err != nil {
		return core.Secret{}, errors.New("cannot turn off the terminal's echo")
	}
	started := make(chan struct{})
	line, err := await(ctx, func() (string, error) {
		close(started)
		data, err := term.ReadPassword(fd)
		if errors.Is(err, io.EOF) {
			err = errNoInput
		}
		return string(data), err
	})
	if ctx.Err() != nil {
		<-started
		// The abandoned read may be about to turn the echo off, so let it do that
		// first. Otherwise the shell would be left without echo.
		for range 100 {
			if now, err := term.GetState(fd); err != nil || !reflect.DeepEqual(now, before) {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		_ = term.Restore(fd, before)
	}
	return core.NewSecret(line), err
}

// confirm asks a yes or no question. Anything but yes is no.
func confirm(ctx context.Context, deps *Deps, question string) (bool, error) {
	answer, err := promptFresh(ctx, deps, question+" [y/N] ")
	if errors.Is(err, errNoInput) {
		return false, nil
	}
	answer = strings.ToLower(answer)
	return answer == "y" || answer == "yes", err
}

// readPipedSecret reads a token from standard input until it ends.
func readPipedSecret(ctx context.Context, in io.Reader) (core.Secret, error) {
	text, err := await(ctx, func() (string, error) {
		data, err := io.ReadAll(io.LimitReader(in, maxPipedSecret+1))
		return string(data), err
	})
	if err != nil {
		return core.Secret{}, err
	}
	if len(text) > maxPipedSecret {
		return core.Secret{}, errors.New("standard input is too long for an API key")
	}
	return core.NewSecret(strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")), nil
}

// await returns early if ctx ends. A blocked read cannot be stopped, so it is
// left behind: do not read from the same input again after that.
func await(ctx context.Context, read func() (string, error)) (string, error) {
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := read()
		done <- result{text, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-done:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return r.text, r.err
	}
}

// readLine reads single bytes, so that nothing meant for the next prompt is lost.
func readLine(in io.Reader) (string, error) {
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := in.Read(buf)
		if n > 0 {
			if buf[0] == '\n' {
				return strings.TrimSuffix(string(line), "\r"), nil
			}
			if line = append(line, buf[0]); len(line) > maxLine {
				return "", errors.New("the line is too long")
			}
		}
		switch {
		case errors.Is(err, io.EOF) && len(line) == 0:
			return "", errNoInput
		case errors.Is(err, io.EOF):
			return string(line), nil
		case err != nil:
			return "", errors.New("cannot read the answer")
		}
	}
}
