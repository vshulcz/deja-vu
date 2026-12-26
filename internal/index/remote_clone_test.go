package index

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/query"
)

func setupRemoteCloneIndexEnv(t *testing.T) (home, claudeRoot, indexDir string) {
	t.Helper()
	home = t.TempDir()
	setHome(t, home)
	cfgHome := filepath.Join(home, ".config")
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(cfgHome, "deja", "policy.json"))
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	claudeRoot = filepath.Join(home, ".claude", "projects")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_XCODE_CLAUDE_ROOT", filepath.Join(home, "no-xcode"))
	indexDir = filepath.Join(t.TempDir(), "idx")
	return home, claudeRoot, indexDir
}

func makeGitRepoWithRemote(t *testing.T, dir, remoteURL string) {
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

func writeRemoteCloneClaudeSession(t *testing.T, claudeRoot, cwd, sid, userText, assistantText string, at time.Time) {
	t.Helper()
	enc := filepath.Join(claudeRoot, encodeRemoteCloneClaudeFolder(cwd))
	if err := os.MkdirAll(enc, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := at.UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n", cwd, sid, ts, userText) +
		fmt.Sprintf(`{"type":"assistant","cwd":%q,"sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":%q}}`+"\n", cwd, sid, ts, assistantText)
	if err := os.WriteFile(filepath.Join(enc, sid+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func encodeRemoteCloneClaudeFolder(cwd string) string {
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

func TestProjectsForRemoteSurvivesDeletedCheckoutAndForcedRebuild(t *testing.T) {
	home, claudeRoot, dir := setupRemoteCloneIndexEnv(t)

	cloneA := filepath.Join(home, "work", "widget")
	makeGitRepoWithRemote(t, cloneA, "https://github.com/Acme/Widget.git")
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	writeRemoteCloneClaudeSession(t, claudeRoot, cloneA, "clone-a-1", "Check quorumx rollout", "Verified quorumx rollout", baseTime)

	if err := Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	meta, ok := MetaForKey(dir, "claude:clone-a-1")
	if !ok {
		t.Fatal("missing SessionMeta for Claude:clone-a-1")
	}
	const wantRemote = "github.com/acme/widget"
	if meta.Remote != wantRemote {
		t.Fatalf("meta.Remote = %q, want %q", meta.Remote, wantRemote)
	}
	if got := ProjectsForRemote(dir, wantRemote); !slices.Equal(got, []string{"work/widget"}) {
		t.Fatalf("ProjectsForRemote = %v, want [work/widget]", got)
	}

	if err := os.RemoveAll(cloneA); err != nil {
		t.Fatal(err)
	}
	if got := ProjectsForRemote(dir, wantRemote); !slices.Equal(got, []string{"work/widget"}) {
		t.Fatalf("ProjectsForRemote after checkout removal = %v, want [work/widget]", got)
	}

	if err := Ensure(dir, "claude", true, io.Discard); err != nil {
		t.Fatalf("forced Ensure: %v", err)
	}
	metaAfter, ok := MetaForKey(dir, "claude:clone-a-1")
	if !ok {
		t.Fatal("missing SessionMeta after forced rebuild")
	}
	if metaAfter.Remote != wantRemote {
		t.Fatalf("meta.Remote after forced rebuild = %q, want %q", metaAfter.Remote, wantRemote)
	}
	if got := ProjectsForRemote(dir, wantRemote); !slices.Equal(got, []string{"work/widget"}) {
		t.Fatalf("ProjectsForRemote after forced rebuild = %v, want [work/widget]", got)
	}
}

func TestRecentMatchingCountedBreaksTiesByPrimaryProjects(t *testing.T) {
	home, claudeRoot, dir := setupRemoteCloneIndexEnv(t)

	cloneA := filepath.Join(home, "work", "widget")
	cloneB := filepath.Join(home, "tmp", "other-name")
	makeGitRepoWithRemote(t, cloneA, "https://github.com/Acme/Widget.git")
	makeGitRepoWithRemote(t, cloneB, "git@github.com:acme/widget.git")
	sameTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	writeRemoteCloneClaudeSession(t, claudeRoot, cloneA, "sess-a", "Check retry budget", "Updated retry budget", sameTime)
	writeRemoteCloneClaudeSession(t, claudeRoot, cloneB, "sess-b", "Check retry budget", "Updated retry budget", sameTime)

	if err := Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	gotB, total, err := RecentMatchingCounted(dir, 10, query.Options{
		Projects:        []string{"work/widget", "tmp/other-name"},
		PrimaryProjects: []string{"tmp/other-name"},
	})
	if err != nil {
		t.Fatalf("RecentMatchingCounted (primary tmp/other-name): %v", err)
	}
	if total != 2 || len(gotB) != 2 {
		t.Fatalf("got total=%d len=%d, want 2/2", total, len(gotB))
	}
	if gotB[0].Project != "tmp/other-name" {
		t.Fatalf("gotB[0].Project = %q, want tmp/other-name", gotB[0].Project)
	}

	gotA, total, err := RecentMatchingCounted(dir, 10, query.Options{
		Projects:        []string{"work/widget", "tmp/other-name"},
		PrimaryProjects: []string{"work/widget"},
	})
	if err != nil {
		t.Fatalf("RecentMatchingCounted (primary work/widget): %v", err)
	}
	if total != 2 || len(gotA) != 2 {
		t.Fatalf("got total=%d len=%d, want 2/2", total, len(gotA))
	}
	if gotA[0].Project != "work/widget" {
		t.Fatalf("gotA[0].Project = %q, want work/widget", gotA[0].Project)
	}
}

func TestProjectsForRemoteOmitsExcludedAndPolicyIgnored(t *testing.T) {
	home, claudeRoot, dir := setupRemoteCloneIndexEnv(t)

	keepDir := filepath.Join(home, "work", "widget")
	exclDir := filepath.Join(home, "work", "widget-excl")
	ignDir := filepath.Join(home, "work", "widget-ign")
	const remoteURL = "https://github.com/Acme/Widget.git"
	makeGitRepoWithRemote(t, keepDir, remoteURL)
	makeGitRepoWithRemote(t, exclDir, remoteURL)
	makeGitRepoWithRemote(t, ignDir, remoteURL)

	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	writeRemoteCloneClaudeSession(t, claudeRoot, keepDir, "keep-1", "Check kept clone", "Kept clone ok", baseTime)
	writeRemoteCloneClaudeSession(t, claudeRoot, exclDir, "excl-1", "Check excluded clone", "Excluded clone ok", baseTime)
	writeRemoteCloneClaudeSession(t, claudeRoot, ignDir, "ign-1", "Check ignored clone", "Ignored clone ok", baseTime)

	if err := Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/widget-excl")
	cfgDeja := filepath.Join(home, ".config", "deja")
	if err := os.MkdirAll(cfgDeja, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDeja, "policy.json"), []byte(`{"ignore":["work/widget-ign"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := ProjectsForRemote(dir, "github.com/acme/widget")
	if !slices.Equal(got, []string{"work/widget"}) {
		t.Fatalf("ProjectsForRemote = %v, want [work/widget]", got)
	}
}

func TestProjectsForRemoteExcludesUmbrellaAndMixedBuckets(t *testing.T) {
	home, claudeRoot, dir := setupRemoteCloneIndexEnv(t)

	keepDir := filepath.Join(home, "work", "widget")
	otherDir := filepath.Join(home, "work", "other-svc")
	const widgetRemote = "https://github.com/Acme/Widget.git"
	const otherRemote = "https://github.com/Acme/Other.git"
	makeGitRepoWithRemote(t, keepDir, widgetRemote)
	makeGitRepoWithRemote(t, otherDir, otherRemote)

	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	writeRemoteCloneClaudeSession(t, claudeRoot, keepDir, "keep-1", "Check widget retry", "Widget ok", baseTime)
	if err := Ensure(dir, "claude", false, io.Discard); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	// Inject synthetic umbrella/mixed bucket manifest entries.
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	m.Sessions["claude:hermes-1"] = SessionMeta{ID: "hermes-1", Harness: "claude", Project: "hermes", Remote: "github.com/acme/widget"}
	m.Sessions["claude:mixed-1"] = SessionMeta{ID: "mixed-1", Harness: "claude", Project: "shared-chat", Remote: "github.com/acme/widget"}
	m.Sessions["claude:mixed-2"] = SessionMeta{ID: "mixed-2", Harness: "claude", Project: "shared-chat", Remote: "github.com/acme/other"}
	m.Sessions["claude:diluted-1"] = SessionMeta{ID: "diluted-1", Harness: "claude", Project: "general-chat", Remote: "github.com/acme/widget"}
	m.Sessions["claude:diluted-2"] = SessionMeta{ID: "diluted-2", Harness: "claude", Project: "general-chat"}
	m.Sessions["claude:diluted-3"] = SessionMeta{ID: "diluted-3", Harness: "claude", Project: "general-chat"}
	if err := writeManifest(dir, m); err != nil {
		t.Fatalf("writeManifest: %v", err)
	}

	got := ProjectsForRemote(dir, "github.com/acme/widget")
	if !slices.Equal(got, []string{"work/widget"}) {
		t.Fatalf("ProjectsForRemote = %v, want [work/widget] only", got)
	}
}
