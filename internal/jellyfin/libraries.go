package jellyfin

import (
	"context"
	"fmt"
	"net/http"

	"github.com/anbarsaleem/passerby/internal/core"
)

// ListLibraries implements core.LibraryAPI.
func (c *Client) ListLibraries(ctx context.Context) ([]core.Library, error) {
	var out struct {
		Items []struct {
			ID             string `json:"Id"`
			Name           string
			CollectionType string
		}
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/Library/MediaFolders", out: &out})
	if err == nil && out.Items == nil {
		err = errBadAnswer()
	}
	if err != nil {
		return nil, fmt.Errorf("list libraries: %w", err)
	}
	libraries := make([]core.Library, 0, len(out.Items))
	for _, item := range out.Items {
		if item.ID == "" {
			return nil, fmt.Errorf("list libraries: %w", errBadAnswer())
		}
		libraries = append(libraries, core.Library{ID: item.ID, Name: item.Name, CollectionType: item.CollectionType})
	}
	return libraries, nil
}
