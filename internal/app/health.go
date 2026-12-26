package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const healthTimeout = 5 * time.Second

const (
	warnNoService = "no health address is saved for this server, so jellyttl cannot tell whether expired users are removed: " +
		"nobody is removed unless \"jellyttl serve\" or \"jellyttl reap\" runs"
	warnSkipped = "the health check was skipped: nobody is removed unless \"jellyttl serve\" or \"jellyttl reap\" runs"
)

// ErrNoHealthURL means that no health address is saved for the server.
var ErrNoHealthURL = errors.New(warnNoService)

// Health asks the background service whether it is running. It returns
// ErrNoHealthURL if jellyttl does not know where that is.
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
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.server.HealthURL, nil)
	if err != nil {
		return "", errors.New("the health address is not valid")
	}
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	const problem = "the background service that removes expired users is not healthy"
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", problem, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: HTTP status %d", problem, resp.StatusCode)
	}
	return "", nil
}
