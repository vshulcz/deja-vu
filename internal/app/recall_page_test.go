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

func TestAboutCount(t *testing.T) {
	if got := AboutCount(5, false); got != "5" {
		t.Fatalf("AboutCount(5, false) = %q, want %q", got, "5")
	}
	if got := AboutCount(5, true); got != "about 5" {
		t.Fatalf("AboutCount(5, true) = %q, want %q", got, "about 5")
	}
}

func TestFormatContextOthersNote(t *testing.T) {
	cases := []struct {
		name  string
		hits  int
		about bool
		want  string
	}{
		{name: "zero hits", hits: 0, want: ""},
		{name: "single hit", hits: 1, want: ""},
		{
			name: "two exact hits singular",
			hits: 2,
			want: "\n1 other session matched this question — call the deja tool in \"recall\" mode (or recall) for the list if this one does not answer it.\n",
		},
		{
			name:  "forty one estimated hits plural",
			hits:  41,
			about: true,
			want:  "\nabout 40 other sessions matched this question — call the deja tool in \"recall\" mode (or recall) for the list if this one does not answer it.\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatContextOthersNote(tc.hits, tc.about); got != tc.want {
				t.Fatalf("FormatContextOthersNote(%d, %v) = %q, want %q", tc.hits, tc.about, got, tc.want)
			}
		})
	}
}
