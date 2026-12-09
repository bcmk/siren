package main

import (
	"fmt"
	"testing"
)

// fakeDatabase records the last call
type fakeDatabase struct{ call string }

func (d *fakeDatabase) SetHideImages(nickname string, hide bool) bool {
	d.call = fmt.Sprintf("SetHideImages(%s, %t)", nickname, hide)
	return true
}

func (d *fakeDatabase) SetPoll(nickname string, on bool) bool {
	d.call = fmt.Sprintf("SetPoll(%s, %t)", nickname, on)
	return true
}

func TestParseChange(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		site     string
		command  string
		nickname string
		value    string
		// want is the call the change makes, empty for an error
		want string
	}{
		{"poll on", "chaturbate", "poll", "alice", "on", "SetPoll(alice, true)"},
		{"poll off", "chaturbate", "poll", "alice", "off", "SetPoll(alice, false)"},
		{"images on", "chaturbate", "images", "alice", "on", "SetHideImages(alice, false)"},
		{"images off", "chaturbate", "images", "alice", "off", "SetHideImages(alice, true)"},
		{"a nickname to preprocess", "chaturbate", "images", "Alice", "off", "SetHideImages(alice, true)"},
		{"a site without polling", "twitch", "poll", "alice", "on", ""},
		{"unknown command", "chaturbate", "pics", "alice", "off", ""},
		{"invalid nickname", "chaturbate", "images", "alice!", "off", ""},
		{"neither on nor off", "chaturbate", "images", "alice", "no", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apply, err := parseChange(tt.site, tt.command, tt.nickname, tt.value)
			if (err != nil) != (tt.want == "") {
				t.Fatalf("error = %v, want call %q", err, tt.want)
			}
			if err != nil {
				return
			}
			var d fakeDatabase
			apply(&d)
			if d.call != tt.want {
				t.Errorf("call = %q, want %q", d.call, tt.want)
			}
		})
	}
}
