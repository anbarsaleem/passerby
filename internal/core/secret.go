package core

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[redacted]"

// Secret holds a password or token and prints as "[redacted]" everywhere.
// The only way to get the value out is Reveal.
//
// The value sits behind a pointer rather than in a plain string type because
// fmt cannot call methods on unexported struct fields: a plain string type
// would print in full when nested in one. The pointer prints as an address.
//
// The zero value is an empty secret. Secrets cannot be compared with ==, which
// would compare addresses; use Equal.
type Secret struct {
	_ [0]func() // Makes == a compile error.
	p *string
}

// NewSecret wraps a sensitive string.
func NewSecret(value string) Secret { return Secret{p: &value} }

// Reveal returns the sensitive value. Call it only where the value is used, for
// example when building a request header, and never keep or log the result.
func (s Secret) Reveal() string {
	if s.p == nil {
		return ""
	}
	return *s.p
}

// IsEmpty reports whether there is no value.
func (s Secret) IsEmpty() bool { return s.Reveal() == "" }

// Equal compares two secrets without leaking their content through timing.
func (s Secret) Equal(other Secret) bool {
	return subtle.ConstantTimeCompare([]byte(s.Reveal()), []byte(other.Reveal())) == 1
}

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// Format implements fmt.Formatter, which covers every verb including %#v and %x.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText implements encoding.TextMarshaler, which encoding/json also uses.
// Code that must store a secret has to say so by calling Reveal.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// UnmarshalText implements encoding.TextUnmarshaler so that a response can be
// decoded straight into a Secret.
func (s *Secret) UnmarshalText(text []byte) error {
	if string(text) == redacted {
		// Someone marshalled a Secret and is now reading it back.
		return errors.New("secret was stored in redacted form and is lost")
	}
	*s = NewSecret(string(text))
	return nil
}
