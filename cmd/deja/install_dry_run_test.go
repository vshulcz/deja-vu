package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/sources"
)

type treeEntry struct {
	kind    string
	mode    fs.FileMode
	content string
}

// snapshotTree records every entry under root — directories, files and
// symlinks alike — along with its type, mode and contents. Unlike snapshotHome,
// it skips nothing (.bak files, .config/deja and empty directories included),
// so any stray write or mkdir during --dry-run is caught.
func snapshotTree(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	out := map[string]treeEntry{}
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		mode := fi.Mode()
		switch {
		case mode.IsDir():
			out[key] = treeEntry{kind: "dir", mode: mode}
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[key] = treeEntry{kind: "symlink", mode: mode, content: target}
		case mode.IsRegular():
			b, err := os.ReadFile(path) //nolint:gosec // walking the test's own temp root
			if err != nil {
				return err
			}
			out[key] = treeEntry{kind: "file", mode: mode, content: string(b)}
		default:
			out[key] = treeEntry{kind: mode.Type().String(), mode: mode}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotTree(%s): %v", root, err)
	}
	return out
}

func assertTreeEqual(t *testing.T, before, after map[string]treeEntry) {
	t.Helper()
	keys := make([]string, 0, len(before)+len(after))
	seen := map[string]bool{}
	for k := range before {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range after {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		a, okA := before[k]
		b, okB := after[k]
		switch {
		case !okA:
			t.Errorf("dry run created unexpected %s %q (mode %v)", b.kind, k, b.mode)
		case !okB:
			t.Errorf("dry run removed %s %q (mode %v)", a.kind, k, a.mode)
		case a != b:
			t.Errorf("dry run modified %q:\n  before: kind=%s mode=%v len=%d\n  after:  kind=%s mode=%v len=%d",
				k, a.kind, a.mode, len(a.content), b.kind, b.mode, len(b.content))
		}
	}
}

func captureInstall(t *testing.T, dir string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	stdout = captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			err = runInstall(dir, args, false)
		})
	})
	return stdout, stderr, err
}

func assertDryRunStderr(t *testing.T, stderr string) {
	t.Helper()
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.HasPrefix(strings.TrimSuffix(line, "\r"), "dry run: nothing was written") {
			return
		}
	}
	t.Errorf("stderr missing line starting %q:\n%s", "dry run: nothing was written", stderr)
}

func assertNoFileContentsPrinted(t *testing.T, stdout, stderr string, sentinels ...string) {
	t.Helper()
	for _, token := range []string{
		"mcpServers",
		"[mcp_servers",
		"#!/bin/sh",
		"name: deja-history",
		"name: deja-search",
		`"hooks"`,
	} {
		if strings.Contains(stdout, token) {
			t.Errorf("dry-run stdout leaked config/file content %q:\n%s", token, stdout)
		}
	}
	for _, s := range sentinels {
		if s == "" {
			continue
		}
		if strings.Contains(stdout, s) {
			t.Errorf("dry-run stdout leaked existing config content %q:\n%s", s, stdout)
		}
		if strings.Contains(stderr, s) {
			t.Errorf("dry-run stderr leaked existing config content %q:\n%s", s, stderr)
		}
	}
}

type dryRunPreview struct {
	actions   map[string]string // slash-normalized path relative to HOME -> "would create"|"would update"|"would remove"
	targets   map[string]bool
	unchanged map[string]bool
	runs      []string
}

func expandShortHome(rawPath, home string) (rel string, contracted bool) {
	if rawPath == "~" {
		return ".", true
	}
	if strings.HasPrefix(rawPath, "~/") || strings.HasPrefix(rawPath, `~\`) {
		rest := strings.ReplaceAll(rawPath[2:], `\`, "/")
		return filepath.ToSlash(filepath.Clean(filepath.FromSlash(rest))), true
	}
	if absRel, err := filepath.Rel(home, rawPath); err == nil && !strings.HasPrefix(absRel, "..") {
		return filepath.ToSlash(filepath.Clean(absRel)), false
	}
	return filepath.ToSlash(filepath.Clean(rawPath)), false
}

func parseDryRunPreview(t *testing.T, stdout, home string) dryRunPreview {
	t.Helper()
	p := dryRunPreview{
		actions:   map[string]string{},
		targets:   map[string]bool{},
		unchanged: map[string]bool{},
	}
	for rawLine := range strings.SplitSeq(stdout, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		target, rest, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		var action, rawPath string
		switch {
		case strings.HasPrefix(rest, "would create "):
			action = "would create"
			rawPath = strings.TrimSpace(strings.TrimPrefix(rest, "would create "))
		case strings.HasPrefix(rest, "would update "):
			action = "would update"
			rawPath = strings.TrimSpace(strings.TrimPrefix(rest, "would update "))
		case strings.HasPrefix(rest, "would remove "):
			action = "would remove"
			rawPath = strings.TrimSpace(strings.TrimPrefix(rest, "would remove "))
		case strings.HasPrefix(rest, "would run "):
			p.targets[target] = true
			p.runs = append(p.runs, strings.TrimSpace(strings.TrimPrefix(rest, "would run ")))
			continue
		case rest == "unchanged" || strings.HasPrefix(rest, "unchanged "):
			p.targets[target] = true
			p.unchanged[target] = true
			continue
		default:
			continue
		}
		p.targets[target] = true
		if rawPath == "" {
			t.Errorf("preview line %q has empty path", line)
			continue
		}
		rel, contracted := expandShortHome(rawPath, home)
		if !contracted && strings.HasPrefix(filepath.Clean(rawPath), filepath.Clean(home)) {
			t.Errorf("preview path %q was not contracted with ~ for HOME (%s)", rawPath, home)
		}
		// If a run touches the same newly created path twice, the net effect
		// relative to the initial state is still creation.
		if prev, exists := p.actions[rel]; !exists || prev != "would create" {
			p.actions[rel] = action
		}
	}
	return p
}

func ignoreInstallBookkeeping(home, rel string) bool {
	if strings.HasSuffix(rel, ".bak") {
		return true
	}
	abs := filepath.Clean(filepath.Join(home, filepath.FromSlash(rel)))
	if abs == filepath.Clean(wiringStatePath()) || abs == filepath.Clean(installLockPath()) {
		return true
	}
	return rel == ".config/deja/wiring.json" || rel == ".config/deja/install.lock"
}

func diffHomeFiles(t *testing.T, tmp, home string, before, after map[string]treeEntry) map[string]string {
	t.Helper()
	homeRel, err := filepath.Rel(tmp, home)
	if err != nil {
		t.Fatalf("rel(%s, %s): %v", tmp, home, err)
	}
	prefix := filepath.ToSlash(homeRel) + "/"
	changed := map[string]string{}
	keys := map[string]bool{}
	for k, e := range before {
		if e.kind != "dir" && strings.HasPrefix(k, prefix) {
			keys[strings.TrimPrefix(k, prefix)] = true
		}
	}
	for k, e := range after {
		if e.kind != "dir" && strings.HasPrefix(k, prefix) {
			keys[strings.TrimPrefix(k, prefix)] = true
		}
	}
	for rel := range keys {
		if ignoreInstallBookkeeping(home, rel) {
			continue
		}
		fullKey := prefix + rel
		a, okA := before[fullKey]
		b, okB := after[fullKey]
		switch {
		case !okA && okB:
			changed[rel] = "would create"
		case okA && !okB:
			changed[rel] = "would remove"
		case okA && okB && a != b:
			changed[rel] = "would update"
		}
	}
	return changed
}

func assertPreviewMatchesRealInstall(t *testing.T, tmp, home string, before, afterReal map[string]treeEntry, preview dryRunPreview) {
	t.Helper()
	actual := diffHomeFiles(t, tmp, home, before, afterReal)
	if len(actual) == 0 {
		t.Fatal("real install changed no files under HOME; nothing to compare against preview")
	}
	all := make([]string, 0, len(actual)+len(preview.actions))
	seen := map[string]bool{}
	for p := range actual {
		seen[p] = true
		all = append(all, p)
	}
	for p := range preview.actions {
		if !seen[p] {
			all = append(all, p)
		}
	}
	sort.Strings(all)
	for _, p := range all {
		gotAction, inPreview := preview.actions[p]
		wantAction, inActual := actual[p]
		switch {
		case !inPreview:
			t.Errorf("real install performed %q on %s, but dry-run preview omitted it", wantAction, p)
		case !inActual:
			t.Errorf("dry-run preview reported %q on %s, but real install did not change it", gotAction, p)
		case gotAction != wantAction:
			t.Errorf("path %s: dry-run preview reported %q, but real install effect was %q", p, gotAction, wantAction)
		}
	}
}

func allDryRunTargets() []string {
	targets := append([]string(nil), installTargetNames()...)
	if !slices.Contains(targets, "sync-timer") {
		targets = append(targets, "sync-timer")
	}
	return targets
}

// `deja install <target> --dry-run` must leave the temp root byte-for-byte
// untouched, print no file contents, and list the exact paths and create-vs-
// update actions that a subsequent real install performs (#6786).
func TestInstallDryRunWritesNothingAndMatchesTheInstall(t *testing.T) {
	const sentinel = "dry-run-sentinel-never-print"
	cases := []struct {
		name     string
		target   string
		seed     func(t *testing.T)
		sentinel string
	}{
		{
			name:   "claude-auto fresh home",
			target: "claude-auto",
		},
		{
			name:     "claude-auto existing config",
			target:   "claude-auto",
			sentinel: sentinel,
			seed: func(t *testing.T) {
				t.Helper()
				writeFileMkdir(t, sources.ClaudeJSONPath(),
					fmt.Sprintf(`{"mcpServers":{"existing":{"command":"/usr/bin/%s"}}}`, sentinel)+"\n")
			},
		},
		{
			name:   "codex-auto fresh home",
			target: "codex-auto",
		},
		{
			name:     "codex-auto existing config",
			target:   "codex-auto",
			sentinel: sentinel,
			seed: func(t *testing.T) {
				t.Helper()
				writeFileMkdir(t, filepath.Join(sources.CodexHome(), "config.toml"),
					fmt.Sprintf("model = %q\n", sentinel))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			home := os.Getenv("HOME")
			dir := os.Getenv("DEJA_INDEX_DIR")
			if filepath.Dir(home) != tmp {
				t.Fatalf("expected HOME (%s) directly under temp root (%s)", home, tmp)
			}
			if tc.seed != nil {
				tc.seed(t)
			}

			before := snapshotTree(t, tmp)
			stdout, stderr, err := captureInstall(t, dir, tc.target, "--dry-run")
			if err != nil {
				t.Fatalf("dry run %s failed: %v\nstdout:\n%s\nstderr:\n%s", tc.target, err, stdout, stderr)
			}
			assertDryRunStderr(t, stderr)
			assertNoFileContentsPrinted(t, stdout, stderr, tc.sentinel)
			assertTreeEqual(t, before, snapshotTree(t, tmp))

			preview := parseDryRunPreview(t, stdout, home)
			if !preview.targets[tc.target] {
				t.Errorf("preview did not report target %q:\n%s", tc.target, stdout)
			}
			if !preview.targets["skill"] {
				t.Errorf("preview did not report CLI skill under target %q:\n%s", "skill", stdout)
			}

			anotherRun()
			if out, errOut, err := captureInstall(t, dir, tc.target, "--no-index"); err != nil {
				t.Fatalf("real install %s failed: %v\nstdout:\n%s\nstderr:\n%s", tc.target, err, out, errOut)
			}
			afterReal := snapshotTree(t, tmp)
			assertPreviewMatchesRealInstall(t, tmp, home, before, afterReal, preview)

			// Once wired, a second dry run must report unchanged and write nothing.
			anotherRun()
			stdout2, stderr2, err2 := captureInstall(t, dir, tc.target, "--dry-run")
			if err2 != nil {
				t.Fatalf("second dry run %s failed: %v\nstdout:\n%s\nstderr:\n%s", tc.target, err2, stdout2, stderr2)
			}
			assertDryRunStderr(t, stderr2)
			assertTreeEqual(t, afterReal, snapshotTree(t, tmp))
			preview2 := parseDryRunPreview(t, stdout2, home)
			if !preview2.unchanged[tc.target] {
				t.Errorf("second dry run did not report %q unchanged:\n%s", tc.target, stdout2)
			}
			if len(preview2.actions) != 0 {
				t.Errorf("second dry run still proposed file changes %v:\n%s", preview2.actions, stdout2)
			}
		})
	}
}

// `deja install --auto --dry-run` in a home with detected agents must preview
// every detected target without writing anything, and match the files changed
// by a real `deja install --auto --no-index` (#6786).
func TestInstallDryRunAutoDetectedMatchesInstall(t *testing.T) {
	tmp := hermeticEnv(t)
	home := os.Getenv("HOME")
	dir := os.Getenv("DEJA_INDEX_DIR")

	// Create the exact sentinels harnessRegistry().DetectedNames inspects for
	// claude-code, codex and opencode.
	sentinels := []string{
		sources.ClaudeConfigDir(),
		sources.CodexHome(),
		filepath.Join(opencodeConfigHome(), "opencode"),
	}
	for _, p := range sentinels {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wantDetected := []string{"claude-code", "codex", "opencode"}
	if got := existingTargets(); !slices.Equal(got, wantDetected) {
		t.Fatalf("existingTargets() = %v, want %v", got, wantDetected)
	}

	before := snapshotTree(t, tmp)
	stdout, stderr, err := captureInstall(t, dir, "--auto", "--dry-run")
	if err != nil {
		t.Fatalf("dry run --auto failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	assertDryRunStderr(t, stderr)
	assertNoFileContentsPrinted(t, stdout, stderr)
	assertTreeEqual(t, before, snapshotTree(t, tmp))

	preview := parseDryRunPreview(t, stdout, home)
	for _, d := range wantDetected {
		autoTarget := autoTargetFor(d)
		if !preview.targets[autoTarget] {
			t.Errorf("preview did not name detected target %q (from %q):\n%s", autoTarget, d, stdout)
		}
	}
	if !preview.targets["skill"] {
		t.Errorf("preview did not report CLI skill under target %q:\n%s", "skill", stdout)
	}

	anotherRun()
	if out, errOut, err := captureInstall(t, dir, "--auto", "--no-index"); err != nil {
		t.Fatalf("real install --auto failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	afterReal := snapshotTree(t, tmp)
	assertPreviewMatchesRealInstall(t, tmp, home, before, afterReal, preview)
}

// Even when agent session history is present on disk and a real install would
// build the index, `--dry-run` must skip indexing completely, leave
// DEJA_INDEX_DIR absent, and emit no "index:" line (#6786).
func TestInstallDryRunSkipsIndexing(t *testing.T) {
	cases := []struct {
		name     string
		dryArgs  []string
		realArgs []string
	}{
		{
			name:     "explicit target",
			dryArgs:  []string{"claude-auto", "--dry-run"},
			realArgs: []string{"claude-auto"},
		},
		{
			name:     "auto",
			dryArgs:  []string{"--auto", "--dry-run"},
			realArgs: []string{"--auto"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			dir := os.Getenv("DEJA_INDEX_DIR")
			if err := os.MkdirAll(sources.ClaudeConfigDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			claude := filepath.Join(tmp, "claude")
			t.Setenv("DEJA_CLAUDE_ROOT", claude)
			at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
			writeClaudeFixture(t, filepath.Join(claude, "alpha", "one.jsonl"), "c1", []string{
				`{"type":"user","sessionId":"c1","timestamp":"` + at +
					`","message":{"role":"user","content":"why does the retry loop spin"}}`,
			})
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("setup: DEJA_INDEX_DIR already exists: %v", err)
			}

			before := snapshotTree(t, tmp)
			stdout, stderr, err := captureInstall(t, dir, tc.dryArgs...)
			if err != nil {
				t.Fatalf("dry run %v failed: %v\nstdout:\n%s\nstderr:\n%s", tc.dryArgs, err, stdout, stderr)
			}
			assertDryRunStderr(t, stderr)
			if strings.Contains(stdout, "index:") || strings.Contains(stderr, "index:") {
				t.Errorf("dry run printed an index: line:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("dry run created DEJA_INDEX_DIR (%s): stat err=%v", dir, err)
			}
			assertTreeEqual(t, before, snapshotTree(t, tmp))

			// Confirm the seeded history actually triggers an index build on a
			// real install, so the absence check above is not vacuous.
			anotherRun()
			_, realErrOut, realErr := captureInstall(t, dir, tc.realArgs...)
			if realErr != nil {
				t.Fatalf("real install %v failed: %v\nstderr:\n%s", tc.realArgs, realErr, realErrOut)
			}
			if !strings.Contains(realErrOut, "index: built (1 session") {
				t.Errorf("real install did not build the seeded index:\n%s", realErrOut)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("real install did not create DEJA_INDEX_DIR (%s): %v", dir, err)
			}
		})
	}
}

// Every install target — both on a bare home (create path) and over an existing
// install pointing at a different binary (update path) — must leave the entire
// temp root untouched under `--dry-run` (#6786).
func TestInstallDryRunEveryTargetWritesNothing(t *testing.T) {
	for _, target := range allDryRunTargets() {
		t.Run(target, func(t *testing.T) {
			tmp := hermeticEnv(t)
			dir := os.Getenv("DEJA_INDEX_DIR")

			// First pass: bare home.
			beforeBare := snapshotTree(t, tmp)
			_, stderr, err := captureInstall(t, dir, target, "--dry-run")
			if err != nil && !strings.Contains(err.Error(), "would be refused") {
				t.Fatalf("bare dry run %s returned unexpected error: %v", target, err)
			}
			assertDryRunStderr(t, stderr)
			assertTreeEqual(t, beforeBare, snapshotTree(t, tmp))

			// Second pass: pre-installed with a different binary path.
			anotherRun()
			_, _ = installTarget(target, "/old/bin/deja", false)
			anotherRun()

			beforeUpdate := snapshotTree(t, tmp)
			_, stderr, err = captureInstall(t, dir, target, "--dry-run")
			if err != nil && !strings.Contains(err.Error(), "would be refused") {
				t.Fatalf("update dry run %s returned unexpected error: %v", target, err)
			}
			assertDryRunStderr(t, stderr)
			assertTreeEqual(t, beforeUpdate, snapshotTree(t, tmp))
		})
	}
}

// When a target's config cannot be parsed, `--dry-run` must surface an error
// containing "would be refused" and the target name, still print the dry-run
// notice on stderr, and write nothing (#6786).
func TestInstallDryRunReportsARefusal(t *testing.T) {
	cases := []struct {
		name        string
		seed        func(t *testing.T)
		args        []string
		wantTarget  string
		alsoPreview string
	}{
		{
			name: "claude-code malformed json",
			seed: func(t *testing.T) {
				t.Helper()
				writeFileMkdir(t, sources.ClaudeJSONPath(), `{"mcpServers":`)
			},
			args:       []string{"claude-code", "--dry-run"},
			wantTarget: "claude-code",
		},
		{
			name: "opencode malformed json",
			seed: func(t *testing.T) {
				t.Helper()
				writeFileMkdir(t, filepath.Join(opencodeConfigHome(), "opencode", "opencode.json"), `{"mcp":`)
			},
			args:       []string{"opencode", "--dry-run"},
			wantTarget: "opencode",
		},
		{
			name: "one refused target beside a valid target",
			seed: func(t *testing.T) {
				t.Helper()
				writeFileMkdir(t, sources.ClaudeJSONPath(), `{"mcpServers":`)
			},
			args:        []string{"claude-code", "codex", "--dry-run"},
			wantTarget:  "claude-code",
			alsoPreview: "codex",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticEnv(t)
			home := os.Getenv("HOME")
			dir := os.Getenv("DEJA_INDEX_DIR")
			tc.seed(t)

			before := snapshotTree(t, tmp)
			stdout, stderr, err := captureInstall(t, dir, tc.args...)
			if err == nil {
				t.Fatalf("dry run %v succeeded over an unparseable config\nstdout:\n%s\nstderr:\n%s",
					tc.args, stdout, stderr)
			}
			if !strings.Contains(err.Error(), "would be refused") {
				t.Errorf("error %q does not contain %q", err.Error(), "would be refused")
			}
			if !strings.Contains(err.Error(), tc.wantTarget) {
				t.Errorf("error %q does not name refused target %q", err.Error(), tc.wantTarget)
			}
			assertDryRunStderr(t, stderr)
			assertTreeEqual(t, before, snapshotTree(t, tmp))

			if tc.alsoPreview != "" {
				preview := parseDryRunPreview(t, stdout, home)
				if !preview.targets[tc.alsoPreview] {
					t.Errorf("preview did not still report valid sibling target %q:\n%s", tc.alsoPreview, stdout)
				}
			}
		})
	}
}

// `--dry-run` must combine cleanly with --no-guidance, --no-index, --no-mcp
// and --force, and a near-miss typo like `--dryrun` must suggest `--dry-run`
// (#6786).
func TestInstallDryRunFlagPlumbing(t *testing.T) {
	combos := []struct {
		name  string
		args  []string
		check func(t *testing.T, preview dryRunPreview, stdout string)
	}{
		{
			name: "with --no-guidance",
			args: []string{"claude-auto", "--dry-run", "--no-guidance"},
			check: func(t *testing.T, preview dryRunPreview, stdout string) {
				t.Helper()
				if preview.targets["skill"] {
					t.Errorf("--no-guidance should skip CLI skill:\n%s", stdout)
				}
				for p := range preview.actions {
					if strings.HasSuffix(p, "SKILL.md") || strings.HasSuffix(p, "/commands/deja.md") {
						t.Errorf("--no-guidance should not preview guidance/command file %q:\n%s", p, stdout)
					}
				}
				if len(preview.actions) == 0 {
					t.Errorf("expected MCP/hook preview lines with --no-guidance:\n%s", stdout)
				}
			},
		},
		{
			name: "with --no-index",
			args: []string{"claude-auto", "--dry-run", "--no-index"},
			check: func(t *testing.T, preview dryRunPreview, stdout string) {
				t.Helper()
				if len(preview.actions) == 0 {
					t.Errorf("expected preview lines with --no-index:\n%s", stdout)
				}
			},
		},
		{
			name: "with --no-mcp",
			args: []string{"claude-auto", "--dry-run", "--no-mcp"},
			check: func(t *testing.T, preview dryRunPreview, stdout string) {
				t.Helper()
				if _, ok := preview.actions[".claude.json"]; ok {
					t.Errorf("--no-mcp should not preview .claude.json:\n%s", stdout)
				}
				if len(preview.actions) == 0 {
					t.Errorf("expected hook/guidance preview lines with --no-mcp:\n%s", stdout)
				}
			},
		},
		{
			name: "with --force",
			args: []string{"claude-auto", "--dry-run", "--force"},
			check: func(t *testing.T, preview dryRunPreview, stdout string) {
				t.Helper()
				if len(preview.actions) == 0 {
					t.Errorf("expected preview lines with --force:\n%s", stdout)
				}
			},
		},
		{
			name: "flags before target combined",
			args: []string{"--dry-run", "--no-guidance", "--no-index", "--no-mcp", "claude-auto"},
			check: func(t *testing.T, preview dryRunPreview, stdout string) {
				t.Helper()
				if _, ok := preview.actions[".claude.json"]; ok {
					t.Errorf("--no-mcp should not preview .claude.json:\n%s", stdout)
				}
				if preview.targets["skill"] {
					t.Errorf("--no-guidance should skip CLI skill:\n%s", stdout)
				}
				if len(preview.actions) == 0 {
					t.Errorf("expected hook preview lines:\n%s", stdout)
				}
			},
		},
	}

	for _, tc := range combos {
		t.Run(tc.name, func(t *testing.T) {
			savedForce := forceGuidance
			t.Cleanup(func() { forceGuidance = savedForce })

			tmp := hermeticEnv(t)
			home := os.Getenv("HOME")
			dir := os.Getenv("DEJA_INDEX_DIR")
			before := snapshotTree(t, tmp)

			stdout, stderr, err := captureInstall(t, dir, tc.args...)
			if err != nil {
				t.Fatalf("dry run %v failed: %v\nstdout:\n%s\nstderr:\n%s", tc.args, err, stdout, stderr)
			}
			assertDryRunStderr(t, stderr)
			assertTreeEqual(t, before, snapshotTree(t, tmp))

			preview := parseDryRunPreview(t, stdout, home)
			tc.check(t, preview, stdout)
		})
	}

	t.Run("typo --dryrun suggests --dry-run", func(t *testing.T) {
		tmp := hermeticEnv(t)
		dir := os.Getenv("DEJA_INDEX_DIR")
		before := snapshotTree(t, tmp)

		_, _, err := captureInstall(t, dir, "claude-auto", "--dryrun")
		if err == nil {
			t.Fatal("install --dryrun: expected error, got nil")
		}
		if !strings.Contains(err.Error(), "did you mean --dry-run") {
			t.Errorf("install --dryrun: want suggestion for --dry-run, got %q", err.Error())
		}
		assertTreeEqual(t, before, snapshotTree(t, tmp))
	})
}
