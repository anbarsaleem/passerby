package marker

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const good = "passerby.v1.exp=1900000000.act=delete.by=ab-12"

func withTags(t testing.TB, tags ...string) core.Policy {
	t.Helper()
	data, err := json.Marshal(map[string]any{"BlockedTags": tags, "Other": 1})
	if err != nil {
		t.Fatal(err)
	}
	p, err := core.ParsePolicy(data)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func state(t testing.TB, p core.Policy) core.MarkerState {
	t.Helper()
	l, err := Lookup(p)
	if err != nil {
		t.Fatal(err)
	}
	return l.State
}

func TestLookupValid(t *testing.T) {
	want := core.Marker{Expires: time.Unix(1900000000, 0).UTC(), Action: core.ActionDelete, CreatedBy: "ab-12"}
	l, err := Lookup(withTags(t, "horror", good, "x"))
	if err != nil || l.State != core.MarkerValid || l.Marker != want {
		t.Errorf("got %+v, %v", l, err)
	}
	if s := state(t, withTags(t, "passerby.v1.exp=1900000000.act=disable.by=")); s != core.MarkerValid {
		t.Errorf("empty creator: %v", s)
	}
}

func TestLookupNone(t *testing.T) {
	if s := state(t, withTags(t, "horror", "my passerby", "passerby", "Passerby", "passerby-fans", "a=b")); s != core.MarkerNone {
		t.Errorf("got %v", s)
	}
}

func TestLookupMalformed(t *testing.T) {
	bad := []string{
		"passerby.", "passerby v1 exp=1900000000", "passerby=", "v1.exp=1900000000.act=delete.by=a", " " + good, good + " ", good + "\n", "\t" + good, strings.ToUpper(good),
		"\ufeff" + good, "\u200b" + good, `"` + good + `"`, "x " + strings.ToUpper(good), "Passerby" + good[8:], good + ".x=1", good + "_",
		strings.Replace(good, "v1", "v2", 1),
		strings.Replace(good, "v1", "v01", 1),
		strings.Replace(good, "delete", "Delete", 1),
		strings.Replace(good, "delete", "", 1),
		strings.Replace(good, "delete", "keep", 1),
		"passerby.v1.act=delete.exp=1900000000.by=a",
		"passerby.v1.exp=1900000000.act=delete",
		"passerby.v1.exp=1900000000.act=delete.by=é",
		"passerby.v1.exp=1900000000.act=delete.by=" + strings.Repeat("a", 65),
	}
	for _, n := range []string{"", "0", "-1900000000", "+1900000000", "01900000000", "1.9e9", "0x71", "1900000000.0",
		"1577836799", "7289654400", "99999999999999999999999", "١٩"} {
		bad = append(bad, strings.Replace(good, "1900000000", n, 1))
	}
	for _, tag := range bad {
		if s := state(t, withTags(t, tag)); s != core.MarkerMalformed {
			t.Errorf("%q: %v", tag, s)
		}
		if s := state(t, withTags(t, good, tag)); s != core.MarkerMalformed {
			t.Errorf("valid marker with %q: %v", tag, s)
		}
	}
	if s := state(t, withTags(t, good, good)); s != core.MarkerMalformed {
		t.Errorf("duplicate: %v", s)
	}
}

func TestRangeEdges(t *testing.T) {
	for _, n := range []string{"1577836800", "7289654399"} {
		if s := state(t, withTags(t, strings.Replace(good, "1900000000", n, 1))); s != core.MarkerValid {
			t.Errorf("%s: %v", n, s)
		}
	}
}

func TestUnreadablePolicy(t *testing.T) {
	for _, s := range []string{`{"a":1}`, `{"BlockedTags":"` + good + `"}`, `{"BlockedTags":[null]}`} {
		p, err := core.ParsePolicy([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		m := core.Marker{Expires: time.Unix(1900000000, 0), Action: core.ActionDelete}
		_, lookupErr := Lookup(p)
		for _, err := range []error{lookupErr, Set(&p, m), Remove(&p)} {
			if !errors.Is(err, core.ErrPolicyField) {
				t.Errorf("%s: %v", s, err)
			}
		}
	}
}

func TestSetAndRemove(t *testing.T) {
	original := withTags(t, "b", good, "a", "PasserBy.junk", "c")
	p := original
	m := core.Marker{Expires: time.Unix(2000000000, 0).UTC(), Action: core.ActionDisable, CreatedBy: "sam"}
	if err := Set(&p, m); err != nil {
		t.Fatal(err)
	}
	if l, err := Lookup(p); err != nil || l.State != core.MarkerValid || l.Marker != m {
		t.Errorf("got %+v, %v", l, err)
	}
	tags, _ := p.BlockedTags()
	if want := []string{"b", "a", "c", "passerby.v1.exp=2000000000.act=disable.by=sam"}; !slices.Equal(tags, want) {
		t.Errorf("after Set: %q", tags)
	}
	if err := Remove(&p); err != nil {
		t.Fatal(err)
	}
	if tags, _ = p.BlockedTags(); !slices.Equal(tags, []string{"b", "a", "c"}) || !p.Has("Other") {
		t.Errorf("after Remove: %q", tags)
	}
	if tags, _ = original.BlockedTags(); len(tags) != 5 {
		t.Errorf("the original changed: %q", tags)
	}
}

func TestSetRefuses(t *testing.T) {
	at := time.Unix(1900000000, 0)
	for name, m := range map[string]core.Marker{
		"empty":       {},
		"no action":   {Expires: at},
		"bad action":  {Expires: at, Action: "keep"},
		"fraction":    {Expires: at.Add(time.Nanosecond), Action: core.ActionDelete},
		"too early":   {Expires: time.Unix(1577836799, 0), Action: core.ActionDelete},
		"too late":    {Expires: time.Unix(7289654400, 0), Action: core.ActionDelete},
		"comma":       {Expires: at, Action: core.ActionDelete, CreatedBy: "a,b"},
		"line break":  {Expires: at, Action: core.ActionDelete, CreatedBy: "a\n"},
		"long author": {Expires: at, Action: core.ActionDelete, CreatedBy: strings.Repeat("a", 65)},
	} {
		p := withTags(t, "a")
		if err := Set(&p, m); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if tags, _ := p.BlockedTags(); !slices.Equal(tags, []string{"a"}) {
			t.Errorf("%s: policy changed to %q", name, tags)
		}
	}
}

func FuzzRoundTrip(f *testing.F) {
	f.Add(int64(1900000000), int64(0), true, "ab-12")
	f.Add(int64(-1), int64(5), false, "a,b")
	f.Fuzz(func(t *testing.T, seconds, nanos int64, del bool, by string) {
		m := core.Marker{Expires: time.Unix(seconds, nanos).UTC(), Action: core.ActionDisable, CreatedBy: by}
		if del {
			m.Action = core.ActionDelete
		}
		p := withTags(t, "keep")
		if Set(&p, m) != nil {
			return
		}
		l, err := Lookup(p)
		if err != nil || l.State != core.MarkerValid || l.Marker != m {
			t.Errorf("%+v came back as %+v, %v", m, l, err)
		}
	})
}

func FuzzOnlyCanonicalIsValid(f *testing.F) {
	for _, s := range []string{good, " " + good, "passerby", "horror", good + "\n", "passerby.v1.exp=01.act=delete.by="} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, tag string) {
		l, err := Lookup(withTags(t, tag))
		if err != nil {
			t.Fatal(err)
		}
		if l.State != core.MarkerValid {
			return
		}
		if again, err := encode(l.Marker); err != nil || again != tag {
			t.Errorf("%q is valid but encodes as %q, %v", tag, again, err)
		}
	})
}
