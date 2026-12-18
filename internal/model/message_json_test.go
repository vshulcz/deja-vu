package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The zero time marshals as "0001-01-01T00:00:00Z", which reads as a date
// rather than as the absence of one — a consumer sorting by it puts the message
// before everything that ever happened. Every surface deja prints already says
// "-" for it (#765, #2113).
func TestAMessageWithNoStampCarriesNoTimeField(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	stamped, err := json.Marshal(Message{Role: "user", Text: "the pool was exhausted", Time: when})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stamped), `"time":"2026-01-02T03:04:05Z"`) {
		t.Fatalf("a stamped message lost its time: %s", stamped)
	}

	bare, err := json.Marshal(Message{Role: "assistant", Text: "raise the pool cap"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bare), "0001-01-01") {
		t.Errorf("a message deja could not date is published as the year one: %s", bare)
	}
	if strings.Contains(string(bare), `"time"`) {
		t.Errorf("the time field is present for a message that has none: %s", bare)
	}
	// The rest of the message is untouched, and it still round-trips.
	var back Message
	if err := json.Unmarshal(bare, &back); err != nil {
		t.Fatal(err)
	}
	if back.Role != "assistant" || back.Text != "raise the pool cap" || !back.Time.IsZero() {
		t.Errorf("the message did not survive the round trip: %#v", back)
	}
}

func TestMessageBranchJSON(t *testing.T) {
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		msg       Message
		wantKey   bool
		wantValue string
	}{
		{
			name:      "stamped command with branch",
			msg:       Message{Role: RoleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/auth-refresh"},
			wantKey:   true,
			wantValue: `"branch":"feat/auth-refresh"`,
		},
		{
			name:      "unstamped command with branch",
			msg:       Message{Role: RoleCommand, Text: "$ pytest -q", Branch: "main"},
			wantKey:   true,
			wantValue: `"branch":"main"`,
		},
		{
			name:    "stamped command without branch omits key",
			msg:     Message{Role: RoleCommand, Text: "$ pytest -q", Time: when},
			wantKey: false,
		},
		{
			name:    "unstamped command without branch omits key and never emits null",
			msg:     Message{Role: RoleCommand, Text: "$ pytest -q"},
			wantKey: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.msg)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			s := string(raw)
			if strings.Contains(s, `"branch":null`) {
				t.Fatalf("marshaled message emitted branch:null: %s", s)
			}
			if tc.wantKey != strings.Contains(s, `"branch"`) {
				t.Fatalf("marshaled branch presence mismatch (%s): got %s", tc.name, s)
			}
			if tc.wantValue != "" && !strings.Contains(s, tc.wantValue) {
				t.Fatalf("marshaled message = %s, want %s", s, tc.wantValue)
			}
		})
	}
}
