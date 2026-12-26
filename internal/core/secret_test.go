package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const hidden = "hunter2"

func assertHidden(t *testing.T, how, out string) {
	t.Helper()
	for _, leak := range []string{hidden, fmt.Sprintf("%x", hidden), fmt.Sprintf("%X", hidden)} {
		if strings.Contains(out, leak) {
			t.Errorf("%s leaks the secret: %s", how, out)
		}
	}
}

func TestSecretFmt(t *testing.T) {
	s := NewSecret(hidden)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%#q", "%x", "%X", "% x", "%d", "%t", "%c", "%U", "%20s", "%.3s"} {
		if got := fmt.Sprintf(verb, s); got != redacted {
			t.Errorf("%s printed %q", verb, got)
		}
		assertHidden(t, verb+" of a pointer", fmt.Sprintf(verb, &s))
		assertHidden(t, verb+" in an exported field", fmt.Sprintf(verb, Credential{Token: s}))
		assertHidden(t, verb+" in an unexported field", fmt.Sprintf(verb, struct{ s Secret }{s}))
		assertHidden(t, verb+" in a slice", fmt.Sprintf(verb, []Secret{s}))
	}
	// fmt handles these two without asking the value.
	for _, verb := range []string{"%p", "%T"} {
		assertHidden(t, verb, fmt.Sprintf(verb, s))
	}
	if got := fmt.Sprint(s) + fmt.Sprintln(s) + s.String(); got != redacted+redacted+"\n"+redacted {
		t.Errorf("got %q", got)
	}
	assertHidden(t, "error", fmt.Errorf("sign in with %v: %w", s, errors.New("x")).Error())
}

func TestSecretSlog(t *testing.T) {
	var b bytes.Buffer
	s := NewSecret(hidden)
	for _, h := range []slog.Handler{slog.NewTextHandler(&b, nil), slog.NewJSONHandler(&b, nil)} {
		slog.New(h).Info("x", "s", s, "p", &s, "c", Credential{Token: s}, "u", struct{ s Secret }{s})
	}
	assertHidden(t, "slog", b.String())
	if strings.Count(b.String(), redacted) < 4 {
		t.Errorf("expected redacted values: %s", b.String())
	}
}

func TestSecretMarshal(t *testing.T) {
	s := NewSecret(hidden)
	text, err := s.MarshalText()
	if err != nil || string(text) != redacted {
		t.Errorf("MarshalText = %q, %v", text, err)
	}
	out, err := json.Marshal(map[string]any{"v": s, "p": &s, "c": Credential{Token: s}, "k": map[string]Secret{"a": s}})
	if err != nil {
		t.Fatal(err)
	}
	assertHidden(t, "json", string(out))
	if strings.Count(string(out), redacted) != 4 {
		t.Errorf("json = %s", out)
	}
}

func TestSecretUnmarshal(t *testing.T) {
	var v struct{ AccessToken Secret }
	if err := json.Unmarshal([]byte(`{"AccessToken":"hunter2"}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.AccessToken.Reveal() != hidden {
		t.Error("decoded the wrong value")
	}
	if err := json.Unmarshal([]byte(`{"AccessToken":"[redacted]"}`), &v); err == nil {
		t.Error("a redacted value must not be accepted as a secret")
	}
	err := json.Unmarshal([]byte(`{"AccessToken":["hunter2"]}`), &v)
	if err == nil {
		t.Fatal("expected an error")
	}
	assertHidden(t, "decode error", err.Error())
}

func TestSecretValue(t *testing.T) {
	var zero Secret
	if !zero.IsEmpty() || zero.Reveal() != "" || zero.String() != redacted {
		t.Error("the zero value must be an empty secret that still prints as redacted")
	}
	if !NewSecret("").IsEmpty() || NewSecret(hidden).IsEmpty() {
		t.Error("IsEmpty is wrong")
	}
	if !NewSecret(hidden).Equal(NewSecret(hidden)) || NewSecret(hidden).Equal(zero) || !zero.Equal(NewSecret("")) {
		t.Error("Equal is wrong")
	}
}
