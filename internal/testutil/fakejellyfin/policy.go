package fakejellyfin

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/anbarsaleem/passerby/internal/core"
)

// defaultPolicy is what a policy write falls back to for each field it leaves out:
// full access, apart from admin rights. A new user gets nearly the same.
const defaultPolicy = `{
	"IsAdministrator": false,
	"IsHidden": true,
	"EnableCollectionManagement": false,
	"EnableSubtitleManagement": false,
	"EnableLyricManagement": false,
	"IsDisabled": false,
	"BlockedTags": [],
	"AllowedTags": [],
	"EnableUserPreferenceAccess": true,
	"AccessSchedules": [],
	"BlockUnratedItems": [],
	"EnableRemoteControlOfOtherUsers": false,
	"EnableSharedDeviceControl": true,
	"EnableRemoteAccess": true,
	"EnableLiveTvManagement": true,
	"EnableLiveTvAccess": true,
	"EnableMediaPlayback": true,
	"EnableAudioPlaybackTranscoding": true,
	"EnableVideoPlaybackTranscoding": true,
	"EnablePlaybackRemuxing": true,
	"ForceRemoteSourceTranscoding": false,
	"EnableContentDeletion": false,
	"EnableContentDeletionFromFolders": [],
	"EnableContentDownloading": true,
	"EnableSyncTranscoding": true,
	"EnableMediaConversion": true,
	"EnabledDevices": [],
	"EnableAllDevices": true,
	"EnabledChannels": [],
	"EnableAllChannels": true,
	"EnabledFolders": [],
	"EnableAllFolders": true,
	"InvalidLoginAttemptCount": 0,
	"LoginAttemptsBeforeLockout": -1,
	"MaxActiveSessions": 0,
	"EnablePublicSharing": true,
	"BlockedMediaFolders": [],
	"BlockedChannels": [],
	"RemoteClientBitrateLimit": 0,
	"AuthenticationProviderId": "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider",
	"PasswordResetProviderId": "Jellyfin.Server.Implementations.Users.DefaultPasswordResetProvider",
	"SyncPlayAccess": "CreateAndJoinGroups"
}`

func newPolicy() core.Policy {
	p, err := core.ParsePolicy([]byte(defaultPolicy))
	if err != nil {
		panic(err)
	}
	p.SetBool(core.FieldEnableLiveTvManagement, false)
	return p
}

func newAdminPolicy() core.Policy {
	p := newPolicy()
	for _, f := range []core.BoolField{
		core.FieldIsAdministrator, core.FieldEnableContentDeletion, core.FieldEnableRemoteControlOfOtherUsers,
	} {
		p.SetBool(f, true)
	}
	return p
}

// storedPolicy returns what the server makes of a policy someone sends it.
// Fields the server does not have are dropped.
func storedPolicy(sent map[string]json.RawMessage) (core.Policy, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(defaultPolicy), &fields); err != nil {
		return core.Policy{}, err
	}
	byFold := make(map[string]json.RawMessage, len(sent))
	for name, value := range sent {
		byFold[strings.ToLower(name)] = value
	}
	for _, name := range []string{"AuthenticationProviderId", "PasswordResetProviderId"} {
		var id string
		if err := json.Unmarshal(byFold[strings.ToLower(name)], &id); err != nil || id == "" {
			return core.Policy{}, fmt.Errorf("%s is required", name)
		}
	}
	for _, name := range slices.Collect(maps.Keys(fields)) {
		value, ok := byFold[strings.ToLower(name)]
		if !ok {
			continue
		}
		stored, err := storedValue(name, fields[name], value)
		if err != nil {
			return core.Policy{}, fmt.Errorf("%s: %w", name, err)
		}
		fields[name] = stored
	}
	// These two are left out of an answer when they are not set.
	for _, name := range []string{"MaxParentalRating", "MaxParentalSubRating"} {
		if value, ok := byFold[strings.ToLower(name)]; ok && string(value) != "null" {
			stored, err := storedValue(name, json.RawMessage("0"), value)
			if err != nil {
				return core.Policy{}, fmt.Errorf("%s: %w", name, err)
			}
			fields[name] = stored
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return core.Policy{}, err
	}
	return core.ParsePolicy(data)
}

// storedValue checks that value has the same type as the default.
func storedValue(name string, def, value json.RawMessage) (json.RawMessage, error) {
	switch name {
	case "BlockedMediaFolders", "BlockedChannels":
		return def, nil // Accepted and ignored.
	case "AccessSchedules":
		var v []map[string]any
		if err := json.Unmarshal(value, &v); err != nil {
			return nil, err
		}
		if v == nil {
			return nil, errors.New("null")
		}
		return value, nil
	case "SyncPlayAccess":
		if !slices.Contains([]string{`"CreateAndJoinGroups"`, `"JoinGroups"`, `"None"`}, string(value)) {
			return nil, errors.New("unknown access")
		}
		return value, nil
	}
	switch def[0] {
	case '[':
		var items []string
		if err := json.Unmarshal(value, &items); err != nil {
			return nil, err
		}
		if items == nil && name != "BlockUnratedItems" {
			return nil, errors.New("null")
		}
		if name == "EnabledFolders" || name == "EnabledChannels" {
			for i, id := range items {
				if items[i] = normalID(id); !isID(items[i]) {
					return nil, errors.New("not an id")
				}
			}
		}
		return json.Marshal(joinAndSplit(items))
	case '"':
		return value, sameType[string](value)
	case 't', 'f':
		return value, sameType[bool](value)
	default:
		if name == "LoginAttemptsBeforeLockout" && string(value) == "0" {
			return json.RawMessage("3"), nil
		}
		return value, sameType[int32](value)
	}
}

// joinAndSplit is how the server stores a list: an item with a comma comes back
// as two.
func joinAndSplit(items []string) []string {
	joined := strings.Join(items, ",")
	if joined == "" {
		return []string{}
	}
	return strings.Split(joined, ",")
}

func sameType[T any](value json.RawMessage) error {
	var v *T
	if err := json.Unmarshal(value, &v); err != nil {
		return err
	}
	if v == nil {
		return errors.New("null")
	}
	return nil
}

func isID(s string) bool {
	return len(s) == 32 && strings.Trim(s, "0123456789abcdef") == ""
}
