package policy

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// DefaultPreset is used when Options names none.
const DefaultPreset = "watch"

// MaxSessionsLimit is the most sessions Options may ask for.
const MaxSessionsLimit = 100

const loginAttempts = 10

// The server's names for SyncPlay access.
const (
	syncPlayNone = "None"
	syncPlayJoin = "JoinGroups"
	syncPlayFull = "CreateAndJoinGroups"
)

// Preset is a named starting point.
type Preset struct {
	Name        string
	Description string
	// Permissions are the names of the optional permissions that are on.
	Permissions []string
	MaxSessions int
}

// Presets returns every preset, the default first.
func Presets() []Preset {
	return []Preset{{
		Name:        DefaultPreset,
		Description: "Browse and play, without any right to manage the server.",
		Permissions: []string{"transcoding", "remote"},
		MaxSessions: 2,
	}}
}

// Permission is something an admin may allow or deny on top of a preset.
type Permission struct {
	Name        string
	Description string
}

type permission struct {
	Permission
	bools    []core.BoolField
	syncPlay bool
}

// Never add a permission that uses a field from alwaysOff.
var permissions = []permission{
	{Permission{"downloads", "Download original media files."}, []core.BoolField{core.FieldEnableContentDownloading}, false},
	{Permission{"livetv", "Watch live TV."}, []core.BoolField{core.FieldEnableLiveTvAccess}, false},
	{Permission{"syncplay", "Create and join groups that watch in sync."}, nil, true},
	{Permission{"transcoding", "Convert media the device cannot play, which uses the server's processor."},
		[]core.BoolField{core.FieldEnableAudioPlaybackTranscoding, core.FieldEnableVideoPlaybackTranscoding}, false},
	{Permission{"remote", "Connect from outside the server's local network."}, []core.BoolField{core.FieldEnableRemoteAccess}, false},
	{Permission{"preferences", "Change their own settings, name and password."}, []core.BoolField{core.FieldEnableUserPreferenceAccess}, false},
}

var alwaysOn = []core.BoolField{
	core.FieldEnableMediaPlayback,
	core.FieldEnablePlaybackRemuxing,
	core.FieldIsHidden,
}

// alwaysOff is what no temporary user may ever have.
var alwaysOff = []core.BoolField{
	core.FieldIsAdministrator,
	core.FieldIsDisabled,
	core.FieldEnableContentDeletion,
	core.FieldEnableCollectionManagement,
	core.FieldEnableSubtitleManagement,
	core.FieldEnableLyricManagement,
	core.FieldEnableLiveTvManagement,
	core.FieldEnableRemoteControlOfOtherUsers,
	core.FieldEnableSharedDeviceControl,
	core.FieldEnablePublicSharing,
	core.FieldEnableSyncTranscoding,
	core.FieldEnableMediaConversion,
}

// Permissions returns every permission that Options may name.
func Permissions() []Permission {
	list := make([]Permission, 0, len(permissions))
	for _, p := range permissions {
		list = append(list, p.Permission)
	}
	return list
}

// Options says how a user's policy differs from the preset.
type Options struct {
	// Preset may be empty for DefaultPreset.
	Preset string
	// Allow and Deny hold permission names. Deny wins.
	Allow []string
	Deny  []string
	// LibraryIDs limits the user to these libraries. Nil means every library, and
	// an empty list that is not nil is an error.
	LibraryIDs []string
	// MaxSessions is 1 to MaxSessionsLimit, or 0 for the preset's value.
	MaxSessions int
	// MaxBitrate is in bits per second, 0 for no limit.
	MaxBitrate int
}

// Apply returns base with opts applied. It never changes base, which must be the
// policy the server returned for the user, and keeps fields it does not know.
func Apply(base core.Policy, opts Options) (core.Policy, error) {
	for _, f := range []core.StringField{core.FieldAuthenticationProviderID, core.FieldPasswordResetProviderID} {
		if v, err := base.Text(f); err != nil {
			return core.Policy{}, err
		} else if v == "" {
			return core.Policy{}, fmt.Errorf("%w: %s is empty", core.ErrPolicyField, f)
		}
	}
	preset, err := findPreset(opts.Preset)
	if err != nil {
		return core.Policy{}, err
	}
	if err := checkNames(opts.Allow, opts.Deny); err != nil {
		return core.Policy{}, err
	}
	libraries, err := checkLibraries(opts.LibraryIDs)
	if err != nil {
		return core.Policy{}, err
	}
	if len(libraries) > 0 {
		if err := checkBlockLists(base); err != nil {
			return core.Policy{}, err
		}
	}
	sessions := opts.MaxSessions
	if sessions == 0 {
		sessions = preset.MaxSessions
	}
	if sessions < 1 || sessions > MaxSessionsLimit {
		return core.Policy{}, fmt.Errorf("max sessions must be from 1 to %d", MaxSessionsLimit)
	}
	if opts.MaxBitrate < 0 || opts.MaxBitrate > math.MaxInt32 {
		return core.Policy{}, fmt.Errorf("the bitrate limit must be from 0 to %d bits per second", math.MaxInt32)
	}

	p := base.Clone()
	for _, f := range alwaysOn {
		p.SetBool(f, true)
	}
	for _, perm := range permissions {
		on := slices.Contains(preset.Permissions, perm.Name) || slices.Contains(opts.Allow, perm.Name)
		perm.set(&p, on && !slices.Contains(opts.Deny, perm.Name))
	}
	for _, f := range alwaysOff {
		p.SetBool(f, false)
	}
	p.SetInt(core.FieldMaxActiveSessions, sessions)
	p.SetInt(core.FieldLoginAttemptsBeforeLockout, loginAttempts)
	p.SetInt(core.FieldRemoteClientBitrateLimit, opts.MaxBitrate)
	p.SetBool(core.FieldEnableAllFolders, len(libraries) == 0)
	lists := map[core.ListField][]string{
		core.FieldEnabledFolders:                   libraries,
		core.FieldEnableContentDeletionFromFolders: nil,
	}
	if len(libraries) > 0 {
		// Plugin channels are not libraries, so they would escape the limit.
		p.SetBool(core.FieldEnableAllChannels, false)
		lists[core.FieldEnabledChannels] = nil
	}
	for f, items := range lists {
		if err := p.SetList(f, items); err != nil {
			return core.Policy{}, err
		}
	}
	if err := verify(p); err != nil {
		return core.Policy{}, err
	}
	return p, nil
}

func (perm permission) set(p *core.Policy, on bool) {
	for _, f := range perm.bools {
		p.SetBool(f, on)
	}
	if perm.syncPlay {
		access := syncPlayNone
		if on {
			access = syncPlayFull
		}
		p.SetText(core.FieldSyncPlayAccess, access)
	}
}

// verify checks what will be sent, not what was meant. Parsing it again rejects
// keys that differ only in case: the server could take the unsafe one of the two.
func verify(p core.Policy) error {
	data, err := p.JSON()
	if err != nil {
		return err
	}
	sent, err := core.ParsePolicy(data)
	if err != nil {
		return err
	}
	for _, f := range alwaysOff {
		if on, err := sent.Bool(f); err != nil {
			return err
		} else if on {
			return fmt.Errorf("%w: %s must be off", core.ErrPolicyField, f)
		}
	}
	folders, err := sent.List(core.FieldEnableContentDeletionFromFolders)
	if err != nil {
		return err
	}
	if len(folders) > 0 {
		return fmt.Errorf("%w: %s must be empty", core.ErrPolicyField, core.FieldEnableContentDeletionFromFolders)
	}
	return nil
}

func findPreset(name string) (Preset, error) {
	if name == "" {
		name = DefaultPreset
	}
	var names []string
	for _, p := range Presets() {
		if p.Name == name {
			return p, nil
		}
		names = append(names, p.Name)
	}
	return Preset{}, fmt.Errorf("unknown preset %q: use %s", name, strings.Join(names, ", "))
}

func checkNames(lists ...[]string) error {
	var valid []string
	for _, p := range permissions {
		valid = append(valid, p.Name)
	}
	for _, name := range slices.Concat(lists...) {
		if !slices.Contains(valid, name) {
			return fmt.Errorf("unknown permission %q: use %s", name, strings.Join(valid, ", "))
		}
	}
	return nil
}

var hexDigits = regexp.MustCompile(`^[0-9a-f]{32}$`)

// checkBlockLists refuses a base with old block lists. They can make the server
// ignore EnabledFolders, and it does not let a policy update clear them.
func checkBlockLists(base core.Policy) error {
	for _, f := range []core.ListField{"BlockedMediaFolders", "BlockedChannels"} {
		if !base.Has(string(f)) {
			continue
		}
		items, err := base.List(f)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			return fmt.Errorf("%w: cannot limit libraries while %s is set", core.ErrPolicyField, f)
		}
	}
	return nil
}

// checkLibraries also drops repeated IDs.
func checkLibraries(ids []string) ([]string, error) {
	if ids != nil && len(ids) == 0 {
		return nil, errors.New("the list of libraries is empty")
	}
	var list []string
	seen := make(map[string]bool)
	for _, id := range ids {
		if id == "" {
			return nil, errors.New("a library ID is empty")
		}
		key := normalID(id)
		if !hexDigits.MatchString(key) {
			return nil, fmt.Errorf("invalid library ID %q: it must be 32 hex digits, with or without dashes", id)
		}
		if !seen[key] {
			seen[key] = true
			list = append(list, id)
		}
	}
	return list, nil
}

// normalID removes what differs between the ways the server writes one ID.
func normalID(id string) string { return strings.ToLower(strings.ReplaceAll(id, "-", "")) }
