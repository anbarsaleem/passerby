package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGuardIsAPart(t *testing.T) {
	e := newEnv(t)
	stopped := make(chan struct{})
	e.guard = func(ctx context.Context) error {
		<-ctx.Done()
		close(stopped)
		return nil
	}
	e.door.SetTarget("") // The guard must not depend on the rest.
	cancel, wait := e.start()
	e.clock.WaitForTimers(t, 1)
	if _, body := e.status(); body["guard"] != true {
		t.Errorf("health = %v", body)
	}
	select {
	case <-stopped:
		t.Fatal("the guard ended because the server is down")
	default:
	}
	cancel()
	if err := wait(); err != nil {
		t.Error(err)
	}
	select {
	case <-stopped:
	default:
		t.Error("Run did not wait for the guard")
	}
}

func TestGuardFailureEndsTheService(t *testing.T) {
	for _, late := range []bool{false, true} {
		e := newEnv(t)
		broken := errors.New("the port is taken")
		fail := make(chan struct{})
		e.guard = func(context.Context) error {
			<-fail
			return broken
		}
		if !late {
			close(fail)
		}
		_, wait := e.start()
		if late {
			e.clock.WaitForTimers(t, 1)
			close(fail)
		}
		done := make(chan error, 1)
		go func() { done <- wait() }()
		select {
		case err := <-done:
			if !errors.Is(err, broken) {
				t.Errorf("late %v: Run returned %v", late, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the service goes on without its guard")
		}
	}
}
