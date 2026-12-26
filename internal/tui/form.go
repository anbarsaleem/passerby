package tui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/passerby/internal/core"
)

const maxInput = 4096

type field struct {
	label, hint string
	input       textinput.Model
}

// form is a column of text fields.
type form struct {
	fields []field
	focus  int
}

func newField(label, hint, value string, secret bool) field {
	in := textinput.New()
	in.Prompt = "> "
	in.CharLimit = maxInput
	// The terminal's own paste works. This one would run other programs.
	in.KeyMap.Paste.SetEnabled(false)
	styles := in.Styles()
	styles.Cursor.Blink = false
	styles.Focused, styles.Blurred = textinput.StyleState{}, textinput.StyleState{}
	in.SetStyles(styles)
	if secret {
		in.EchoMode = textinput.EchoPassword
	}
	in.SetValue(value)
	return field{label, hint, in}
}

func newForm(fields ...field) form {
	f := form{fields: fields}
	f.move(0)
	return f
}

func (f *form) move(by int) {
	f.focus = (f.focus + by + len(f.fields)) % len(f.fields)
	for i := range f.fields {
		if i == f.focus {
			_ = f.fields[i].input.Focus() // Only a command to blink the cursor.
		} else {
			f.fields[i].input.Blur()
		}
	}
}

// update reports whether the form was submitted, with Enter on the last field.
func (f *form) update(msg tea.Msg) (submitted bool) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "tab", "down":
			f.move(1)
			return false
		case "shift+tab", "up":
			f.move(-1)
			return false
		case "enter":
			if f.focus == len(f.fields)-1 {
				return true
			}
			f.move(1)
			return false
		}
	}
	if paste, ok := msg.(tea.PasteMsg); ok {
		// Copied text often ends in a line break, which would become a space.
		msg = tea.PasteMsg{Content: strings.Trim(paste.Content, "\r\n")}
	}
	f.fields[f.focus].input, _ = f.fields[f.focus].input.Update(msg)
	return false
}

func (f *form) value(i int) string { return f.fields[i].input.Value() }

// takeSecret empties the field.
func (f *form) takeSecret(i int) core.Secret {
	secret := core.NewSecret(f.value(i))
	f.fields[i].input.Reset()
	return secret
}

func (f *form) view(p *page) {
	for i := range f.fields {
		field := &f.fields[i]
		field.input.SetWidth(p.width - 4)
		if i == f.focus {
			p.line(bold.Render(field.label))
		} else {
			p.line(field.label)
		}
		if field.hint != "" {
			p.styled(faint, field.hint)
		}
		p.line(field.input.View())
		p.gap()
	}
}

func (f *form) keys() []hint {
	if len(f.fields) == 1 {
		return []hint{{"enter", "continue"}}
	}
	return []hint{{"tab", "next field"}, {"enter", "continue"}}
}
