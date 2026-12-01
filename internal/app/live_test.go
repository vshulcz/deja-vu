package app

import (
	"testing"
	"time"
)

func TestShouldExcludeSession(t *testing.T) {
	cut := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		id          string
		updated     time.Time
		excludeIDs  map[string]bool
		excludeUpTo map[string]time.Time
		want        bool
	}{
		{
			name:        "empty id is never excluded even if maps populated",
			id:          "",
			updated:     cut,
			excludeIDs:  map[string]bool{"": true, "s1": true},
			excludeUpTo: map[string]time.Time{"": cut},
			want:        false,
		},
		{
			name:        "id present in excludeIDs",
			id:          "s1",
			updated:     cut.Add(time.Hour),
			excludeIDs:  map[string]bool{"s1": true},
			excludeUpTo: nil,
			want:        true,
		},
		{
			name:        "id absent from excludeIDs",
			id:          "s2",
			updated:     cut,
			excludeIDs:  map[string]bool{"s1": true},
			excludeUpTo: nil,
			want:        false,
		},
		{
			name:        "id in excludeUpTo updated equal to cut",
			id:          "fork1",
			updated:     cut,
			excludeIDs:  nil,
			excludeUpTo: map[string]time.Time{"fork1": cut},
			want:        true,
		},
		{
			name:        "id in excludeUpTo updated before cut",
			id:          "fork1",
			updated:     cut.Add(-time.Minute),
			excludeIDs:  nil,
			excludeUpTo: map[string]time.Time{"fork1": cut},
			want:        true,
		},
		{
			name:        "id in excludeUpTo updated after cut is kept",
			id:          "fork1",
			updated:     cut.Add(time.Second),
			excludeIDs:  nil,
			excludeUpTo: map[string]time.Time{"fork1": cut},
			want:        false,
		},
		{
			name:        "nil maps never exclude",
			id:          "s1",
			updated:     cut,
			excludeIDs:  nil,
			excludeUpTo: nil,
			want:        false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldExcludeSession(tc.id, tc.updated, tc.excludeIDs, tc.excludeUpTo); got != tc.want {
				t.Errorf("ShouldExcludeSession() = %v, want %v", got, tc.want)
			}
		})
	}
}
