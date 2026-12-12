package sources

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestFlatRoleExitStatusOnLastLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		code int
		ok   bool
	}{
		{"first line", "Exit code: 2\nmore output", 2, true},
		{"last line", "some output\nmore output\nExit code: 2", 2, true},
		{"last line with parenthetical", "output\nExit code: 7 (command failed)", 7, true},
		{"first line wins", "Exit code: 0\noutput\nExit code: 2", 0, true},
		{"no status", "just output\nnothing else", 0, false},
		{"empty", "", 0, false},
		{"negative not a status", "output\nExit code: -1", 0, false},
		{"not a whole line", "output\nExit code: 2 trailing words", 0, false},
		{"single line", "Exit code: 9", 9, true},
		{"last line no colon", "output\nExit code 3", 3, true},
		{"last line command exited", "output\nCommand exited with code 4", 4, true},
		{"last line command failed", "output\nCommand failed with exit code 5.", 5, true},
		{"first line command failed", "Command failed with exit code 6.\noutput", 6, true},
		{"first line command exited", "Command exited with code 7\noutput", 7, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, ok := parseExitStatusLine(tc.body)
			if code != tc.code || ok != tc.ok {
				t.Errorf("parseExitStatusLine(%q) = (%d, %v), want (%d, %v)", tc.body, code, ok, tc.code, tc.ok)
			}
		})
	}
}

func TestFlatRoleResultExitCodeToolUseError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result map[string]any
		code   int
		ok     bool
	}{
		{
			name:   "tool_use_error without is_error",
			result: map[string]any{"tool_use_id": "t1", "content": "<tool_use_error>File does not exist</tool_use_error>"},
			code:   1,
			ok:     true,
		},
		{
			name:   "tool_use_error with leading whitespace",
			result: map[string]any{"tool_use_id": "t1", "content": "\n  <tool_use_error>boom</tool_use_error>"},
			code:   1,
			ok:     true,
		},
		{
			name:   "tool_use_error in text field",
			result: map[string]any{"tool_use_id": "t1", "text": "<tool_use_error>boom</tool_use_error>"},
			code:   1,
			ok:     true,
		},
		{
			name:   "is_error still wins",
			result: map[string]any{"tool_use_id": "t1", "is_error": true, "content": "plain failure"},
			code:   1,
			ok:     true,
		},
		{
			name:   "trailing exit code",
			result: map[string]any{"tool_use_id": "t1", "content": "output\nExit code: 2"},
			code:   2,
			ok:     true,
		},
		{
			name:   "clean result with id",
			result: map[string]any{"tool_use_id": "t1", "content": "all good"},
			code:   0,
			ok:     true,
		},
		{
			name:   "no id and no status",
			result: map[string]any{"content": "all good"},
			code:   0,
			ok:     false,
		},
		{
			name:   "tool_use_error mid-body is not a prefix",
			result: map[string]any{"tool_use_id": "t1", "content": "log line\n<tool_use_error>late</tool_use_error>"},
			code:   0,
			ok:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, ok := flatRoleResultExitCode(tc.result)
			if code != tc.code || ok != tc.ok {
				t.Errorf("flatRoleResultExitCode(%#v) = (%d, %v), want (%d, %v)", tc.result, code, ok, tc.code, tc.ok)
			}
		})
	}
}

func TestAnyIntBounds(t *testing.T) {
	maxInt := int64(math.MaxInt)
	minInt := int64(math.MinInt)
	minIntFloatWant, minIntFloatOK := 0, minInt == math.MinInt64
	if minIntFloatOK {
		minIntFloatWant = int(minInt)
	}
	for _, tc := range []struct {
		name string
		in   any
		want int
		ok   bool
	}{
		{"int", int(3), 3, true},
		{"int64 fits", int64(42), 42, true},
		{"int64 max int", maxInt, int(maxInt), true},
		{"int64 min int", minInt, int(minInt), true},
		{"float integral", float64(12), 12, true},
		{"float negative", float64(-12), -12, true},
		{"float zero", float64(0), 0, true},
		{"float fractional", 1.5, 0, false},
		{"float nan", math.NaN(), 0, false},
		{"float +inf", math.Inf(1), 0, false},
		{"float -inf", math.Inf(-1), 0, false},
		{"float 2^63 overflows", float64(1 << 63), 0, false},
		{"float -2^63 boundary", float64(-1 << 63), minIntFloatWant, minIntFloatOK},
		{"float huge", 1e300, 0, false},
		{"float tiny", 1e-300, 0, false},
		{"json number", json.Number("17"), 17, true},
		{"json number negative", json.Number("-17"), -17, true},
		{"json number max int", json.Number(strconv.FormatInt(maxInt, 10)), int(maxInt), true},
		{"json number min int", json.Number(strconv.FormatInt(minInt, 10)), int(minInt), true},
		{"json number 2^63", json.Number("9223372036854775808"), 0, false},
		{"json number below int64", json.Number("-9223372036854775809"), 0, false},
		{"json number decimal", json.Number("1.5"), 0, false},
		{"json number exponent", json.Number("1e3"), 0, false},
		{"json number garbage", json.Number("abc"), 0, false},
		{"string", "12", 0, false},
		{"nil", nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := anyInt(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Errorf("anyInt(%#v) = (%d, %v), want (%d, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestFlatRoleJSONLCountsTrailingExitAndToolUseError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flat.jsonl")
	lines := strings.Join([]string{
		`{"role":"assistant","content":"running","timestamp":"2026-01-02T03:04:05Z"}`,
		`{"role":"tool","tool_call_id":"t1","content":"output\nExit code: 2","timestamp":"2026-01-02T03:04:06Z"}`,
		`{"role":"tool","tool_call_id":"t2","content":"<tool_use_error>File does not exist</tool_use_error>","timestamp":"2026-01-02T03:04:07Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := parseFlatRoleJSONL(path, 0, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("sessions = %d, want 1", len(ss))
	}
	if ss[0].ToolErrors != 2 {
		t.Errorf("ToolErrors = %d, want 2 (trailing exit 2 + tool_use_error)", ss[0].ToolErrors)
	}
}

func FuzzFlatRole(f *testing.F) {
	f.Add(`{"role":"tool","tool_call_id":"t1","content":"output\nExit code: 2"}` + "\n")
	f.Add(`{"role":"tool","tool_call_id":"t1","content":"<tool_use_error>boom</tool_use_error>"}` + "\n")
	f.Add(`{"role":"assistant","content":[{"type":"tool_result","tool_use_id":"t1","is_error":false,"content":"Exit code: 0"}]}` + "\n")
	f.Add(`{"role":"tool","tool_call_id":"t1","exit_code":9223372036854775807}` + "\n")
	f.Add(`{"role":"tool","tool_call_id":"t1","exit_code":1e400}` + "\n")
	f.Add(`{"role":"tool","tool_call_id":"t1","exit_code":-1e400}` + "\n")
	f.Add(`{"role":"tool","tool_call_id":"t1","exit_code":1.5}` + "\n")
	f.Add(`{"role":"tool","tool_call_id":"t1","content":"x\nExit code: 999999999999999999999"}` + "\n")
	f.Add("{\"role\":\"tool\",\"content\":\xff\xfe\n")
	f.Add("torn fragment without newline")
	f.Add("")

	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 64<<10 {
			return
		}

		for line := range strings.SplitSeq(raw, "\n") {
			_, _ = parseExitStatusLine(line)
		}

		var num json.Number
		if json.Unmarshal([]byte(raw), &num) == nil {
			got, ok := anyInt(num)
			i, err := num.Int64()
			inRange := err == nil && i >= math.MinInt && i <= math.MaxInt
			if ok && (!inRange || int(i) != got) {
				t.Fatalf("anyInt(%q) = %d, want the in-range value %d", num.String(), got, i)
			}
			if !ok && inRange {
				t.Fatalf("anyInt(%q) rejected the in-range value %d", num.String(), i)
			}
		}

		dir := t.TempDir()
		path := filepath.Join(dir, "fuzz.jsonl")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, _ := parseFlatRoleJSONL(path, 0, "proj")
		for i, s := range ss {
			assertValidSessionUTF8(t, "flatrole["+strconv.Itoa(i)+"]", s)
		}
		if off := int64(len(raw)); off > 0 {
			if _, err := parseFlatRoleJSONL(path, off, "proj"); err != nil {
				t.Fatalf("parse at end offset: %v", err)
			}
		}
	})
}
