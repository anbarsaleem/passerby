package core

import (
	"errors"
	"testing"
	"time"
)

func TestMarkerExpired(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	m := Marker{Expires: at, Action: ActionDelete}
	if m.Expired(at.Add(-time.Nanosecond)) || !m.Expired(at) || !m.Expired(at.Add(time.Hour)) {
		t.Error("wrong around the expiry time")
	}
	for _, bad := range []Marker{{}, {Action: ActionDelete}, {Expires: at}, {Expires: at, Action: "Delete"}} {
		if bad.Validate() == nil || bad.Expired(at.Add(time.Hour)) {
			t.Errorf("invalid marker %+v must never expire", bad)
		}
	}
}

func TestMarkerLookupManaged(t *testing.T) {
	good := Marker{Expires: time.Unix(1, 0), Action: ActionDisable, CreatedBy: "alex"}
	if m, err := (MarkerLookup{State: MarkerValid, Marker: good}).Managed(); err != nil || m != good {
		t.Errorf("valid: %v, %v", m, err)
	}
	tests := []struct {
		lookup    MarkerLookup
		malformed bool
	}{
		{MarkerLookup{}, false},
		{MarkerLookup{State: MarkerNone, Marker: good}, false},
		{MarkerLookup{State: 99, Marker: good}, false},
		{MarkerLookup{State: MarkerMalformed, Marker: good}, true},
		{MarkerLookup{State: MarkerValid}, true},
	}
	for _, tc := range tests {
		m, err := tc.lookup.Managed()
		if !errors.Is(err, ErrNotManaged) || errors.Is(err, ErrMalformedMarker) != tc.malformed || m != (Marker{}) {
			t.Errorf("%v: %v, %v", tc.lookup, m, err)
		}
	}
}
