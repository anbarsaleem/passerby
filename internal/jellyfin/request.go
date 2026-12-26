package jellyfin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"

	"github.com/anbarsaleem/passerby/internal/core"
)

// request describes one call. A nil out means the server must answer 204.
type request struct {
	method string
	path   string // Every variable part must already be a checked ID.
	query  url.Values
	body   any
	out    any
	// anonymous calls work without a credential and never send it.
	anonymous bool
	// sensitive requests carry a password or Quick Connect secret, which a server
	// can echo in many forms, so their errors never contain server text.
	sensitive bool
	// creates makes do return core.ErrOutcomeUnknown where it applies.
	creates bool
	// header, if set, receives the headers of a successful answer.
	header *http.Header
}

func (c *Client) do(ctx context.Context, r request) (err error) {
	if !r.anonymous && c.credential.Token.IsEmpty() {
		return core.ErrUnauthorized
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if r.creates {
		var connected atomic.Bool
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
		})
		defer func() {
			if err != nil && connected.Load() && !errors.Is(err, errRefused) {
				err = fmt.Errorf("%w: %w", core.ErrOutcomeUnknown, err)
			}
		}()
	}
	req, err := c.newRequest(ctx, r)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return c.transportError(ctx, err, r.sensitive)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return c.statusError(resp, r.sensitive)
	}
	want := http.StatusOK
	if r.out == nil {
		want = http.StatusNoContent
	}
	// A login page of a proxy also answers 200, so a write must get its exact status.
	if resp.StatusCode != want {
		return fmt.Errorf("%w: unexpected HTTP status %d", core.ErrUnavailable, resp.StatusCode)
	}
	if r.header != nil {
		*r.header = resp.Header
	}
	if r.out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return c.transportError(ctx, err, r.sensitive)
	}
	if len(data) > maxResponseSize {
		return fmt.Errorf("%w: the answer is too large", core.ErrUnavailable)
	}
	if err := json.Unmarshal(data, r.out); err != nil {
		return errBadAnswer()
	}
	return nil
}

func (c *Client) newRequest(ctx context.Context, r request) (*http.Request, error) {
	target := c.base + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	var body io.Reader
	if r.body != nil {
		data, ok := r.body.([]byte)
		if !ok {
			var err error
			if data, err = json.Marshal(r.body); err != nil {
				return nil, errors.New("cannot encode the request")
			}
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, body)
	if err != nil {
		return nil, errors.New("cannot build the request") // err would show the URL.
	}
	req.Header.Set("Authorization", c.authorization(!r.anonymous))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", clientName)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
