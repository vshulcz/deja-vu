package sources

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var senpiBOM = []byte{0xEF, 0xBB, 0xBF}

func writeSenpiTestFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSenpiAndKimchiEnvRootNormalization(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	t.Setenv("SENPI_CODING_AGENT_DIR", "  ~/custom-senpi/agent/..//agent/  ")
	wantSenpiCfg := filepath.Join(home, "custom-senpi", "agent")
	if got := SenpiConfigDir(); got != wantSenpiCfg {
		t.Fatalf("SenpiConfigDir() = %q; want %q", got, wantSenpiCfg)
	}

	// Unset DEJA_SENPI_ROOT inherits normalized SenpiConfigDir.
	t.Setenv("DEJA_SENPI_ROOT", "")
	wantDefaultSenpiRoot := filepath.Join(wantSenpiCfg, "sessions")
	if got := SenpiRoot(); got != wantDefaultSenpiRoot {
		t.Fatalf("SenpiRoot() default = %q; want %q", got, wantDefaultSenpiRoot)
	}

	t.Setenv("DEJA_SENPI_ROOT", "  ~/senpi-sessions//sub/..  ")
	wantSenpiRoot := filepath.Join(home, "senpi-sessions")
	if got := SenpiRoot(); got != wantSenpiRoot {
		t.Fatalf("SenpiRoot() = %q; want %q", got, wantSenpiRoot)
	}

	t.Setenv("DEJA_KIMCHI_ROOT", "  ~/kimchi-sessions//sub/..  ")
	wantKimchiRoot := filepath.Join(home, "kimchi-sessions")
	if got := KimchiRoot(); got != wantKimchiRoot {
		t.Fatalf("KimchiRoot() = %q; want %q", got, wantKimchiRoot)
	}
}

func TestSenpiSessionFilesCaseInsensitiveExt(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_SENPI_ROOT", root)

	lower := filepath.Join(root, "proj-a", "s1.jsonl")
	upper := filepath.Join(root, "proj-b", "s2.JSONL")
	mixed := filepath.Join(root, "proj-c", "s3.JsonL")
	ignored := filepath.Join(root, "proj-c", "notes.txt")

	for _, p := range []string{lower, upper, mixed, ignored} {
		writeSenpiTestFile(t, p, []byte(`{"type":"session"}`+"\n"))
	}

	got := SenpiSessionFiles()
	slices.Sort(got)
	want := []string{lower, upper, mixed}
	slices.Sort(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SenpiSessionFiles() = %v; want %v", got, want)
	}
}

func TestKimchiUnderRootBoundaryAndCaseInsensitiveExt(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "kimchi")
	sibling := filepath.Join(base, "kimchi-other")
	t.Setenv("DEJA_KIMCHI_ROOT", root)
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "")

	inLower := filepath.Join(root, "proj", "a.jsonl")
	inUpper := filepath.Join(root, "proj", "b.JSONL")
	inWrongExt := filepath.Join(root, "proj", "c.json")
	inSubagent := filepath.Join(root, "proj", "sub.jsonl")
	inSibling := filepath.Join(sibling, "d.jsonl")
	viaTraversal := filepath.Join(root, "..", "kimchi-other", "e.jsonl")

	for _, p := range []string{inLower, inUpper, inWrongExt, inSibling, viaTraversal} {
		writeSenpiTestFile(t, p, []byte(`{"type":"session"}`+"\n"))
	}
	writeSenpiTestFile(t, inSubagent, []byte(
		`{"type":"session","parentSession":"parent-1"}`+"\n"+
			`{"type":"custom","customType":"kimchi:subagent-session"}`+"\n",
	))

	cases := []struct {
		name string
		path string
		want bool
	}{
		{"lowercase inside root", inLower, true},
		{"uppercase inside root", inUpper, true},
		{"non-jsonl inside root", inWrongExt, false},
		{"subagent excluded by default", inSubagent, false},
		{"sibling prefix dir rejected", inSibling, false},
		{"dotdot traversal to sibling rejected", viaTraversal, false},
		{"root dir itself rejected", root, false},
		{"empty path rejected", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := KimchiUnderRoot(tc.path); got != tc.want {
				t.Fatalf("KimchiUnderRoot(%q) = %v; want %v", tc.path, got, tc.want)
			}
		})
	}

	gotFiles := KimchiSessionFiles()
	slices.Sort(gotFiles)
	wantFiles := []string{inLower, inUpper}
	slices.Sort(wantFiles)
	if !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatalf("KimchiSessionFiles() = %v; want %v", gotFiles, wantFiles)
	}
}

func TestKimchiSubagentFileDetectionAndBOM(t *testing.T) {
	dir := t.TempDir()

	subagent := filepath.Join(dir, "subagent.jsonl")
	writeSenpiTestFile(t, subagent, []byte(
		`{"type":"session","parentSession":"parent-123"}`+"\n"+
			`{"type":"custom","customType":"kimchi:subagent-session"}`+"\n",
	))

	bomSubagent := filepath.Join(dir, "bom-subagent.jsonl")
	bomBody := append(append([]byte{}, senpiBOM...), `{"type":"session","parentSession":"parent-456"}`+"\n"...)
	bomBody = append(bomBody, senpiBOM...)
	bomBody = append(bomBody, `{"type":"custom","customType":"kimchi:subagent-session"}`+"\n"...)
	writeSenpiTestFile(t, bomSubagent, bomBody)

	fork := filepath.Join(dir, "fork.jsonl")
	writeSenpiTestFile(t, fork, []byte(
		`{"type":"session","parentSession":"parent-123"}`+"\n"+
			`{"type":"message","role":"user","content":"continue from fork"}`+"\n",
	))

	proseSession := filepath.Join(dir, "prose.jsonl")
	writeSenpiTestFile(t, proseSession, []byte(
		`{"type":"session","cwd":"/tmp/work","note":"mentions \"parentSession\":\"fake\""}`+"\n"+
			`{"type":"custom","customType":"kimchi:subagent-session"}`+"\n",
	))

	emptyParent := filepath.Join(dir, "empty-parent.jsonl")
	writeSenpiTestFile(t, emptyParent, []byte(
		`{"type":"session","parentSession":"   "}`+"\n"+
			`{"type":"custom","customType":"kimchi:subagent-session"}`+"\n",
	))

	oversized := filepath.Join(dir, "oversized.jsonl")
	hugeHeader := `{"type":"session","parentSession":"p1","pad":"` + strings.Repeat("a", (1<<20)+64) + `"}` + "\n" +
		`{"type":"custom","customType":"kimchi:subagent-session"}` + "\n"
	writeSenpiTestFile(t, oversized, []byte(hugeHeader))

	cases := []struct {
		name string
		path string
		want bool
	}{
		{"valid subagent", subagent, true},
		{"BOM-prefixed subagent", bomSubagent, true},
		{"fork with parentSession but non-subagent line 2", fork, false},
		{"plain session with parentSession in prose", proseSession, false},
		{"empty parentSession field", emptyParent, false},
		{"oversized header exceeds limit", oversized, false},
		{"missing file", filepath.Join(dir, "missing.jsonl"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := KimchiSubagentFile(tc.path); got != tc.want {
				t.Fatalf("KimchiSubagentFile(%q) = %v; want %v", tc.path, got, tc.want)
			}
		})
	}
}
