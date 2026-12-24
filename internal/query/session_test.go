package query

import "testing"

func TestSessionMatches(t *testing.T) {
	cases := []struct {
		name    string
		harness string
		id      string
		origID  string
		want    string
		ok      bool
	}{
		{"empty matches all", "claude", "abc123", "", "", true},
		{"plain id prefix", "claude", "abc123", "", "abc", true},
		{"plain origID prefix", "claude", "imp-999", "orig-42", "orig-", true},
		{"harness qualified id", "claude", "abc123", "", "claude:abc", true},
		{"harness qualified case-insensitive", "Claude", "abc123", "", "claude:abc", true},
		{"harness qualified origID", "codex", "imp-999", "orig-42", "codex:orig-", true},
		{"wrong harness rejected", "codex", "abc123", "", "claude:abc", false},
		{"wrong prefix rejected", "claude", "xyz", "", "claude:abc", false},
		{"colon empty rest rejected", "claude", "abc123", "", "claude:", false},
		{"colon empty harness rejected", "claude", "abc123", "", ":abc", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionMatches(tc.harness, tc.id, tc.origID, tc.want); got != tc.ok {
				t.Fatalf("SessionMatches(%q, %q, %q, %q) = %v, want %v", tc.harness, tc.id, tc.origID, tc.want, got, tc.ok)
			}
		})
	}
}
