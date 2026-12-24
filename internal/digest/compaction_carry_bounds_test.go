package digest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExtractCarryCapsTurnsAndRepeatedLinks(t *testing.T) {
	msgs := make([]model.Message, 0, maxCarryScanTurns+200)
	// Earlier open item well beyond maxCarryScanTurns should be dropped by turn cap.
	msgs = append(msgs, model.Message{Role: "assistant", Text: "Open issue #9001 needs follow-up."})
	for i := range maxCarryScanTurns + 50 {
		msgs = append(msgs, model.Message{Role: "user", Text: fmt.Sprintf("ok %d", i)})
	}
	var refs []string
	for i := 1; i <= 40; i++ {
		refs = append(refs, fmt.Sprintf("#%d", i))
	}
	// Many repeated linked-closure lines should stay bounded and still close #1..#10 with PR #99.
	line := "fixes " + strings.Join(refs[:10], " ") + " in PR #99\n"
	msgs = append(msgs,
		model.Message{Role: "assistant", Text: "PR #99 is open and " + strings.Repeat(line, 20)},
		model.Message{Role: "user", Text: "merged #99"},
	)
	got := ExtractCarry(msgs, nil)
	for _, c := range got {
		if strings.Contains(c.Key, "#9001") || strings.Contains(c.Text, "#9001") {
			t.Fatalf("expected turn cap to skip old #9001, got %+v", got)
		}
		if strings.Contains(c.Key, "#1") {
			t.Fatalf("expected linked issue #1 to be closed by PR #99, got %+v", got)
		}
	}
}
