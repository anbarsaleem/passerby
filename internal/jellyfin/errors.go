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

const (
	maxErrorText = 200
	maxErrorBody = 4 << 10
)

// errRefused marks an answer that says the request was not carried out.
var errRefused = errors.New("the server refused the request")

func errBadAnswer() error {
	return fmt.Errorf("%w: the answer is not what a Jellyfin server sends", core.ErrUnavailable)
}

// transportError describes a call that got no complete answer. It never wraps
// err, because net/http puts the URL in it.
func (c *Client) transportError(ctx context.Context, err error, sensitive bool) error {
	var (
		redirect *redirectError
		dns      *net.DNSError
		cert     *tls.CertificateVerificationError
		op       *net.OpError
		timeout  net.Error
	)
	problem, detail := "the connection broke or did not speak HTTP", ""
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return fmt.Errorf("%w: %w", core.ErrUnavailable, context.Canceled)
	case ctx.Err() != nil, errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("%w: no answer in time: %w", core.ErrUnavailable, context.DeadlineExceeded)
	case errors.Is(err, core.ErrInsecureURL):
		return fmt.Errorf("%w: its name leads to an address where plain HTTP is not allowed", core.ErrInsecureURL)
	case errors.As(err, &redirect):
		problem, detail = "it redirects elsewhere, use its final address instead", "host "+redirect.host
	case errors.As(err, &dns):
		problem = "its host name could not be looked up"
	case errors.As(err, &cert):
		problem, detail = "its certificate is not valid", cert.Err.Error()
	case errors.As(err, &op):
		problem, detail = "connection failed", op.Err.Error()
	}
	return fmt.Errorf("%w: %s%s", core.ErrUnavailable, problem, c.suffix(detail, sensitive))
}

func (c *Client) statusError(resp *http.Response, sensitive bool) error {
	switch code := resp.StatusCode; {
	case code == http.StatusUnauthorized:
		return refusal{core.ErrUnauthorized}
	case code == http.StatusForbidden:
		return refusal{core.ErrForbidden}
	case code == http.StatusNotFound:
		return refusal{core.ErrNotFound}
	case code == http.StatusTooManyRequests:
		return refusal{fmt.Errorf("%w: HTTP status %d", core.ErrUnavailable, code)}
	case code < 400 || code >= 500 || code == http.StatusRequestTimeout:
		return fmt.Errorf("%w: HTTP status %d", core.ErrUnavailable, code)
	}
	return fmt.Errorf("%w (HTTP status %d)%s", errRefused, resp.StatusCode, c.suffix(errorText(resp), sensitive))
}

// refusal adds errRefused to an error without changing its text.
type refusal struct{ error }

func (r refusal) Unwrap() []error { return []error{r.error, errRefused} }

// errorText finds the server's explanation, and ignores HTML pages. Text that was
// cut off is dropped, as it could end in part of a secret.
func errorText(resp *http.Response) string {
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	if err != nil || len(data) > maxErrorBody {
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

// suffix makes server text fit to end an error with. It drops the text if the
// request was sensitive or the text contains the token.
func (c *Client) suffix(text string, sensitive bool) string {
	// Sanitizing first stops invisible characters from hiding the token.
	text = core.SanitizeTextLimit(text, 2*maxErrorBody)
	if sensitive || text == "" || containsSecret(text, c.credential.Token.Reveal()) {
		return ""
	}
	return ": " + core.SanitizeTextLimit(text, maxErrorText)
}

func containsSecret(text, secret string) bool {
	if secret == "" {
		return false
	}
	text = strings.ToLower(text)
	for _, form := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret)} {
		if strings.Contains(text, strings.ToLower(form)) {
			return true
		}
	}
	return false
}
