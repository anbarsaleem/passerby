package service

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// The parts here are extras: users are removed even if they do not work.

const (
	extraPause    = time.Minute
	extraLogPause = time.Hour
)

func (s *service) openWebhook() error {
	webhook, err := s.OpenWebhook()
	if err == nil {
		s.notices.setWebhook(webhook)
	}
	return err
}

// waitForWebhook tries again until the webhook's address can be read. err is why
// it could not be read at the start.
func (s *service) waitForWebhook(ctx context.Context, err error) error {
	var (
		logged time.Time
		last   string
	)
	for ctx.Err() == nil {
		if now := s.Clock.Now(); err.Error() != last || now.Sub(logged) >= extraLogPause {
			logged, last = now, err.Error()
			s.Log.Error("cannot read the webhook address, so nobody is told about trouble, will keep trying", "error", errorText(err))
		}
		s.wait(ctx, extraPause)
		if ctx.Err() != nil {
			break
		}
		if err = s.openWebhook(); err == nil {
			s.Log.Info("the webhook address was read, trouble will be told")
			break
		}
	}
	return nil
}

// serveHealth answers health checks, and tries again when it cannot.
func (s *service) serveHealth(ctx context.Context) error {
	failing := false
	for ctx.Err() == nil {
		listener, err := s.Listen(ctx)
		if err == nil {
			failing = false
			s.Log.Info("answering health checks", "address", listener.Addr().String())
			s.notices.setHealth(false)
			err = s.health.serve(ctx, listener)
		}
		if ctx.Err() != nil {
			break
		}
		if !failing {
			failing = true
			message := "cannot answer health checks, will keep trying"
			if portInUse(err) {
				message += "; another program uses the port and may be answering health checks there"
			}
			s.Log.Error(message, "error", errorText(err))
		}
		s.notices.setHealth(true)
		s.wait(ctx, extraPause)
	}
	return nil
}

func portInUse(err error) bool {
	const windowsInUse = syscall.Errno(10048) // syscall.EADDRINUSE is another number there.
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, windowsInUse)
}
