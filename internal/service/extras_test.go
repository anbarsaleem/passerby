package service

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/testutil/freeport"
)

func TestBusyHealthPortDoesNotStopTheService(t *testing.T) {
	e := newEnv(t)
	c, hook := newChat(t)
	e.webhook = hook
	other, err := net.Listen("tcp", freeport.Address(t))
	if err != nil {
		t.Fatal(err)
	}
	address := other.Addr().String()
	e.listen = func(ctx context.Context) (net.Listener, error) {
		return new(net.ListenConfig).Listen(ctx, "tcp", address)
	}
	guest := e.guest("sam", 15*time.Second)
	cancel, wait := e.start()
	minutes := func(n int) {
		for range 4 * n {
			e.clock.WaitForTimers(t, 2)
			e.clock.Advance(15 * time.Second)
		}
		e.clock.WaitForTimers(t, 2)
	}
	minutes(4)
	if e.exists(guest) {
		t.Error("the guest was not removed")
	}
	if c.count() != 0 {
		t.Error("told too early")
	}
	minutes(2)
	eventually(t, "a notice", func() bool { return c.count() == 1 })
	contains(t, strings.Join(c.take(), ""), "Health checks are not answered")
	contains(t, e.log.String(), "level=ERROR", "will keep trying", "another program uses the port and may be answering")
	if n := strings.Count(e.log.String(), "level=ERROR"); n != 1 {
		t.Errorf("%d errors logged", n)
	}

	_ = other.Close()
	e.clock.Advance(time.Minute)
	eventually(t, "an answer", func() bool { return CheckHealth(t.Context(), address) == nil })
	cancel()
	if err := wait(); err != nil {
		t.Error(err)
	}
}

func TestBrokenHealthListenerIsOpenedAgain(t *testing.T) {
	e := newEnv(t)
	listeners := make(chan net.Listener, 2)
	e.listen = func(ctx context.Context) (net.Listener, error) {
		l, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
		listeners <- l
		return l, err
	}
	e.start()
	_ = (<-listeners).Close()
	e.clock.WaitForTimers(t, 2)
	e.clock.Advance(time.Minute)
	select {
	case l := <-listeners:
		eventually(t, "an answer", func() bool { return CheckHealth(t.Context(), l.Addr().String()) == nil })
	case <-time.After(10 * time.Second):
		t.Fatal("not opened again")
	}
}

func TestUnreadableWebhookFileDoesNotStopTheService(t *testing.T) {
	e := newEnv(t)
	c, hook := newChat(t)
	var tries int // Only used by the service while it runs, and read when it waits.
	readable := make(chan bool, 1)
	e.openWebhook = func() (*Webhook, error) {
		tries++
		select {
		case <-readable:
			return hook, nil
		default:
			return nil, errors.New("permission denied")
		}
	}
	guest := e.guest("sam", 15*time.Second)
	e.start()
	minutes := func(n int) {
		for range n {
			e.clock.WaitForTimers(t, 2)
			e.clock.Advance(time.Minute)
		}
		e.clock.WaitForTimers(t, 2)
	}
	errorsLogged := func() int { return strings.Count(e.log.String(), "level=ERROR") }
	minutes(59)
	if e.exists(guest) {
		t.Error("the guest was not removed")
	}
	if tries != 60 || errorsLogged() != 1 {
		t.Errorf("%d tries, %d errors logged, want 60 and 1", tries, errorsLogged())
	}
	contains(t, e.log.String(), "nobody is told about trouble", "permission denied")
	minutes(1)
	if errorsLogged() != 2 {
		t.Errorf("%d errors logged after an hour, want 2", errorsLogged())
	}

	readable <- true
	e.clock.Advance(time.Minute)
	eventually(t, "the webhook", func() bool { return strings.Contains(e.log.String(), "trouble will be told") })
	e.door.SetTarget("")
	for range 6 {
		e.clock.WaitForTimers(t, 1)
		e.clock.Advance(time.Minute)
	}
	eventually(t, "a notice", func() bool { return c.count() == 1 })
}

func TestBadWebhookEndsAtTheStart(t *testing.T) {
	e := newEnv(t)
	e.openWebhook = func() (*Webhook, error) { return nil, ErrBadWebhook }
	_, wait := e.start()
	if err := wait(); !errors.Is(err, ErrBadWebhook) {
		t.Errorf("got %v", err)
	}
}

func TestANewReasonForAnUnreadableWebhookIsLoggedAtOnce(t *testing.T) {
	e := newEnv(t)
	reasons := make(chan string, 3)
	reasons <- "permission denied"
	reasons <- "permission denied"
	reasons <- "is empty"
	e.openWebhook = func() (*Webhook, error) { return nil, errors.New(<-reasons) }
	e.start()
	e.clock.WaitForTimers(t, 2)
	e.clock.Advance(time.Minute)
	e.clock.WaitForTimers(t, 2)
	e.clock.Advance(time.Minute)
	eventually(t, "the new reason", func() bool { return strings.Contains(e.log.String(), "is empty") })
	if n := strings.Count(e.log.String(), "permission denied"); n != 1 {
		t.Errorf("the first reason was logged %d times", n)
	}
}
