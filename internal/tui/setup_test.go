package tui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/core"
)

// toMethods goes through the address step.
func (d *driver) toMethods() {
	d.t.Helper()
	d.see("Address of your Jellyfin server")
	d.write(d.fake.URL())
	d.press("enter", "enter", "enter")
	d.see("How do you want to sign in?")
}

func (d *driver) toCode() string {
	d.t.Helper()
	d.press("enter")
	d.see("In plain text:")
	return d.code()
}

func (d *driver) code() string {
	s, _ := d.u.top().(*setup)
	return s.pending.Code
}

func (d *driver) toPassword() {
	d.t.Helper()
	d.press("down", "enter")
	d.see("Shown as stars")
}

func (d *driver) finish(who string) {
	d.t.Helper()
	d.see("Done. You are signed in with " + who)
	d.see("passerby serve")
	d.press("enter")
	d.see("There are no temporary users yet. Press n to create one.")
	if _, _, err := d.store.Load("home"); err != nil {
		d.t.Error(err)
	}
}

func TestSetupWithQuickConnect(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	code := d.toCode()
	d.see("another 5m.")
	d.pass(2 * time.Second)
	d.see("another 4m 58s.")
	d.clock.WaitForTimers(t, 2) // Until the first poll is over.
	d.fake.ApproveQuickConnect(code, d.admin)
	d.pass(2 * time.Second)
	d.finish(`the account "alex"`)
}

func TestSetupWithPassword(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	d.toPassword()
	d.write("alex")
	d.press("enter")
	d.write("wrong horse")
	d.press("enter")
	d.see("The user name or the password is wrong.")
	if s, _ := d.u.top().(*setup); s.form.value(0) != "alex" || s.form.value(1) != "" {
		t.Error("the user name must stay and the password must go")
	}
	d.press("enter")
	d.send(tea.PasteMsg{Content: "correct horse"})
	d.see("> *************")
	d.press("enter")
	d.finish(`the account "alex"`)
	if strings.Contains(d.seen.String(), "horse") {
		t.Error("a password was shown")
	}
}

func TestSetupWithAPIKey(t *testing.T) {
	d := newDriver(t)
	key := d.fake.AddAPIKey().Reveal()
	d.open(80, 24)
	d.toMethods()
	d.press("down", "down", "enter")
	d.see("API key")
	d.press("enter")
	d.see("Type or paste the API key first.")
	d.write("wrong")
	d.press("enter")
	d.see("does not accept this API key")
	d.write(key)
	d.press("enter")
	d.finish("an API key")
	if strings.Contains(d.seen.String(), key) {
		t.Error("the key was shown")
	}
}

func TestSetupRefusesOrdinaryAccounts(t *testing.T) {
	d := newDriver(t)
	d.fake.AddUser("sam", "pw", false)
	d.open(80, 24)
	d.toMethods()
	d.toPassword()
	d.write("sam")
	d.press("enter")
	d.write("pw")
	d.press("enter")
	d.see("not a Jellyfin administrator")
	d.see("How do you want to sign in?")
	if d.tokens() != 0 {
		t.Error("a token is still valid")
	}
}

func TestSetupWithoutQuickConnect(t *testing.T) {
	d := newDriver(t)
	d.fake.SetQuickConnect(false)
	d.open(80, 24)
	d.toMethods()
	d.press("enter")
	d.see("Quick Connect is turned off on this server. Choose another way")
}

func TestAddressProblems(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.write("192.0.2.1:8096")
	d.press("enter", "enter", "enter")
	d.see("The address must start with https://")
	s, _ := d.u.top().(*setup)
	s.address.fields[0].input.SetValue("http://127.0.0.1:1")
	d.press("enter", "enter", "enter")
	d.see("Check that it is running and that the address is right.")
	s.address.fields[0].input.SetValue("http://192.0.2.1")
	d.press("enter", "enter", "enter")
	d.see("Use plain HTTP anyway?")
	d.press("n")
	d.see("Address of your Jellyfin server")
	d.press("enter", "enter", "enter")
	d.see("Use plain HTTP anyway?")
	d.press("y") // Still refused by package app: the address is public.
	d.see("Plain HTTP (http://) is only possible on your own network")
	if len(d.store.Servers()) != 0 {
		t.Error("something was saved")
	}
}

func TestPlainHTTPNeedsAYes(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	var asked []bool
	d.u.beginAdd = func(ctx context.Context, deps app.SignInDeps, add app.NewServer) (*app.SignInFlow, error) {
		asked = append(asked, add.AllowInsecure)
		if !add.AllowInsecure {
			return nil, core.ErrInsecureURL
		}
		return app.BeginAdd(ctx, deps, add)
	}
	d.write(d.fake.URL())
	d.press("enter", "enter", "enter")
	d.see("Use plain HTTP anyway?")
	d.press("enter") // Not an answer.
	d.see("Use plain HTTP anyway?")
	d.press("y")
	d.see("this connection is not encrypted")
	if len(asked) != 2 || asked[0] || !asked[1] {
		t.Errorf("asked with %v", asked)
	}
}

func TestUntestedVersion(t *testing.T) {
	d := newDriver(t)
	info := d.fake.Info()
	info.Version = "99.1"
	d.fake.SetInfo(info)
	d.open(80, 24)
	d.toMethods()
	d.see("passerby is tested with Jellyfin 12.4, not with this version (99.1)")
}

func TestQuickConnectCodeExpiresAndCanBeReplaced(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	first := d.toCode()
	d.press("n")
	d.until("a new code", func() bool { return d.code() != "" && d.code() != first })
	d.fake.ExpireQuickConnect()
	d.pass(2 * time.Second)
	d.see("This code has expired")
	d.press("n")
	d.see("In plain text:")
	d.fake.ApproveQuickConnect(d.code(), d.admin)
	d.pass(2 * time.Second)
	d.finish(`the account "alex"`)
	if d.tokens() != 1 {
		t.Errorf("%d tokens", d.tokens())
	}
}

// adminCheck is the request during which a new token is live but not saved.
const adminCheck = "/Auth/Providers"

func TestCancellingLeavesNoToken(t *testing.T) {
	for _, how := range []string{"esc", "ctrl+c", "end of the context"} {
		for _, method := range []string{"password", "Quick Connect"} {
			t.Run(how+" "+method, func(t *testing.T) {
				d := newDriver(t)
				d.open(80, 24)
				d.toMethods()
				reached, release := d.hold("GET", adminCheck)
				leaving, signOut := d.hold("POST", "/Sessions/Logout")
				if method == "password" {
					d.toPassword()
					d.write("alex")
					d.press("enter")
					d.write("correct horse")
					d.press("enter")
				} else {
					d.fake.ApproveQuickConnect(d.toCode(), d.admin)
					d.pass(2 * time.Second)
				}
				d.await("the admin check", reached)
				if d.tokens() != 1 {
					t.Fatal("there is no token to sign out")
				}
				if how == "end of the context" {
					d.send(stopMsg{})
				} else {
					d.press(how)
				}
				release()
				// The text is only shown while something is going on.
				d.await("the sign-out", leaving)
				d.seeCancelling(how)
				signOut()
				if how == "esc" {
					d.see("How do you want to sign in?")
				} else {
					d.untilEnd()
				}
				if d.tokens() != 0 || len(d.store.Servers()) != 0 {
					t.Errorf("%d tokens are still valid, %d servers saved", d.tokens(), len(d.store.Servers()))
				}
				if notes := d.u.jobs.leftovers(); len(notes) != 0 {
					t.Errorf("notes: %q", notes)
				}
			})
		}
	}
}

func (d *driver) seeCancelling(how string) {
	d.t.Helper()
	if how == "esc" {
		d.see("Cancelling.")
	} else {
		d.see("Cancelling the sign-in and signing out again")
	}
}

func TestCancellingBeforeTheSignIn(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.fake.Delay("GET", "/System/Info/Public", time.Minute)
	d.write(d.fake.URL())
	d.press("enter", "enter", "enter")
	d.see("Contacting the server...")
	d.until("the request", func() bool { return len(d.fake.Requests()) == 1 })
	d.press("esc")
	d.see("Address of your Jellyfin server")

	d.press("enter", "enter", "enter")
	d.see("How do you want to sign in?")
	d.press("esc")
	d.see("Address of your Jellyfin server")
	d.press("enter", "enter", "enter")
	d.see("How do you want to sign in?")
	d.toCode()
	d.press("esc")
	d.see("How do you want to sign in?")
	d.toPassword()
	d.write("alex")
	d.press("esc")
	d.see("How do you want to sign in?")
	d.press("ctrl+c")
	d.untilEnd()
	if d.tokens() != 0 || len(d.store.Servers()) != 0 {
		t.Error("something was left behind")
	}
}

func TestAFailedSignOutIsReported(t *testing.T) {
	for _, how := range []string{"esc", "ctrl+c"} {
		d := newDriver(t)
		d.open(80, 24)
		d.toMethods()
		reached, release := d.hold("GET", adminCheck)
		d.fake.Fail("POST", "/Sessions/Logout", 500)
		d.toPassword()
		d.write("alex")
		d.press("enter")
		d.write("correct horse")
		d.press("enter")
		d.await("the admin check", reached)
		d.press(how)
		release()
		const want = `remove the device "passerby"`
		if how == "esc" {
			d.see(want)
			continue
		}
		d.untilEnd()
		if notes := d.u.jobs.leftovers(); len(notes) != 1 || !strings.Contains(notes[0], want) {
			t.Errorf("notes: %q", notes)
		}
	}
}

func TestQuittingWaitsOnlySoLong(t *testing.T) {
	for _, how := range []string{"limit", "second Ctrl+C"} {
		d := newDriver(t)
		d.open(80, 24)
		d.toMethods()
		// Not a server that hangs, which package app gives up on by itself.
		blocked := make(chan struct{})
		release := sync.OnceFunc(func() { close(blocked) })
		t.Cleanup(release)
		s, _ := d.u.top().(*setup)
		d.exec(s.signIn(time.Time{}, func(context.Context) (app.SignedIn, error) {
			<-blocked
			return app.SignedIn{}, context.Canceled
		}))
		d.until("the sign-in", d.u.jobs.signingIn)
		want := 1
		if how == "limit" {
			d.u.jobs.codeShown(d.clock.Now().Add(time.Hour)) // It may be approved later.
			want = 2
		}
		d.press("ctrl+c")
		d.see("Cancelling the sign-in")
		if how == "limit" {
			d.until("the limit", func() bool {
				d.clock.Advance(quitLimit) // Its timer may start a moment later.
				return d.ended
			})
		} else {
			d.press("ctrl+c")
		}
		d.untilEnd()
		if notes := d.u.jobs.leftovers(); len(notes) != want {
			t.Errorf("%s: notes: %q", how, notes)
		}
		release()
	}
}

func TestPastedLineBreaks(t *testing.T) {
	for _, secret := range []bool{false, true} {
		f := newForm(newField("x", "", "", secret))
		f.update(tea.PasteMsg{Content: "\r\n\n a\tb \r\n"})
		if got := f.value(0); got != " a b " {
			t.Errorf("secret %v: %q", secret, got)
		}
	}
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	d.press("down", "down", "enter")
	d.see("Shown as stars")
	d.send(tea.PasteMsg{Content: d.fake.AddAPIKey().Reveal() + "\n"})
	d.press("enter")
	d.finish("an API key")
}

func TestSignInAgain(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.open(80, 24)
	d.see("There are no temporary users yet.")
	d.fake.Fail("GET", "/Users", 401)
	d.press("r")
	d.see("OUT OF DATE")
	d.see("Press l to sign in again")
	d.press("l")
	d.see("Sign in again to home")
	d.see("How do you want to sign in?")
	d.toPassword()
	d.write("alex")
	d.press("enter")
	d.write("correct horse")
	d.press("enter")
	d.see("the API key used before still works")
	d.press("enter")
	d.see("There are no temporary users yet.")
	d.seeNot("OUT OF DATE")
}

func TestSignInAgainWhileTheServerIsDown(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.open(80, 24)
	d.see("There are no temporary users yet.")
	d.fake.Fail("GET", "/System/Info/Public", 500)
	d.exec(d.u.push(newLogin(d.u, "home")))
	d.see("Press Enter to try again.")
	d.press("enter")
	d.see("How do you want to sign in?")
	d.press("esc")
	d.see("There are no temporary users yet.")
}

// TestAnOpenCodeIsNamed: the server lets the code be approved after a cancel.
func TestAnOpenCodeIsNamed(t *testing.T) {
	const advice = "o not approve the Quick Connect code any more: if you already did, remove the new device"
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	first := d.toCode()
	d.seeNot("old code")
	d.press("n")
	d.until("a new code", func() bool { return d.code() != "" && d.code() != first })
	d.see("In plain text: " + d.code())
	d.see("Do not approve the old code any more.")

	d.press("esc")
	d.see("How do you want to sign in?")
	d.see("D" + advice)
	d.seeNot("Problem")
	d.toPassword()
	d.press("esc")
	d.see("D" + advice) // Trying something else does not close the code.
	d.press("up")
	d.toCode()
	d.see("Do not approve the old code any more.")

	d.fake.Fail("POST", "/QuickConnect/Initiate", 500)
	d.press("n")
	d.see("Problem: ")
	d.see("D" + advice) // Also if there is no new code.

	d = newDriver(t)
	d.open(80, 24)
	d.toMethods()
	d.toCode()
	d.press("ctrl+c")
	d.untilEnd()
	if notes := d.u.jobs.leftovers(); len(notes) != 1 || !strings.Contains(notes[0], "d"+advice) {
		t.Errorf("notes: %q", notes)
	}
}

// TestQuittingLaterNamesAnOpenCode: the advice was on a screen that is gone.
func TestQuittingLaterNamesAnOpenCode(t *testing.T) {
	const advice, earlier = "do not approve the Quick Connect code any more: if", "an earlier Quick Connect code still works"
	signIn := func(d *driver) {
		d.toPassword()
		d.write("alex")
		d.press("enter")
		d.write("correct horse")
		d.press("enter")
		d.see("Done. You are signed in")
	}
	for name, test := range map[string]struct {
		before, later func(*driver)
		note          string
	}{
		"at once":               {note: advice},
		"while typing":          {later: func(d *driver) { d.toPassword() }, note: advice},
		"at the address again":  {later: func(d *driver) { d.press("esc") }, note: advice},
		"after another sign-in": {later: signIn, note: earlier},
		"after a cancel without an answer": {
			before: func(d *driver) { d.fake.Fail("GET", "/QuickConnect/Connect", 503) },
			later:  func(d *driver) { d.see("may still be signed in") }, note: advice,
		},
		"after it has expired":                        {later: func(d *driver) { d.clock.Advance(time.Hour) }},
		"after another sign-in, and after it expired": {later: func(d *driver) { signIn(d); d.clock.Advance(time.Hour) }},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDriver(t)
			d.open(80, 24)
			d.toMethods()
			d.toCode()
			if test.before != nil {
				test.before(d)
			}
			d.press("esc")
			d.see("How do you want to sign in?")
			if test.later != nil {
				test.later(d)
			}
			d.press("ctrl+c")
			d.untilEnd()
			notes := d.u.jobs.leftovers()
			if test.note == "" && len(notes) != 0 || test.note != "" && (len(notes) != 1 || !strings.HasPrefix(notes[0], test.note)) {
				t.Errorf("notes: %q", notes)
			}
		})
	}
}

// TestQuittingAsTheCodeAppears: the request that waits for the approval may not
// have started yet, and then never does.
func TestQuittingAsTheCodeAppears(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	s, _ := d.u.top().(*setup)
	pending, err := s.flow.StartQuickConnect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.step = stepCode
	wait := s.answered(codeReady{pending, nil})
	d.see("In plain text: " + pending.Code)
	d.press("ctrl+c")
	d.exec(wait)
	d.untilEnd()
	if notes := d.u.jobs.leftovers(); len(notes) != 1 || !strings.Contains(notes[0], "do not approve the Quick Connect code") {
		t.Errorf("notes: %q", notes)
	}
}
