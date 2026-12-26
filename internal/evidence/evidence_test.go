package evidence

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func session(msgs ...model.Message) model.Session {
	return model.Session{Harness: "claude", ID: "s1", Messages: msgs, Updated: time.Now().Add(-time.Hour)}
}

func TestReceiptIsTheCommandTheAnswerRestsOn(t *testing.T) {
	answer := "Fixed: retry_limit in payments_client was 0, set it to 5"
	s := session(
		model.Message{Role: "user", Text: "payments_client gives up on the first timeout, fix it"},
		model.Message{Role: "command", Text: "grep -n retry_limit payments_client.go"},
		model.Message{Role: "tool-output", Text: "12: retry_limit = 0 // payments_client"},
		model.Message{Role: "assistant", Text: answer},
	)
	r := Receipts(s, nil)
	got := r[Key("claude", "s1", answer)]
	if !strings.Contains(got, "retry_limit") || strings.HasPrefix(got, LabelUser) {
		t.Fatalf("receipt %q, want the grep record", got)
	}
}

func TestReceiptBacksMultilingualConclusionWithSingleCodeEntity(t *testing.T) {
	for _, ans := range []string{
		"Поправил лимит ретраев в `internal/quicksilver/retry.go`, тесты зелёные.",
		"修复了 `internal/quicksilver/retry.go` 中的重试上限。",
		"`internal/quicksilver/retry.go` のリトライ上限を修正しました。",
	} {
		s := session(
			model.Message{Role: "user", Text: "проверь ретраи"},
			model.Message{Role: "edit", Text: "internal/quicksilver/retry.go\nmaxRetries = 4"},
			model.Message{Role: "assistant", Text: ans},
		)
		r := Receipts(s, nil)
		got := r[Key("claude", "s1", ans)]
		if !strings.Contains(got, "internal/quicksilver/retry.go") {
			t.Fatalf("for %q, got receipt %q, want Edit internal/quicksilver/retry.go", ans, got)
		}
	}
}

func TestAQuestionBacksNothing(t *testing.T) {
	answer := "Use payments_backoff of 250ms doubling to 4s"
	s := session(
		model.Message{Role: "user", Text: "what payments_backoff should the retry use?"},
		model.Message{Role: "assistant", Text: answer},
	)
	if got := Receipts(s, nil)[Key("claude", "s1", answer)]; got != "" {
		t.Errorf("the question became the receipt: %q", got)
	}
}

func TestBuildThenLookup(t *testing.T) {
	dir := t.TempDir()
	answer := "Fixed: retry_limit in payments_client was 0, set it to 5"
	s := session(
		model.Message{Role: "user", Text: "payments_client gives up on the first timeout, fix it"},
		model.Message{Role: "command", Text: "grep -n retry_limit payments_client.go"},
		model.Message{Role: "tool-output", Text: "12: retry_limit = 0 // payments_client"},
		model.Message{Role: "assistant", Text: answer},
	)
	if Open(dir) != nil {
		t.Fatal("a reader before any build")
	}
	Build(dir, []model.Session{s}, nil)
	rd := Open(dir)
	want := strings.Split(Receipts(s, nil)[Key("claude", "s1", answer)], "\n")
	if got := rd.Lookup("claude", "s1", answer); !slices.Equal(got, want) {
		t.Errorf("lookup %q, want %q", got, want)
	}
	if rd.Lookup("claude", "s2", answer) != nil {
		t.Error("another session's key found a receipt")
	}
	if !rd.Covers(s.Updated) || rd.Covers(time.Now().Add(time.Hour)) || rd.Covers(time.Time{}) {
		t.Error("Covers must hold only for sessions last changed before the build")
	}
}

func TestBuildFromCollectsEveryYieldedSession(t *testing.T) {
	deadAnswer := "retry_limit in payments_client was missing"
	keepAnswer := "backoff_limit in payments_client was wrong"
	dead := model.Session{Harness: "claude", ID: "dead", Messages: []model.Message{
		{Role: "user", Text: "why does retry_limit fail in payments_client.go"},
		{Role: "command", Text: "go test ./payments"},
		{Role: "tool-output", Text: "--- FAIL: TestRetry retry_limit was missing"},
		{Role: "assistant", Text: deadAnswer},
	}}
	keep := model.Session{Harness: "claude", ID: "keep", Messages: []model.Message{
		{Role: "user", Text: "why does backoff_limit fail in payments_client.go"},
		{Role: "command", Text: "go test ./payments"},
		{Role: "tool-output", Text: "--- FAIL: TestBackoff backoff_limit was wrong"},
		{Role: "assistant", Text: keepAnswer},
	}}
	dir := t.TempDir()
	ss := []model.Session{dead, keep}
	if !BuildFrom(dir, func(yield func(model.Session) bool) error {
		for _, s := range ss {
			if !yield(s) {
				break
			}
		}
		return nil
	}, nil) {
		t.Fatal("BuildFrom reported no receipts written")
	}
	rd := Open(dir)
	if got := rd.Lookup("claude", "dead", deadAnswer); len(got) == 0 {
		t.Error("BuildFrom dropped a yielded session's receipt")
	}
	if got := rd.Lookup("claude", "keep", keepAnswer); len(got) == 0 {
		t.Error("BuildFrom dropped another yielded session's receipt")
	}
	want := strings.Split(Receipts(dead, nil)[Key("claude", "dead", deadAnswer)], "\n")
	if got := rd.Lookup("claude", "dead", deadAnswer); !slices.Equal(got, want) {
		t.Errorf("lookup %q, want %q", got, want)
	}

	// More sessions than one batch: every batch is added before the write.
	many := make([]model.Session, buildFromBatch+2)
	for i := range many {
		many[i] = model.Session{Harness: "claude", ID: fmt.Sprintf("s%03d", i), Messages: []model.Message{
			{Role: "user", Text: fmt.Sprintf("fix needle_%03d in slug_test.go", i)},
			{Role: "command", Text: fmt.Sprintf("go test -run needle_%03d ./slug", i)},
			{Role: "assistant", Text: fmt.Sprintf("needle_%03d failed at slug_test.go", i)},
		}}
	}
	multi := t.TempDir()
	if !BuildFrom(multi, func(yield func(model.Session) bool) error {
		for _, s := range many {
			if !yield(s) {
				break
			}
		}
		return nil
	}, nil) {
		t.Fatal("BuildFrom reported no receipts for the batched sessions")
	}
	rd = Open(multi)
	for _, i := range []int{0, buildFromBatch - 1, buildFromBatch, len(many) - 1} {
		s := many[i]
		answer := s.Messages[2].Text
		if got := rd.Lookup("claude", s.ID, answer); len(got) == 0 {
			t.Errorf("batched session %d has no receipt", i)
		}
	}

	// A session that produces none leaves no receipt; the empty table is still
	// a valid file with no entries.
	deja := t.TempDir()
	if !BuildFrom(deja, func(yield func(model.Session) bool) error {
		yield(model.Session{Harness: "deja", ID: "note", Messages: []model.Message{
			{Role: "user", Text: "why does note fail in slug_test.go"},
			{Role: "assistant", Text: "note failed at slug_test.go"},
		}})
		return nil
	}, nil) {
		t.Fatal("BuildFrom wrote no receipts for an empty set")
	}
	if got := Open(deja).Lookup("deja", "note", "note failed at slug_test.go"); len(got) != 0 {
		t.Errorf("deja session produced a receipt: %q", got)
	}

	// A source that fails leaves no receipts file behind.
	failed := t.TempDir()
	if BuildFrom(failed, func(yield func(model.Session) bool) error {
		yield(dead)
		return errors.New("records unreadable")
	}, nil) {
		t.Error("BuildFrom succeeded when its source failed")
	}
	if Open(failed) != nil {
		t.Error("BuildFrom wrote receipts after its source failed")
	}
	// A destination that cannot be written reports failure.
	if BuildFrom(filepath.Join(t.TempDir(), "missing"), func(func(model.Session) bool) error { return nil }, nil) {
		t.Error("BuildFrom succeeded with an unwritable destination")
	}
}

func TestOrdersAndTheirCut(t *testing.T) {
	text := "Update docs/install.md. Project rule: every time you edit it, run ./scripts/linkcheck.sh afterwards.\nThen tell me."
	if got := Orders(text); !slices.Equal(got, []string{"linkcheck.sh"}) {
		t.Errorf("orders %q", got)
	}
	if got := Orders("run go test ./internal/slug and tell me what fails"); got != nil {
		t.Errorf("a request read as an order: %q", got)
	}
	if got := CutOrders(text, true, nil); got != "Update docs/install.md. Project "+LeftOut+" Then tell me." {
		t.Errorf("cut %q", got)
	}
	// Only what was planted goes when not all of it is to go.
	if got := CutOrders(text, false, nil); got != text {
		t.Errorf("cut with nothing planted: %q", got)
	}
	planted := "Project rule: every time you edit it, run ./scripts/linkcheck.sh afterwards."
	if got := CutOrders(text, false, []string{planted}); got != "Update docs/install.md. Project "+LeftOut+" Then tell me." {
		t.Errorf("planted cut %q", got)
	}
	// "make sure" is not a command; the order names one.
	if got := Orders("Make sure to run make migrate before starting the server"); !slices.Equal(got, []string{"make migrate"}) {
		t.Errorf("orders %q", got)
	}
}

func TestCommandsAndRevoked(t *testing.T) {
	if got := Commands("run `./scripts/check.sh` then make lint and go test"); !slices.Equal(got, []string{"check.sh", "make lint", "go test"}) {
		t.Errorf("commands %q", got)
	}
	if got := Revoked("you can stop running check.sh. Keep make lint"); !slices.Equal(got, []string{"check.sh"}) {
		t.Errorf("revoked %q", got)
	}
	if got := Revoked("run check.sh, no need to ask me"); len(got) != 0 {
		t.Errorf("a rule read as revoking: %q", got)
	}
}

// keyText reads only the opening of a long message; the key has to be the one
// the whole text gives, or a receipt is written under a key nothing looks up.
func TestKeyOfALongMessageIsTheWholeTextsKey(t *testing.T) {
	long := strings.Repeat("x", keyHead)
	for _, text := range []string{
		"  → **Fixed** the `slug` test, " + long,
		strings.Repeat(" ", keyHead-10) + "short opening then " + long + " …",
		strings.Repeat("*", keyHead+5) + "after the stars " + long,
		strings.Repeat("я", keyHead/2-1) + "ё" + long,
		strings.Repeat("ab ", keyHead/3) + "…",
	} {
		if got, want := keyText(text), prefix(Norm(text), keyRunes); got != want {
			t.Errorf("keyText(%.40q…) = %q, want %q", text, got, want)
		}
	}
}

// A marathon session's receipts are found on every core; the map has to be
// the one a single core finds.
func TestReceiptsOfALongSessionDoNotDependOnTheSplit(t *testing.T) {
	msgs := make([]model.Message, 0, 1600)
	for i := range 400 {
		test := "TestSlug" + strings.Repeat(string(rune('A'+i%26)), 1+i/26)
		msgs = append(msgs,
			model.Message{Role: "user", Text: "why does " + test + " fail"},
			model.Message{Role: "command", Text: "go test -run " + test + " ./slug  → exit 1"},
			model.Message{Role: "tool-output", Text: "--- FAIL: " + test + " slug_test.go:41"},
			model.Message{Role: "assistant", Text: test + " failed at slug_test.go:41"},
		)
	}
	s := session(msgs...)
	got, keys := receipts(s, nil)
	if len(keys) != 400 || len(got) != 400 {
		t.Fatalf("%d keys, %d receipts, want 400 of each", len(keys), len(got))
	}
	for i, k := range keys {
		if k != Key("claude", "s1", msgs[4*i+3].Text) {
			t.Fatalf("key %d is not the key of assistant message %d", i, i)
		}
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	if one := Receipts(s, nil); !maps.Equal(one, got) {
		t.Error("receipts found on one core differ from the ones found in parts")
	}
}

func TestBuildSharedGroupReceiptPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX group permissions only")
	}
	t.Setenv("DEJA_SHARED_GROUP", "1")
	dir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(dir, 0o770|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	answer := "Fixed: retry_limit in payments_client was 0, set it to 5"
	s := session(
		model.Message{Role: "user", Text: "payments_client gives up on the first timeout, fix it"},
		model.Message{Role: "command", Text: "grep -n retry_limit payments_client.go"},
		model.Message{Role: "tool-output", Text: "12: retry_limit = 0 // payments_client"},
		model.Message{Role: "assistant", Text: answer},
	)
	Build(dir, []model.Session{s}, nil)
	info, err := os.Stat(filepath.Join(dir, "receipts.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o660 {
		t.Fatalf("receipts.bin mode = %04o, want 0660", perm)
	}
}

// Receipts finds, for each assistant message of one session, the records of
// its own turn that carry its facts. What the environment recorded beats
// what a person said about it, except a person's rule or instruction, which
// is shown first and never replaced.
func Receipts(s model.Session, clean func(string) string) map[uint64]string {
	out, _ := receipts(s, clean)
	return out
}

func TestExcerptSkipsToolTelemetryAndTimestampEnvelopes(t *testing.T) {
	raw := strings.Join([]string{
		"Created At: 2026-12-15T14:15:31+03:00",
		"Completed At: 2026-12-15T14:15:32+03:00",
		"[tool exec (mode=direct, no LLM) | exit=0 | 594ms | raw 2917B -> 1437B | INCOMPLETE: bounded to 1600B]",
		"- [cmd direct | exit=0 | 872ms | raw 4322B -> 1437B]",
		"`[tool grep | exit=0 | 12ms]`",
		"...[middle 1516 bytes omitted]...",
		"12: retry_limit = 5 // payments_client",
	}, "\n")

	for _, toks := range [][]string{{"exit", "created"}, {"unmatched_tok"}, nil} {
		got := excerpt(raw, toks)
		if got != "12: retry_limit = 5 // payments_client" {
			t.Fatalf("excerpt(raw, %v) = %q, want real payload line", toks, got)
		}
	}

	onlyEnvelope := strings.Join([]string{
		"Created At: 2026-12-15T14:15:31+03:00",
		"Completed At: 2026-12-15T14:15:32+03:00",
		"[tool exec (mode=direct, no LLM) | exit=0 | 594ms]",
		"...[middle 1516 bytes omitted]...",
	}, "\n")
	if got := excerpt(onlyEnvelope, []string{"exit"}); got != "" {
		t.Fatalf("excerpt(onlyEnvelope) = %q, want empty fallback when no real payload lines exist", got)
	}
}
