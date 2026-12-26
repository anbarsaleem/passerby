package tui

import tea "charm.land/bubbletea/v2"

type help struct {
	u      *ui
	scroll scroller
	height int
}

func (s *help) title() string  { return "Help" }
func (s *help) start() tea.Cmd { return nil }
func (s *help) close()         {}

func (s *help) update(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok || s.scroll.key(key.String(), max(1, s.height-3)) {
		return nil
	}
	switch key.String() {
	case "esc", "enter", "?":
		return s.u.pop()
	case "q":
		return s.u.quit()
	}
	return nil
}

func (s *help) keys() []hint {
	return []hint{{"esc", "back to the list"}, {"up/down", "scroll"}, {"q", "quit"}}
}

func (s *help) view(width, height int) string {
	s.height = height
	p := &page{width: width}
	helpText(p)
	return s.scroll.view(p.lines, height)
}

func helpText(p *page) {
	p.text("passerby gives someone a Jellyfin account that is for watching, not for managing the server, and that ends by itself.")
	p.gap()
	p.styled(bold, "The background service")
	serviceHelp(p)
	p.gap()
	p.text("This screen can only check the service if it knows its health address. " +
		"To set the address, go back to the list, press s, then h.")
	p.gap()
	p.styled(bold, "What the status of a user means")
	for _, x := range [][2]string{
		{"active", "The user can sign in and watch until the time runs out."},
		{"OVERDUE", "The time is over but the account is still there. The background service is probably not running."},
		{"locked", "Jellyfin disabled the account after too many wrong passwords. You can unlock it with u."},
		{"disabled", "The account exists but cannot sign in."},
		{"DAMAGED", "The note that says when the account ends cannot be trusted. passerby leaves the account alone, so check it yourself."},
		{"UNREADABLE", "The account's settings cannot be read. passerby leaves it alone, so check it yourself."},
		{"ADMINISTRATOR", "Someone made this user an administrator. passerby leaves it alone, so check it yourself."},
	} {
		p.item(cell(x[0], 14), x[1])
	}
	p.gap()
	p.styled(bold, "Good to know")
	p.item("-", "Only users that passerby created are listed. It never touches other accounts.")
	p.item("-", "Guests can still change what is their own, such as favourites, played marks and playlists.")
	p.item("-", "A guest who has too many devices can sign in again after you sign out all of them: open the details and press o.")
	p.item("-", "The list refreshes every 15 seconds.")
	p.item("-", "Everything here also works as a command, see \"passerby help\".")
	p.item("-", "\"passerby tui --accessible\" uses plain questions and answers, for screen readers.")
}
