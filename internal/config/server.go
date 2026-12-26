package config

import (
	"crypto/rand"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Server is a saved server. It holds nothing secret.
type Server struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// ServerID is public: anyone can ask the server for it.
	ServerID string `json:"server_id"`
	// DeviceID identifies this installation to the server, see NewDeviceID.
	DeviceID      string `json:"device_id"`
	AllowInsecure bool   `json:"allow_insecure,omitempty"`
	// HealthURL is the background service's health address, if there is one.
	HealthURL string `json:"health_url,omitempty"`
	// UserName is who signed in. It is for display only and empty for an API key.
	UserName string `json:"user_name,omitempty"`
}

var (
	validName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	validID   = regexp.MustCompile(`^[!-~]{1,128}$`)
)

// NewDeviceID returns a random device ID.
func NewDeviceID() string { return "jellyttl-" + rand.Text() }

// ValidateName checks a server name.
func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("a server name must be 1 to 40 letters, digits, dashes or underscores")
	}
	return nil
}

// NormalizeURL checks the form of a server address and removes trailing slashes.
// Its errors never repeat the address, which could contain a password.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("the address is not a valid URL")
	}
	port, portErr := strconv.ParseUint(u.Port(), 10, 16)
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("the address must start with http:// or https://")
	case u.User != nil:
		return "", errors.New("the address must not contain a user name or password")
	case u.Hostname() == "":
		return "", errors.New("the address has no host name")
	case u.Port() == "" && strings.HasSuffix(u.Host, ":"), u.Port() != "" && (portErr != nil || port == 0):
		return "", errors.New("the address has an invalid port")
	case strings.ContainsAny(raw, "?#"):
		return "", errors.New("the address must not contain a query or fragment")
	}
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/"), nil
}

// clean validates s and returns it in the form that is stored.
func (s Server) clean() (Server, error) {
	if err := ValidateName(s.Name); err != nil {
		return Server{}, err
	}
	var err error
	if s.URL, err = NormalizeURL(s.URL); err != nil {
		return Server{}, err
	}
	if s.HealthURL != "" {
		if s.HealthURL, err = NormalizeURL(s.HealthURL); err != nil {
			return Server{}, errors.New("health address: " + err.Error())
		}
	}
	if !validID.MatchString(s.ServerID) {
		return Server{}, errors.New("the server ID is missing or malformed")
	}
	if !validID.MatchString(s.DeviceID) {
		return Server{}, errors.New("the device ID is missing or malformed")
	}
	s.UserName = core.SanitizeText(s.UserName)
	return s, nil
}
