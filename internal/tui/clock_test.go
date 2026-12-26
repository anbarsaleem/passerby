package tui

import (
	"testing"
	"time"
)

func (d *driver) serverAhead(by time.Duration) {
	d.fake.SetClock(func() time.Time { return d.clock.Now().Add(by) })
}

func TestClocksThatDiffer(t *testing.T) {
	const (
		stop = "The clocks of this machine and the server differ too much, so no user is changed: this machine's clock is 10m0s behind the server's. " +
			"To go on, set the wrong one right, for example by turning on automatic time, and try again."
		warn = "this machine's clock is 2m0s ahead of the server's, so the access may end earlier or later than you expect"
	)
	d := newDriver(t)
	d.openGuest(time.Hour)

	d.serverAhead(10 * time.Minute)
	d.press("n")
	d.write("kim")
	for _, question := range []string{"How long may kim watch?", "What should happen", "Which libraries", "What may kim do?"} {
		d.press("enter")
		d.see(question)
	}
	d.press("enter")
	d.see(stop)
	d.see("No user was created.")
	d.serverAhead(-2 * time.Minute)
	d.press("r")
	d.see("Create this user?")
	d.see(warn)
	d.press("y")
	d.see("Password:")
	d.see(warn)
	if _, ok := d.user("kim"); !ok {
		t.Error("no user")
	}

	d = newDriver(t)
	d.openGuest(time.Hour)
	d.serverAhead(10 * time.Minute)
	d.press("e")
	d.see("New end:")
	d.press("enter")
	d.see(stop)
	if d.changes() != 0 {
		t.Error("something was changed")
	}
	d.serverAhead(-2 * time.Minute)
	d.press("enter")
	d.see("New end:")
	d.press("enter")
	d.see("Done. The new end is saved.")
	d.see(warn)
}

func TestPlainClocksThatDiffer(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.addGuest("sam", time.Hour, "delete")
	d.serverAhead(10 * time.Minute)
	text, err := d.plain(t.Context(), "n", "kim", "1", "1", "1", "1", "b", "b", "b", "b", "b", "e", "1", "1", "yes", "q")
	if err != nil || d.changes() != 0 {
		t.Errorf("%v, %d changes", err, d.changes())
	}
	contains(t, text, "Problem: The clocks of this machine and the server differ too much", "10m0s behind the server's. To go on, set the wrong one right")

	d.serverAhead(-2 * time.Minute)
	text, err = d.plain(t.Context(), "e", "1", "1", "yes", "n", "kim", "1", "1", "1", "1", "yes", "q")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "Done. The new end is saved.", "Done. The password is shown only now.", "Warning: this machine's clock is 2m0s ahead")
}
