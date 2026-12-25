package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func setOrcaAgyEnv(t *testing.T, home, orcaRoot string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("DEJA_ORCA_ROOT", orcaRoot)
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", "")
}

func writeAgyTranscript(t *testing.T, root, id string) string {
	t.Helper()
	p := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAntigravityRootsDiscoverOrcaAgySessions(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	orcaRoot := filepath.Join(tmp, "orca")
	setOrcaAgyEnv(t, home, orcaRoot)

	geminiRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	geminiTranscript := writeAgyTranscript(t, geminiRoot, "gemini-session")

	agyBase := filepath.Join(orcaRoot, "agy-sessions")
	validHash := filepath.Join(agyBase, "hash-valid")
	orcaTranscript := writeAgyTranscript(t, validHash, "orca-session")
	if err := os.MkdirAll(filepath.Join(agyBase, "hash-no-brain", "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyBase, "not-a-dir"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	roots := AntigravityRoots()
	for _, want := range []string{geminiRoot, validHash} {
		if !slices.Contains(roots, want) {
			t.Errorf("AntigravityRoots() missing %q: %v", want, roots)
		}
	}
	for _, unwanted := range []string{filepath.Join(agyBase, "hash-no-brain"), filepath.Join(agyBase, "not-a-dir")} {
		if slices.Contains(roots, unwanted) {
			t.Errorf("AntigravityRoots() included invalid %q: %v", unwanted, roots)
		}
	}
	if !slices.IsSorted(roots) {
		t.Errorf("AntigravityRoots() not sorted: %v", roots)
	}

	files := AntigravityTranscripts()
	for _, want := range []string{geminiTranscript, orcaTranscript} {
		if !slices.Contains(files, want) {
			t.Errorf("AntigravityTranscripts() missing %q: %v", want, files)
		}
	}
}

func TestAntigravityRootsStrictOverride(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	orcaRoot := filepath.Join(tmp, "orca")
	setOrcaAgyEnv(t, home, orcaRoot)
	writeAgyTranscript(t, filepath.Join(home, ".gemini", "antigravity-cli"), "gemini-session")
	writeAgyTranscript(t, filepath.Join(orcaRoot, "agy-sessions", "hash"), "orca-session")

	override := filepath.Join(tmp, "override")
	p := writeAgyTranscript(t, override, "override-session")
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", override)
	roots := AntigravityRoots()
	if len(roots) != 1 || roots[0] != override {
		t.Fatalf("AntigravityRoots() with override = %v, want [%s]", roots, override)
	}
	files := AntigravityTranscripts()
	if len(files) != 1 || files[0] != p {
		t.Fatalf("AntigravityTranscripts() with override = %v, want [%s]", files, p)
	}
}

func TestAntigravityRootsNoDuplicates(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	orcaRoot := filepath.Join(tmp, "orca")
	setOrcaAgyEnv(t, home, orcaRoot)
	writeAgyTranscript(t, filepath.Join(home, ".gemini", "antigravity-cli"), "gemini-session")
	for _, hash := range []string{"hash-b", "hash-a"} {
		writeAgyTranscript(t, filepath.Join(orcaRoot, "agy-sessions", hash), "orca-"+hash)
	}
	roots := AntigravityRoots()
	seen := map[string]bool{}
	for _, root := range roots {
		if seen[root] {
			t.Fatalf("duplicate root %q in %v", root, roots)
		}
		seen[root] = true
	}
	if len(roots) != 3 {
		t.Fatalf("roots = %v, want 3", roots)
	}
}

func TestAntigravityOrcaAgySidecarAndSkipDirs(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "agy-sessions", "hash")
	setOrcaAgyEnv(t, filepath.Join(tmp, "home"), filepath.Join(tmp, "orca"))
	write := func(rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sidecars := []string{
		write("settings.json"),
		write("mcp_oauth_tokens.json"),
		write("conversation_summaries.db"),
		write("cache/onboarding.json"),
		write("mcp/server.json"),
		write("media_cas/item.json"),
		write("plugin_cli_shims/tool.json"),
	}
	for _, p := range sidecars {
		if !IsAntigravitySidecar(root, p) {
			t.Errorf("IsAntigravitySidecar(%q) = false, want true", p)
		}
	}
	transcript := write("brain/s1/.system_generated/logs/transcript.jsonl")
	if IsAntigravitySidecar(root, transcript) {
		t.Errorf("transcript %q claimed as sidecar", transcript)
	}
	for _, rel := range []string{"cache", "mcp", "media_cas", "plugin_cli_shims", "brain/s1/scratch"} {
		if !AntigravitySkipUnplacedDir(root, filepath.Join(root, filepath.FromSlash(rel))) {
			t.Errorf("AntigravitySkipUnplacedDir(%q) = false, want true", rel)
		}
	}
}

func TestAntigravityOrcaMetadataScopedToOwnRoot(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	orcaRoot := filepath.Join(tmp, "orca")
	setOrcaAgyEnv(t, home, orcaRoot)
	const id = "scoped-session"
	ownRoot := filepath.Join(orcaRoot, "agy-sessions", "hash-b")
	decoyRoot := filepath.Join(orcaRoot, "agy-sessions", "hash-a")
	transcript := writeAgyTranscript(t, ownRoot, id)
	if err := os.WriteFile(transcript, []byte(
		`{"source":"USER_EXPLICIT","type":"USER_REQUEST","created_at":"2026-07-20T10:00:00Z","content":"<USER_REQUEST>\nhello\n</USER_REQUEST>"}`+"\n"+
			`{"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-07-20T10:00:05Z","content":"hi"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMeta := func(root, workspace string) {
		t.Helper()
		cache := filepath.Join(root, "cache")
		if err := os.MkdirAll(cache, 0o755); err != nil {
			t.Fatal(err)
		}
		doc := `{"conversations":{"` + id + `":{"summary":{"WorkspaceURIs":["` + workspace + `"]}}}}`
		if err := os.WriteFile(filepath.Join(cache, "conversation_metadata.json"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeMeta(decoyRoot, "file:///work/team/decoy-a")
	writeMeta(ownRoot, "file:///work/team/own-b")

	ss, err := ParseAntigravityFile(transcript)
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseAntigravityFile = %v, %#v", err, ss)
	}
	if ss[0].Project != "team/own-b" {
		t.Fatalf("project = %q, want own hash-b metadata", ss[0].Project)
	}

	if SQLite3Available() {
		antigravitySummariesDB(t, decoyRoot, antigravitySummariesSchema+`insert into conversation_summaries(conversation_id,title) values('`+id+`','Decoy Title');`)
		antigravitySummariesDB(t, ownRoot, antigravitySummariesSchema+`insert into conversation_summaries(conversation_id,title) values('`+id+`','Own Orca Title');`)

		ss, err = ParseAntigravityFile(transcript)
		if err != nil || len(ss) != 1 {
			t.Fatalf("ParseAntigravityFile title = %v, %#v", err, ss)
		}
		if ss[0].Title != "Own Orca Title" {
			t.Fatalf("title = %q, want own hash-b title", ss[0].Title)
		}
		if rmErr := os.Remove(filepath.Join(ownRoot, "conversation_summaries.db")); rmErr != nil {
			t.Fatal(rmErr)
		}
		ss, err = ParseAntigravityFile(transcript)
		if err != nil || len(ss) != 1 {
			t.Fatalf("ParseAntigravityFile without own title = %v, %#v", err, ss)
		}
		if ss[0].Title != "" {
			t.Fatalf("title = %q, want empty rather than decoy title from hash-a", ss[0].Title)
		}
	}
	if rmErr := os.Remove(filepath.Join(ownRoot, "cache", "conversation_metadata.json")); rmErr != nil {
		t.Fatal(rmErr)
	}
	geminiRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	writeMeta(geminiRoot, "file:///work/team/gemini-fallback")
	ss, err = ParseAntigravityFile(transcript)
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseAntigravityFile fallback = %v, %#v", err, ss)
	}
	if ss[0].Project != "team/gemini-fallback" {
		t.Fatalf("fallback project = %q, want team/gemini-fallback", ss[0].Project)
	}
}
