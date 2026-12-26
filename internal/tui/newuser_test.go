package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/policy"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

// RunCommand runs jellyttl's command line, see command_test.go.
var RunCommand func(dir string, clock core.Clock, args ...string) (code int, output string)

func (d *driver) newUser() *newUser {
	s, _ := d.u.top().(*newUser)
	return s
}

// toReview accepts every suggestion.
func (d *driver) toReview(name string) {
	d.t.Helper()
	d.press("n")
	d.see("Name of the guest")
	d.write(name)
	d.press("enter")
	d.see("How long may " + name + " watch?")
	d.press("enter")
	d.see("What should happen to the account")
	d.press("enter")
	d.see("Which libraries may " + name + " see?")
	d.press("enter")
	d.see("What may " + name + " do?")
	d.press("enter")
	d.see("Create this user?")
}

func (d *driver) openList() {
	d.t.Helper()
	d.save("home")
	d.open(80, 24)
	d.see("There are no temporary users yet.")
}

func TestFromTheFirstLaunchToAGuest(t *testing.T) {
	d := newDriver(t)
	d.open(80, 24)
	d.toMethods()
	d.toPassword()
	d.write("alex")
	d.press("enter")
	d.write("correct horse")
	d.press("enter")
	d.finish(`the account "alex"`)

	d.toReview("sam")
	d.see("Until 2030-01-03 15:04 CET (UTC+01:00), in 1d. Then the account is deleted.")
	d.see("Libraries all, also ones that are added later")
	d.see("Can watch and listen, have media converted for their device, connect from outside your home network, be signed in on 2 devices at once")
	d.see("Cannot manage the server, download files, change or delete media")
	d.see("Warning: no health address is saved for this server")
	if _, ok := d.user("sam"); ok {
		t.Fatal("the user exists before it was confirmed")
	}
	d.press("enter") // Not an answer.
	d.seeNot("Creating")
	d.press("y")
	d.see("Done. Send this to your guest:")

	u, ok := d.user("sam")
	password := d.newUser().created.Password.Reveal()
	if !ok || len(password) < 20 {
		t.Fatal("no user or no password")
	}
	d.see("Password: " + password)
	d.see(u.ID)
	if _, err := signIn(d, "sam", password); err != nil {
		t.Errorf("the password on the card is wrong: %v", err)
	}

	d.press("ctrl+c")
	d.see("You have not copied anything here")
	d.press("n")
	d.press("enter")
	d.see("Leave anyway?")
	d.press("enter") // Means no.
	d.press("p")
	d.see("The password was sent to your clipboard")
	d.until("the password", func() bool { return d.clipboard() == password })
	d.press("c")
	want := "Address:   " + d.fake.URL() + "\nUser name: sam\nPassword:  " + password + "\nExpires:   2030-01-03 15:04 CET (UTC+01:00)\n"
	d.until("the card", func() bool { return d.clipboard() == want })
	if title := d.u.View().WindowTitle; title != "jellyttl" {
		t.Errorf("window title %q", title)
	}

	card := d.newUser()
	d.press("enter")
	d.see("> sam 1d active")
	if !card.created.Password.IsEmpty() {
		t.Error("the password is still in memory")
	}
	d.seen.Reset()
	d.press("enter")
	d.see("Details of sam")
	d.press("esc", "q")
	d.untilEnd()
	if strings.Contains(d.seen.String(), password) || strings.Contains(strings.Join(d.u.jobs.leftovers(), ""), password) {
		t.Error("the password is shown after the card")
	}
	if notes := d.u.jobs.leftovers(); len(notes) != 0 {
		t.Errorf("notes: %q", notes)
	}
}

func (d *driver) clipboard() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.copied
}

func TestNamesAreCheckedAtOnce(t *testing.T) {
	d := newDriver(t)
	d.fake.AddUser("Kim", "pw", false)
	d.openList()
	d.press("n")
	d.write("a/b")
	d.see("This name cannot be used:")
	before := len(d.fake.Requests())
	d.press("enter")
	if len(d.fake.Requests()) != before || d.newUser().step != newName {
		t.Error("a bad name was accepted")
	}
	d.newUser().nameForm.fields[0].input.SetValue("")
	d.write("kim")
	d.seeNot("cannot be used")
	d.press("enter")
	d.see("The name is taken by user \"Kim\"")
	d.write("2")
	d.seeNot("is taken")
	d.press("enter")
	d.see("How long may kim2 watch?")
}

func TestGoingBackKeepsWhatWasTyped(t *testing.T) {
	d := newDriver(t)
	d.fake.AddLibrary("Movies", "movies")
	d.fake.AddLibrary("Shows", "tvshows")
	d.openList()
	d.press("n")
	d.write("sam")
	d.press("enter")
	d.see("How long may sam watch?")
	d.press("down", "down", "down")
	d.see("nothing typed yet")
	d.press("enter")
	d.see("nothing typed yet")
	d.write("2030-01-05 18:00")
	d.see("Ends: 2030-01-05 18:00 CET (UTC+01:00), in 3d 2h")
	d.press("enter", "down", "enter", "down", "enter")
	d.see("0 of 2 ticked.")
	d.press("enter")
	d.see("No library is ticked")
	d.press("down", "space")
	d.see("1 of 2 ticked.")
	d.press("enter", "space", "end")
	for range 6 {
		d.press("down")
	}
	d.press("right")
	d.see("< 3 >")
	d.press("enter")
	review := []string{"Then the account is disabled, not deleted.", "only 1 of 2: Shows", "download files", "3 devices"}
	for _, text := range review {
		d.see(text)
	}
	for _, text := range []string{"< 3 >", "[x] Shows", "> Only some libraries", "> Disable the account", "> 2030-01-05 18:00", "> sam"} {
		d.press("esc")
		d.see(text)
	}
	d.press("enter")
	d.see("How long may sam watch?")
	d.press("enter", "enter", "enter", "enter", "enter")
	for _, text := range review {
		d.see(text)
	}
	d.press("ctrl+c")
	d.untilEnd()
	if _, ok := d.user("sam"); ok {
		t.Error("a user was created")
	}
}

func TestNoLibraryNeverMeansAll(t *testing.T) {
	c := newChoices()
	c.name, c.some = "sam", true
	c.ticked["gone"] = true
	if _, err := c.request(); err == nil {
		t.Error("a request without libraries was made")
	}
}

func TestEveryPermissionIsDescribed(t *testing.T) {
	for _, p := range policy.Permissions() {
		if _, ok := switches[p.Name]; !ok {
			t.Errorf("no words for the permission %s", p.Name)
		}
	}
	other := []string{"Account disabled", "Libraries", "Sessions at once", "Bitrate limit", "Hidden from the sign-in screen"}
	for _, line := range policy.Describe(core.Policy{}) {
		if _, ok := phrases[line.Label]; !ok && !slices.Contains(other, line.Label) {
			t.Errorf("no words for %s", line.Label)
		}
	}
}

func TestManyAndHostileLibraries(t *testing.T) {
	const nasty = "\x1b[2J\x1b]0;x\aAll\r\n\u202egnp"
	d := newDriver(t)
	var ids []string
	for i := range 198 {
		ids = append(ids, d.fake.AddLibrary(fmt.Sprintf("Library %03d", i), ""))
	}
	twin := d.fake.AddLibrary(nasty+strings.Repeat("界", 100), nasty)
	d.fake.AddLibrary(nasty+strings.Repeat("界", 100), nasty)
	d.openList()
	d.press("n")
	d.write("sam")
	d.press("enter")
	d.see("How long")
	d.press("enter", "enter", "down", "enter")
	d.see("0 of 200 ticked")
	d.tidy("libraries")
	d.press("space", "end", "up", "space")
	d.see("ID " + twin)
	d.see("2 of 200 ticked.")
	d.tidy("libraries")
	if strings.ContainsAny(d.u.View().Content, "\a\r\u202e") || strings.Contains(d.u.View().Content, "\x1b[2J") {
		t.Error("control characters were shown")
	}
	d.press("enter", "enter")
	d.see("Create this user?")
	d.tidy("review")
	d.press("y")
	d.see("Done. Send this to your guest:")
	u, _ := d.user("sam")
	all, _ := u.Policy.Bool(core.FieldEnableAllFolders)
	got, err := u.Policy.List(core.FieldEnabledFolders)
	slices.Sort(got)
	want := []string{ids[0], twin}
	slices.Sort(want)
	if err != nil || all || !slices.Equal(got, want) {
		t.Errorf("libraries %v, all %v, want %v, %v", got, all, want, err)
	}
}

// TestCancellingAtEveryRequest stops each request of a creation in turn, before
// and after the server has carried it out.
func TestCancellingAtEveryRequest(t *testing.T) {
	setUp := func(t *testing.T) (*driver, *gate) {
		d := newDriver(t)
		g := newGate(t, d.fake.URL())
		d.saveWith(app.NewServer{Name: "home", URL: g.URL})
		d.open(80, 24)
		d.u.limit = 100 * time.Hour
		d.see("There are no temporary users yet.")
		d.toReview("sam")
		return d, g
	}
	d, g := setUp(t)
	g.arm(t, -1, stopBefore)
	d.press("y")
	d.see("Done. Send this")
	steps := g.requests()
	if len(steps) < 7 || !slices.Contains(steps, "POST /Users/New") {
		t.Fatalf("unexpected requests: %q", steps)
	}
	for at, request := range steps {
		request = regexp.MustCompile(`[0-9a-f]{32}`).ReplaceAllString(request, "ID")
		for _, how := range []stop{stopBefore, stopAfter} {
			for _, key := range []string{"esc", "ctrl+c"} {
				t.Run(fmt.Sprintf("%d %s %d %s", at, request, how, key), func(t *testing.T) {
					d, g := setUp(t)
					reached, release := g.arm(t, at, how)
					d.press("y")
					d.await("the request", reached)
					d.press(key)
					release()
					if key == "esc" {
						d.hurry("the end of the undo", func() bool { return d.newUser().step != newBusy })
					} else {
						d.hurry("the end", func() bool { return d.ended })
					}
					if u, ok := d.user("sam"); ok {
						t.Errorf("user %s was left behind", u.ID)
					}
					// Only a request that never arrived leaves a doubt.
					doubt := request == "POST /Users/New" && how == stopBefore
					notes := strings.Join(d.u.jobs.leftovers(), " ")
					if doubt != strings.Contains(notes, `it is not known whether user "sam" was created`) || !doubt && notes != "" {
						t.Errorf("notes: %q", notes)
					}
					if key == "esc" && !doubt {
						d.see("Cancelled.")
						d.see("Create this user?")
					}
					if key == "esc" && doubt {
						d.see("It is not known whether user \"sam\" was created")
					}
					if secret := g.secret(); secret != "" && strings.Contains(d.seen.String()+notes, secret) {
						t.Error("the password was shown")
					}
				})
			}
		}
	}
}

func TestCancellingIsVisible(t *testing.T) {
	for _, key := range []string{"esc", "ctrl+c"} {
		d := newDriver(t)
		d.openList()
		d.toReview("sam")
		reached, release := d.hold("POST", "/Users/*/Policy")
		deleting, finish := d.hold("DELETE", "/Users/*")
		d.press("y")
		d.await("the policy", reached)
		u, _ := d.user("sam")
		d.press(key)
		release()
		d.await("the deletion", deleting)
		d.see("Cancelling.")
		d.see(`removing the new user "sam" (ID ` + u.ID + ")")
		finish()
		if key == "esc" {
			d.see("The new user was already on the server and has been deleted again.")
		} else {
			d.untilEnd()
		}
		if _, ok := d.user("sam"); ok || len(d.u.jobs.leftovers()) != 0 {
			t.Errorf("%s: left behind, %q", key, d.u.jobs.leftovers())
		}
	}
}

func TestALeftoverUserIsNamed(t *testing.T) {
	for _, key := range []string{"esc", "ctrl+c", ""} {
		d := newDriver(t)
		d.openList()
		d.u.limit = 100 * time.Hour
		d.toReview("sam")
		reached, release := d.hold("POST", "/Users/*/Policy")
		d.fake.Fail("POST", "/Users/*/Policy", 500)
		for range 3 {
			d.fake.Fail("DELETE", "/Users/*", 500)
		}
		d.press("y")
		d.await("the policy", reached)
		u, _ := d.user("sam")
		if key != "" {
			d.press(key)
		}
		release()
		if key == "ctrl+c" {
			d.hurry("the end", func() bool { return d.ended })
		} else {
			d.hurry("the failure", func() bool { return d.newUser().step == newFailed })
			d.see(`User "sam" (ID ` + u.ID + ") could not be deleted again")
			d.press("ctrl+c")
			d.untilEnd()
		}
		notes := d.u.jobs.leftovers()
		if len(notes) != 1 || !strings.Contains(notes[0], `"sam" (ID `+u.ID) {
			t.Errorf("%q: notes: %q", key, notes)
		}
	}
}

// TestNotWaitingForTheUndo covers the time limit and a second Ctrl+C.
func TestNotWaitingForTheUndo(t *testing.T) {
	for _, how := range []string{"limit", "second Ctrl+C"} {
		d := newDriver(t)
		d.openList()
		d.toReview("sam")
		reached, release := d.hold("POST", "/Users/*/Policy")
		deleting, _ := d.hold("DELETE", "/Users/*")
		d.press("y")
		d.await("the policy", reached)
		u, _ := d.user("sam")
		d.press("ctrl+c")
		release()
		d.await("the deletion", deleting)
		if how == "limit" {
			d.until("the limit", func() bool { d.clock.Advance(quitLimit); return d.ended })
		} else {
			d.press("ctrl+c")
		}
		d.untilEnd()
		if notes := d.u.jobs.leftovers(); len(notes) != 1 || !strings.Contains(notes[0], `"sam" (ID `+u.ID) {
			t.Errorf("%s: notes: %q", how, notes)
		}
	}
}

func TestQuittingAsTheUserIsReady(t *testing.T) {
	d := newDriver(t)
	d.openList()
	d.toReview("sam")
	d.press("y")
	task := d.newUser().task
	for limit := time.Now().Add(10 * time.Second); task.leftover() == "" || !task.isOver(); time.Sleep(time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("the creation does not end")
		}
	}
	d.send(stopMsg{}) // Before the interface has read the answer.
	d.untilEnd()
	u, _ := d.user("sam")
	notes := d.u.jobs.leftovers()
	if len(notes) != 1 || !strings.Contains(notes[0], "password was not shown. Remove it with: jellyttl revoke "+u.ID) {
		t.Errorf("notes: %q", notes)
	}
}

func TestCancellingTooLateStillShowsTheCard(t *testing.T) {
	d := newDriver(t)
	d.openList()
	d.toReview("sam")
	d.press("y")
	task := d.newUser().task
	for limit := time.Now().Add(10 * time.Second); !task.isOver(); time.Sleep(time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("the creation does not end")
		}
	}
	d.press("esc")
	d.see("It was too late to cancel: the user exists.")
	d.see("Password:")
}

func (t *task) isOver() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ended
}

func TestCreatingWithoutAHealthyService(t *testing.T) {
	var healthy atomic.Bool
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(service.Close)
	d := newDriver(t)
	d.saveWith(app.NewServer{Name: "home", URL: d.fake.URL(), HealthURL: service.URL})
	d.open(80, 24)
	d.see("There are no temporary users yet.")
	d.press("n")
	d.write("sam")
	d.press("enter")
	d.see("How long")
	d.press("enter", "enter", "enter", "enter")
	d.see("Problem: The background service that removes expired users is not healthy: HTTP status 503.")
	d.press("y")
	d.see("press a to go on anyway")
	healthy.Store(true)
	d.press("r")
	d.see("Nothing has been created yet. Create this user?")
	d.seeNot("Problem")
	healthy.Store(false)
	d.press("y") // It is checked again when creating.
	d.see("is not healthy")
	d.press("a")
	d.see("Create the user anyway?")
	d.press("enter") // Means no.
	d.see("press a to go on anyway")
	if _, ok := d.user("sam"); ok {
		t.Fatal("created without a yes")
	}
	d.press("a", "y")
	d.see("Done. Send this to your guest:")
}

func TestProblemsWhileCreating(t *testing.T) {
	d := newDriver(t)
	d.fake.AddLibrary("Movies", "movies")
	d.openList()
	d.press("n")
	d.write("sam")
	d.fake.Fail("GET", "/Users", 503)
	d.press("enter")
	d.see("Problem: The server is unavailable")
	d.press("enter")
	d.see("How long")
	d.fake.Fail("GET", "/Library/MediaFolders", 503)
	d.press("enter", "enter", "down", "enter")
	d.see("Problem: The server is unavailable")
	d.press("enter")
	d.see("0 of 1 ticked")
	d.press("space", "enter")
	d.fake.Fail("GET", "/Users", 503)
	d.press("enter")
	d.see("No user was created.")
	d.press("r")
	d.see("Create this user?")
	// Someone takes the name in the last moment.
	d.fake.AddUser("sam", "pw", false)
	d.press("y")
	d.see("The name is taken by user")
	d.see("Create this user?")
}

func TestLateAnswersWhileCreating(t *testing.T) {
	d := newDriver(t)
	d.openList()
	d.press("n")
	d.write("sam")
	s := d.newUser()
	reached, release := d.hold("GET", "/Users")
	d.press("enter")
	d.await("the check", reached)
	d.see("Checking that the name is free...")
	late := answer{s.call.id, result{}}
	d.press("esc")
	d.send(late)
	if s.step != newName {
		t.Error("a cancelled check went on")
	}
	release()
	d.press("enter")
	d.see("How long")
	d.press("enter", "enter", "enter")
	reached, release = d.hold("GET", "/Users")
	d.press("enter")
	d.await("the review", reached)
	late = answer{s.call.id, result{checked{}, nil}}
	d.press("esc")
	d.send(late)
	d.see("What may sam do?")
	release()
}

// steps are requests with the ID of the user replaced.
func steps(log []fakejellyfin.Request, id string) []string {
	var list []string
	for _, r := range log {
		list = append(list, strings.ReplaceAll(fmt.Sprintf("%s %s %v %s", r.Method, r.Path, r.Query, r.Body), id, "ID"))
	}
	return list
}

func (d *driver) command(args ...string) []fakejellyfin.Request {
	d.t.Helper()
	before := len(d.fake.Requests())
	if code, output := RunCommand(d.dir, d.clock, args...); code != 0 {
		d.t.Fatalf("%q: code %d, %s", args, code, output)
	}
	return d.fake.Requests()[before:]
}

func (d *driver) sameRequests(what string, screens, command []string) {
	d.t.Helper()
	if len(screens) == 0 || !slices.Equal(screens, command) {
		d.t.Errorf("%s: the interface sent\n%s\nand the command\n%s", what, strings.Join(screens, "\n"), strings.Join(command, "\n"))
	}
}

func TestSameRequestsAsTheCommands(t *testing.T) {
	d := newDriver(t)
	library := d.fake.AddLibrary("Movies", "movies")
	d.fake.AddLibrary("Shows", "tvshows")
	d.openList()

	for name, c := range map[string]struct {
		choose  func()
		command []string
	}{
		"plain": {func() { d.press("enter", "enter", "enter", "enter") }, []string{"--ttl", "1d"}},
		"everything changed": {func() {
			d.press("down", "down", "down")
			d.write("2030-01-05 18:00")
			d.press("enter", "down", "enter", "down", "enter")
			d.see("0 of 2 ticked")
			d.press("space", "enter") // Movies.
			d.press("space", "down", "down", "down", "space", "down", "down", "down", "right", "enter")
		}, []string{"--until", "2030-01-05 18:00", "--on-expiry", "disable", "--library", library,
			"--allow", "downloads", "--deny", "transcoding", "--max-sessions", "3"}},
	} {
		d.press("n")
		d.write("sam")
		d.press("enter")
		d.see("How long")
		c.choose()
		d.see("Create this user?")
		before := len(d.fake.Requests())
		d.press("y")
		d.see("Done. Send this")
		log := d.fake.Requests()[before:]
		u, _ := d.user("sam")
		screens := steps(log, u.ID)
		d.fake.RemoveUser(u.ID)
		log = d.command(append([]string{"create", "sam"}, c.command...)...)
		u, _ = d.user("sam")
		d.sameRequests("create, "+name, screens, steps(log, u.ID))
		d.fake.RemoveUser(u.ID)
		d.press("c", "enter")
		d.idle()
	}

	kim := d.addGuest("kim", time.Hour, core.ActionDelete)
	d.press("r")
	d.see("> kim")
	d.press("e")
	d.see("New end:")
	before := len(d.fake.Requests())
	d.press("enter")
	d.see("Done. The new end is saved.")
	screens := steps(d.fake.Requests()[before:], kim)
	d.fake.RemoveUser(kim)
	kim = d.addGuest("kim", time.Hour, core.ActionDelete)
	d.sameRequests("extend", screens, steps(d.command("extend", kim, "--ttl", "1d"), kim))

	d.press("enter")
	d.idle()
	d.see(kim)
	d.press("x")
	d.see("Delete the user kim now?")
	before = len(d.fake.Requests())
	d.press("y")
	d.see("Done. The user was deleted")
	screens = steps(d.fake.Requests()[before:], kim)
	kim = d.addGuest("kim", 25*time.Hour, core.ActionDelete)
	d.sameRequests("revoke", screens, steps(d.command("revoke", kim, "--yes"), kim))
}

func TestTheCardSurvivesASmallWindow(t *testing.T) {
	d := newDriver(t)
	d.openList()
	d.toReview("sam")
	d.press("y")
	d.see("Done. Send this")
	d.send(tea.WindowSizeMsg{Width: 40, Height: 10})
	d.press("enter", "y")
	d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	d.see("Password:")
}
