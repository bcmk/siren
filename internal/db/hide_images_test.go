package db

import (
	"maps"
	"slices"
	"testing"
)

func TestSetHideImages(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	insertStreamerRow(db.Database, Streamer{Nickname: "known"})
	insertStreamerRow(db.Database, Streamer{Nickname: "other"})

	// Each step acts on what the steps before it left
	steps := []struct {
		name     string
		nickname string
		hide     bool
		want     bool
		wantOff  []string
	}{
		{"hide a known streamer's", "known", true, true, []string{"known"}},
		{"hide an unknown streamer's", "unknown", true, false, []string{"known"}},
		{"show a known streamer's", "known", false, true, nil},
		{"show an unknown streamer's", "unknown", false, false, nil},
	}
	for _, s := range steps {
		got := db.SetHideImages(s.nickname, s.hide)
		off := db.StreamersWithImagesOff()
		t.Run(s.name, func(t *testing.T) {
			if got != s.want {
				t.Errorf("got %t, want %t", got, s.want)
			}
			if !slices.Equal(off, s.wantOff) {
				t.Errorf("images off = %v, want %v", off, s.wantOff)
			}
		})
	}
}

func TestNewNotificationsHideImages(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	userID := db.EnsureUserAndChat("ep", 1)
	hiding := insertStreamerRow(db.Database, Streamer{Nickname: "hiding"})
	showing := insertStreamerRow(db.Database, Streamer{Nickname: "showing"})
	db.StoreNotifications([]Notification{
		{Endpoint: "ep", UserID: userID, StreamerID: &hiding},
		{Endpoint: "ep", UserID: userID, StreamerID: &showing},
	})
	db.SetHideImages("hiding", true)
	got := map[string]bool{}
	for _, n := range db.NewNotifications() {
		got[n.Nickname] = n.HideImages
	}
	if want := map[string]bool{"hiding": true, "showing": false}; !maps.Equal(got, want) {
		t.Errorf("hide images = %v, want %v", got, want)
	}
}
