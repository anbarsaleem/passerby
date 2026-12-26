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
		case s.full:
			return []hint{{"up/down", "scroll"}, {"esc", "back to the question"}, stop}
		case s.anyway:
			return []hint{{"y", "yes, create the user anyway"}, {"n", "no"}, {"l", "show everything"}, stop}
		case s.checked == nil:
			return []hint{{"r", "check again"}, back, stop}
		case s.checked.unhealthy != "":
			return []hint{{"r", "check again"}, {"a", "go on anyway"}, {"l", "show everything"}, back, stop}
		}
		return []hint{{"y", "yes, create the user"}, {"l", "show everything"}, back, stop}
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
var phrases = map[string]struct {
	text string
	more bool // It is more than watching.
}{
	"Administrator":                          {"manage the server", true},
	"Play media":                             {"watch and listen", false},
	"Download files":                         {"download files", true},
	"Edit or delete media":                   {"change or delete media", true},
	"Control other users' devices":           {"control other users' devices", true},
	"Live TV":                                {"watch live TV", false},
	"SyncPlay groups":                        {"watch in sync with others", true},
	"Transcoding":                            {"have media converted for their device", false},
	"Connect from outside the local network": {"connect from outside your home network", false},
	"Change own settings, name and password": {"change their own settings, name and password", true},
}

// abilities sorts what the policy says. more is what goes beyond watching.
func abilities(lines []policy.Line) (can, more, cannot []string) {
	for _, line := range lines {
		phrase, ok := phrases[line.Label]
		text := phrase.text
		if line.Value == "unknown" {
			text = "perhaps " + text
		}
		switch {
		case ok && line.Value == "no":
			cannot = append(cannot, text)
		case ok && phrase.more:
			more = append(more, text)
		case ok:
			can = append(can, text)
		case line.Label == "Sessions at once":
			can = append(can, "be signed in on "+deviceCount(line.Value)+" at once")
		}
	}
	return can, more, cannot
}

func deviceCount(n string) string {
	if n == "1" {
		return "1 device"
	}
	return n + " devices"
}

func reviewRow(p *page, label, text string) { p.item(cell(label, 10), text) }

// reviewLines says what matters most, in few lines.
func reviewLines(p *page, clock core.Clock, c *choices, planned checked) {
	room := p.width - 11
	reviewRow(p, "Name", ansi.Truncate(core.SanitizeText(planned.Guest.Name), room, "…"))
	end, err := c.limit.End(time.Time{}, clock.Now()) // Moves on while the person reads.
	then := ", then deleted"
	if planned.Guest.OnExpiry == core.ActionDisable {
		then = ", then disabled"
	}
	if err != nil {
		p.styled(bad, "Not possible any more: "+core.SanitizeTextLimit(err.Error(), 2*maxName))
	} else {
		reviewRow(p, "Until", endText(clock, end)+then)
	}
	can, more, _ := abilities(planned.Guest.Permissions)
	reviewRow(p, "Can", strings.Join(can, ", "))
	if len(more) > 0 {
		p.styled(warned, moreMark+": "+strings.Join(more, ", "))
	}
	reviewRow(p, "Libraries", c.libraryText(room))
}

func cannotLines(p *page, planned checked) {
	_, _, cannot := abilities(planned.Guest.Permissions)
	reviewRow(p, "Cannot", strings.Join(cannot, ", "))
}

// libraryText is one line of at most room cells.
func (c *choices) libraryText(room int) string {
	if !c.some {
		return "all, also ones that are added later"
	}
	picked := c.picked()
	if len(picked) == len(c.libraries) {
		return fmt.Sprintf("all that exist now (%d), but none that is added later", len(picked))
	}
	start := fmt.Sprintf("only %d of %d: ", len(picked), len(c.libraries))
	text := start
	for i, l := range picked {
		text += ansi.Truncate(showName(l.Name), 24, "…")
		if i == len(picked)-1 {
			break
		}
		next := ansi.StringWidth(ansi.Truncate(showName(picked[i+1].Name), 24, "…"))
		if ansi.StringWidth(text)+2+next+len(" and 9999 more") > room {
			return text + fmt.Sprintf(" and %d more", len(picked)-1-i)
		}
		text += ", "
	}
	return text
}

func (c *choices) allLibraries(p *page) {
	for _, l := range c.picked() {
		p.item("-", libraryLabel(c.libraries, l))
	}
}

// viewReview always shows what the guest can do and the question. If something
// else has no room, it says so next to the question.
func (s *newUser) viewReview(width, height int) string {
	top, said, question := &page{width: width}, &page{width: width}, &page{width: width}
	s.viewOutcome(said)
	if s.checked == nil {
		if s.busy() {
			top.text("Checking your choices with the server. Nothing is created yet...")
			return top.String()
		}
		said.text("No user was created. Go back to change something, or press r to check again.")
		return said.String()
	}
	if s.checked.unhealthy != "" && !s.anyway {
		said.styled(bad, "Problem: "+s.checked.unhealthy)
	} else {
		for _, warning := range s.checked.Warnings {
			said.styled(warned, "Warning: "+warning+".")
		}
	}
	reviewLines(top, s.u.opts.Clock, &s.choices, *s.checked)
	cannot := &page{width: width}
	cannotLines(cannot, *s.checked)

	if s.full {
		full := &page{width: width}
		reviewRow(full, "Name", core.SanitizeText(s.checked.Guest.Name))
		full.lines = append(full.lines, top.lines[1:]...)
		full.lines = append(full.lines, cannot.lines...)
		full.gap()
		full.lines = append(full.lines, said.lines...)
		if s.some {
			full.gap()
			full.styled(bold, "The libraries that the guest can see")
			s.allLibraries(full)
		}
		return s.scroll.view(full.lines, height)
	}

	switch {
	case s.anyway:
		question.styled(bold, "The guest may keep access after the time is over. Create the user anyway?")
	case s.checked.unhealthy != "":
		question.styled(bold, "Start \"jellyttl serve\" and press r to check again, or press a to go on anyway.")
	default:
		question.styled(bold, "Nothing has been created yet. Create this user?")
	}
	room := height - len(top.lines) - len(question.lines) - 1
	if len(said.lines) > 0 {
		room-- // A gap.
	}
	if len(cannot.lines)+len(said.lines) <= room {
		top.lines = append(top.lines, cannot.lines...)
	} else {
		question.lines = append([]string{warned.Render("Not everything fits here. Press l to read the rest first.")}, question.lines...)
		said.lines = said.lines[:max(0, min(len(said.lines), room-1))]
	}
	if len(said.lines) > 0 {
		top.gap()
		top.lines = append(top.lines, said.lines...)
	}
	top.gap()
	return strings.Join(append(top.lines, question.lines...), "\n")
}

func (s *newUser) viewOutcome(p *page) {
	if s.notice != "" {
		p.text(s.notice)
	}
	if s.problem != "" {
		p.styled(bad, "Problem: "+s.problem)
	}
}

const localAddress = "Guests outside this network probably cannot use this address. To save the server's public one,"

func (s *newUser) viewCard(width, height int) string {
	if s.task != nil && s.copied == "" {
		s.task.shown()
	}
	top, bottom := &page{width: width}, &page{width: width}
	if s.cancelled {
		top.styled(warned, "It was too late to cancel: the user exists. To remove it, press x in the list.")
	}
	top.styled(good.Bold(true), "Done. Send this to your guest:")
	top.gap()
	for i, line := range cardLines(s.u.opts.Clock, s.created) {
		top.item("  "+line[0], line[1])
		if i == 0 && app.LocalAddress(s.created.Address) {
			top.styled(warned, localAddress+" press a in the list.")
		}
	}
	top.gap()
	for _, warning := range s.created.Warnings {
		top.styled(warned, "Warning: "+warning+".")
	}
	top.styled(faint, "User ID, only for you: "+core.SanitizeText(s.created.Guest.ID))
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
