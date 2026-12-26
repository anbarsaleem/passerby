package core

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestSanitizeText(t *testing.T) {
	tests := map[string]struct{ in, want string }{
		"plain":                {"alex's TV", "alex's TV"},
		"other scripts":        {"Zoë 日本語 שלום", "Zoë 日本語 שלום"},
		"emoji parts":          {"👩\u200d💻 ❤\ufe0f", "👩💻 ❤"},
		"joiners":              {"al\u200dex\u200c", "alex"},
		"ignorable":            {"a\u034fl\u115f\u1160e\u17b4\uffa0x\u3164", "alex"},
		"variation selectors":  {"a\ufe00l\U000e0100ex\u180b", "alex"},
		"blank symbols":        {"al\u2800e\U0001d159x", "alex"},
		"colour":               {"\x1b[1;31mred\x1b[0m", "red"},
		"cursor":               {"a\x1b[2J\x1b[Hb", "ab"},
		"title, bell":          {"\x1b]0;evil\x07ok", "ok"},
		"link, terminator":     {"\x1b]8;;https://example.com\x1b\\ok", "ok"},
		"one-byte introducer":  {"\u009b31mred", "red"},
		"charset":              {"\x1b(0ok", "ok"},
		"reset":                {"\x1bcok", "ok"},
		"unfinished hides nil": {"\x1b]0;visible", "0;visible"},
		"unfinished colour":    {"\x1b[31", "31"},
		"lone escape":          {"a\x1b", "a"},
		"escape before escape": {"\x1b\x1b[31mok", "ok"},
		"line breaks":          {"a\r\nb\tc\u2028d", "a  b c d"},
		"controls":             {"a\x00b\x08c\x7fd\u0085e", "abcde"},
		"bidi":                 {"a\u202eb\u2066c\u200fd", "abcd"},
		"invisible":            {"a\u200bb\ufeffc\U000e0041d", "abcd"},
		"invalid utf-8":        {"a\xffb", "a\ufffdb"},
		"empty":                {"", ""},
		"exact length":         {strings.Repeat("é", 256), strings.Repeat("é", 256)},
		"too long":             {strings.Repeat("é", 257), strings.Repeat("é", 255) + "…"},
	}
	for name, tc := range tests {
		if got := SanitizeText(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	if got := SanitizeTextLimit("abc", 2); got != "a…" {
		t.Errorf("limit 2: %q", got)
	}
	if got := SanitizeTextLimit("abc", 0); got != "" {
		t.Errorf("limit 0: %q", got)
	}
}

func FuzzSanitizeText(f *testing.F) {
	for _, s := range []string{"alex", "\x1b[31mred\x1b[0m", "\x1b]0;t\x07", "\u202e", "\xff\x1b", strings.Repeat("\x1b]", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := SanitizeText(s)
		if !utf8.ValidString(got) {
			t.Errorf("invalid UTF-8: %q", got)
		}
		if n := utf8.RuneCountInString(got); n > maxTextRunes {
			t.Errorf("%d characters", n)
		}
		for _, r := range got {
			if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Join_Control,
				unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
				t.Errorf("%U in %q", r, got)
			}
		}
		if again := SanitizeText(got); again != got {
			t.Errorf("not stable: %q, then %q", got, again)
		}
	})
}
