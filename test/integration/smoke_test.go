//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestSmoke(t *testing.T) {
	s := Start(t)
	t.Logf("Jellyfin %s", s.Version)
	token := s.SignIn(t, s.AdminName, s.AdminPassword)

	var folders struct{ Items []core.Library }
	if status := s.Call(t, token, http.MethodGet, "/Library/MediaFolders", nil, &folders); status != http.StatusOK {
		t.Fatalf("libraries: status %d", status)
	}
	kinds := make(map[string]string)
	for _, l := range folders.Items {
		kinds[l.ID] = l.CollectionType
	}
	if kinds[s.Movies.ID] != "movies" || kinds[s.Shows.ID] != "tvshows" {
		t.Errorf("libraries = %+v", folders.Items)
	}

	status, media, err := s.do(t.Context(), token, http.MethodGet, "/Videos/"+s.Movie+"/stream?static=true", nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("stream: status %d, %v", status, err)
	}
	// An MP4 file has its type in bytes 4 to 8.
	if len(media) < 1000 || string(media[4:8]) != "ftyp" {
		t.Errorf("the stream is not the clip: %d bytes", len(media))
	}
}
