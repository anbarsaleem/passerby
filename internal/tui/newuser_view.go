package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/policy"
)

const noneChosen = "No library is ticked, so the guest could not see anything. Tick at least one, or go back and choose all libraries."

// switches describes permissions in plain language, by their names.
var switches = map[string]struct {
	short, help string
	more        bool // It gives a guest more than watching.
}{
	"downloads": {"Download files", "The guest can save the original files and keep them after the time is over.", true},
	"livetv":    {"Watch live TV", "Only matters if your server has a TV tuner. The guest can then use it up for others.", false},
	"syncplay":  {"Watch in sync with others", "The guest can join other users who watch together, or start a group, and can then pause or skip for everyone in it.", true},
	"transcoding": {"Convert media when needed", "Without this, some films do not play on some devices. " +
		"Converting uses your server's processor.", false},
	"remote":      {"Connect from outside your home network", "Turn this off for a guest who only watches at your place.", false},
	"preferences": {"Change their own name and password", "The guest can also change settings. The password you send them may then stop working.", true},
}

const moreMark = "MORE THAN WATCHING"

func describeSwitch(p policy.Permission) (short, help string, more bool) {
	if s, ok := switches[p.Name]; ok {
		return s.short, s.help, s.more
	}
	return p.Description, "", true // Unknown, so rather warn.
}

func (s *newUser) keys() []hint {
	stop, back := hint{"ctrl+c", "quit"}, hint{"esc", "go back"}
	next, choose := hint{"enter", "continue"}, hint{"up/down", "choose"}
	switch s.step {
	case newName:
		if s.busy() {
			return []hint{{"esc", "cancel"}, stop}
		}
		return []hint{next, {"esc", "back to the list"}, stop}
	case newTime, newEnding, newScope:
		return []hint{choose, next, back, stop}
	case newPick:
		switch {
		case s.busy() || len(s.libraries) == 0 && s.libraries != nil:
			return []hint{back, stop}
		case s.libraries == nil:
			return []hint{{"enter", "try again"}, back, stop}
		}
		return []hint{choose, {"space", "tick or untick"}, next, {"r", "load again"}, back, stop}
	case newPermissions:
		if s.atSwitch == len(s.on) {
			return []hint{choose, {"left/right", "fewer or more"}, next, back, stop}
		}
		return []hint{choose, {"space", "turn on or off"}, next, back, stop}
	case newReview:
		switch {
		case s.busy():
			return []hint{back, stop}
		case s.anyway:
			return []hint{{"y", "yes, create the user anyway"}, {"n", "no"}, stop}
		case s.checked == nil:
			return []hint{{"r", "check again"}, back, stop}
		case s.checked.unhealthy != "":
			return []hint{{"r", "check again"}, {"a", "go on anyway"}, back, {"up/down", "scroll"}, stop}
		}
		return []hint{{"y", "yes, create the user"}, back, {"up/down", "scroll"}, stop}
	case newBusy:
		if s.cancelled {
			return []hint{stop}
		}
		return []hint{{"esc", "cancel and undo"}, stop}
	case newCard:
		if s.leaving {
			return []hint{{"y", "yes, leave"}, {"n", "no, stay here"}}
		}
		return []hint{{"c", "copy the whole card"}, {"p", "copy only the password"}, {"enter", "done"}}
	}
	return []hint{{"enter", "back to the list"}, stop}
}

func (s *newUser) view(width, height int) string {
	s.height = height
	p := &page{width: width}
	switch s.step {
	case newName:
		s.nameForm.view(p)
		s.viewNameState(p)
	case newTime:
		p.text("How long may " + showName(s.name) + " watch? The time starts when you create the user.")
		p.gap()
		s.time.view(p)
		s.time.viewEnd(p, "Ends:", time.Time{})
	case newEnding:
		p.text("What should happen to the account when the time is over? The guest is signed out in both cases.")
		p.gap()
		s.ending.view(p)
	case newScope:
		p.text("Which libraries may " + showName(s.name) + " see?")
		p.gap()
		s.scope.view(p)
	case newPick:
		s.viewPick(p, height)
	case newPermissions:
		s.viewPermissions(p)
	case newReview:
		return s.viewReview(width, height)
	case newBusy:
		if s.cancelled {
			p.styled(warned, "Cancelling. Please wait until jellyttl has made sure that no user stays behind.")
		} else {
			p.text("Creating the user. This takes a few seconds.")
		}
		p.gap()
		s.task.viewProgress(p)
	case newCard:
		return s.viewCard(width, height)
	case newFailed:
		p.styled(bad, "Please check your server: a user may have been left behind.")
		p.gap()
		p.text(s.problem)
		p.gap()
		p.text("jellyttl shows this message again when you quit.")
		return s.scroll.view(p.lines, height)
	}
	return p.String()
}

func (s *newUser) viewNameState(p *page) {
	name := s.typedName()
	err := app.CheckName(name)
	switch {
	case s.busy():
		p.text("Checking that the name is free...")
	case s.problem != "":
		p.problem(s.problem)
	case name == "":
		p.styled(faint, "Any name that nobody on the server has yet, for example: weekend-guest")
	case err != nil:
		p.styled(bad, "This name cannot be used: "+core.SanitizeTextLimit(err.Error(), maxErrorText)+".")
	}
}

// libraryLabel adds the ID if another library looks the same.
func libraryLabel(all []core.Library, l core.Library) string {
	name, same := showName(l.Name), 0
	for _, other := range all {
		if showName(other.Name) == name {
			same++
		}
	}
	if same > 1 {
		name = ansi.Truncate(name, 24, "…") + " (ID " + core.SanitizeTextLimit(l.ID, maxName) + ")"
	}
	return name
}

func (s *newUser) viewPick(p *page, height int) {
	switch {
	case s.busy():
		p.text("Loading the libraries...")
		return
	case s.libraries == nil:
		p.problem(s.problem)
		return
	case len(s.libraries) == 0:
		p.text("This server has no libraries yet. Go back and choose all libraries: the guest then sees the ones you add later.")
		return
	}
	p.text("Tick the libraries that " + showName(s.name) + " may see. The others stay hidden.")
	p.gap()
	p.problem(s.problem)
	rows := max(1, height-len(p.lines)-2)
	from := max(0, min(s.atLib-rows/2, len(s.libraries)-rows))
	to := min(len(s.libraries), from+rows)
	for i := from; i < to; i++ {
		l := s.libraries[i]
		text := tick(s.ticked[l.ID]) + " " + libraryLabel(s.libraries, l)
		if kind := core.SanitizeTextLimit(l.CollectionType, 20); kind != "" {
			if plain, ok := libraryKinds[kind]; ok {
				kind = plain
			}
			text += " (" + kind + ")"
		}
		choiceLine(p, cell(text, p.width-3), i == s.atLib)
	}
	p.gap()
	p.line(fmt.Sprintf("%d of %d ticked. Showing %d to %d.", len(s.picked()), len(s.libraries), from+1, to))
}

var libraryKinds = map[string]string{
	"tvshows": "TV shows", "homevideos": "home videos", "musicvideos": "music videos", "boxsets": "collections",
}

func tick(on bool) string {
	if on {
		return "[x]"
	}
	return "[ ]"
}

func (s *newUser) viewPermissions(p *page) {
	p.text("What may " + showName(s.name) + " do? The usual choice for a guest is already set.")
	p.gap()
	help, warning := "", ""
	for i, permission := range policy.Permissions() {
		short, about, more := describeSwitch(permission)
		text := cell(tick(s.on[i])+" "+short, 46)
		if more {
			text += moreMark
		}
		choiceLine(p, text, i == s.atSwitch)
		if i == s.atSwitch {
			help = about
		}
		if more && s.on[i] {
			warning = "Warning: this guest gets more than watching."
		}
	}
	devices := s.atSwitch == len(s.on)
	number := fmt.Sprintf("    Devices that can be signed in at once: %d", s.devices)
	if devices {
		number = fmt.Sprintf("    Devices that can be signed in at once: < %d >", s.devices)
		help = "Use the left and right arrow keys to change the number. One household often needs two."
	}
	choiceLine(p, number, devices)
	p.gap()
	p.text(help)
	if warning != "" {
		p.styled(warned, warning)
	}
}

// phrases puts what policy.Describe reports in words that follow "can".
var phrases = map[string]string{
	"Administrator":                          "manage the server",
	"Play media":                             "watch and listen",
	"Download files":                         "download files",
	"Edit or delete media":                   "change or delete media",
	"Control other users' devices":           "control other users' devices",
	"Live TV":                                "watch live TV",
	"SyncPlay groups":                        "watch in sync with others",
	"Transcoding":                            "have media converted for their device",
	"Connect from outside the local network": "connect from outside your home network",
	"Change own settings, name and password": "change their own settings, name and password",
}

// abilities sorts what the policy says into what the guest can and cannot do.
func abilities(lines []policy.Line) (can, cannot []string) {
	for _, line := range lines {
		text, ok := phrases[line.Label]
		switch {
		case ok && line.Value == "no":
			cannot = append(cannot, text)
		case ok && line.Value == "unknown":
			can = append(can, "perhaps "+text)
		case ok:
			can = append(can, text)
		case line.Label == "Sessions at once":
			can = append(can, "be signed in on "+deviceCount(line.Value)+" at once")
		}
	}
	return can, cannot
}

func deviceCount(n string) string {
	if n == "1" {
		return "1 device"
	}
	return n + " devices"
}

// reviewLines says in plain language what will be created.
func reviewLines(p *page, clock core.Clock, c *choices, planned checked) {
	row := func(label, text string) { p.item(cell(label, 10), text) }
	row("Name", core.SanitizeText(planned.Guest.Name))
	end, err := c.limit.End(time.Time{}, clock.Now()) // Moves on while the person reads.
	if err != nil {
		row("Until", "not possible any more: "+core.SanitizeTextLimit(err.Error(), maxErrorText))
	} else {
		then := ". Then the account is deleted."
		if planned.Guest.OnExpiry == core.ActionDisable {
			then = ". Then the account is disabled, not deleted."
		}
		row("Until", endText(clock, end)+then)
	}
	row("Libraries", c.libraryText())
	can, cannot := abilities(planned.Guest.Permissions)
	row("Can", strings.Join(can, ", "))
	row("Cannot", strings.Join(cannot, ", "))
}

func (c *choices) libraryText() string {
	if !c.some {
		return "all, also ones that are added later"
	}
	var names []string
	for _, l := range c.picked() {
		names = append(names, libraryLabel(c.libraries, l))
	}
	return fmt.Sprintf("only %d of %d: %s", len(names), len(c.libraries), strings.Join(names, ", "))
}

func (s *newUser) viewReview(width, height int) string {
	top, bottom := &page{width: width}, &page{width: width}
	if s.checked == nil {
		if s.busy() {
			top.text("Checking your choices with the server. Nothing is created yet...")
		} else {
			s.viewOutcome(top)
			top.text("No user was created. Go back to change something, or press r to check again.")
		}
		return top.String()
	}
	reviewLines(top, s.u.opts.Clock, &s.choices, *s.checked)
	bottom.gap()
	s.viewOutcome(bottom)
	switch {
	case s.anyway:
		for _, warning := range s.checked.Warnings {
			bottom.styled(warned, "Warning: "+warning+".")
		}
		bottom.styled(bold, "The guest may keep access after the time is over. Create the user anyway?")
	case s.checked.unhealthy != "":
		bottom.styled(bad, "Problem: "+s.checked.unhealthy)
		bottom.styled(bold, "Start \"jellyttl serve\" and press r to check again, or press a to go on anyway.")
	default:
		for _, warning := range s.checked.Warnings {
			bottom.styled(warned, "Warning: "+warning+".")
			bottom.gap()
		}
		bottom.styled(bold, "Nothing has been created yet. Create this user?")
	}
	return s.scroll.pinned(top.lines, bottom.lines, height)
}

func (s *newUser) viewOutcome(p *page) {
	if s.notice != "" {
		p.text(s.notice)
	}
	if s.problem != "" {
		p.styled(bad, "Problem: "+s.problem)
	}
}

func (s *newUser) viewCard(width, height int) string {
	top, bottom := &page{width: width}, &page{width: width}
	if s.cancelled {
		top.styled(warned, "It was too late to cancel: the user exists. To remove it, press x in the list.")
	}
	top.styled(good.Bold(true), "Done. Send this to your guest:")
	top.gap()
	for _, line := range cardLines(s.u.opts.Clock, s.created) {
		top.item("  "+line[0], line[1])
	}
	top.gap()
	top.styled(faint, "User ID, only for you: "+core.SanitizeText(s.created.Guest.ID))
	for _, warning := range s.created.Warnings {
		top.styled(warned, "Warning: "+warning+".")
	}
	bottom.gap()
	switch {
	case s.leaving:
		bottom.styled(warned, "You have not copied anything here, and the password cannot be shown again.")
		bottom.styled(bold, "Leave anyway?")
	case s.copied != "":
		bottom.text(s.copied + " was sent to your clipboard, if your terminal allows that. " +
			"Paste it somewhere to be sure, because the password cannot be shown again.")
	default:
		bottom.styled(lipgloss.NewStyle().Bold(true), "The password is only shown now. Nobody can show it again later, so copy it before you leave.")
	}
	return s.scroll.pinned(top.lines, bottom.lines, height)
}
