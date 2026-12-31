package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDeepSeekLogDiscoveryIgnoresNameCase(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("DEJA_DEEPSEEK_ROOT", root)

	dir := filepath.Join(root, "--work-demo--", "session-one")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SESSION.JSONL", "session.v3.JsonL", "other.JSONL"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(deepSeekLog), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	newest := filepath.Join(dir, "SESSION.V4.JSONL.ZSTD")
	if err := os.WriteFile(newest, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := deepSeekLogs(root); !slices.Equal(got, []string{newest}) {
		t.Fatalf("discovered logs = %v, want only %s", got, newest)
	}

	for _, tt := range []struct {
		name string
		gen  int
		ok   bool
	}{
		{"session.jsonl", 0, true},
		{"SESSION.JSONL", 0, true},
		{"Session.Jsonl.Zstd", 0, true},
		{"session.V4.JSONL", 4, true},
		{"SESSION.V12.JSONL.ZSTD", 12, true},
		{"SESSION.V0.JSONL", 0, false},
		{"SESSION.V04.JSONL", 0, false},
		{"SESSION.JSONL.TMP", 0, false},
		{"MYSESSION.JSONL", 0, false},
		{"seſsion.jsonl", 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gen, ok := deepSeekLogGeneration(filepath.Join(dir, tt.name))
			if gen != tt.gen || ok != tt.ok {
				t.Errorf("generation = (%d, %v), want (%d, %v)", gen, ok, tt.gen, tt.ok)
			}
		})
	}

	raw := filepath.Join(dir, "SESSION.JSONL")
	got, err := readDeepSeekLog(raw)
	if err != nil || string(got) != deepSeekLog {
		t.Errorf("raw log = %q, %v", got, err)
	}
}

func TestDeepSeekReadsCompressedLogIgnoringExtensionCase(t *testing.T) {
	if !ZstdAvailable() {
		t.Skip("zstd CLI not installed")
	}
	for _, name := range []string{"session.jsonl.zstd", "SESSION.JSONL.ZSTD", "session.v4.jsonl.ZsTd"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			t.Setenv("USERPROFILE", root)
			path := writeDeepSeekSession(t, root, "compressed", deepSeekLog, true)
			renamed := filepath.Join(filepath.Dir(path), name)
			if renamed != path {
				if err := os.Rename(path, renamed); err != nil {
					t.Fatal(err)
				}
			}
			got, err := readDeepSeekLog(renamed)
			if err != nil || string(got) != deepSeekLog {
				t.Errorf("decoded log = %q, %v", got, err)
			}
		})
	}
}

func TestAnyZstdFramedIgnoresExtensionCase(t *testing.T) {
	for _, tt := range []struct {
		files []string
		want  bool
	}{
		{nil, false},
		{[]string{"session.jsonl"}, false},
		{[]string{"session.jsonl.zstd"}, true},
		{[]string{"session.jsonl.zst"}, true},
		{[]string{"SESSION.JSONL.ZSTD"}, true},
		{[]string{"session.jsonl", "archive.ZsT"}, true},
		{[]string{"archive.ZSTD.tmp"}, false},
	} {
		if got := anyZstdFramed(tt.files); got != tt.want {
			t.Errorf("anyZstdFramed(%v) = %v, want %v", tt.files, got, tt.want)
		}
	}
}
