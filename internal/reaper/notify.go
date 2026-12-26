package reaper

import (
	"context"
	"sync"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	noticeLimit = 3 * time.Second // For all users together.
	// messageLimit leaves time to stop playback on a device that does not answer.
	messageLimit  = time.Second
	noticeWorkers = 8
)

var notice = core.Message{
	Header:  "Access ended",
	Text:    "Your temporary access to this server has ended.",
	Timeout: 10 * time.Second,
}

// notify tells users who still have access that it ends and stops their playback.
// It is best effort: errors are ignored, and it returns in time even if a call hangs.
func (r *Reaper) notify(ctx context.Context, tasks []*task) {
	enabled := map[string]bool{}
	for _, t := range tasks {
		if disabled, err := t.user.Policy.IsDisabled(); err == nil && !disabled {
			enabled[plainID(t.user.ID)] = true
		}
	}
	if len(enabled) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, noticeLimit)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		r.notifySessions(ctx, enabled)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (r *Reaper) notifySessions(ctx context.Context, userIDs map[string]bool) {
	sessions, err := r.server.ListSessions(ctx)
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	free := make(chan struct{}, noticeWorkers)
	for _, s := range sessions {
		if s.UserID == "" || !userIDs[plainID(s.UserID)] {
			continue
		}
		select {
		case free <- struct{}{}:
		case <-ctx.Done():
			return
		}
		wg.Go(func() {
			defer func() { <-free }()
			messageCtx, cancel := context.WithTimeout(ctx, messageLimit)
			defer cancel()
			_ = r.server.SendMessage(messageCtx, s.ID, notice)
			_ = r.server.StopPlayback(ctx, s.ID)
		})
	}
}
