package core

import (
	"strings"
	"unicode"
)

const (
	// maxTextRunes is plenty for a user, device or client name.
	maxTextRunes = 256
	// maxTextInput bounds the work done on hostile input.
	maxTextInput = 64 << 10
)

// SanitizeText makes text from a server or another person safe to show on one
// line of a terminal. It removes ANSI escape sequences, control characters and
// invisible characters, including those that reorder text. Line
// breaks and tabs become spaces. Long text is cut and ends in "…".
//
// It is for display only. Different names can give the same result, so never use
// it to identify or compare anything, and show an ID where a person must choose.
func SanitizeText(s string) string { return SanitizeTextLimit(s, maxTextRunes) }

// SanitizeTextLimit is SanitizeText with a limit in characters, for text such as
// error messages that needs more room. A limit below 1 gives an empty string.
func SanitizeTextLimit(s string, limit int) string {
	if limit < 1 {
		return ""
	}
	cut := len(s) > maxTextInput
	if cut {
		s = s[:maxTextInput]
	}
	in := []rune(s) // Invalid UTF-8 becomes U+FFFD.

	out := make([]rune, 0, min(len(in), limit))
	for i := 0; i < len(in); {
		if n := escapeLen(in[i:]); n > 0 {
			i += n
			continue
		}
		r := in[i]
		i++
		switch {
		case r == '\n', r == '\r', r == '\t', r == '\u2028', r == '\u2029':
			r = ' '
		case !printable(r):
			continue
		}
		if len(out) == limit {
			cut = true
			break
		}
		out = append(out, r)
	}
	if cut {
		out = append(out[:min(len(out), limit-1)], '…')
	}
	return strings.TrimSpace(string(out))
}

// printable reports whether r may be shown. It drops everything that has no
// visible form, because such characters can hide in a name or reorder it. That
// includes joiners and variation selectors, so some emoji appear as their parts.
func printable(r rune) bool {
	switch r {
	case '\u2800', '\U00016fe4', '\U0001d159': // Blank, but not classed as ignorable.
		return false
	}
	return !unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs,
		unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// maxSequence is far longer than any real title or link sequence. Without a
// limit, many unfinished sequences would each scan the rest of the text.
const maxSequence = 1024

// escapeLen returns the length of the escape sequence at the start of in, or 0
// if there is none. An unfinished sequence loses only its introducer, so it
// cannot be used to hide the text after it.
func escapeLen(in []rune) int {
	const esc = '\u001b'
	kind, start := in[0], 1
	if kind == esc {
		if len(in) == 1 {
			return 1
		}
		kind, start = in[1], 2
		if kind >= '@' && kind <= '_' {
			kind += 0x40 // The two-character form of a C1 control.
		} else if kind >= ' ' && kind <= '/' {
			// Intermediate bytes, then one final byte, such as a charset switch.
			i := start
			for i < len(in) && i < maxSequence && in[i] >= ' ' && in[i] <= '/' {
				i++
			}
			if i < len(in) && in[i] >= '0' && in[i] <= '~' {
				return i + 1
			}
			return start
		} else if kind >= '0' && kind <= '~' {
			return start
		} else {
			return 1 // Not a sequence: drop the escape, look at the rest again.
		}
	}
	switch kind {
	case '\u009b': // CSI: parameters, then a final byte.
		for i := start; i < len(in) && i < maxSequence; i++ {
			if in[i] >= '@' && in[i] <= '~' {
				return i + 1
			}
			if in[i] < ' ' || in[i] > '?' {
				break
			}
		}
		return start
	case '\u0090', '\u0098', '\u009d', '\u009e', '\u009f': // Strings with a terminator.
		for i := start; i < len(in) && i < maxSequence; i++ {
			switch in[i] {
			case '\a', '\u009c':
				return i + 1
			case esc:
				if i+1 < len(in) && in[i+1] == '\\' {
					return i + 2
				}
				return start
			}
		}
		return start
	}
	if in[0] == esc {
		return start
	}
	return 0
}
