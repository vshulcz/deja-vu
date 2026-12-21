package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

func setupCloneRecallEnv(t *testing.T) (home, cfgDeja, claudeRoot, indexDir string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	cfgHome := filepath.Join(home, ".config")
	cfgDeja = filepath.Join(cfgHome, "deja")
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(cfgDeja, "policy.json"))
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	t.Setenv("DEJA_RECALL", "")
	claudeRoot = filepath.Join(home, ".claude", "projects")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_XCODE_CLAUDE_ROOT", filepath.Join(home, "no-xcode"))
	indexDir = filepath.Join(t.TempDir(), "idx")
	t.Setenv("DEJA_INDEX_DIR", indexDir)
	return home, cfgDeja, claudeRoot, indexDir
}

func writeTestGitRemote(t *testing.T, dir, remoteURL string) {
	t.Helper()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = %s\n", remoteURL)
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeTestClaudeTranscript(t *testing.T, claudeRoot, cwd, sid, userText, assistantText string, at time.Time) {
	t.Helper()
	dir := filepath.Join(claudeRoot, encodeTestClaudeFolder(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := at.UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n", cwd, sid, ts, userText) +
		fmt.Sprintf(`{"type":"assistant","cwd":%q,"sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":%q}}`+"\n", cwd, sid, ts, assistantText)
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func encodeTestClaudeFolder(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	enc := b.String()
	if len(enc) > 200 {
		return enc[:200] + "-test"
	}
	return enc
}

func runScopedSearch(t *testing.T, dir string, sc QueryScope, queryText string) []search.Hit {
	t.Helper()
	opts := search.Options{Query: queryText}
	sc.ApplyToSearch(&opts)
	sr, err := index.SearchWithRecoveryDetailed(dir, opts, io.Discard)
	if err != nil {
		t.Fatalf("index.SearchWithRecoveryDetailed: %v", err)
	}
	opts.Unread = sr.Unread
	opts.Tier = sr.Tier
	res, err := search.RunDetailed(sr.Sessions, opts)
	if err != nil {
		t.Fatalf("search.RunDetailed: %v", err)
	}
	return res.Hits
}

func TestCloneBRecallsDeletedCloneAAndBreaksTiesForExactProject(t *testing.T) {
	home, _, claudeRoot, dir := setupCloneRecallEnv(t)

	cloneA := filepath.Join(home, "aaa", "widget")
	cloneB := filepath.Join(home, "zzz", "other-name")
	writeTestGitRemote(t, cloneA, "https://github.com/Acme/Widget.git")
	sameTime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	const qUser = "How should we rotate the bluedelta signing key"
	const qAsst = "Rotated the bluedelta signing key with a dual-accept window and dropped the old kid after 24h"
	writeTestClaudeTranscript(t, claudeRoot, cloneA, "clone-a", qUser, qAsst, sameTime)

	if err := index.Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("initial index.Ensure: %v", err)
	}
	if err := os.RemoveAll(cloneA); err != nil {
		t.Fatal(err)
	}
	writeTestGitRemote(t, cloneB, "git@github.com:acme/widget.git")

	sc, err := resolveQueryScope(QueryScopeInput{IndexDir: dir, CWD: cloneB})
	if err != nil {
		t.Fatalf("resolveQueryScope (empty cloneB): %v", err)
	}
	if !slices.Contains(sc.Projects, "aaa/widget") {
		t.Fatalf("sc.Projects = %v, want to include aaa/widget", sc.Projects)
	}
	if slices.Contains(sc.PrimaryProjects, "aaa/widget") {
		t.Fatalf("sc.PrimaryProjects = %v, must not include sibling clone aaa/widget", sc.PrimaryProjects)
	}

	hits := runScopedSearch(t, dir, sc, "bluedelta")
	if len(hits) != 1 || hits[0].Session.ID != "clone-a" {
		t.Fatalf("empty cloneB search hits = %+v, want [clone-a]", hits)
	}

	digest, n, _, _, _, ids, _ := hookDigestResultFor(dir, cloneB, "")
	if n == 0 || strings.TrimSpace(digest) == "" || !slices.Contains(ids, "clone-a") {
		t.Fatalf("hookDigestResultFor(cloneB) got n=%d ids=%v digest=%q, want clone-a", n, ids, digest)
	}

	// Add a session with identical text and timestamp in cloneB; both clones
	// stay visible and cloneB's exact-project match wins the score/time tie.
	writeTestClaudeTranscript(t, claudeRoot, cloneB, "clone-b", qUser, qAsst, sameTime)
	if err = index.Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("second index.Ensure: %v", err)
	}

	sc2, err := resolveQueryScope(QueryScopeInput{IndexDir: dir, CWD: cloneB})
	if err != nil {
		t.Fatalf("resolveQueryScope (cloneB with session): %v", err)
	}
	if !slices.Contains(sc2.Projects, "aaa/widget") || !slices.Contains(sc2.Projects, "zzz/other-name") {
		t.Fatalf("sc2.Projects = %v, want both aaa/widget and zzz/other-name", sc2.Projects)
	}

	hits2 := runScopedSearch(t, dir, sc2, "bluedelta")
	if len(hits2) != 2 {
		t.Fatalf("cloneB+cloneA search returned %d hits, want 2: %+v", len(hits2), hits2)
	}
	if hits2[0].Session.ID != "clone-b" || hits2[1].Session.ID != "clone-a" {
		t.Fatalf("tie-break order = [%s, %s], want [clone-b, clone-a]", hits2[0].Session.ID, hits2[1].Session.ID)
	}
}

func TestCloneJoinRespectsProjectAliasAndExcludes(t *testing.T) {
	home, cfgDeja, claudeRoot, dir := setupCloneRecallEnv(t)
	if err := os.MkdirAll(cfgDeja, 0o755); err != nil {
		t.Fatal(err)
	}

	cloneA := filepath.Join(home, "work", "widget")
	cloneB := filepath.Join(home, "tmp", "renamed")
	writeTestGitRemote(t, cloneA, "https://github.com/Acme/Widget.git")
	writeTestGitRemote(t, cloneB, "git@github.com:acme/widget.git")

	aliasLine := cloneA + " = widget-main\n"
	if err := os.WriteFile(filepath.Join(cfgDeja, "projects"), []byte(aliasLine), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeTestClaudeTranscript(t, claudeRoot, cloneA, "alias-a", "Inspect cobaltqueue timeout", "Raised cobaltqueue timeout", now)
	if err := index.Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	sc, err := resolveQueryScope(QueryScopeInput{IndexDir: dir, CWD: cloneB})
	if err != nil {
		t.Fatalf("resolveQueryScope (aliased): %v", err)
	}
	if !slices.Contains(sc.Projects, "widget-main") {
		t.Fatalf("sc.Projects = %v, want widget-main via shared remote", sc.Projects)
	}

	exclPath := filepath.Join(cfgDeja, "exclude")
	if err = os.WriteFile(exclPath, []byte("widget-main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remoteProjectsCache.Delete(dir + "\x00github.com/acme/widget")
	scExclA, err := resolveQueryScope(QueryScopeInput{IndexDir: dir, CWD: cloneB})
	if err != nil {
		t.Fatalf("resolveQueryScope (excluded sibling): %v", err)
	}
	if slices.Contains(scExclA.Projects, "widget-main") {
		t.Fatalf("scExclA.Projects = %v, must omit excluded widget-main", scExclA.Projects)
	}

	if err = os.WriteFile(exclPath, []byte("tmp/renamed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remoteProjectsCache.Delete(dir + "\x00github.com/acme/widget")
	scExclB, err := resolveQueryScope(QueryScopeInput{IndexDir: dir, CWD: cloneB})
	if err != nil {
		t.Fatalf("resolveQueryScope (excluded self): %v", err)
	}
	if slices.Contains(scExclB.Projects, "widget-main") {
		t.Fatalf("scExclB.Projects = %v, must not join when current clone is excluded", scExclB.Projects)
	}
}

func TestNoRemoteDirectoriesNeverJoin(t *testing.T) {
	home, _, claudeRoot, dir := setupCloneRecallEnv(t)

	dirAPI := filepath.Join(home, "api")
	dirClientAPI := filepath.Join(home, "clients", "acme", "api")
	if err := os.MkdirAll(dirAPI, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirClientAPI, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeTestClaudeTranscript(t, claudeRoot, dirClientAPI, "client-api-1", "Debug acme payment route", "Fixed acme payment route", now)
	if err := index.Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	sc, err := resolveQueryScope(QueryScopeInput{IndexDir: dir, CWD: dirAPI})
	if err != nil {
		t.Fatalf("resolveQueryScope: %v", err)
	}
	for _, p := range sc.Projects {
		if strings.Contains(p, "clients/acme/api") || strings.Contains(p, "acme/api") {
			t.Fatalf("sc.Projects = %v, leaked clients/acme/api into no-remote api dir", sc.Projects)
		}
	}

	_, handoffCands := handoffProjectCandidates(dir, dirAPI, policy.ActivationSearch)
	for _, p := range handoffCands {
		if strings.Contains(p, "clients/acme/api") || strings.Contains(p, "acme/api") {
			t.Fatalf("handoffProjectCandidates = %v, leaked clients/acme/api into no-remote api dir", handoffCands)
		}
	}
}
