package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestSyncHooksSkipWarmupRequestWhileRebuildInProgress(t *testing.T) {
	dir := hermeticEnv(t)
	t.Setenv("DEJA_WARMUP_SENTINEL", "")

	oldSpawn := spawnWarmup
	oldRebuild := rebuildInProgress
	oldInstallBuilds := installBuildsIndex
	t.Cleanup(func() {
		spawnWarmup = oldSpawn
		rebuildInProgress = oldRebuild
		installBuildsIndex = oldInstallBuilds
	})

	installBuildsIndex = false
	spawned := 0
	spawnWarmup = func(string, string) error {
		spawned++
		return nil
	}
	rebuildInProgress = func(string) bool { return true }

	if err := runHookPromptMode(dir, strings.NewReader(`{"prompt":"fix bug in internal/index/retrieval.go TestRecall","cwd":"/Users/alex/proj"}`), io.Discard, false); err != nil {
		t.Fatalf("runHookPromptMode: %v", err)
	}
	if err := runHookTool(dir, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./internal/index"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookTool Bash: %v", err)
	}
	if err := runHookTool(dir, strings.NewReader(`{"tool_name":"Task","tool_input":{"prompt":"inspect retrieval.go"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookTool Task: %v", err)
	}
	if err := runHookToolAfter(dir, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./internal/index"},"tool_response":"FAIL","cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookToolAfter: %v", err)
	}
	if err := runHookPlan(dir, strings.NewReader(`{"tool_name":"ExitPlanMode","tool_input":{"plan":"1. Edit internal/index/retrieval.go\n2. Run go test ./internal/index"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookPlan: %v", err)
	}
	_, _, _, _, _, _, _ = cachedHookDigestFor(dir, "/Users/alex/proj")

	if spawned != 0 {
		t.Fatalf("spawned = %d while rebuild in progress, want 0", spawned)
	}
	sentinel := filepath.Join(dir, "warmup.sentinel")
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("expected %s to stay absent while rebuild in progress, stat err = %v", sentinel, err)
	}

	rebuildInProgress = func(string) bool { return false }
	if err := runHookTool(dir, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./internal/index"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookTool Bash idle: %v", err)
	}
	if spawned != 1 {
		t.Fatalf("spawned = %d once rebuild idle, want 1", spawned)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("expected %s to exist after idle hook warmup request: %v", sentinel, err)
	}
}

func TestRunHookRefreshWarmsRepoCheckoutCaches(t *testing.T) {
	home := t.TempDir()
	if evalHome, err := filepath.EvalSymlinks(home); err == nil {
		home = evalHome
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("DEJA_WARMUP_SENTINEL", filepath.Join(home, "warmup.sentinel"))
	t.Setenv("DEJA_HOOK_REFRESH", "")

	repo := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc WarmHookTargetSymbol() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", repo)

	dir := filepath.Join(home, "index.db")
	orientTreeCache.Clear()
	repoSymbolMapCache.Clear()
	t.Cleanup(func() {
		orientTreeCache.Clear()
		repoSymbolMapCache.Clear()
	})

	runHookRefresh(dir)

	scanRoot := safeScanRoot(repo)
	if _, err := os.Stat(repoTreeDiskPath(dir, scanRoot)); err != nil {
		t.Fatalf("expected runHookRefresh to warm repo tree disk cache: %v", err)
	}
	if _, err := os.Stat(repoSymbolDiskPath(dir, scanRoot, repo)); err != nil {
		t.Fatalf("expected runHookRefresh to warm repo symbol disk cache: %v", err)
	}

	orientTreeCache.Clear()
	repoSymbolMapCache.Clear()
	treeWalksBefore := orientRepoTreeWalks.Load()
	symWalksBefore := repoSymbolMapWalks.Load()

	tree := hookRepoTree(dir, repo)
	sym := hookRepoSymbolMap(dir, repo)

	if !tree.exists("main.go") {
		t.Fatalf("hookRepoTree did not load warmed snapshot for main.go")
	}
	if sym.numFiles == 0 {
		t.Fatalf("hookRepoSymbolMap returned numFiles=0 from warmed snapshot")
	}
	if got := orientRepoTreeWalks.Load(); got != treeWalksBefore {
		t.Fatalf("hookRepoTree walked %d times after runHookRefresh, want 0", got-treeWalksBefore)
	}
	if got := repoSymbolMapWalks.Load(); got != symWalksBefore {
		t.Fatalf("hookRepoSymbolMap walked %d times after runHookRefresh, want 0", got-symWalksBefore)
	}
}

func TestHookRepoCachesServeMtimeValidExpiredDiskSnapshotsWithoutWalking(t *testing.T) {
	home := t.TempDir()
	if evalHome, err := filepath.EvalSymlinks(home); err == nil {
		home = evalHome
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("DEJA_WARMUP_SENTINEL", filepath.Join(home, "warmup.sentinel"))
	t.Setenv("DEJA_HOOK_REFRESH", "")

	repo := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc ExpiredSnapshotSymbol() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(home, "index.db")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	orientTreeCache.Clear()
	repoSymbolMapCache.Clear()
	t.Cleanup(func() {
		orientTreeCache.Clear()
		repoSymbolMapCache.Clear()
	})

	scanRoot := safeScanRoot(repo)
	tree := orientRepoTreeTo(dir, repo)
	tree.at = tree.at.Add(-2 * repoTreeDiskTTL)
	rawTree, ok := encodeRepoFileTree(tree)
	if !ok {
		t.Fatal("encodeRepoFileTree failed")
	}
	if err := os.WriteFile(repoTreeDiskPath(dir, scanRoot), rawTree, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, strictOK := decodeRepoFileTree(rawTree); strictOK {
		t.Fatal("decodeRepoFileTree should still reject expired snapshot under strict TTL")
	}

	sym := loadRepoSymbolMapTo(dir, repo)
	sym.at = sym.at.Add(-2 * repoSymbolDiskTTL)
	rawSym, ok := encodeRepoSymbolMap(sym)
	if !ok {
		t.Fatal("encodeRepoSymbolMap failed")
	}
	if err := os.WriteFile(repoSymbolDiskPath(dir, scanRoot, repo), rawSym, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, strictOK := loadRepoSymbolMapFromDisk(dir, scanRoot, repo); strictOK {
		t.Fatal("loadRepoSymbolMapFromDisk should still reject expired snapshot under strict TTL")
	}

	orientTreeCache.Clear()
	repoSymbolMapCache.Clear()
	treeWalksBefore := orientRepoTreeWalks.Load()
	symWalksBefore := repoSymbolMapWalks.Load()

	gotTree := hookRepoTree(dir, repo)
	gotSym := hookRepoSymbolMap(dir, repo)

	if !gotTree.exists("main.go") {
		t.Fatalf("hookRepoTree failed to serve expired mtime-valid snapshot")
	}
	if gotSym.numFiles == 0 {
		t.Fatalf("hookRepoSymbolMap failed to serve expired mtime-valid snapshot")
	}
	if got := orientRepoTreeWalks.Load(); got != treeWalksBefore {
		t.Fatalf("hookRepoTree walked %d times on expired mtime-valid snapshot, want 0", got-treeWalksBefore)
	}
	if got := repoSymbolMapWalks.Load(); got != symWalksBefore {
		t.Fatalf("hookRepoSymbolMap walked %d times on expired mtime-valid snapshot, want 0", got-symWalksBefore)
	}
	refreshSentinel := hookCachePath(dir, scanRoot) + ".refreshing"
	if _, err := os.Stat(refreshSentinel); err != nil {
		t.Fatalf("expected hookRepoTree/hookRepoSymbolMap to queue background refresh (%s): %v", refreshSentinel, err)
	}

	// Mtime invalidation must fall back and refresh the stale snapshot.
	if err := os.WriteFile(filepath.Join(repo, "extra.go"), []byte("package main\n\nfunc FreshAfterMtimeChange() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := gotTree.at.Add(repoTreeDiskTTL)
	_ = os.Chtimes(repo, future, future)

	orientTreeCache.Clear()
	repoSymbolMapCache.Clear()

	refreshedTree := hookRepoTree(dir, repo)
	refreshedSym := hookRepoSymbolMap(dir, repo)
	if !refreshedTree.exists("extra.go") {
		t.Fatalf("hookRepoTree did not pick up extra.go after dir mtime change")
	}
	if refreshedSym.numFiles < 2 {
		t.Fatalf("hookRepoSymbolMap numFiles=%d after adding extra.go, want >= 2", refreshedSym.numFiles)
	}
	if orientRepoTreeWalks.Load() == treeWalksBefore {
		t.Fatalf("expected mtime-invalidated hookRepoTree to fall back to a walk")
	}
	if repoSymbolMapWalks.Load() == symWalksBefore {
		t.Fatalf("expected mtime-invalidated hookRepoSymbolMap to fall back to a walk")
	}
}
