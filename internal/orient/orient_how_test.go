package orient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestOrientHelpersAndEvidenceJSON(t *testing.T) {
	if got := CommandBody("  $ cd /work/repo && go test ./... | tail -20  "); got != "go test ./..." {
		t.Fatalf("CommandBody = %q, want %q", got, "go test ./...")
	}

	plainLong := "go test ./pkg/" + strings.Repeat("a", CommandMax+20)
	if got := Command(plainLong); len(got) > CommandMax+len("…") || !strings.HasSuffix(got, "…") {
		t.Fatalf("Command(plain) = %q (len %d)", got, len(got))
	}

	envLong := "CGO_ENABLED=0 go test ./pkg/" + strings.Repeat("b", CommandMax+10)
	if got := Command(envLong); strings.HasSuffix(got, "…") {
		t.Fatalf("Command(env prefix) truncated unexpectedly at len %d: %q", len(got), got)
	}

	if !EphemeralCommand("go test /tmp/probe") {
		t.Fatal("expected /tmp/ command to be ephemeral")
	}
	if !EphemeralCommand("cd /work/repo/.claude/worktrees/wt1 && go test ./...") {
		t.Fatal("expected .claude/worktrees command to be ephemeral")
	}
	if EphemeralCommand("go test ./...") {
		t.Fatal("normal command marked ephemeral")
	}

	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-24 * time.Hour)
	if !EventTime(old, now).Equal(old) {
		t.Fatal("EventTime replaced explicit timestamp")
	}
	if !EventTime(time.Time{}, now).Equal(now) {
		t.Fatal("EventTime did not fall back to session updated time")
	}

	raw, err := json.Marshal(EmptyEvidence())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "null") {
		t.Fatalf("EmptyEvidence marshaled null slice: %s", raw)
	}
	itemRaw, err := json.Marshal(Item{SessionID: "s1", Text: "hi"})
	if err != nil || strings.Contains(string(itemRaw), `"when"`) {
		t.Fatalf("Item omitted zero time failed: %s, %v", itemRaw, err)
	}
}

func TestScanHowEntriesAndHistory(t *testing.T) {
	tmp := t.TempDir()
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_STORES", "claude")

	projDir := filepath.Join(claudeRoot, "-work-demo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Format(time.RFC3339)
	lines := []string{
		`{"type":"user","sessionId":"s1","cwd":"/work/demo","timestamp":"` + stamp + `","message":{"role":"user","content":"run tests"}}`,
		`{"type":"assistant","sessionId":"s1","cwd":"/work/demo","timestamp":"` + stamp + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"type":"user","sessionId":"s1","cwd":"/work/demo","timestamp":"` + stamp + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","is_error":true,"content":"Exit code 1\nFAIL"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(projDir, "s1.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	history := NewHistory(dir, []string{"work/demo"}, policy.ActivationSearch, "", 24*time.Hour)
	entries, hidden, ignored, widened, err := ScanHowEntries(HowScanOptions{
		Dir:        dir,
		Terms:      []string{"go", "test"},
		Projects:   []string{"work/demo"},
		Activation: policy.ActivationSearch,
		History:    history,
	})
	if err != nil {
		t.Fatalf("ScanHowEntries: %v", err)
	}
	if hidden != 0 || ignored != 0 || widened {
		t.Fatalf("unexpected flags: hidden=%d ignored=%d widened=%v", hidden, ignored, widened)
	}
	if len(entries) != 1 || entries[0].Runs != 1 || entries[0].Failures != 1 {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	ev := history.Evidence(dir, 5)
	if len(ev.FailingCommands) != 1 || ev.FailingCommands[0].SessionID != "s1" {
		t.Fatalf("expected failing command citation for s1, got %+v", ev.FailingCommands)
	}

	// Verify DJCMDS05 cache hit path (no cutoff).
	cachedEntries, _, _, _, err := ScanHowEntries(HowScanOptions{
		Dir:        dir,
		Terms:      []string{"go", "test"},
		Projects:   []string{"work/demo"},
		Activation: policy.ActivationSearch,
	})
	if err != nil || len(cachedEntries) != 1 || cachedEntries[0].Command != entries[0].Command || cachedEntries[0].Failures != 1 {
		t.Fatalf("cached ScanHowEntries mismatch: %+v, err=%v", cachedEntries, err)
	}

	// An exclude file that cannot be read withholds every store.
	if err = os.MkdirAll(sources.ExcludePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	withheld, _, _, _, err := ScanHowEntries(HowScanOptions{
		Dir:        dir,
		Terms:      []string{"go", "test"},
		Projects:   []string{"work/demo"},
		Activation: policy.ActivationSearch,
	})
	if err != nil || len(withheld) != 0 {
		t.Fatalf("unreadable exclude file: ScanHowEntries = %+v, err=%v, want nothing", withheld, err)
	}
}
