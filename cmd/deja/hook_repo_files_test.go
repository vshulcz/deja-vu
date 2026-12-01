package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestRepoFileTreeDiskCacheAndInvalidation(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := filepath.Join(tmp, "sample-repo")
	pkgDir := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "alpha.go"), []byte("package pkg\n\nfunc AlphaHelper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		orientTreeCache.Delete(repo)
		repoSymbolMapCache.Delete(repo)
	})

	dir := filepath.Join(tmp, "index.db")
	prevDir := getActiveDejaDir()
	setActiveDejaDir(dir)
	t.Cleanup(func() { setActiveDejaDir(prevDir) })

	// Before manifest.gob exists: in-memory walk works, no disk cache or <repo>/.deja created.
	orientTreeCache.Delete(repo)
	t0 := orientRepoTree(repo)
	if !t0.exists("pkg/alpha.go") {
		t.Fatal("expected pkg/alpha.go to exist before index initialization")
	}
	diskPath := repoTreeDiskPath(dir, repo)
	if _, err := os.Stat(diskPath); !os.IsNotExist(err) {
		t.Fatalf("expected no .repotree cache before manifest exists, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".deja")); !os.IsNotExist(err) {
		t.Fatalf("expected no <repo>/.deja dir created, stat err=%v", err)
	}

	// After index.Ensure creates manifest.gob: persists beside <indexDir>, never inside repo.
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	orientTreeCache.Delete(repo)
	w0 := orientRepoTreeWalks.Load()
	t1 := orientRepoTree(repo)
	if orientRepoTreeWalks.Load() != w0+1 {
		t.Fatalf("walks after Ensure = %d, want %d", orientRepoTreeWalks.Load(), w0+1)
	}
	if !t1.exists("pkg/alpha.go") {
		t.Fatal("expected pkg/alpha.go in t1")
	}
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatalf("expected persisted repotree cache at %s: %v", diskPath, err)
	}
	if !strings.HasPrefix(string(raw), repoTreeDiskMagic) {
		t.Fatalf("magic = %q, want prefix %q", string(raw[:min(len(raw), 8)]), repoTreeDiskMagic)
	}
	if _, err := os.Stat(filepath.Join(repo, ".deja")); !os.IsNotExist(err) {
		t.Fatalf("expected no <repo>/.deja dir after persistence, stat err=%v", err)
	}

	// Evict in-memory cache: reload from disk without any WalkDir.
	orientTreeCache.Delete(repo)
	w1 := orientRepoTreeWalks.Load()
	t2 := orientRepoTree(repo)
	if orientRepoTreeWalks.Load() != w1 {
		t.Fatalf("expected disk cache hit with 0 extra walks, got %d -> %d", w1, orientRepoTreeWalks.Load())
	}
	if got := t2.resolveRel("alpha.go"); got != "pkg/alpha.go" {
		t.Fatalf("resolveRel(alpha.go) = %q, want pkg/alpha.go", got)
	}

	// Corrupt disk payload must fall back cleanly to WalkDir without panicking.
	if err := os.WriteFile(diskPath, []byte("DJRTREE1\xff\xff\xff"), 0o600); err != nil {
		t.Fatal(err)
	}
	orientTreeCache.Delete(repo)
	tCorrupt := orientRepoTree(repo)
	if !tCorrupt.exists("pkg/alpha.go") {
		t.Fatal("expected clean fallback after corrupt disk cache payload")
	}

	// Directory mtime change invalidates both in-memory and disk caches.
	if err := os.WriteFile(filepath.Join(pkgDir, "beta.go"), []byte("package pkg\n\nfunc BetaHelper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(pkgDir, future, future); err != nil {
		t.Fatal(err)
	}
	t3 := orientRepoTree(repo)
	if !t3.exists("pkg/beta.go") {
		t.Fatal("expected in-memory cache invalidation on subdir mtime change")
	}

	if err := os.WriteFile(filepath.Join(pkgDir, "gamma.go"), []byte("package pkg\n\nfunc GammaHelper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(2 * time.Second)
	if err := os.Chtimes(pkgDir, future2, future2); err != nil {
		t.Fatal(err)
	}
	orientTreeCache.Delete(repo)
	t4 := orientRepoTree(repo)
	if !t4.exists("pkg/gamma.go") {
		t.Fatal("expected disk cache invalidation on subdir mtime change")
	}
}

func TestRepoFileTreePowersHookSymbolHelpers(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := filepath.Join(tmp, "helper-repo")
	for _, sub := range []string{".git", "pkg", "web", "testdata"} {
		if err := os.MkdirAll(filepath.Join(repo, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		orientTreeCache.Delete(repo)
		repoSymbolMapCache.Delete(repo)
	})

	serviceSrc := `package pkg

type OrderService struct{}

func (s *OrderService) ValidateOrder(id string) error { return nil }

func ComputeChecksum(raw string) string { return raw }
`
	if err := os.WriteFile(filepath.Join(repo, "pkg", "service.go"), []byte(serviceSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "caller.go"), []byte("package pkg\n\nfunc RunAll() string {\n\treturn ComputeChecksum(\"ok\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tsSrc := "export class ApiClient {\n\tfetchAccountProfile(id: string): Promise<void> {\n\t\treturn Promise.resolve();\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "web", "client.ts"), []byte(tsSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "testdata", "ignored.go"), []byte("package testdata\n\nfunc IgnoredFixtureHelper() string { return ComputeChecksum(\"fixture\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Cap repoSymbolMap at 1 file so findSymbolDeclarationInRepo hits its cachedRepoFiles fallback.
	prevMax := repoSymbolScanMaxFiles
	repoSymbolScanMaxFiles = 1
	t.Cleanup(func() {
		repoSymbolScanMaxFiles = prevMax
		repoSymbolMapCache.Delete(repo)
	})

	orientTreeCache.Delete(repo)
	walksBefore := orientRepoTreeWalks.Load()

	if disk, rel := locateFailingFileInScanRoot(repo, "service.go", "", ""); rel != "pkg/service.go" || disk == "" {
		t.Fatalf("locateFailingFileInScanRoot = (%q, %q), want rel pkg/service.go", disk, rel)
	}
	if rel, line, sig := findTSMethodByNameInRepo(repo, "fetchAccountProfile", true); rel != "web/client.ts" || line == 0 || sig == "" {
		t.Fatalf("findTSMethodByNameInRepo = (%q, %d, %q), want web/client.ts", rel, line, sig)
	}
	if defRel, _, members := collectTypeMembersInRepo(repo, "OrderService", false); defRel != "pkg/service.go" || len(members) == 0 {
		t.Fatalf("collectTypeMembersInRepo = (%q, %d members), want pkg/service.go", defRel, len(members))
	}
	if line := nearMissSymbolSignatureLine(repo, "ComputeChecksums", ""); !strings.Contains(line, "ComputeChecksum") {
		t.Fatalf("nearMissSymbolSignatureLine = %q, want ComputeChecksum", line)
	}
	cands := collectCallerCandidates(repo, filepath.Join(repo, "pkg"), filepath.Join(repo, "pkg", "service.go"), ".go")
	wantCaller := filepath.Join(repo, "pkg", "caller.go")
	if !slices.Contains(cands, wantCaller) {
		t.Fatalf("collectCallerCandidates = %v, want %q", cands, wantCaller)
	}
	for _, c := range cands {
		if strings.Contains(filepath.ToSlash(c), "testdata") {
			t.Fatalf("collectCallerCandidates leaked testdata path: %v", cands)
		}
	}
	if rel, line, sig := findSymbolDeclarationInRepo(repo, "ComputeChecksum"); rel != "pkg/service.go" || line == 0 || sig == "" {
		t.Fatalf("findSymbolDeclarationInRepo(ComputeChecksum) = (%q, %d, %q), want pkg/service.go", rel, line, sig)
	}
	if rel, _, _ := findSymbolDeclarationInRepo(repo, "IgnoredFixtureHelper"); rel != "" {
		t.Fatalf("findSymbolDeclarationInRepo(IgnoredFixtureHelper) = %q, want empty (testdata excluded)", rel)
	}

	if gotWalks := orientRepoTreeWalks.Load() - walksBefore; gotWalks != 1 {
		t.Fatalf("expected all 6 hook helpers to share 1 cached walk, got %d", gotWalks)
	}
}
