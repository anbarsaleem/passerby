package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const webhookTimeout = 10 * time.Second

// Webhook posts messages to a chat service. Its address is a secret: whoever
// knows it can post too. No error contains it.
type Webhook struct {
	address core.Secret
	client  *http.Client
	timeout time.Duration
}

// ErrBadWebhook means that the address itself is wrong, not just hard to read.
var ErrBadWebhook = errors.New("not an allowed webhook address")

var (
	errPublicHTTP  = errors.New("the webhook address must use https://, except on a private network")
	errMaybePosted = errors.New("no answer")
)

// NewWebhook checks the address. It does not contact the service.
func NewWebhook(address core.Secret) (*Webhook, error) {
	u, err := url.Parse(address.Reveal())
	if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("%w: it is not a valid https:// address", ErrBadWebhook)
	}
	dialer := &net.Dialer{Timeout: webhookTimeout}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: webhookTimeout, IdleConnTimeout: webhookTimeout, MaxResponseHeaderBytes: 64 << 10,
	}
	if u.Scheme == "http" {
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !privateAddr(ip) {
			return nil, fmt.Errorf("%w: %w", ErrBadWebhook, errPublicHTTP)
		}
		// Checked again for the address that a name leads to. A proxy would hide it.
		transport.Proxy = nil
		dialer.ControlContext = func(_ context.Context, _, address string, _ syscall.RawConn) error {
			if to, err := netip.ParseAddrPort(address); err != nil || !privateAddr(to.Addr()) {
				return errPublicHTTP
			}
			return nil
		}
	}
	return &Webhook{address: address, timeout: webhookTimeout, client: &http.Client{
		Transport: transport,
		// A redirect could lead the message, or a secret in the address, elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

func privateAddr(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || sharedAddresses.Contains(addr)
}

// send posts one message. It returns errMaybePosted if the service may have it.
func (w *Webhook) send(ctx context.Context, message string) error {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	var written atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) { written.Store(true) },
	})
	// Discord reads content, Slack reads text.
	body, err := json.Marshal(map[string]string{"content": message, "text": message})
	if err != nil {
		return errors.New("cannot encode the message")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.address.Reveal(), bytes.NewReader(body))
	if err != nil {
		return errors.New("the webhook address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "jellyttl")
	resp, err := w.client.Do(req)
	switch {
	case err == nil:
	case written.Load():
		return errMaybePosted
	case errors.Is(err, errPublicHTTP):
		return errPublicHTTP
	default: // The original error has the address in it.
		return errors.New("cannot connect")
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	return nil
}

// plain makes text from elsewhere harmless in a chat message: no mentions,
// formatting or slashes, which a full web address needs.
func plain(text string, limit int) string {
	text = strings.ReplaceAll(core.SanitizeTextLimit(text, limit), "@", "(at)")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || strings.ContainsRune(` -'.+,:;()%`, r) {
			return r
		}
		return ' '
	}, text)
}
