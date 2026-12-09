package db

import (
	"reflect"
	"testing"
)

func TestSetPollAndStreamersToPoll(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)

	insertStreamerRow(db.Database, Streamer{Nickname: "alice"})

	if got := db.StreamersToPoll(); len(got) != 0 {
		t.Errorf("expected empty initial set, got %v", got)
	}

	// Toggle on/off on an existing streamer.
	if !db.SetPoll("alice", true) {
		t.Error("SetPoll(alice, true) should succeed")
	}
	if got := db.StreamersToPoll(); !reflect.DeepEqual(got, []string{"alice"}) {
		t.Errorf("after enabling alice, got %v", got)
	}

	if !db.SetPoll("alice", false) {
		t.Error("SetPoll(alice, false) should report success when row exists")
	}
	if got := db.StreamersToPoll(); len(got) != 0 {
		t.Errorf("after disabling alice, got %v", got)
	}

	// An unknown streamer is reported back so the owner notices typos.
	for _, on := range []bool{true, false} {
		if db.SetPoll("phantom", on) {
			t.Errorf("SetPoll(phantom, %t) should return false (row absent)", on)
		}
	}
	if db.MaybeStreamer("phantom") != nil {
		t.Error("SetPoll should not create a row")
	}
}
