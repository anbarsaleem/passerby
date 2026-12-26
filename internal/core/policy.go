package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The policy fields passerby knows, grouped by type so that a field can only be
// read and written as what it is.
type (
	// BoolField names a policy field that holds true or false.
	BoolField string
	// IntField names a policy field that holds a whole number.
	IntField string
	// StringField names a policy field that holds text.
	StringField string
	// ListField names a policy field that holds a list of strings.
	ListField string
)

// Boolean policy fields.
const (
	FieldIsAdministrator                 BoolField = "IsAdministrator"
	FieldIsHidden                        BoolField = "IsHidden"
	FieldIsDisabled                      BoolField = "IsDisabled"
	FieldEnableAllFolders                BoolField = "EnableAllFolders"
	FieldEnableAllChannels               BoolField = "EnableAllChannels"
	FieldEnableAllDevices                BoolField = "EnableAllDevices"
	FieldEnableMediaPlayback             BoolField = "EnableMediaPlayback"
	FieldEnableAudioPlaybackTranscoding  BoolField = "EnableAudioPlaybackTranscoding"
	FieldEnableVideoPlaybackTranscoding  BoolField = "EnableVideoPlaybackTranscoding"
	FieldEnablePlaybackRemuxing          BoolField = "EnablePlaybackRemuxing"
	FieldForceRemoteSourceTranscoding    BoolField = "ForceRemoteSourceTranscoding"
	FieldEnableContentDownloading        BoolField = "EnableContentDownloading"
	FieldEnableContentDeletion           BoolField = "EnableContentDeletion"
	FieldEnableSyncTranscoding           BoolField = "EnableSyncTranscoding"
	FieldEnableMediaConversion           BoolField = "EnableMediaConversion"
	FieldEnableLiveTvAccess              BoolField = "EnableLiveTvAccess"
	FieldEnableLiveTvManagement          BoolField = "EnableLiveTvManagement"
	FieldEnableRemoteAccess              BoolField = "EnableRemoteAccess"
	FieldEnableRemoteControlOfOtherUsers BoolField = "EnableRemoteControlOfOtherUsers"
	FieldEnableSharedDeviceControl       BoolField = "EnableSharedDeviceControl"
	FieldEnablePublicSharing             BoolField = "EnablePublicSharing"
	FieldEnableCollectionManagement      BoolField = "EnableCollectionManagement"
	FieldEnableSubtitleManagement        BoolField = "EnableSubtitleManagement"
	FieldEnableLyricManagement           BoolField = "EnableLyricManagement"
	FieldEnableUserPreferenceAccess      BoolField = "EnableUserPreferenceAccess"
)

// Numeric policy fields.
const (
	// FieldLoginAttemptsBeforeLockout: -1 means off, the server turns 0 into 3.
	FieldLoginAttemptsBeforeLockout IntField = "LoginAttemptsBeforeLockout"
	// FieldInvalidLoginAttemptCount goes back to 0 with a correct password. The
	// server does not count while the user is disabled.
	FieldInvalidLoginAttemptCount IntField = "InvalidLoginAttemptCount"
	// FieldMaxActiveSessions: 0 means no limit.
	FieldMaxActiveSessions IntField = "MaxActiveSessions"
	// FieldRemoteClientBitrateLimit is in bits per second, 0 means no limit.
	FieldRemoteClientBitrateLimit IntField = "RemoteClientBitrateLimit"
)

// Text policy fields.
const (
	// FieldAuthenticationProviderID and FieldPasswordResetProviderID are
	// required by the server. Keep the values it returned.
	FieldAuthenticationProviderID StringField = "AuthenticationProviderId"
	FieldPasswordResetProviderID  StringField = "PasswordResetProviderId"
	// FieldSyncPlayAccess is one of the server's access level names.
	FieldSyncPlayAccess StringField = "SyncPlayAccess"
)

// List policy fields.
const (
	FieldBlockedTags                      ListField = "BlockedTags"
	FieldAllowedTags                      ListField = "AllowedTags"
	FieldEnabledFolders                   ListField = "EnabledFolders"
	FieldEnabledChannels                  ListField = "EnabledChannels"
	FieldEnabledDevices                   ListField = "EnabledDevices"
	FieldEnableContentDeletionFromFolders ListField = "EnableContentDeletionFromFolders"
)

// Policy is a user's permissions as the server sent them. The server replaces
// the whole policy on every write, so fields passerby does not know are kept
// exactly as they were. Always start from a policy the server returned.
//
// Policy behaves as a value: changing a copy never changes the original.
// The zero value has no fields and cannot be sent to a server.
type Policy struct {
	// Values are never modified in place, and setters replace the map.
	fields map[string]json.RawMessage
}

// ParsePolicy reads a policy from a JSON object.
func ParsePolicy(data []byte) (Policy, error) {
	var p Policy
	err := json.Unmarshal(data, &p)
	return p, err
}

// UnmarshalJSON implements json.Unmarshaler.
func (p *Policy) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("policy is not a JSON object: %w", err)
	}
	if fields == nil {
		return errors.New("policy is null")
	}
	if err := checkDuplicates(data); err != nil {
		return err
	}
	p.fields = fields
	return nil
}

// checkDuplicates rejects a JSON object that has a key twice, including keys that
// differ only in case, which the server treats as the same. A decoder keeps just
// one of them, so passerby could take an administrator for an ordinary user.
func checkDuplicates(object []byte) error {
	dec := json.NewDecoder(bytes.NewReader(object))
	if _, err := dec.Token(); err != nil { // The opening brace.
		return err
	}
	seen := make(map[string]bool)
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := token.(string)
		if !ok {
			return errors.New("policy has a key that is not a string")
		}
		// Both conversions are needed to fold letters such as the long s.
		folded := strings.ToLower(strings.ToUpper(name))
		if seen[folded] {
			return fmt.Errorf("%w: %q appears more than once", ErrPolicyField, name)
		}
		seen[folded] = true
		var skipped json.RawMessage
		if err := dec.Decode(&skipped); err != nil {
			return err
		}
	}
	return nil
}

// JSON returns the policy as a JSON object, ready to send. Unlike json.Marshal
// it copies every untouched value byte for byte.
func (p Policy) JSON() ([]byte, error) {
	if len(p.fields) == 0 {
		return nil, errors.New("policy is empty")
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for i, name := range slices.Sorted(maps.Keys(p.fields)) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(encode(name))
		b.WriteByte(':')
		b.Write(p.fields[name])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// MarshalJSON implements json.Marshaler. json.Marshal may reformat the result
// without changing its meaning. Use JSON to build a request body.
func (p Policy) MarshalJSON() ([]byte, error) {
	if len(p.fields) == 0 {
		return []byte("null"), nil
	}
	return p.JSON()
}

// Clone returns a deep copy.
func (p Policy) Clone() Policy {
	if p.fields == nil {
		return Policy{}
	}
	fields := make(map[string]json.RawMessage, len(p.fields))
	for name, value := range p.fields {
		fields[name] = bytes.Clone(value)
	}
	return Policy{fields: fields}
}

// Has reports whether the policy has the named field, known or not.
func (p Policy) Has(name string) bool {
	_, ok := p.fields[name]
	return ok
}

// IsAdministrator reports whether the user is an administrator. On error the
// answer is unknown and the caller must not treat the user as an ordinary one.
func (p Policy) IsAdministrator() (bool, error) { return p.Bool(FieldIsAdministrator) }

// IsDisabled reports whether the user is disabled. On error the answer is unknown.
func (p Policy) IsDisabled() (bool, error) { return p.Bool(FieldIsDisabled) }

// BlockedTags returns the blocked tags.
func (p Policy) BlockedTags() ([]string, error) { return p.List(FieldBlockedTags) }

// Bool reads a boolean field. A field that is missing, null or of another type
// is an ErrPolicyField error, never false.
func (p Policy) Bool(f BoolField) (bool, error) { return get[bool](p, string(f)) }

// Int reads a numeric field, with errors as for Bool.
func (p Policy) Int(f IntField) (int, error) { return get[int](p, string(f)) }

// Text reads a text field, with errors as for Bool.
func (p Policy) Text(f StringField) (string, error) { return get[string](p, string(f)) }

// List reads a list field, with errors as for Bool, except that null is an
// empty list: that is how the server may write a list with nothing in it.
func (p Policy) List(f ListField) ([]string, error) {
	raw, ok := p.fields[string(f)]
	if !ok {
		return nil, fieldError(string(f), "missing")
	}
	var items []*string
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fieldError(string(f), "not a list of strings")
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		if item == nil {
			return nil, fieldError(string(f), "contains null")
		}
		list = append(list, *item)
	}
	return list, nil
}

// SetBool sets a boolean field, adding it if needed.
func (p *Policy) SetBool(f BoolField, v bool) { p.set(string(f), encode(v)) }

// SetInt sets a numeric field, adding it if needed.
func (p *Policy) SetInt(f IntField, v int) { p.set(string(f), encode(v)) }

// SetText sets a text field, adding it if needed.
func (p *Policy) SetText(f StringField, v string) { p.set(string(f), encode(v)) }

// SetList replaces a list field, adding it if needed. The server stores lists
// comma-separated, so an item that is empty or contains a comma would come back
// as something else and is refused.
func (p *Policy) SetList(f ListField, items []string) error {
	for _, item := range items {
		if item == "" || strings.Contains(item, ",") {
			return fmt.Errorf("%s: item %q is empty or contains a comma", f, item)
		}
	}
	if items == nil {
		items = []string{} // Encode as [], not null.
	}
	p.set(string(f), encode(items))
	return nil
}

// Raw returns a field that has no type here, as the server sent it.
func (p Policy) Raw(name string) (json.RawMessage, bool) {
	raw, ok := p.fields[name]
	return bytes.Clone(raw), ok
}

// SetRaw sets such a field. The value must be valid JSON.
func (p *Policy) SetRaw(name string, value json.RawMessage) { p.set(name, bytes.Clone(value)) }

func (p *Policy) set(name string, value json.RawMessage) {
	fields := maps.Clone(p.fields)
	if fields == nil {
		fields = make(map[string]json.RawMessage)
	}
	fields[name] = value
	p.fields = fields
}

func get[T any](p Policy, name string) (T, error) {
	var zero T
	raw, ok := p.fields[name]
	if !ok {
		return zero, fieldError(name, "missing")
	}
	// Decoding null into a plain value succeeds and leaves it unset, which would
	// turn "unknown" into false. A pointer tells the two apart.
	var v *T
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return zero, fieldError(name, fmt.Sprintf("not a %T", zero))
	}
	return *v, nil
}

func fieldError(name, problem string) error {
	return fmt.Errorf("%w: %s is %s", ErrPolicyField, name, problem)
}

// encode is only used for types that always have a JSON form.
func encode(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic("core: cannot encode policy value: " + err.Error())
	}
	return data
}
