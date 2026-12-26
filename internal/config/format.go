package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	settingsFile    = "config.json"
	credentialsFile = "credentials.json"
	formatVersion   = 1
)

// settings is the content of config.json.
type settings struct {
	Version int      `json:"version"`
	Default string   `json:"default,omitempty"`
	Servers []Server `json:"servers"`
}

// savedCredential remembers which address and server the token was saved for.
type savedCredential struct {
	core.Credential
	url           string
	serverID      string
	allowInsecure bool
}

func (c savedCredential) matches(s Server) bool {
	return c.url == s.URL && c.serverID == s.ServerID && c.allowInsecure == s.AllowInsecure
}

// credentialEntry is the only type that holds a token as plain text. Use it for
// encoding and decoding only.
type credentialEntry struct {
	URL           string              `json:"url"`
	ServerID      string              `json:"server_id"`
	AllowInsecure bool                `json:"allow_insecure,omitempty"`
	Kind          core.CredentialKind `json:"kind"`
	Token         string              `json:"token"`
}

type credentialsContent struct {
	Version     int                        `json:"version"`
	Credentials map[string]credentialEntry `json:"credentials"`
}

func loadSettings(root *os.Root) (settings, error) {
	var cfg settings
	if err := loadJSON(root, settingsFile, ownerWrites, &cfg); err != nil {
		return settings{}, err
	}
	seen := map[string]bool{}
	for i, server := range cfg.Servers {
		server, err := server.clean()
		if err == nil && seen[server.Name] {
			err = errors.New("the name is used twice")
		}
		if err != nil {
			return settings{}, fmt.Errorf("%s, server number %d: %w", pathOf(root, settingsFile), i+1, err)
		}
		seen[server.Name] = true
		cfg.Servers[i] = server
	}
	if cfg.Default != "" && !seen[cfg.Default] {
		return settings{}, fmt.Errorf("%s: the default server is not in the list", pathOf(root, settingsFile))
	}
	cfg.sort()
	return cfg, nil
}

func saveSettings(root *os.Root, cfg settings) error {
	cfg.Version = formatVersion
	return saveJSON(root, settingsFile, cfg)
}

func loadCredentials(root *os.Root) (map[string]savedCredential, error) {
	var content credentialsContent
	if err := loadJSON(root, credentialsFile, ownerOnly, &content); err != nil {
		return nil, err
	}
	credentials := map[string]savedCredential{}
	for name, entry := range content.Credentials {
		credential := core.Credential{Kind: entry.Kind, Token: core.NewSecret(entry.Token)}
		if ValidateName(name) != nil || checkCredential(credential) != nil {
			return nil, damaged(pathOf(root, credentialsFile))
		}
		credentials[name] = savedCredential{
			Credential: credential, url: entry.URL, serverID: entry.ServerID, allowInsecure: entry.AllowInsecure,
		}
	}
	return credentials, nil
}

func saveCredentials(root *os.Root, credentials map[string]savedCredential) error {
	content := credentialsContent{Version: formatVersion, Credentials: map[string]credentialEntry{}}
	for name, c := range credentials {
		content.Credentials[name] = credentialEntry{
			URL: c.url, ServerID: c.serverID, AllowInsecure: c.allowInsecure, Kind: c.Kind, Token: c.Token.Reveal(),
		}
	}
	return saveJSON(root, credentialsFile, content)
}

// validToken allows what fits in a request header.
var validToken = regexp.MustCompile(`^[!-~]+$`)

const maxToken = 4096

func checkCredential(c core.Credential) error {
	if c.Kind != core.CredentialUserToken && c.Kind != core.CredentialAPIKey {
		return errors.New("unknown kind of credential")
	}
	token := c.Token.Reveal()
	if token == "" {
		return errors.New("the token is empty")
	}
	if len(token) > maxToken || !validToken.MatchString(token) {
		return errors.New("the token is malformed: it must be one line without spaces")
	}
	return nil
}

func damaged(path string) error {
	return fmt.Errorf("%s is damaged and was left as it is: repair it, or move it away to start again", path)
}

// loadJSON leaves out as it is if the file does not exist. The JSON package's
// errors can quote the file, so they are not passed on.
func loadJSON(root *os.Root, name string, rule accessRule, out any) error {
	data, err := readFile(root, name, rule)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	path := pathOf(root, name)
	var header struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(data, &header) != nil || header.Version < 1 {
		return damaged(path)
	}
	if header.Version > formatVersion {
		return fmt.Errorf("%s was written by a newer version of jellyttl: update jellyttl to use it", path)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields() // They would be lost at the next save.
	if decoder.Decode(out) != nil {
		return damaged(path)
	}
	return nil
}

func saveJSON(root *os.Root, name string, content any) error {
	data, err := json.MarshalIndent(content, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s failed", name)
	}
	if len(data) >= maxFile {
		return fmt.Errorf("%s would become too large", name)
	}
	if err := replaceFile(root, name, append(data, '\n')); err != nil {
		return fmt.Errorf("save %s: %w", pathOf(root, name), err)
	}
	return nil
}

func pathOf(root *os.Root, name string) string { return filepath.Join(root.Name(), name) }
