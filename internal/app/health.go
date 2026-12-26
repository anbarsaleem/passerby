package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
)

const healthTimeout = 5 * time.Second

const (
	warnNoService = "no health address is saved for this server, so passerby cannot tell whether expired users are removed: " +
		"nobody is removed unless \"passerby serve\" or \"passerby reap\" runs"
	warnSkipped = "the health check was skipped: nobody is removed unless \"passerby serve\" or \"passerby reap\" runs"
)

// ErrNoHealthURL means that no health address is saved for the server.
var ErrNoHealthURL = errors.New(warnNoService)

// Health asks the background service whether it is running. It returns
// ErrNoHealthURL if passerby does not know where that is.
func (s *Service) Health(ctx context.Context) error {
	if s.server.HealthURL == "" {
		return ErrNoHealthURL
	}
	_, err := s.checkHealth(ctx, false)
	return err
}

// checkHealth returns a warning, or an error if the background service is not
// running. The request carries no credential.
func (s *Service) checkHealth(ctx context.Context, skip bool) (warning string, err error) {
	if s.server.HealthURL == "" {
		return warnNoService, nil
	}
	if skip {
		return warnSkipped, nil
	}
	return "", askHealth(ctx, s.server.HealthURL)
}

// HealthError means that the background service is not running properly.
type HealthError struct{ err error }

func (e HealthError) Error() string {
	return "the background service that removes expired users is not healthy: " + e.err.Error()
}
func (e HealthError) Unwrap() error { return e.err }

// CheckHealthURL asks the background service at an address that need not be saved.
func CheckHealthURL(ctx context.Context, address string) error {
	address, err := config.NormalizeURL(address)
	if err != nil {
		return InputError{err}
	}
	return askHealth(ctx, address)
}

// SetHealthURL saves the health address of a server. Empty removes it. It does
// not contact the background service.
func SetHealthURL(store *config.Store, name, address string) error {
	if address != "" {
		var err error
		if address, err = config.NormalizeURL(address); err != nil {
			return InputError{err}
		}
	}
	if err := store.SetHealthURL(name, address); err != nil {
		return fmt.Errorf("server %q: %w", name, err)
	}
	return nil
}

func askHealth(ctx context.Context, address string) error {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return HealthError{errors.New("the health address is not valid")}
	}
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return HealthError{err}
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthError{fmt.Errorf("HTTP status %d", resp.StatusCode)}
	}
	return nil
}
