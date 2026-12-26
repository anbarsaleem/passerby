package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
)

// quitLimit is a little more than package app needs to sign a new token out.
const quitLimit = 12 * time.Second

// Options is what the interface needs from outside.
type Options struct {
	Store   *config.Store
	Clock   core.Clock
	Version string
	// Server is the saved server to open. Empty means the default one.
	Server  string
	In      io.Reader
	Out     io.Writer
	NoColor bool
}

// Run shows the full-screen interface until the person quits or ctx ends. The
// warnings are for after that, when the terminal is back to normal.
func Run(ctx context.Context, opts Options) (warnings []string, err error) {
	u := newUI(ctx, opts)
	defer u.cancel()
	profile := colorprofile.ANSI
	if opts.NoColor {
		profile = colorprofile.ASCII
	}
	program := tea.NewProgram(u, tea.WithInput(opts.In), tea.WithOutput(opts.Out),
		tea.WithoutSignalHandler(), tea.WithColorProfile(profile))
	u.send = program.Send
	stop := context.AfterFunc(ctx, func() { program.Send(stopMsg{}) })
	defer stop()
	defer killOnSecondSignal(program)()

	_, err = program.Run()
	// The program may have ended by itself, for example with the terminal.
	u.cancel()
	if !u.forced {
		u.jobs.wait(opts.Clock, u.limit)
	}
	warnings = u.jobs.leftovers()
	switch {
	case u.crash != nil:
		return warnings, u.crash
	case ctx.Err() != nil:
		return warnings, ctx.Err()
	case errors.Is(err, tea.ErrProgramKilled) && !errors.Is(err, tea.ErrProgramPanic):
		return warnings, context.Canceled
	}
	return warnings, err
}

// killOnSecondSignal keeps a second signal from ending the process while the
// terminal is still in raw mode. The first one ends the context of Run.
func killOnSecondSignal(program *tea.Program) (stop func()) {
	signals, done := make(chan os.Signal, 2), make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		for range 2 {
			select {
			case <-signals:
			case <-done:
				return
			}
		}
		program.Kill()
	}()
	return func() {
		signal.Stop(signals)
		close(done)
	}
}

// screen is one page. Only the top one gets keys and ticks. Answers to requests
// go to all of them, see call.
type screen interface {
	title() string
	// start runs once, when the screen opens.
	start() tea.Cmd
	update(msg tea.Msg) tea.Cmd
	// view returns at most height lines of at most width cells.
	view(width, height int) string
	keys() []hint
	// close cancels the screen's requests.
	close()
}

// hint is a key and what it does, for the bottom of the screen.
type hint struct{ key, does string }

// holder is a screen that may want to ask something before Ctrl+C quits.
type holder interface {
	// unseen is true while leaving would lose something.
	unseen() bool
	// asked is true while the question of hold waits.
	asked() bool
	// hold asks and reports whether to stay for now.
	hold() bool
}

type (
	tickMsg    struct{}
	redrawMsg  struct{} // A running task has something new to say.
	stopMsg    struct{} // The context of Run ended.
	quitNowMsg struct{}
	crashMsg   struct{ err error }
)

// ui is the Bubble Tea model: a stack of screens inside a frame.
type ui struct {
	opts   Options
	ctx    context.Context
	cancel context.CancelFunc
	jobs   jobs
	lastID int

	stack         []screen
	width, height int

	limit    time.Duration // How long quitting may take.
	quitting bool
	forced   bool // The person did not want to wait.
	crash    error

	send     func(tea.Msg)                                                                 // Safe in any goroutine.
	beginAdd func(context.Context, app.SignInDeps, app.NewServer) (*app.SignInFlow, error) // Tests replace it.
}

func newUI(ctx context.Context, opts Options) *ui {
	u := &ui{opts: opts, limit: quitLimit, beginAdd: app.BeginAdd, send: func(tea.Msg) {}}
	// Not a child of ctx, so that an ending goes through quit.
	u.ctx, u.cancel = context.WithCancel(context.WithoutCancel(ctx))
	u.jobs.ctx, u.jobs.clock = u.ctx, opts.Clock
	u.stack = []screen{u.firstScreen()}
	return u
}

func (u *ui) firstScreen() screen {
	name := u.opts.Server
	if name == "" {
		if server, err := u.opts.Store.Default(); err == nil {
			name = server.Name
		}
	}
	switch {
	case name != "":
		return newUsers(u, name)
	case len(u.opts.Store.Servers()) > 0:
		return newServers(u, "")
	}
	return newSetup(u)
}

func (u *ui) top() screen { return u.stack[len(u.stack)-1] }

func (u *ui) push(s screen) tea.Cmd {
	u.stack = append(u.stack, s)
	return s.start()
}

func (u *ui) pop() tea.Cmd {
	if len(u.stack) > 1 {
		u.top().close()
		u.stack = u.stack[:len(u.stack)-1]
	}
	return nil
}

// back returns to the list of users and refreshes it. A selected ID may be empty.
func (u *ui) back(selected string) tea.Cmd {
	cmd := u.pop()
	list, ok := u.top().(*users)
	if !ok {
		return cmd
	}
	if selected != "" {
		list.selected = selected
	}
	return list.refresh()
}

// reset closes everything and opens s.
func (u *ui) reset(s screen) tea.Cmd {
	for _, old := range u.stack {
		old.close()
	}
	u.stack = nil
	return u.push(s)
}

// quit cancels everything and waits for sign-outs. A second call does not wait.
func (u *ui) quit() tea.Cmd {
	if u.quitting {
		u.forced = true
		return tea.Quit
	}
	u.quitting = true
	u.cancel()
	return func() tea.Msg {
		u.jobs.wait(u.opts.Clock, u.limit)
		return quitNowMsg{}
	}
}

func (u *ui) tick() tea.Cmd {
	return func() tea.Msg {
		timer := u.opts.Clock.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-timer.C():
			return tickMsg{}
		case <-u.ctx.Done():
			return nil
		}
	}
}

// Init implements tea.Model.
func (u *ui) Init() tea.Cmd { return guard(tea.Batch(u.tick(), u.top().start())) }

// Update implements tea.Model.
func (u *ui) Update(msg tea.Msg) (model tea.Model, cmd tea.Cmd) {
	defer func() {
		if r := recover(); r != nil {
			model, cmd = u, u.crashed(crashError(r))
		}
	}()
	return u, guard(u.update(msg))
}

func (u *ui) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		u.width, u.height = msg.Width, msg.Height
		return nil
	case crashMsg:
		return u.crashed(msg.err)
	case quitNowMsg:
		return tea.Quit
	case stopMsg:
		if u.quitting {
			return nil
		}
		return u.quit()
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			if top, ok := u.top().(holder); ok && !u.quitting && u.canAsk() && top.hold() {
				return nil
			}
			return u.quit()
		}
		if u.quitting || u.tooSmall() {
			return nil
		}
	case tea.PasteMsg:
		if u.tooSmall() {
			return nil
		}
	case tickMsg:
		return tea.Batch(u.tick(), u.top().update(msg))
	case answer:
		var cmds []tea.Cmd
		for _, s := range u.stack {
			cmds = append(cmds, s.update(msg))
		}
		return tea.Batch(cmds...)
	}
	if u.quitting {
		return nil
	}
	return u.top().update(msg)
}

func (u *ui) crashed(err error) tea.Cmd {
	if u.crash == nil {
		u.crash = err
	}
	if u.quitting {
		return nil
	}
	return u.quit()
}

// guard turns a panic in a command into a message. Bubble Tea would print a
// stack trace.
func guard(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() (msg tea.Msg) {
		defer func() {
			if r := recover(); r != nil {
				msg = crashMsg{crashError(r)}
			}
		}()
		msg = cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for i := range batch {
				batch[i] = guard(batch[i])
			}
		}
		return msg
	}
}

// crashError describes a panic by its place. Call it from the deferred function.
func crashError(r any) error {
	place := "an unknown place"
	callers := make([]uintptr, 32)
	frames := runtime.CallersFrames(callers[:runtime.Callers(3, callers)])
	for {
		frame, more := frames.Next()
		if strings.Contains(frame.Function, "/passerby/") {
			place = fmt.Sprintf("%s line %d", frame.Function[strings.LastIndex(frame.Function, "/")+1:], frame.Line)
			break
		}
		if !more {
			break
		}
	}
	what := "unexpected state"
	if err, ok := r.(runtime.Error); ok { // Any other value could hold anything.
		what = err.Error()
	}
	return fmt.Errorf("the interface stopped because of a bug in passerby, please report it: %s, in %s", what, place)
}

// answer is the result of the call with this ID.
type answer struct {
	id    int
	value any
}

// call is one request at a time. An answer that is no longer wanted is ignored.
type call struct {
	id     int
	cancel context.CancelFunc
}

// run starts work and gives up on the request before it.
func (u *ui) run(c *call, work func(context.Context) any) tea.Cmd {
	c.stop()
	u.lastID++
	id := u.lastID
	ctx, cancel := context.WithCancel(u.ctx)
	c.id, c.cancel = id, cancel
	return func() tea.Msg {
		defer cancel()
		if !u.jobs.begin() {
			return nil
		}
		defer u.jobs.done()
		return answer{id, work(ctx)}
	}
}

func (c *call) active() bool { return c.id != 0 }

// abort cancels the request but still takes its answer.
func (c *call) abort() {
	if c.cancel != nil {
		c.cancel()
	}
}

func (c *call) stop() {
	c.abort()
	c.id = 0
}

func (c *call) take(msg tea.Msg) (any, bool) {
	a, ok := msg.(answer)
	if !ok || c.id == 0 || a.id != c.id {
		return nil, false
	}
	c.id = 0
	return a.value, true
}

// jobs counts running requests, so that quitting can wait for them.
type jobs struct {
	ctx   context.Context
	clock core.Clock

	mu      sync.Mutex
	group   sync.WaitGroup
	signIns int
	// shownUntil is when the code in use expires, openUntil when one does that was
	// left, perhaps without an approval.
	shownUntil, openUntil time.Time
	signedIn              bool // Since the last code was shown.
	tasks                 []*task
	notes                 []string
}

// begin returns false if it is too late to start.
func (j *jobs) begin() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ctx.Err() != nil {
		return false
	}
	j.group.Add(1)
	return true
}

func (j *jobs) done() { j.group.Done() }

// signIn runs work that may get a new token. If nobody will see its error any
// more, a token that was left behind becomes a note. codeUntil is when its Quick
// Connect code expires, or zero.
func (j *jobs) signIn(codeUntil time.Time, work func() (app.SignedIn, error)) (app.SignedIn, error) {
	j.mu.Lock()
	j.signIns++
	j.mu.Unlock()
	result, err := work()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.signIns--
	j.signedIn = j.signedIn || err == nil
	if !codeUntil.IsZero() {
		j.shownUntil = time.Time{}
		switch {
		case errors.Is(err, app.ErrQuickConnectExpired): // The earlier one was older.
			j.openUntil = time.Time{}
		case leavesCode(err), errors.Is(err, app.ErrMayBeSignedIn) && j.ctx.Err() == nil: // Or its own note says so.
			j.openUntil = codeUntil
		}
	}
	if j.ctx.Err() != nil && leavesToken(err) {
		j.notes = append(j.notes, core.SanitizeTextLimit(err.Error(), maxErrorText))
	}
	return result, err
}

// wait returns when all requests have ended or the limit is over. Cancel the
// context first.
func (j *jobs) wait(clock core.Clock, limit time.Duration) {
	idle := make(chan struct{})
	go func() {
		// The lock makes sure that nothing begins from here on.
		j.mu.Lock()
		j.mu.Unlock() //nolint:staticcheck // See above.
		j.group.Wait()
		close(idle)
	}()
	timer := clock.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-idle:
	case <-timer.C():
	}
}

func (j *jobs) signingIn() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.signIns > 0
}

func (j *jobs) codeShown(expires time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.shownUntil, j.signedIn = expires, false
}

func (j *jobs) leftovers() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	notes := slices.Clone(j.notes)
	for _, t := range j.tasks {
		if text := t.leftover(); text != "" {
			notes = append(notes, text)
		}
	}
	if now := j.clock.Now(); now.Before(j.shownUntil) || now.Before(j.openUntil) {
		if j.signedIn { // The new device is the right one.
			notes = append(notes, "an earlier Quick Connect code still works for some minutes: do not approve it any more")
		} else {
			notes = append(notes, app.ErrCodeStillOpen.Error())
		}
	}
	if j.signIns > 0 {
		return append(notes, "a sign-in was interrupted before it could be undone: "+
			"if the server's dashboard shows a new device \"passerby\", remove it")
	}
	return notes
}

// leavesCode is true if a code that nobody has approved yet still works.
func leavesCode(err error) bool { return errors.Is(err, app.ErrCodeStillOpen) }

func leavesToken(err error) bool {
	return errors.Is(err, app.ErrStillSignedIn) || errors.Is(err, core.ErrOutcomeUnknown)
}
