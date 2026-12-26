package core

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func mustPolicy(t *testing.T, s string) Policy {
	t.Helper()
	p, err := ParsePolicy([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPolicyKeepsUnknownFields(t *testing.T) {
	// Values that a decode and encode through ordinary Go types would change.
	values := map[string]string{
		"Big":     `12345678901234567890123`,
		"Float":   `1.50e+02`,
		"Escapes": `"\u003cb\u003e <b> & \/ \u00e9 é"`,
		"Nested":  `{ "b" : [1, 2 ,{"z":null}], "a":"" }`,
		"Null":    `null`,
	}
	var in []string
	for k, v := range values {
		in = append(in, `"`+k+`": `+v)
	}
	p := mustPolicy(t, `{"IsDisabled":false, `+strings.Join(in, " , ")+`}`)
	p.SetBool(FieldIsDisabled, true)

	out, err := p.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("invalid JSON %s: %v", out, err)
	}
	for k, v := range values {
		if string(got[k]) != v {
			t.Errorf("%s: got %s, want %s", k, got[k], v)
		}
	}
	if string(got["IsDisabled"]) != "true" || len(got) != len(values)+1 {
		t.Errorf("got %s", out)
	}

	// Through json.Marshal the meaning must survive, if not the bytes.
	data, err := json.Marshal(struct{ P Policy }{p})
	if err != nil || !strings.Contains(string(data), "12345678901234567890123") {
		t.Errorf("Marshal = %s, %v", data, err)
	}
}

func TestPolicyRefusesToGuess(t *testing.T) {
	for _, value := range []string{"", `null`, `"false"`, `0`, `[]`, `{}`} {
		s := `{"Other":1}`
		if value != "" {
			s = `{"IsAdministrator":` + value + `,"IsDisabled":` + value + `}`
		}
		p := mustPolicy(t, s)
		if _, err := p.IsAdministrator(); !errors.Is(err, ErrPolicyField) {
			t.Errorf("IsAdministrator with %s: err = %v", s, err)
		}
		if _, err := p.IsDisabled(); !errors.Is(err, ErrPolicyField) {
			t.Errorf("IsDisabled with %s: err = %v", s, err)
		}
	}
	if _, err := (Policy{}).IsAdministrator(); !errors.Is(err, ErrPolicyField) {
		t.Errorf("zero policy: err = %v", err)
	}
	// Names that differ in case are different fields.
	if _, err := mustPolicy(t, `{"isadministrator":false}`).IsAdministrator(); err == nil {
		t.Error("a field with another name was accepted")
	}
}

func TestPolicyGettersAndSetters(t *testing.T) {
	p := mustPolicy(t, `{"IsAdministrator":true,"IsDisabled":false,"BlockedTags":["a","b"]}`)
	if v, err := p.IsAdministrator(); err != nil || !v {
		t.Errorf("IsAdministrator = %v, %v", v, err)
	}
	if v, err := p.IsDisabled(); err != nil || v {
		t.Errorf("IsDisabled = %v, %v", v, err)
	}
	if v, err := p.BlockedTags(); err != nil || !slices.Equal(v, []string{"a", "b"}) {
		t.Errorf("BlockedTags = %v, %v", v, err)
	}
	p.SetInt(FieldLoginAttemptsBeforeLockout, -1)
	p.SetText(FieldSyncPlayAccess, "None")
	if err := p.SetList(FieldEnabledFolders, nil); err != nil {
		t.Fatal(err)
	}
	if v, err := p.Int(FieldLoginAttemptsBeforeLockout); err != nil || v != -1 {
		t.Errorf("Int = %v, %v", v, err)
	}
	if v, err := p.Text(FieldSyncPlayAccess); err != nil || v != "None" {
		t.Errorf("Text = %v, %v", v, err)
	}
	if v, err := p.List(FieldEnabledFolders); err != nil || len(v) != 0 {
		t.Errorf("List = %v, %v", v, err)
	}
	out, err := p.JSON()
	if err != nil || !strings.Contains(string(out), `"EnabledFolders":[]`) {
		t.Errorf("JSON = %s, %v", out, err)
	}
	if !p.Has("SyncPlayAccess") || p.Has("Nope") {
		t.Error("Has is wrong")
	}
}

func TestPolicyLists(t *testing.T) {
	if v, err := mustPolicy(t, `{"BlockedTags":null}`).BlockedTags(); err != nil || len(v) != 0 {
		t.Errorf("null list = %v, %v", v, err)
	}
	for _, s := range []string{`{}`, `{"BlockedTags":"a"}`, `{"BlockedTags":["a",null]}`, `{"BlockedTags":[1]}`} {
		if _, err := mustPolicy(t, s).BlockedTags(); !errors.Is(err, ErrPolicyField) {
			t.Errorf("%s: err = %v", s, err)
		}
	}
	var p Policy
	for _, item := range []string{"", "a,b"} {
		if err := p.SetList(FieldBlockedTags, []string{"ok", item}); err == nil || p.Has("BlockedTags") {
			t.Errorf("item %q was accepted", item)
		}
	}
}

func TestPolicyIsAValue(t *testing.T) {
	a := mustPolicy(t, `{"IsDisabled":false}`)
	b, c := a, a.Clone()
	b.SetBool(FieldIsDisabled, true)
	c.SetBool(FieldIsHidden, true)
	if v, _ := a.IsDisabled(); v || a.Has("IsHidden") {
		t.Error("changing a copy changed the original")
	}
}

func TestPolicyRejectsBadInput(t *testing.T) {
	for _, s := range []string{``, `null`, `[]`, `"x"`, `1`, `{`} {
		if _, err := ParsePolicy([]byte(s)); err == nil {
			t.Errorf("ParsePolicy(%q) succeeded", s)
		}
	}
	if _, err := (Policy{}).JSON(); err == nil {
		t.Error("an empty policy must not be sendable")
	}
	if out, err := json.Marshal(User{}); err != nil || !strings.Contains(string(out), `"Policy":null`) {
		t.Errorf("Marshal(User{}) = %s, %v", out, err)
	}
}

func TestPolicyRejectsDuplicates(t *testing.T) {
	for _, s := range []string{
		`{"IsAdministrator":true,"IsAdministrator":false}`,
		`{"IsAdministrator":true,"x":{"a":[1]},"isadministrator":false}`,
		`{"IsAdministrator":true,"I\u0073Administrator":false}`,
		"{\"IsAdministrator\":true,\"I\u017fAdministrator\":false}",
	} {
		if _, err := ParsePolicy([]byte(s)); !errors.Is(err, ErrPolicyField) {
			t.Errorf("%s: err = %v", s, err)
		}
		var u struct{ Policy Policy }
		if err := json.Unmarshal([]byte(`{"Policy":`+s+`}`), &u); !errors.Is(err, ErrPolicyField) {
			t.Errorf("nested %s: err = %v", s, err)
		}
	}
	// The same key in different objects is fine.
	mustPolicy(t, `{"a":{"x":1,"y":[{"x":2}]},"b":{"x":1},"x":{}}`)
}
