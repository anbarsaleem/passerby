package policy

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/anbarsaleem/passerby/internal/core"
)

const unknown = "unknown"

// Line is one row of a summary.
type Line struct {
	Label string
	Value string
}

// Describe sums up a policy for a person to review. A field that cannot be read
// is shown as "unknown".
func Describe(p core.Policy) []Line {
	return []Line{
		{"Administrator", yesNo(p, core.FieldIsAdministrator)},
		{"Account disabled", yesNo(p, core.FieldIsDisabled)},
		{"Play media", yesNo(p, core.FieldEnableMediaPlayback)},
		{"Libraries", libraries(p)},
		{"Download files", yesNo(p, core.FieldEnableContentDownloading)},
		{"Edit or delete media", mayEdit(p)},
		{"Control other users' devices", yesNo(p, core.FieldEnableRemoteControlOfOtherUsers, core.FieldEnableSharedDeviceControl)},
		{"Live TV", yesNo(p, core.FieldEnableLiveTvAccess)},
		{"SyncPlay groups", syncPlay(p)},
		{"Transcoding", yesNo(p, core.FieldEnableAudioPlaybackTranscoding, core.FieldEnableVideoPlaybackTranscoding)},
		{"Connect from outside the local network", yesNo(p, core.FieldEnableRemoteAccess)},
		{"Change own settings, name and password", yesNo(p, core.FieldEnableUserPreferenceAccess)},
		{"Sessions at once", limit(p, core.FieldMaxActiveSessions, strconv.Itoa)},
		{"Bitrate limit", limit(p, core.FieldRemoteClientBitrateLimit, bitrate)},
		{"Hidden from the sign-in screen", yesNo(p, core.FieldIsHidden)},
	}
}

// yesNo is "yes" if any of the fields is on, and "no" only if all are known to be off.
func yesNo(p core.Policy, fields ...core.BoolField) string {
	answer := "no"
	for _, f := range fields {
		on, err := p.Bool(f)
		if on {
			return "yes"
		}
		if err != nil {
			answer = unknown
		}
	}
	return answer
}

func mayEdit(p core.Policy) string {
	folders, err := p.List(core.FieldEnableContentDeletionFromFolders)
	if len(folders) > 0 {
		return "yes"
	}
	answer := yesNo(p, core.FieldEnableContentDeletion, core.FieldEnableCollectionManagement,
		core.FieldEnableSubtitleManagement, core.FieldEnableLyricManagement, core.FieldEnableLiveTvManagement)
	if err != nil && answer == "no" {
		return unknown
	}
	return answer
}

func libraries(p core.Policy) string {
	all, err := p.Bool(core.FieldEnableAllFolders)
	if err != nil {
		return unknown
	}
	if all {
		return "all"
	}
	ids, err := p.List(core.FieldEnabledFolders)
	switch {
	case err != nil:
		return unknown
	case len(ids) == 0:
		return "none"
	}
	return fmt.Sprintf("%d selected", len(ids))
}

func syncPlay(p core.Policy) string {
	access, err := p.Text(core.FieldSyncPlayAccess)
	if err != nil {
		return unknown
	}
	switch access {
	case syncPlayNone:
		return "no"
	case syncPlayJoin:
		return "join only"
	case syncPlayFull:
		return "create and join"
	}
	return core.SanitizeText(access)
}

func limit(p core.Policy, f core.IntField, format func(int) string) string {
	n, err := p.Int(f)
	switch {
	case err != nil:
		return unknown
	case n <= 0:
		return "no limit"
	}
	return format(n)
}

func bitrate(n int) string {
	if n < 1_000_000 {
		return strconv.FormatFloat(float64(n)/1000, 'f', -1, 64) + " kbit/s"
	}
	return strconv.FormatFloat(float64(n)/1_000_000, 'f', -1, 64) + " Mbit/s"
}

// Difference is a field that the server did not store as sent.
type Difference struct {
	Field string
	Sent  string
	Got   string
}

// Compare lists the fields set by Apply that differ between the policy that was
// sent and the one read back. It does not look at the marker.
func Compare(sent, got core.Policy) []Difference {
	want, have := fieldValues(sent), fieldValues(got)
	var list []Difference
	for i, w := range want {
		if h := have[i]; h.value != w.value {
			list = append(list, Difference{Field: w.name, Sent: core.SanitizeText(w.value), Got: core.SanitizeText(h.value)})
		}
	}
	return list
}

type fieldValue struct{ name, value string }

// fieldValues always returns the same fields in the same order.
func fieldValues(p core.Policy) []fieldValue {
	var out []fieldValue
	add := func(name, value string, err error) {
		if err != nil {
			value = "missing or invalid"
		}
		out = append(out, fieldValue{name, value})
	}
	bools := slices.Concat(alwaysOff, alwaysOn)
	for _, perm := range permissions {
		bools = append(bools, perm.bools...)
	}
	bools = append(bools, core.FieldEnableAllFolders, core.FieldEnableAllChannels)
	for _, f := range bools {
		v, err := p.Bool(f)
		add(string(f), strconv.FormatBool(v), err)
	}
	for _, f := range []core.IntField{core.FieldMaxActiveSessions, core.FieldLoginAttemptsBeforeLockout, core.FieldRemoteClientBitrateLimit} {
		v, err := p.Int(f)
		add(string(f), strconv.Itoa(v), err)
	}
	access, err := p.Text(core.FieldSyncPlayAccess)
	add(string(core.FieldSyncPlayAccess), access, err)
	for _, f := range []core.ListField{core.FieldEnabledFolders, core.FieldEnabledChannels, core.FieldEnableContentDeletionFromFolders} {
		ids, err := p.List(f)
		for i := range ids {
			ids[i] = normalID(ids[i])
		}
		slices.Sort(ids)
		add(string(f), "["+strings.Join(ids, " ")+"]", err)
	}
	return out
}
