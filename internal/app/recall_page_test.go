package app

import "testing"

func TestRecallBodyBudget(t *testing.T) {
	if got := RecallBodyBudget(1000, 100, "", "", "", ""); got != 900 {
		t.Errorf("plain budget = %d, want 900", got)
	}
	if got := RecallBodyBudget(1000, 100, "brief", "blame", "env", "dated"); got != 900-3-5-5-2-5-2 {
		t.Errorf("full header budget = %d, want %d", got, 900-3-5-5-2-5-2)
	}
}

func TestAssembleRecallBody(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		brief     string
		blameHead string
		env       string
		want      string
	}{
		{
			name: "plain",
			text: "hits",
			want: "hits",
		},
		{
			name:      "brief and blame with text",
			text:      "hits",
			brief:     "BRIEF",
			blameHead: "BLAME",
			env:       "\nENV",
			want:      "BRIEF\n\nBLAME\n\nhits\nENV",
		},
		{
			name:      "blame with empty text trims env leading newlines",
			text:      "   ",
			brief:     "",
			blameHead: "BLAME",
			want:      "BLAME",
		},
		{
			name: "empty body trims env leading newlines",
			text: "\n\t",
			env:  "\n\nENV",
			want: "\n\tENV",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AssembleRecallBody(tc.text, tc.brief, tc.blameHead, tc.env); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
