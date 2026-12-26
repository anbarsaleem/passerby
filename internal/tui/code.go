package tui

import "strings"

// digits are five rows high and four cells wide.
var digits = map[rune][5]string{
	'0': {"████", "█  █", "█  █", "█  █", "████"},
	'1': {"  █ ", " ██ ", "  █ ", "  █ ", " ███"},
	'2': {"████", "   █", "████", "█   ", "████"},
	'3': {"████", "   █", " ███", "   █", "████"},
	'4': {"█  █", "█  █", "████", "   █", "   █"},
	'5': {"████", "█   ", "████", "   █", "████"},
	'6': {"████", "█   ", "████", "█  █", "████"},
	'7': {"████", "   █", "  █ ", " █  ", " █  "},
	'8': {"████", "█  █", "████", "█  █", "████"},
	'9': {"████", "█  █", "████", "   █", "████"},
}

// largeCode draws a code in big digits. It returns nil if the code has anything
// else in it or does not fit.
func largeCode(code string, width int) []string {
	rows := make([]string, 5)
	for _, r := range code {
		shape, ok := digits[r]
		if !ok {
			return nil
		}
		for i := range rows {
			rows[i] += shape[i] + "  "
		}
	}
	if code == "" || len(code)*6 > width {
		return nil
	}
	return rows
}

// spaced puts a space between all characters, so that a code is easy to read.
func spaced(code string) string { return strings.Join(strings.Split(code, ""), " ") }
