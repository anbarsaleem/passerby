package jellyfin

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const maxErrorText = 200

func errBadAnswer() error {
	return fmt.Errorf("%w: the answer is not what a Jellyfin server sends", core.ErrUnavailable)
}

// transportError describes a call that got no complete answer. It never wraps
// err, because net/http puts the URL in it.
func transportError(ctx context.Context, err error, secrets []core.Secret) error {
	var (
		redirect *redirectError
		dns      *net.DNSError
		cert     *tls.CertificateVerificationError
		op       *net.OpError
		timeout  net.Error
	)
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return fmt.Errorf("%w: %w", core.ErrUnavailable, context.Canceled)
	case ctx.Err() != nil, errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("%w: no answer in time: %w", core.ErrUnavailable, context.DeadlineExceeded)
	case errors.Is(err, core.ErrInsecureURL):
		return fmt.Errorf("%w: its name leads to an address where plain HTTP is not allowed", core.ErrInsecureURL)
	case errors.As(err, &redirect):
		return fmt.Errorf("%w: it redirects to host %q, use its final address instead",
			core.ErrUnavailable, cleanText(redirect.host, secrets))
	case errors.As(err, &dns):
		return fmt.Errorf("%w: its host name could not be looked up", core.ErrUnavailable)
	case errors.As(err, &cert):
		return fmt.Errorf("%w: its certificate is not valid: %s", core.ErrUnavailable, cleanText(cert.Err.Error(), secrets))
	case errors.As(err, &op):
		return fmt.Errorf("%w: connection failed: %s", core.ErrUnavailable, cleanText(op.Err.Error(), secrets))
	}
	return fmt.Errorf("%w: the connection broke or did not speak HTTP", core.ErrUnavailable)
}

func statusError(resp *http.Response, secrets []core.Secret) error {
	switch code := resp.StatusCode; {
	case code == http.StatusUnauthorized:
		return core.ErrUnauthorized
	case code == http.StatusForbidden:
		return core.ErrForbidden
	case code == http.StatusNotFound:
		return core.ErrNotFound
	case code < 400 || code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests:
		return fmt.Errorf("%w: HTTP status %d", core.ErrUnavailable, code)
	}
	if text := cleanText(errorText(resp), secrets); text != "" {
		return fmt.Errorf("the server refused the request (HTTP status %d): %s", resp.StatusCode, text)
	}
	return fmt.Errorf("the server refused the request (HTTP status %d)", resp.StatusCode)
}

// errorText finds the server's explanation, and ignores HTML pages.
func errorText(resp *http.Response) string {
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil {
		return ""
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mediaType {
	case "text/plain":
		return string(data)
	case "application/json", "application/problem+json":
		var text string
		if json.Unmarshal(data, &text) == nil {
			return text
		}
		var problem struct{ Title string }
		if json.Unmarshal(data, &problem) == nil {
			return problem.Title
		}
	}
	return ""
}

// cleanText makes server text short and printable, and removes secrets that the
// server echoed. Sanitizing first stops invisible characters from hiding one.
func cleanText(s string, secrets []core.Secret) string {
	s = core.SanitizeTextLimit(s, 8<<10)
	for _, secret := range secrets {
		if value := secret.Reveal(); value != "" {
			s = strings.ReplaceAll(s, value, "[redacted]")
			s = strings.ReplaceAll(s, url.QueryEscape(value), "[redacted]")
		}
	}
	return core.SanitizeTextLimit(s, maxErrorText)
}
