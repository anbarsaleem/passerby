package policy

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// newUser resembles what the server gives a new account, and then some.
const newUser = `{"IsAdministrator":true,"IsHidden":false,"IsDisabled":true,"EnableAllFolders":true,"EnabledFolders":[],
"EnableAllChannels":true,"EnabledChannels":[],"EnableContentDownloading":true,"EnableContentDeletion":true,
"EnableContentDeletionFromFolders":["ab"],"SyncPlayAccess":"CreateAndJoinGroups","BlockedTags":["x"],
"AuthenticationProviderId":"auth","PasswordResetProviderId":"reset","Future":{"a": 1.50}}`

var (
	libA       = strings.Repeat("ab", 16)
	libADashed = "ABABABAB-ABAB-ABAB-ABAB-ABABABABABAB"
	libB       = strings.Repeat("cd", 16)
)

func parse(t testing.TB, s string) core.Policy {
	t.Helper()
	p, err := core.ParsePolicy([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func apply(t testing.TB, opts Options) core.Policy {
	t.Helper()
	p, err := Apply(parse(t, newUser), opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWatchPreset(t *testing.T) {
	base := parse(t, newUser)
	before, _ := base.JSON()
	p, err := Apply(base, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := base.JSON(); string(after) != string(before) {
		t.Error("base changed")
	}
	got, err := p.JSON()
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"AuthenticationProviderId":"auth","BlockedTags":["x"],"EnableAllChannels":true,"EnableAllFolders":true,` +
		`"EnableAudioPlaybackTranscoding":true,"EnableCollectionManagement":false,"EnableContentDeletion":false,` +
		`"EnableContentDeletionFromFolders":[],"EnableContentDownloading":false,"EnableLiveTvAccess":false,` +
		`"EnableLiveTvManagement":false,"EnableLyricManagement":false,"EnableMediaConversion":false,"EnableMediaPlayback":true,` +
		`"EnablePlaybackRemuxing":true,"EnablePublicSharing":false,"EnableRemoteAccess":true,` +
		`"EnableRemoteControlOfOtherUsers":false,"EnableSharedDeviceControl":false,"EnableSubtitleManagement":false,` +
		`"EnableSyncTranscoding":false,"EnableUserPreferenceAccess":false,"EnableVideoPlaybackTranscoding":true,` +
		`"EnabledChannels":[],"EnabledFolders":[],"Future":{"a": 1.50},"IsAdministrator":false,"IsDisabled":false,"IsHidden":true,` +
		`"LoginAttemptsBeforeLockout":10,"MaxActiveSessions":2,"PasswordResetProviderId":"reset",` +
		`"RemoteClientBitrateLimit":0,"SyncPlayAccess":"None"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestAllowAndDeny(t *testing.T) {
	var all []string
	for _, perm := range Permissions() {
		all = append(all, perm.Name)
		if perm.Description == "" {
			t.Errorf("%s has no description", perm.Name)
		}
	}
	on, off := apply(t, Options{Allow: all}), apply(t, Options{Allow: all, Deny: all})
	for _, perm := range permissions {
		for _, f := range perm.bools {
			if v, err := on.Bool(f); err != nil || !v {
				t.Errorf("%s allowed: %s = %v, %v", perm.Name, f, v, err)
			}
			if v, err := off.Bool(f); err != nil || v {
				t.Errorf("%s denied: %s = %v, %v", perm.Name, f, v, err)
			}
			if slices.Contains(alwaysOff, f) {
				t.Errorf("%s offers the forbidden %s", perm.Name, f)
			}
		}
	}
	a, _ := on.Text(core.FieldSyncPlayAccess)
	b, _ := off.Text(core.FieldSyncPlayAccess)
	if a != syncPlayFull || b != syncPlayNone {
		t.Errorf("SyncPlay: %q, %q", a, b)
	}
}

func TestLibrariesAndLimits(t *testing.T) {
	p := apply(t, Options{LibraryIDs: []string{libADashed, libB, libA}, MaxSessions: 100, MaxBitrate: 8_000_000})
	all, _ := p.Bool(core.FieldEnableAllFolders)
	channels, _ := p.Bool(core.FieldEnableAllChannels)
	ids, _ := p.List(core.FieldEnabledFolders)
	if all || channels || !slices.Equal(ids, []string{libADashed, libB}) {
		t.Errorf("all %v, channels %v, ids %q", all, channels, ids)
	}
	sessions, _ := p.Int(core.FieldMaxActiveSessions)
	rate, _ := p.Int(core.FieldRemoteClientBitrateLimit)
	if sessions != 100 || rate != 8_000_000 {
		t.Errorf("sessions %d, bitrate %d", sessions, rate)
	}
}

func TestApplyRefuses(t *testing.T) {
	for message, opts := range map[string]Options{
		`unknown preset "x": use watch`: {Preset: "x"},
		`unknown permission "admin": use downloads, livetv, syncplay, transcoding, remote, preferences`: {Allow: []string{"admin"}},
		`unknown permission "Remote"`: {Deny: []string{"Remote"}},
		`list of libraries is empty`:  {LibraryIDs: []string{}},
		`invalid library ID "abc"`:    {LibraryIDs: []string{"abc"}},
		`invalid library ID "a-"`:     {LibraryIDs: []string{"a-"}},
		`32 hex digits`:               {LibraryIDs: []string{libA + "0"}},
		`library ID is empty`:         {LibraryIDs: []string{""}},
		`invalid library ID "-"`:      {LibraryIDs: []string{"-"}},
		`invalid library ID "a,b"`:    {LibraryIDs: []string{"a,b"}},
		`from 1 to 100`:               {MaxSessions: 101},
		`max sessions`:                {MaxSessions: -1},
		`bitrate limit`:               {MaxBitrate: -1},
	} {
		if p, err := Apply(parse(t, newUser), opts); err == nil || !strings.Contains(err.Error(), message) || p.Has("IsHidden") {
			t.Errorf("%+v: %v", opts, err)
		}
	}
	for _, base := range []string{
		`{}`,
		`{"AuthenticationProviderId":"a"}`,
		`{"AuthenticationProviderId":"a","PasswordResetProviderId":""}`,
		`{"AuthenticationProviderId":null,"PasswordResetProviderId":"b"}`,
		// Sent as they are, these would leave two keys that the server treats as one.
		`{"AuthenticationProviderId":"a","PasswordResetProviderId":"b","isAdministrator":true}`,
		`{"AuthenticationProviderId":"a","PasswordResetProviderId":"b","ENABLECONTENTDELETION":true}`,
	} {
		if _, err := Apply(parse(t, base), Options{}); !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("%s: %v", base, err)
		}
	}
}

func TestBlockListsRefuseLibraryLimit(t *testing.T) {
	for _, field := range []string{"BlockedMediaFolders", "BlockedChannels"} {
		for value, ok := range map[string]bool{`null`: true, `[]`: true, `["x"]`: false, `"x"`: false} {
			base := parse(t, strings.Replace(newUser, "{", `{"`+field+`":`+value+`,`, 1))
			_, err := Apply(base, Options{LibraryIDs: []string{libA}})
			if (err == nil) != ok || (!ok && !errors.Is(err, core.ErrPolicyField)) {
				t.Errorf("%s = %s: %v", field, value, err)
			}
			if _, err := Apply(base, Options{}); err != nil {
				t.Errorf("%s = %s with every library: %v", field, value, err)
			}
		}
	}
}

func TestVerify(t *testing.T) {
	for _, f := range alwaysOff {
		p := apply(t, Options{})
		p.SetBool(f, true)
		if verify(p) == nil {
			t.Errorf("%s on was accepted", f)
		}
	}
	p := apply(t, Options{})
	if err := p.SetList(core.FieldEnableContentDeletionFromFolders, []string{"ab"}); err != nil {
		t.Fatal(err)
	}
	if verify(p) == nil {
		t.Error("deletion from a folder was accepted")
	}
}

func TestPropertyNothingForbidden(t *testing.T) {
	// Written out rather than taken from alwaysOff, so that a change there is noticed.
	forbidden := []string{"IsAdministrator", "EnableContentDeletion", "EnableLiveTvManagement", "EnableCollectionManagement",
		"EnableSubtitleManagement", "EnableLyricManagement", "EnableRemoteControlOfOtherUsers", "EnableSharedDeviceControl",
		"EnablePublicSharing"}
	keys := append([]string{"EnableContentDeletionFromFolders", "SyncPlayAccess", "EnableAllFolders", "BlockedTags",
		"MaxActiveSessions", "isadministrator", "EnableContentdeletion", "Future"}, forbidden...)
	values := []any{true, true, false, nil, "true", 1, []string{"ab"}, map[string]any{"x": true}}
	names := []string{"downloads", "livetv", "syncplay", "transcoding", "remote", "preferences", "admin", "deletion"}
	libs := []string{libA, libADashed, libB, "zz", ""}

	seed := rand.Uint64()
	r := rand.New(rand.NewPCG(seed, 0))
	pick := func(from []string) []string {
		var out []string
		for _, s := range from {
			if r.IntN(6) == 0 {
				out = append(out, s)
			}
		}
		return out
	}
	accepted := 0
	for range 5000 {
		fields := map[string]any{"AuthenticationProviderId": "a", "PasswordResetProviderId": "b"}
		for _, k := range keys {
			if r.IntN(3) == 0 {
				fields[k] = values[r.IntN(len(values))]
			}
		}
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		base, err := core.ParsePolicy(data)
		if err != nil {
			continue // Keys that differ only in case.
		}
		opts := Options{Allow: pick(names), Deny: pick(names), LibraryIDs: pick(libs), MaxSessions: r.IntN(110) - 2, MaxBitrate: r.IntN(1000) - 9}
		p, err := Apply(base, opts)
		if err != nil {
			continue
		}
		accepted++
		out, err := p.JSON()
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatal(err)
		}
		for k, v := range result {
			for _, f := range forbidden {
				if strings.EqualFold(k, f) && v != false {
					t.Fatalf("seed %d: %s = %v from %s with %+v", seed, k, v, data, opts)
				}
			}
		}
		if list, ok := result["EnableContentDeletionFromFolders"].([]any); !ok || len(list) > 0 {
			t.Fatalf("seed %d: deletion folders %v", seed, result["EnableContentDeletionFromFolders"])
		}
	}
	if accepted < 100 {
		t.Errorf("seed %d: only %d policies were accepted, the test proves little", seed, accepted)
	}
}

func values(p core.Policy) string {
	var out []string
	for _, l := range Describe(p) {
		out = append(out, l.Value)
	}
	return strings.Join(out, "|")
}

func TestDescribe(t *testing.T) {
	if got := values(apply(t, Options{})); got != "no|no|yes|all|no|no|no|no|no|yes|yes|no|2|no limit|yes" {
		t.Errorf("preset: %s", got)
	}
	got := values(apply(t, Options{Allow: []string{"syncplay"}, LibraryIDs: []string{libA}, MaxBitrate: 1_500_000}))
	if got != "no|no|yes|1 selected|no|no|no|no|create and join|yes|yes|no|2|1.5 Mbit/s|yes" {
		t.Errorf("options: %s", got)
	}
	for _, l := range Describe(core.Policy{}) {
		if l.Value != unknown {
			t.Errorf("empty policy: %+v", l)
		}
	}
	got = values(parse(t, `{"EnableContentDeletionFromFolders":["a"],"SyncPlayAccess":"\u001b[31mx","EnableAllFolders":false,
		"EnabledFolders":[],"RemoteClientBitrateLimit":64000,"MaxActiveSessions":0,"IsAdministrator":true}`))
	if got != "yes|unknown|unknown|none|unknown|yes|unknown|unknown|x|unknown|unknown|unknown|no limit|64 kbit/s|unknown" {
		t.Errorf("odd policy: %s", got)
	}
}

func TestCompare(t *testing.T) {
	sent := apply(t, Options{LibraryIDs: []string{libADashed, libB}})
	got := sent.Clone()
	// The server may reorder and rewrite IDs, and may add fields.
	if err := got.SetList(core.FieldEnabledFolders, []string{libB, libA}); err != nil {
		t.Fatal(err)
	}
	got.SetText("New", "x")
	if d := Compare(sent, got); len(d) != 0 {
		t.Errorf("unexpected: %+v", d)
	}
	got.SetBool(core.FieldEnableContentDownloading, true)
	got.SetText(core.FieldSyncPlayAccess, "\x1b[31mJoinGroups")
	want := []Difference{{"EnableContentDownloading", "false", "true"}, {"SyncPlayAccess", "None", "JoinGroups"}}
	if d := Compare(sent, got); !slices.Equal(d, want) {
		t.Errorf("got %+v", d)
	}
	if d := Compare(sent, core.Policy{}); len(d) < 25 {
		t.Errorf("an empty policy gave only %d differences", len(d))
	}
}
