package index

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeFixVisibilityClaudeSession(t *testing.T, claudeRoot, projRel, id, cwd, errLine, fixCmd string, at time.Time) {
	t.Helper()
	dir := filepath.Join(claudeRoot, projRel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := at.UTC().Format(time.RFC3339)
	rows := []string{
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":"fix build error"}}`, id, ts, cwd),
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}}]}}`, id, ts),
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","content":%q}]}}`, id, ts, errLine),
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":%q}}]}}`, id, ts, fixCmd),
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`, id, ts),
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadFixesAndRecurringFixesEnforceIgnoreAndExclusions(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	setHome(t, home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(tmp, "empty-policy.json"))

	now := time.Now().UTC()
	const (
		hiddenErr = "undefined: hiddenFixSymbol in internal/private/pay.go"
		hiddenCmd = "go generate ./internal/private && go test ./..."
		publicErr = "undefined: publicFixSymbol in internal/public/api.go"
		publicCmd = "go generate ./internal/public && go test ./..."
	)
	writeFixVisibilityClaudeSession(t, claudeRoot, "-work-privateproj", "priv1", "/work/privateproj", hiddenErr, hiddenCmd, now.Add(-4*time.Hour))
	writeFixVisibilityClaudeSession(t, claudeRoot, "-work-privateproj", "priv2", "/work/privateproj", hiddenErr, hiddenCmd, now.Add(-3*time.Hour))
	writeFixVisibilityClaudeSession(t, claudeRoot, "-work-publicproj", "pub1", "/work/publicproj", publicErr, publicCmd, now.Add(-2*time.Hour))
	writeFixVisibilityClaudeSession(t, claudeRoot, "-work-publicproj", "pub2", "/work/publicproj", publicErr, publicCmd, now.Add(-1*time.Hour))

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	baseline := ReadFixes(dir)
	if len(baseline) < 2 {
		t.Fatalf("expected >= 2 baseline fixes, got %+v", baseline)
	}

	hasError := func(pairs []FixPair, needle string) bool {
		return slices.ContainsFunc(pairs, func(p FixPair) bool {
			return strings.Contains(p.Error, needle)
		})
	}

	t.Run("policy ignore hides pairs from ReadFixes", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(polPath, []byte(`{"ignore":["*privateproj*"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		got := ReadFixes(dir)
		if hasError(got, "hiddenFixSymbol") {
			t.Errorf("ReadFixes leaked ignored project fix: %+v", got)
		}
		if !hasError(got, "publicFixSymbol") {
			t.Errorf("ReadFixes dropped non-ignored project fix: %+v", got)
		}
	})

	t.Run("DEJA_EXCLUDE_HARNESSES hides pairs from ReadFixes", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_HARNESSES", "claude")

		got := ReadFixes(dir)
		if len(got) != 0 {
			t.Errorf("ReadFixes leaked excluded harness pairs: %+v", got)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides pairs from ReadFixes FixesFor and RecurringFixes", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "privateproj")

		got := ReadFixes(dir)
		if hasError(got, "hiddenFixSymbol") {
			t.Errorf("ReadFixes leaked excluded project fix: %+v", got)
		}
		if !hasError(got, "publicFixSymbol") {
			t.Errorf("ReadFixes dropped non-excluded project fix: %+v", got)
		}
		if found := FixesFor(dir, hiddenErr, 3, nil); len(found) != 0 {
			t.Errorf("FixesFor leaked excluded project fix: %+v", found)
		}
		if found := FixesFor(dir, publicErr, 3, nil); len(found) == 0 {
			t.Errorf("FixesFor dropped non-excluded project fix")
		}
		rec := RecurringFixes(dir, now.Add(-24*time.Hour), nil)
		for _, r := range rec {
			if strings.Contains(r.Pair.Error, "hiddenFixSymbol") || strings.Contains(r.Pair.Project, "privateproj") {
				t.Errorf("RecurringFixes leaked excluded project fix: %+v", r)
			}
		}
		if !slices.ContainsFunc(rec, func(r RecurringFix) bool {
			return strings.Contains(r.Pair.Error, "publicFixSymbol")
		}) {
			t.Errorf("RecurringFixes dropped non-excluded project fix: %+v", rec)
		}
	})
}
