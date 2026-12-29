package sources

import (
	"slices"
	"testing"
)

func TestPiRoamSaidGuardsNegativeMentionsAndNullChat(t *testing.T) {
	db := piRoamTestDB(t,
		[3]string{"pi.harness.input", piRoamUser(piRoamSender, "after null chat"),
			`{"author":{"kind":"person"},"chat":null}`},
		[3]string{"pi.harness.input", piRoamUser(piRoamSender, "negative blocks", "<mention/>"),
			`{"author":{"kind":"person"},"mentions":[{"blocks":-2},{"blocks":1}]}`},
		[3]string{"pi.harness.input", piRoamUser(piRoamSender, "single negative"),
			`{"author":{"kind":"person"},"mentions":[{"blocks":-1}]}`},
	)
	want := []string{
		"user: after null chat",
		"user: negative blocks",
		"user: single negative",
	}
	if got := piRoamTexts(piRoamParseOne(t, db)); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
