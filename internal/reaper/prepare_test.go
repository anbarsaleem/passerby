package reaper

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestPrepareDecidesAboutEachPass(t *testing.T) {
	e := newEnv(t)
	guest := e.guest("sam", -time.Hour, core.ActionDelete)
	refusal := errors.New("not now")
	r := New(nil, e.clock, Options{Prepare: func(context.Context) (Server, error) { return e.client, refusal }})
	if _, err := r.RunOnce(t.Context()); !errors.Is(err, refusal) || len(e.fake.Requests()) != 0 {
		t.Errorf("got %v and requests %v", err, e.fake.Requests())
	}
	refusal = nil
	e.want(e.pass(r), "sam", "", "", "")
	if e.exists(guest) {
		t.Error("the prepared server was not used")
	}
}

func TestAfterHearsOfEveryPass(t *testing.T) {
	e := newEnv(t)
	e.guest("sam", -time.Hour, core.ActionDelete)
	type outcome struct {
		res Result
		err error
	}
	heard := make(chan outcome, 2)
	stop := startRun(t, New(e.client, e.clock, Options{After: func(res Result, err error) { heard <- outcome{res, err} }}))
	if got := <-heard; got.err != nil || len(got.res.Removed) != 1 {
		t.Errorf("got %+v", got)
	}
	e.fake.Fail("GET", "/Users", 503)
	e.clock.WaitForTimers(t, 1)
	e.clock.Advance(defaultInterval)
	if got := <-heard; !errors.Is(got.err, core.ErrUnavailable) {
		t.Errorf("got %+v", got)
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}
