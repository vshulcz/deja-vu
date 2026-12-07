package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	yamlVersionRe = regexp.MustCompile(`(?m)^\s*version:\s*["']?([^"'\s#]+)["']?`)
	semverRe      = regexp.MustCompile(`^\d+\.\d+\.\d+`)
)

func TestEveryRepoPluginManifestIsPinned(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))

	rootData, err := os.ReadFile(agentPlugin)
	if err != nil {
		t.Fatalf("read %s: %v", agentPlugin, err)
	}
	rootVer := extractJSONVersion(t, agentPlugin, rootData)
	if rootVer == "" {
		t.Fatalf("%s has empty version", agentPlugin)
	}

	allTargets := targets()

	// These manifests intentionally follow their own semver or are templates
	// populated at pack time rather than sharing the core CLI release tag.
	independent := map[string]bool{
		"extensions/grok/.grok-plugin/plugin.json": true,
		"extensions/hermes/plugin.yaml":            true,
		"extensions/zed/extension.toml":            true,
		"npm/package.json":                         true,
		"packaging/mcpb/manifest.json":             true,
	}

	// Harness npm wrappers carry their own publish version on npm and pin
	// their deja-vu dependency version in pinmanifests instead.
	npmDepsOnly := map[string]bool{
		"package.json": true,
	}
	for _, h := range npmHarnessPackages {
		npmDepsOnly[filepath.ToSlash(filepath.Join("extensions", h, "package.json"))] = true
	}

	candidates, err := walkManifestCandidates(".")
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}

	var found []string
	for _, rel := range candidates {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		ver := extractManifestVersion(t, rel, data)
		if ver == "" {
			continue
		}
		found = append(found, rel)
		if independent[rel] {
			continue
		}
		if _, ok := allTargets[rel]; !ok {
			t.Errorf("%s declares version %q but is missing from pinmanifests targets()", rel, ver)
			continue
		}
		if npmDepsOnly[rel] {
			continue
		}
		if ver != rootVer {
			t.Errorf("%s version = %q, want %q (matching %s)", rel, ver, rootVer, agentPlugin)
		}
		rendered, err := allTargets[rel](pins{version: rootVer, amd64: "deadbeef", arm64: "cafebabe"})
		if err != nil {
			t.Errorf("render %s: %v", rel, err)
			continue
		}
		got := extractManifestVersion(t, rel, rendered)
		if got != rootVer {
			t.Errorf("rendered %s version = %q, want %q", rel, got, rootVer)
		}
	}
	if len(found) == 0 {
		t.Fatal("walk found zero manifest files")
	}
}

func TestReleaseWorkflowPinsBeforeEveryBundleAndVerifiesPackedVersions(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))

	data, err := os.ReadFile(filepath.Join(".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	wf := string(data)

	attestIdx := strings.Index(wf, "actions/attest-build-provenance")
	if attestIdx < 0 {
		t.Fatal("release.yml missing actions/attest-build-provenance")
	}
	const pinCmd = "go run ./scripts/pinmanifests -version"
	pinIdx := strings.Index(wf, pinCmd)
	if pinIdx < 0 {
		t.Fatalf("release.yml missing %q", pinCmd)
	}
	if pinIdx <= attestIdx {
		t.Errorf("pinmanifests (%d) must run after attest-build-provenance (%d)", pinIdx, attestIdx)
	}

	bundles := []string{
		"go run ./scripts/mcpb",
		"dist/kimi-deja.zip",
		"dist/deja-spec-kit.zip",
		"dist/deja-status.vsix",
		"dist/deja-jetbrains.zip",
	}
	for _, marker := range bundles {
		idx := strings.Index(wf, marker)
		if idx < 0 {
			t.Fatalf("release.yml missing bundle marker %q", marker)
		}
		if pinIdx >= idx {
			t.Errorf("pinmanifests (%d) must run before %q (%d)", pinIdx, marker, idx)
		}
	}

	requiredChecks := []struct {
		name    string
		snippet string
	}{
		{"kimi archive version", `unzip -p "$GITHUB_WORKSPACE/dist/kimi-deja.zip" kimi.plugin.json | grep -q "\"version\": \"${GITHUB_REF_NAME#v}\""`},
		{"spec-kit archive version", `unzip -p "$GITHUB_WORKSPACE/dist/deja-spec-kit.zip" extension.yml | grep -qx "  version: \"${GITHUB_REF_NAME#v}\""`},
		{"vsix archive version", `unzip -p "$GITHUB_WORKSPACE/dist/deja-status.vsix" extension/package.json | grep -q "\"version\": \"${GITHUB_REF_NAME#v}\""`},
	}
	for _, tc := range requiredChecks {
		if !strings.Contains(wf, tc.snippet) {
			t.Errorf("release.yml missing %s verification %q", tc.name, tc.snippet)
		}
	}

	vscodeStart := strings.Index(wf, "- name: Build and attach VS Code extension")
	vscodeEnd := strings.Index(wf, "dist/deja-status.vsix\" --clobber")
	if vscodeStart < 0 || vscodeEnd <= vscodeStart {
		t.Fatal("release.yml missing VS Code build step")
	}
	if strings.Contains(wf[vscodeStart:vscodeEnd], "node -e") {
		t.Error("VS Code step should rely on pinmanifests instead of inline node -e package.json rewriting")
	}
}

func isManifestCandidate(rel string) bool {
	base := filepath.Base(rel)
	switch base {
	case "plugin.json",
		"orca-plugin.json",
		"kimi.plugin.json",
		"gemini-extension.json",
		"qwen-extension.json",
		"server.json",
		"registry-server.json",
		"manifest.json",
		"package.json",
		"extension.yml",
		"plugin.yaml",
		"extension.toml":
		return true
	default:
		return false
	}
}

func extractManifestVersion(t *testing.T, rel string, data []byte) string {
	t.Helper()
	if strings.HasSuffix(rel, ".json") {
		return extractJSONVersion(t, rel, data)
	}
	if strings.HasSuffix(rel, ".yml") || strings.HasSuffix(rel, ".yaml") || strings.HasSuffix(rel, ".toml") {
		for line := range strings.SplitSeq(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			// Top-level or 2-space-indented scalar version (excludes nested ">=" constraints).
			if strings.HasPrefix(line, "version") || strings.HasPrefix(line, "  version:") {
				norm := strings.ReplaceAll(trimmed, "=", ":")
				if m := yamlVersionRe.FindStringSubmatch(norm); len(m) > 1 && semverRe.MatchString(m[1]) {
					return m[1]
				}
			}
		}
	}
	return ""
}

func extractJSONVersion(t *testing.T, rel string, data []byte) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal %s: %v", rel, err)
	}
	v, ok := doc["version"].(string)
	if !ok {
		return ""
	}
	return v
}

func walkManifestCandidates(root string) ([]string, error) {
	skipDirs := map[string]bool{
		".git":         true,
		".deja-bench":  true,
		"node_modules": true,
		"dist":         true,
		"build":        true,
		"target":       true,
		"fixtures":     true,
		"testdata":     true,
		".gradle":      true,
	}

	var candidates []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if d != nil && d.IsDir() && skipDirs[d.Name()] {
			return filepath.SkipDir
		}
		if walkErr != nil {
			if path != root && errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if isManifestCandidate(rel) {
			candidates = append(candidates, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return candidates, nil
}

func TestWalkManifestCandidatesSkipsDejaBenchScratch(t *testing.T) {
	root := t.TempDir()
	wantPath := filepath.Join(root, ".claude-plugin", "plugin.json")
	if err := os.MkdirAll(filepath.Dir(wantPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantPath, []byte(`{"version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	scratchPkg := filepath.Join(root, "cmd", "deja", ".deja-bench", "run-123", "package.json")
	if err := os.MkdirAll(filepath.Dir(scratchPkg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scratchPkg, []byte(`{"version":"0.0.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := walkManifestCandidates(root)
	if err != nil {
		t.Fatalf("walkManifestCandidates(%q): %v", root, err)
	}
	if len(got) != 1 || got[0] != ".claude-plugin/plugin.json" {
		t.Fatalf("walkManifestCandidates(%q) = %v, want [.claude-plugin/plugin.json]", root, got)
	}
}
