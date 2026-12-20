package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Claw Code work-order asked for what a transcript from a Windows machine
// and a sloppy CLAW_CONFIG_HOME look like on this one: env paths that arrive
// with a tilde and a trailing space, extensions written in any case, message
// rows that carry their own clock, and bash results that only have stderr.

func TestClawCodeConfigDirNormalizesTheEnvPath(t *testing.T) {
	t.Setenv("CLAW_CONFIG_HOME", " ~/claw ")
	if got := ClawCodeConfigDir(); got != filepath.Join(Home(), "claw") {
		t.Fatalf("ClawCodeConfigDir() = %q, want %q", got, filepath.Join(Home(), "claw"))
	}
	t.Setenv("DEJA_CLAWCODE_ROOT", "~/store ")
	if got := ClawCodeRoot(); got != filepath.Join(Home(), "store") {
		t.Fatalf("ClawCodeRoot() = %q, want %q", got, filepath.Join(Home(), "store"))
	}
}

func TestClawCodeSessionFileDetectionIsCaseInsensitive(t *testing.T) {
	for _, p := range []string{"/r/s.JSONL", "/r/s.Json", "/r/s.jsonl", "/r/s.JSON"} {
		if !isClawCodeSessionFile(p) {
			t.Fatalf("isClawCodeSessionFile(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"/r/s.Meta.JSON", "/r/s.DELETED.json", "/r/s.txt", "/r/jsonl"} {
		if isClawCodeSessionFile(p) {
			t.Fatalf("isClawCodeSessionFile(%q) = true, want false", p)
		}
	}
}

func TestClawCodeRoutesUppercaseExtensions(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"workspace_root":"/repo/legacy","created_at_ms":1000,
		"messages":[{"role":"user","content":[{"type":"text","text":"uppercase legacy"}]}]}`
	p := filepath.Join(dir, "LEGACY.JSON")
	if err := os.WriteFile(p, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseClawCodeFile(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("uppercase .JSON parsed to %d sessions: %v", len(ss), err)
	}
	if ss[0].ID != "LEGACY" {
		t.Fatalf("session id = %q, want the extension stripped either way", ss[0].ID)
	}
	if got := ClawCodeSessionDir(p); got != "/repo/legacy" {
		t.Fatalf("ClawCodeSessionDir(%q) = %q, want /repo/legacy", p, got)
	}

	jsonl := `{"type":"session_meta","session_id":"jsonl-up","workspace_root":"/repo/jsonl"}
		{"type":"message","message":{"role":"user","content":[{"type":"text","text":"uppercase jsonl"}]}}`
	p = filepath.Join(dir, "JSONL-UP.JSONL")
	if writeErr := os.WriteFile(p, []byte(jsonl), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	ss, err = ParseClawCodeFile(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("uppercase .JSONL parsed to %d sessions: %v", len(ss), err)
	}
	if ss[0].ID != "jsonl-up" || len(ss[0].Messages) != 1 {
		t.Fatalf("uppercase .JSONL turn did not come through: %#v", ss[0])
	}
}

func TestClawCodeWorkspaceKeepsWindowsPaths(t *testing.T) {
	for _, ws := range []string{`C:\Users\alex\repo`, `\\server\share\proj`, "C:/Users/alex/repo"} {
		if got := cleanClawCodeWorkspace(ws); got != filepath.Clean(ws) {
			t.Fatalf("cleanClawCodeWorkspace(%q) = %q, want %q", ws, got, filepath.Clean(ws))
		}
	}
	for ws, want := range map[string]string{
		"/home/u/repo":     "/home/u/repo",
		"  /home/u/repo  ": "/home/u/repo",
		"relative/path":    "",
		"a:b":              "",
	} {
		if got := cleanClawCodeWorkspace(ws); got != want {
			t.Fatalf("cleanClawCodeWorkspace(%q) = %q, want %q", ws, got, want)
		}
	}
}

func TestClawCodeMessageRowsCarryTheirOwnClock(t *testing.T) {
	dir := t.TempDir()
	body := `{"type":"session_meta","session_id":"clock","workspace_root":"/repo","created_at_ms":1000,"updated_at_ms":1000}
{"type":"message","message":{"role":"user","content":[{"type":"text","text":"stamped"}]},"timestamp_ms":2000}
{"type":"message","message":{"role":"user","content":[{"type":"text","text":"inherited"}]}}
{"type":"prompt_history","timestamp_ms":3000}
{"type":"message","message":{"role":"user","content":[{"type":"text","text":"after-prompt"}]}}
{"type":"message","message":{"role":"user","content":[{"type":"text","text":"rfc"}]},"timestamp":"2026-01-02T03:04:05Z"}
`
	p := filepath.Join(dir, "clock.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseClawCodeFile(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("clock transcript parsed to %d sessions: %v", len(ss), err)
	}
	want := []time.Time{
		time.Unix(2000, 0).UTC(),
		time.Unix(1000, 0).UTC(),
		time.Unix(3000, 0).UTC(),
		time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if len(ss[0].Messages) != len(want) {
		t.Fatalf("got %d messages, want %d", len(ss[0].Messages), len(want))
	}
	for i, m := range ss[0].Messages {
		if !m.Time.Equal(want[i]) {
			t.Fatalf("message %d time = %v, want %v", i, m.Time, want[i])
		}
	}
}

func TestClawCodeResumeClockBeforeOffset(t *testing.T) {
	dir := t.TempDir()
	lines := []string{
		`{"type":"session_meta","session_id":"resume","workspace_root":"/repo","created_at_ms":1000}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"stamped"}]},"timestamp_ms":2000}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"tail"}]}}`,
	}
	p := filepath.Join(dir, "resume.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tail := int64(strings.LastIndex(strings.Join(lines, "\n"), `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"tail"`))
	ss, err := ParseClawCodeFileFromOffset(p, tail)
	if err != nil || len(ss) != 1 {
		t.Fatalf("tail parsed to %d sessions: %v", len(ss), err)
	}
	if len(ss[0].Messages) != 1 || !ss[0].Messages[0].Time.Equal(time.Unix(2000, 0).UTC()) {
		t.Fatalf("the resumed turn did not inherit the stamped row's clock: %#v", ss[0].Messages)
	}
}

func TestClawCodeToolOutputKeepsStderrWithoutStdout(t *testing.T) {
	for _, tc := range []struct {
		output string
		want   string
	}{
		{`{"stderr":"boom\n"}`, "boom"},
		{`{"returnCodeInterpretation":"Command failed with exit code 1"}`, "Command failed with exit code 1"},
		{`{"stdout":"out\n","stderr":"err\n"}`, "out\nerr"},
		{`{"stdout":"","stderr":""}`, ""},
		{`{"stdout":"only\n"}`, "only"},
	} {
		if got := clawCodeToolOutputText(map[string]any{"output": tc.output}); got != tc.want {
			t.Fatalf("clawCodeToolOutputText(%s) = %q, want %q", tc.output, got, tc.want)
		}
	}
}

// The work-order asked for BOM stripping too, and the shared JSONL and legacy
// readers already do it; these pin the behavior so it stays stripped.
func TestClawCodeReadsBOMTranscripts(t *testing.T) {
	dir := t.TempDir()
	legacy := "\xef\xbb\xbf" + `{"session_id":"bom-legacy","created_at_ms":1000,
		"messages":[{"role":"user","content":[{"type":"text","text":"byte order mark"}]}]}`
	p := filepath.Join(dir, "bom-legacy.json")
	if err := os.WriteFile(p, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseClawCodeFile(p)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 {
		t.Fatalf("BOM legacy transcript parsed to %#v: %v", ss, err)
	}

	jsonl := "\xef\xbb\xbf" + `{"type":"session_meta","session_id":"bom-jsonl"}
` + `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"byte order mark"}]}}
`
	p = filepath.Join(dir, "bom-jsonl.jsonl")
	if writeErr := os.WriteFile(p, []byte(jsonl), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	ss, err = ParseClawCodeFile(p)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 {
		t.Fatalf("BOM JSONL transcript parsed to %#v: %v", ss, err)
	}
}

func FuzzParseClawCode(f *testing.F) {
	seeds := []string{
		`{"type":"session_meta","session_id":"fuzz","workspace_root":"/repo","created_at_ms":1}` + "\n" +
			`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"timestamp_ms":2}`,
		`{"session_id":"legacy","messages":[{"role":"user","content":"hello"}]}`,
		"\xef\xbb\xbf" + `{"type":"session_meta"}`,
		`{"type":"message","message":{"role":"assistant","content":[{"type":"tool_use","input":"{bad json"}]}}`,
		`{"type":"message","message":{"role":"tool","content":[{"type":"tool_result","output":"{\"stderr\":\"e\"}"}]}}`,
		"not json at all\n",
		`{"type":"message","mess`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		for _, ext := range []string{".jsonl", ".json"} {
			p := filepath.Join(dir, "s"+ext)
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
			ss, _ := ParseClawCodeFileFromOffset(p, 0)
			for _, s := range ss {
				if s.Harness != "clawcode" {
					t.Fatalf("harness = %q, want clawcode", s.Harness)
				}
			}
			// A resumed read from an arbitrary offset must not trip either.
			_, _ = ParseClawCodeFileFromOffset(p, int64(len(data)/2))
		}
	})
}
