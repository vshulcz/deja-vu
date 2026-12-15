package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func writeClaudeEditSessionForTest(t *testing.T, projDir, fileName, sid, cwd, absFile, toolUseID, tsBase, userPrompt, assistantText string) {
	t.Helper()
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	base, err := time.Parse(time.RFC3339, tsBase)
	if err != nil {
		t.Fatal(err)
	}
	t1 := base.Format(time.RFC3339)
	t2 := base.Add(10 * time.Second).Format(time.RFC3339)
	t3 := base.Add(20 * time.Second).Format(time.RFC3339)

	lines := strings.Join([]string{
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":%q}}`,
			sid, t1, cwd, userPrompt),
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Edit","input":{"file_path":%q,"old_string":"a","new_string":"b"}},{"type":"text","text":%q}]}}`,
			sid, t2, cwd, toolUseID, absFile, assistantText),
		fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"ok"}]}}`,
			sid, t3, cwd, toolUseID),
	}, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(projDir, fileName), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMCPRecallAttachesCausalBlameHeaderOnMultiTermPathAndUniqueSubpath(t *testing.T) {
	tmp := hermeticEnv(t)
	repoDir := filepath.Join(tmp, "work", "bridge-repo")

	storeFile := filepath.Join(repoDir, "internal", "cache", "store.go")
	cacheFile := filepath.Join(repoDir, "pkg", "uniq", "cache.go")
	mainA := filepath.Join(repoDir, "cmd", "a", "main.go")
	mainB := filepath.Join(repoDir, "cmd", "b", "main.go")
	for p, body := range map[string]string{
		storeFile: "package cache\n",
		cacheFile: "package uniq\n",
		mainA:     "package main\n",
		mainB:     "package main\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), encodeClaudeDirForTest(repoDir))
	writeClaudeEditSessionForTest(t, projDir, "s_store.jsonl",
		"11111111-0000-4000-8000-000000000001", repoDir, storeFile, "tu_store",
		"2026-10-20T10:00:00Z",
		"Check RetryBackoff in internal/cache/store.go",
		"internal/cache/store.go uses jittered RetryBackoff because upstream gateways throttle bursts.",
	)
	writeClaudeEditSessionForTest(t, projDir, "s_cache.jsonl",
		"22222222-0000-4000-8000-000000000002", repoDir, cacheFile, "tu_cache",
		"2026-10-20T11:00:00Z",
		"Why does pkg/uniq/cache.go evict entries early?",
		"pkg/uniq/cache.go evicts stale keys after 5m because memory spikes under batch load.",
	)
	writeClaudeEditSessionForTest(t, projDir, "s_main_a.jsonl",
		"33333333-0000-4000-8000-000000000003", repoDir, mainA, "tu_ma",
		"2026-10-20T12:00:00Z",
		"Update cmd/a/main.go startup flags",
		"cmd/a/main.go binds HTTP health listener during startup.",
	)
	writeClaudeEditSessionForTest(t, projDir, "s_main_b.jsonl",
		"44444444-0000-4000-8000-000000000004", repoDir, mainB, "tu_mb",
		"2026-10-20T12:30:00Z",
		"Update cmd/b/main.go startup flags",
		"cmd/b/main.go initializes worker queues during startup.",
	)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repoDir)

	if got := inferAutoMCPMode(json.RawMessage(`{"q":"internal/cache/store.go RetryBackoff"}`)); got != "recall" {
		t.Fatalf("inferAutoMCPMode(multi-term path) = %q, want %q", got, "recall")
	}

	outStore, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"recall","q":"internal/cache/store.go RetryBackoff"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outStore, "Causal blame for store.go") {
		t.Fatalf("missing causal blame header for multi-term path query:\n%s", outStore)
	}

	outCache, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"recall","q":"cache.go:12 eviction"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outCache, "Causal blame for cache.go") {
		t.Fatalf("missing causal blame header for unique basename:line query:\n%s", outCache)
	}

	outMain, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"recall","q":"main.go startup"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(outMain, "Causal blame for main.go") {
		t.Fatalf("ambiguous main.go should not attach a single-file blame header:\n%s", outMain)
	}
}

func TestMCPRecallInfersProjectDirFromIndexedTouchedPathsOutsideRepoCWD(t *testing.T) {
	tmp := hermeticEnv(t)
	repoDir := filepath.Join(tmp, "work", "payments-api")
	targetFile := filepath.Join(repoDir, "internal", "retry", "backoff.go")
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("package retry\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	otherCWD := filepath.Join(tmp, "elsewhere")
	if err := os.MkdirAll(otherCWD, 0o755); err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), encodeClaudeDirForTest(repoDir))
	writeClaudeEditSessionForTest(t, projDir, "s_pay.jsonl",
		"55555555-0000-4000-8000-000000000005", repoDir, targetFile, "tu_pay",
		"2026-10-21T09:00:00Z",
		"Why does internal/retry/backoff.go cap retries at 3?",
		"internal/retry/backoff.go caps retries at 3 because downstream ledger rejects duplicates.",
	)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}

	t.Chdir(otherCWD)

	out, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"recall","project":"payments-api","q":"internal/retry/backoff.go retry"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Causal blame for backoff.go") {
		t.Fatalf("missing causal blame header when called from unrelated CWD with project scope:\n%s", out)
	}
}
