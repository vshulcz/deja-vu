package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func seedFixPolicySession(t *testing.T, claudeRoot, projRel, id, cwd, errLine, fixCmd string, at time.Time) {
	t.Helper()
	dir := filepath.Join(claudeRoot, projRel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := at.UTC().Format(time.RFC3339)
	rows := []string{
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":"fix build failure"}}`, id, ts, cwd),
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}}]}}`, id, ts),
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","content":%q}]}}`, id, ts, errLine),
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":%q}}]}}`, id, ts, fixCmd),
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`, id, ts),
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(strings.Join(rows, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunFixEnforcesClientScopeAndHidesIgnoredNearestError(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	now := time.Now().UTC()

	const (
		publicErr = "undefined: publicShardMarker mismatch on shard 3"
		publicCmd = "go run ./cmd/seed-public-shard"
		hiddenErr = "undefined: hiddenShardMarker mismatch on shard 9"
		hiddenCmd = "go run ./cmd/seed-private-shard"
	)

	// Older public sessions, newer private sessions — both share "mismatch on shard".
	seedFixPolicySession(t, claudeRoot, "-work-publicproj", "pub-1", "/work/publicproj", publicErr, publicCmd, now.Add(-6*time.Hour))
	seedFixPolicySession(t, claudeRoot, "-work-publicproj", "pub-2", "/work/publicproj", publicErr, publicCmd, now.Add(-5*time.Hour))
	seedFixPolicySession(t, claudeRoot, "-work-privateproj", "priv-1", "/work/privateproj", hiddenErr, hiddenCmd, now.Add(-2*time.Hour))
	seedFixPolicySession(t, claudeRoot, "-work-privateproj", "priv-2", "/work/privateproj", hiddenErr, hiddenCmd, now.Add(-1*time.Hour))

	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	t.Run("nearest error fallback skips ignored project instead of leaking or shadowing", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy-ignore.json")
		if err := os.WriteFile(polPath, []byte(`{"ignore":["*privateproj*"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		var out bytes.Buffer
		if err := runFix(idxDir, []string{"mismatch on shard"}, &out); err != nil {
			t.Fatalf("runFix: %v", err)
		}
		text := out.String()
		if strings.Contains(text, "hiddenShardMarker") || strings.Contains(text, hiddenCmd) {
			t.Errorf("runFix leaked ignored project error/remedy:\n%s", text)
		}
		if !strings.Contains(text, "publicShardMarker") || !strings.Contains(text, publicCmd) {
			t.Errorf("runFix failed to fall back to non-ignored public project:\n%s", text)
		}
	})

	t.Run("nearest error fallback skips DEJA_EXCLUDE_PROJECTS", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "privateproj")

		var out bytes.Buffer
		if err := runFix(idxDir, []string{"mismatch on shard"}, &out); err != nil {
			t.Fatalf("runFix: %v", err)
		}
		text := out.String()
		if strings.Contains(text, "hiddenShardMarker") || strings.Contains(text, hiddenCmd) {
			t.Errorf("runFix leaked excluded project error/remedy:\n%s", text)
		}
		if !strings.Contains(text, "publicShardMarker") || !strings.Contains(text, publicCmd) {
			t.Errorf("runFix failed to fall back to non-excluded public project:\n%s", text)
		}
	})

	t.Run("client project scope hides out-of-scope fixes and nearest errors", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy-client.json")
		polJSON := `{"clients":{"public-bot":{"read":true,"write":false,"projects":["work/publicproj"]}}}`
		if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_CLIENT", "public-bot")

		var exactOut bytes.Buffer
		if err := runFix(idxDir, []string{hiddenErr}, &exactOut); err != nil {
			t.Fatalf("runFix exact hidden: %v", err)
		}
		if strings.Contains(exactOut.String(), hiddenCmd) {
			t.Errorf("runFix leaked out-of-scope project remedy to scoped client:\n%s", exactOut.String())
		}

		var nearOut bytes.Buffer
		if err := runFix(idxDir, []string{"mismatch on shard"}, &nearOut); err != nil {
			t.Fatalf("runFix nearest: %v", err)
		}
		if strings.Contains(nearOut.String(), "hiddenShardMarker") || strings.Contains(nearOut.String(), hiddenCmd) {
			t.Errorf("runFix nearest fallback leaked out-of-scope project to scoped client:\n%s", nearOut.String())
		}
		if !strings.Contains(nearOut.String(), "publicShardMarker") || !strings.Contains(nearOut.String(), publicCmd) {
			t.Errorf("runFix dropped allowed project for scoped client:\n%s", nearOut.String())
		}
	})
}
