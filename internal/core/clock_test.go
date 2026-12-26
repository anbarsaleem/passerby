package core

import (
	"testing"
	"time"
)

func TestRealClock(t *testing.T) {
	var c Clock = RealClock{}
	before := time.Now()
	timer := c.NewTimer(time.Hour)
	if !timer.Reset(time.Millisecond) {
		t.Error("the timer should still have been running")
	}
	<-timer.C()
	if timer.Stop() {
		t.Error("the timer should have finished")
	}
	if !c.Now().After(before) {
		t.Error("time did not pass")
	}
}
