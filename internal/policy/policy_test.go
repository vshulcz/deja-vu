package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultsAllowEverything(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "missing.json"))
	p := Load()
	for _, act := range []string{ActivationSearch, ActivationMCP, ActivationAuto} {
		for _, proj := range []string{"deja-vu", "imported:mini/deja-vu"} {
			if !p.Allows(act, proj) {
				t.Fatalf("default policy must allow %s/%s", act, proj)
			}
		}
		if got := p.Describe(act); got != "local+imported" {
			t.Fatalf("Describe(%s) = %q", act, got)
		}
	}
}

func TestOriginClassification(t *testing.T) {
	cases := map[string]string{
		"deja-vu":                "local",
		"imported:mini/deja-vu":  "imported:mini",
		"imported:mini":          "imported",
		"imported:work/api/auth": "imported:work",
	}
	for proj, want := range cases {
		if got := Origin(proj); got != want {
			t.Fatalf("Origin(%q) = %q, want %q", proj, got, want)
		}
	}
}

func TestFileDeniesImportedOnAuto(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	if err := os.WriteFile(path, []byte(`{"activations":{"auto":{"imported":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Load()
	if p.Allows(ActivationAuto, "imported:mini/deja-vu") {
		t.Fatal("auto must deny imported")
	}
	if !p.Allows(ActivationAuto, "deja-vu") || !p.Allows(ActivationMCP, "imported:mini/deja-vu") {
		t.Fatal("local auto and imported mcp must stay allowed")
	}
	if got := p.Describe(ActivationAuto); got != "local-only" {
		t.Fatalf("Describe(auto) = %q, want local-only", got)
	}
}

func TestPeerSpecificRuleWins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	if err := os.WriteFile(path, []byte(`{"activations":{"mcp":{"imported":true,"imported:untrusted":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Load()
	if p.Allows(ActivationMCP, "imported:untrusted/box") {
		t.Fatal("peer rule must deny untrusted")
	}
	if !p.Allows(ActivationMCP, "imported:mini/deja-vu") {
		t.Fatal("other peers stay allowed")
	}
	if got := p.Describe(ActivationMCP); got != "deny imported:untrusted" {
		t.Fatalf("Describe = %q", got)
	}
}

func TestEnvAliasStillWorks(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("DEJA_AUTORECALL_LOCAL_ONLY", "1")
	p := Load()
	if p.Allows(ActivationAuto, "imported:mini/deja-vu") {
		t.Fatal("env alias must deny imported on auto")
	}
	if !p.Allows(ActivationAuto, "deja-vu") || !p.Allows(ActivationSearch, "imported:mini/deja-vu") {
		t.Fatal("alias must only touch the auto path")
	}
	if got := p.Describe(ActivationAuto); got != "local-only" {
		t.Fatalf("Describe = %q", got)
	}
}

func TestMalformedFileFallsBackToDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	if err := os.WriteFile(path, []byte(`{broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Load().Allows(ActivationAuto, "imported:mini/x") {
		t.Fatal("malformed policy must not lock recall out")
	}
}

func TestFilterDropsBlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	if err := os.WriteFile(path, []byte(`{"activations":{"search":{"imported":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	items := []string{"deja-vu", "imported:mini/deja-vu", "other"}
	got := Filter(Load(), ActivationSearch, items, func(s string) string { return s })
	if len(got) != 2 || got[0] != "deja-vu" || got[1] != "other" {
		t.Fatalf("Filter = %v", got)
	}
}

// Load falls back to the permissive default on any error, so a malformed file
// changed nothing and said nothing (#661). Diagnose is what doctor reads.
func TestDiagnose(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)

	if exists, unknown, err := Diagnose(); exists || err != nil || unknown != nil {
		t.Fatalf("no file: exists=%v err=%v unknown=%v", exists, err, unknown)
	}
	if err := os.WriteFile(path, []byte("{ oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if exists, _, err := Diagnose(); !exists || err == nil {
		t.Fatalf("malformed: exists=%v err=%v", exists, err)
	}
	// Rules that name something deja never consults are silently doing nothing,
	// which reads exactly like a rule that works.
	body := `{"activations":{"auto":{"nosuchorigin":false},"nosuch":{"local":false},"mcp":{"imported:peer1":false,"local":true}}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, unknown, err := Diagnose()
	if !exists || err != nil {
		t.Fatalf("valid: exists=%v err=%v", exists, err)
	}
	want := []string{"activation nosuch", "auto.nosuchorigin"}
	if strings.Join(unknown, "|") != strings.Join(want, "|") {
		t.Errorf("unknown = %v, want %v", unknown, want)
	}
}

// A path that exists but cannot be read as a file — the config directory left
// where the file should be — is neither "no policy" nor "malformed policy".
func TestDiagnoseUnreadablePath(t *testing.T) {
	dir := t.TempDir()
	asDir := filepath.Join(dir, "policy.json")
	if err := os.MkdirAll(asDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", asDir)
	exists, _, err := Diagnose()
	if !exists || err == nil {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
}

// A key deja never consults restricts nothing, and naming it in the summary put
// two claims on one screen: "deny tmp/other" here and "this rule does nothing"
// from Diagnose three lines down (#941).
func TestDescribeSkipsKeysDejaNeverConsults(t *testing.T) {
	p := Policy{Activations: map[string]map[string]bool{
		ActivationSearch: {"local": true, "tmp/other": false},
	}}
	if got := p.Describe(ActivationSearch); got != "local+imported" {
		t.Errorf("Describe with a project-shaped key = %q, want the unrestricted summary", got)
	}
	// Real rules still show, including a single machine.
	p.Activations[ActivationSearch]["imported:laptop"] = false
	if got := p.Describe(ActivationSearch); got != "deny imported:laptop" {
		t.Errorf("Describe dropped a rule it does consult: %q", got)
	}
	p.Activations[ActivationSearch]["imported"] = false
	if got := p.Describe(ActivationSearch); got != "local-only" {
		t.Errorf("Describe stopped naming local-only: %q", got)
	}
}

func TestRepoOriginPolicyAndDiagnose(t *testing.T) {
	if got := Origin("repo"); got != "repo" {
		t.Fatalf("Origin(repo) = %q, want repo", got)
	}
	if got := Origin("repo:api"); got != "repo:api" {
		t.Fatalf("Origin(repo:api) = %q, want repo:api", got)
	}
	p := Policy{Activations: map[string]map[string]bool{
		ActivationAuto: {"repo": false, "local": true},
	}}
	if p.Allows(ActivationAuto, "repo:api") {
		t.Fatal("expected repo:api to be denied when repo=false on auto")
	}
	if !p.Allows(ActivationAuto, "api") {
		t.Fatal("expected local api to remain allowed")
	}
	if got := p.Describe(ActivationAuto); got != "deny repo" {
		t.Fatalf("Describe = %q, want deny repo", got)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	if err := os.WriteFile(path, []byte(`{"activations":{"auto":{"repo":false,"local":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if exists, unknown, err := Diagnose(); !exists || err != nil || len(unknown) != 0 {
		t.Fatalf("Diagnose on repo origin: exists=%v unknown=%v err=%v", exists, unknown, err)
	}
}

func TestSourceHintsOptOutAndDiagnose(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	t.Setenv(NoSourceHintsEnv, "")

	if SourceHintsOff() {
		t.Fatal("default policy must leave source hints enabled")
	}
	if err := os.WriteFile(path, []byte(`{"source_hints":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !SourceHintsOff() {
		t.Fatal(`expected "source_hints": false to disable source hints`)
	}
	if exists, unknown, err := Diagnose(); !exists || err != nil || len(unknown) != 0 {
		t.Fatalf("Diagnose with source_hints: exists=%v unknown=%v err=%v", exists, unknown, err)
	}

	// Env override re-enables for one invocation.
	t.Setenv(NoSourceHintsEnv, "0")
	if SourceHintsOff() {
		t.Fatal("DEJA_NO_SOURCE_HINTS=0 must override policy source_hints=false")
	}

	// True in policy file, disabled via env.
	if err := os.WriteFile(path, []byte(`{"source_hints":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if SourceHintsOff() {
		t.Fatal(`expected "source_hints": true to keep source hints enabled`)
	}
	t.Setenv(NoSourceHintsEnv, "1")
	if !SourceHintsOff() {
		t.Fatal("DEJA_NO_SOURCE_HINTS=1 must disable source hints")
	}
}

func TestPolicy_UTF8BOM(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	path := filepath.Join(dir, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	t.Setenv("DEJA_AUTORECALL_LOCAL_ONLY", "")

	bom := "\xef\xbb\xbf"
	body := bom + `{"activations":{"auto":{"imported":false}},"ignore":["*/secrets/*"],"source_hints":false}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	p := Load()
	if p.Allows(ActivationAuto, "imported:mini/deja-vu") {
		t.Fatal("Load must enforce deny rules from a UTF-8 BOM policy.json")
	}
	if len(p.Ignore) != 1 || p.Ignore[0] != "*/secrets/*" {
		t.Fatalf("Ignore = %v, want [*/secrets/*]", p.Ignore)
	}
	if !SourceHintsOff() {
		t.Fatal("SourceHintsOff must honor source_hints=false in a UTF-8 BOM policy.json")
	}

	exists, unknown, err := Diagnose()
	if !exists || err != nil || len(unknown) != 0 {
		t.Fatalf("Diagnose(valid BOM) = (exists=%v, unknown=%v, err=%v), want (true, [], nil)", exists, unknown, err)
	}

	// Unknown top-level key still surfaces when preceded by a UTF-8 BOM.
	if err := os.WriteFile(path, []byte(bom+`{"bogus":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, unknown, err = Diagnose()
	if !exists || err != nil || len(unknown) != 1 || unknown[0] != "bogus" {
		t.Fatalf("Diagnose(unknown key with BOM) = (exists=%v, unknown=%v, err=%v), want (true, [bogus], nil)", exists, unknown, err)
	}
}
