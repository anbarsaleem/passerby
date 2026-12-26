package fakeclock

import (
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

var (
	start = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	_ core.Clock = (*Clock)(nil)
)

func fired(t core.Timer) (time.Time, bool) {
	select {
	case at := <-t.C():
		return at, true
	default:
		return time.Time{}, false
	}
}

func TestAdvance(t *testing.T) {
	c := New(start)
	late, early, never := c.NewTimer(3*time.Second), c.NewTimer(time.Second), c.NewTimer(time.Minute)
	c.Advance(time.Second - 1)
	if _, ok := fired(early); ok {
		t.Error("fired too soon")
	}
	c.Advance(10 * time.Second)
	if at, ok := fired(early); !ok || !at.Equal(start.Add(time.Second)) {
		t.Errorf("early: %v, %v", at, ok)
	}
	if at, ok := fired(late); !ok || !at.Equal(start.Add(3*time.Second)) {
		t.Errorf("late: %v, %v", at, ok)
	}
	if _, ok := fired(never); ok {
		t.Error("the last timer is not due")
	}
	if want := start.Add(11*time.Second - 1); !c.Now().Equal(want) {
		t.Errorf("Now = %v, want %v", c.Now(), want)
	}
}

func TestTimersDueAtOnce(t *testing.T) {
	c := New(start)
	for _, d := range []time.Duration{0, -time.Second} {
		if at, ok := fired(c.NewTimer(d)); !ok || !at.Equal(start) {
			t.Errorf("%v: %v, %v", d, at, ok)
		}
	}
}

// The fake must agree with the real clock on Stop and Reset.
func TestStopAndReset(t *testing.T) {
	c := New(start)
	timer := c.NewTimer(time.Second)
	if !timer.Stop() || timer.Stop() {
		t.Error("Stop must report whether the timer was running")
	}
	c.Advance(time.Minute)
	if _, ok := fired(timer); ok {
		t.Error("a stopped timer fired")
	}
	if timer.Reset(time.Second) {
		t.Error("Reset of a stopped timer returned true")
	}
	c.Advance(time.Second)
	if !timer.Reset(time.Second) {
		t.Error("Reset must report a tick that was not received")
	}
	if _, ok := fired(timer); ok {
		t.Error("an old tick survived Reset")
	}
	c.Advance(time.Second)
	if _, ok := fired(timer); !ok {
		t.Error("the timer did not fire after Reset")
	}
	if timer.Stop() {
		t.Error("Stop after the tick was received returned true")
	}
}

func TestStepALoop(t *testing.T) {
	c := New(start)
	ticks, done := make(chan time.Time), make(chan struct{})
	go func() {
		defer close(ticks)
		timer := c.NewTimer(time.Minute)
		for {
			select {
			case <-timer.C():
				ticks <- c.Now()
				timer.Reset(time.Minute)
			case <-done:
				return
			}
		}
	}()
	for i := 1; i <= 50; i++ {
		c.WaitForTimers(t, 1)
		c.Advance(time.Minute)
		if at, want := <-ticks, start.Add(time.Duration(i)*time.Minute); !at.Equal(want) {
			t.Fatalf("tick %d at %v, want %v", i, at, want)
		}
	}
	close(done)
	<-ticks
}
