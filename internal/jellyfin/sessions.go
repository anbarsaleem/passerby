package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

type wireSession struct {
	ID               string `json:"Id"`
	UserID           string `json:"UserId"`
	UserName         string
	DeviceID         string `json:"DeviceId"`
	DeviceName       string
	Client           string
	RemoteEndPoint   string
	LastActivityDate wireTime
	PlaySessionID    string `json:"PlaySessionId"`
	NowPlayingItem   *struct {
		ID   string `json:"Id"`
		Name string
	}
}

func (w wireSession) session() core.Session {
	s := core.Session{
		ID:            w.ID,
		UserID:        w.UserID,
		UserName:      w.UserName,
		DeviceID:      w.DeviceID,
		DeviceName:    w.DeviceName,
		Client:        w.Client,
		RemoteAddr:    w.RemoteEndPoint,
		LastActivity:  w.LastActivityDate.Time,
		PlaySessionID: w.PlaySessionID,
	}
	if strings.Trim(w.UserID, "0-") == "" { // The server writes "no user" as zeros.
		s.UserID = ""
	}
	if w.NowPlayingItem != nil {
		s.NowPlaying = &core.NowPlaying{ItemID: w.NowPlayingItem.ID, Name: w.NowPlayingItem.Name}
	}
	return s
}

// ListSessions implements core.SessionAPI.
func (c *Client) ListSessions(ctx context.Context) ([]core.Session, error) {
	var out []wireSession
	err := c.do(ctx, request{method: http.MethodGet, path: "/Sessions", out: &out})
	if err == nil && out == nil {
		err = errBadAnswer()
	}
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	sessions := make([]core.Session, 0, len(out))
	for _, w := range out {
		sessions = append(sessions, w.session())
	}
	return sessions, nil
}

// SendMessage implements core.SessionAPI.
func (c *Client) SendMessage(ctx context.Context, sessionID string, message core.Message) error {
	if err := checkSessionID(sessionID); err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	body := struct {
		Header    string
		Text      string
		TimeoutMs int64 `json:",omitempty"`
	}{message.Header, message.Text, max(0, message.Timeout.Milliseconds())}
	err := c.do(ctx, request{method: http.MethodPost, path: "/Sessions/" + sessionID + "/Message", body: body})
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	return nil
}

// StopPlayback implements core.SessionAPI.
func (c *Client) StopPlayback(ctx context.Context, sessionID string) error {
	if err := checkSessionID(sessionID); err != nil {
		return fmt.Errorf("stop playback: %w", err)
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/Sessions/" + sessionID + "/Playing/Stop"})
	if err != nil {
		return fmt.Errorf("stop playback: %w", err)
	}
	return nil
}

// StopEncoding implements core.SessionAPI.
func (c *Client) StopEncoding(ctx context.Context, deviceID, playSessionID string) error {
	if deviceID == "" {
		return errors.New("stop encoding: the device ID is empty")
	}
	query := url.Values{"deviceId": {deviceID}, "playSessionId": {playSessionID}}
	err := c.do(ctx, request{method: http.MethodDelete, path: "/Videos/ActiveEncodings", query: query})
	if err != nil {
		return fmt.Errorf("stop encoding: %w", err)
	}
	return nil
}
