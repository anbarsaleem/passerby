package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const (
	// DefaultHealthListen is where health checks are answered by default.
	DefaultHealthListen = "127.0.0.1:8098"
	healthPath          = "/healthz"
	healthTimeout       = 5 * time.Second
)

// health knows when the last pass succeeded.
type health struct {
	clock   core.Clock
	limit   time.Duration
	version string
	guard   bool

	mu   sync.Mutex
	last time.Time
}

func (h *health) succeeded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last = h.clock.Now()
}

// healthStatus is all that an anonymous caller may learn.
type healthStatus struct {
	Status string `json:"status"`
	// LastSuccess is null before the first successful pass.
	LastSuccess *time.Time `json:"last_success"`
	Version     string     `json:"version"`
	Guard       bool       `json:"guard"` // Whether it is on.
}

func (h *health) status() (int, healthStatus) {
	h.mu.Lock()
	defer h.mu.Unlock()
	body := healthStatus{Status: "unhealthy", Version: h.version, Guard: h.guard}
	if h.last.IsZero() {
		return http.StatusServiceUnavailable, body
	}
	last := h.last.UTC().Truncate(time.Second)
	body.LastSuccess = &last
	if h.clock.Now().Sub(h.last) > h.limit {
		return http.StatusServiceUnavailable, body
	}
	body.Status = "ok"
	return http.StatusOK, body
}

func (h *health) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	code, body := h.status()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// serve returns when ctx ends, or if the listener fails.
func (h *health) serve(ctx context.Context, listener net.Listener) error {
	mux := http.NewServeMux()
	mux.Handle("GET "+healthPath, h)
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: healthTimeout,
		ReadTimeout:       healthTimeout,
		WriteTimeout:      healthTimeout,
		IdleTimeout:       healthTimeout,
		MaxHeaderBytes:    8 << 10,
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	return server.Serve(listener)
}

// HealthURL is where the service that listens on this address can be asked from the
// same machine.
func HealthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", errors.New("the health address must look like " + DefaultHealthListen)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
		if ip != nil && ip.To4() == nil {
			host = "::1"
		}
	}
	return "http://" + net.JoinHostPort(host, port) + healthPath, nil
}

// CheckHealth asks the service that listens on this address on this machine.
func CheckHealth(ctx context.Context, listen string) error {
	address, err := HealthURL(listen)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("the health address is not valid")
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // No proxy.
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("the service does not answer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.CopyN(io.Discard, resp.Body, 4<<10)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the service is not healthy: HTTP status %d", resp.StatusCode)
	}
	return nil
}
