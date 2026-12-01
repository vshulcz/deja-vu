package app

import (
	"bytes"
	"testing"
	"time"
)

func TestFormatFixWhen(t *testing.T) {
	if got := FormatFixWhen(time.Time{}, false); got != "" {
		t.Errorf("zero time cli = %q, want empty", got)
	}
	if got := FormatFixWhen(time.Time{}, true); got != "" {
		t.Errorf("zero time mcp = %q, want empty", got)
	}
	when := time.Date(2026, time.May, 3, 14, 0, 0, 0, time.Local)
	if got := FormatFixWhen(when, false); got != " · 2026-05-03" {
		t.Errorf("cli when = %q, want %q", got, " · 2026-05-03")
	}
	if got := FormatFixWhen(when, true); got != " (2026-05-03)" {
		t.Errorf("mcp when = %q, want %q", got, " (2026-05-03)")
	}
}

func TestWriteEditContextLine(t *testing.T) {
	cases := []struct {
		name string
		sym  string
		why  string
		want string
	}{
		{name: "both", sym: "drainPool", why: "avoid closed channel", want: "    in drainPool: avoid closed channel\n"},
		{name: "sym only", sym: "drainPool", why: "   ", want: "    in drainPool\n"},
		{name: "why only", sym: "", why: "avoid closed channel", want: "    why: avoid closed channel\n"},
		{name: "neither", sym: "  ", why: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			WriteEditContextLine(&buf, tc.sym, tc.why)
			if buf.String() != tc.want {
				t.Errorf("got %q, want %q", buf.String(), tc.want)
			}
		})
	}
}

func TestWriteFixEntries(t *testing.T) {
	when := time.Date(2026, time.May, 4, 9, 0, 0, 0, time.Local)
	entries := []FixEntry{
		{
			Error:     "--- FAIL: TestPool",
			When:      when,
			Edit:      "internal/pool.go",
			Symbol:    "closePool",
			Why:       "drain first",
			DiffLines: []string{"- close(c)", "+ c.drain()"},
			Candidate: true,
		},
		{
			Error:     "pq: deadlock detected",
			Command:   "go test -p 1 ./...",
			Failed:    "go test ./...",
			Candidate: false,
		},
		{
			Error:     "undefined: foo",
			Command:   "go mod tidy",
			Candidate: true,
		},
	}

	var cli bytes.Buffer
	WriteFixEntries(&cli, entries, false)
	wantCLI := "" +
		"--- FAIL: TestPool · 2026-05-04\n" +
		"  changed next, unconfirmed: internal/pool.go\n" +
		"    in closePool: drain first\n" +
		"    - close(c)\n" +
		"    + c.drain()\n" +
		"pq: deadlock detected\n" +
		"  ran next: go test -p 1 ./...\n" +
		"  after this failed: go test ./...\n" +
		"undefined: foo\n" +
		"  ran next, unconfirmed: go mod tidy\n"
	if cli.String() != wantCLI {
		t.Errorf("cli mismatch:\ngot:\n%s\nwant:\n%s", cli.String(), wantCLI)
	}

	var mcp bytes.Buffer
	WriteFixEntries(&mcp, entries[:1], true)
	wantMCP := "" +
		"--- FAIL: TestPool (2026-05-04)\n" +
		"  changed next, unconfirmed: internal/pool.go\n" +
		"    in closePool: drain first\n" +
		"    - close(c)\n" +
		"    + c.drain()\n"
	if mcp.String() != wantMCP {
		t.Errorf("mcp mismatch:\ngot:\n%s\nwant:\n%s", mcp.String(), wantMCP)
	}

	var confirmed bytes.Buffer
	WriteFixEntries(&confirmed, []FixEntry{{Error: "err", Edit: "a.go"}}, false)
	wantConfirmed := "err\n  changed next: a.go\n"
	if confirmed.String() != wantConfirmed {
		t.Errorf("confirmed edit mismatch:\ngot %q, want %q", confirmed.String(), wantConfirmed)
	}
}

func TestLooksLikePastedErrorLine(t *testing.T) {
	if !LooksLikePastedErrorLine("--- FAIL: TestX (0.01s)") {
		t.Error("expected --- FAIL prefix to look like pasted line")
	}
	if !LooksLikePastedErrorLine("-flag with spaces") {
		t.Error("expected whitespace-containing arg to look like pasted line")
	}
	if !LooksLikePastedErrorLine("tab\tseparated") {
		t.Error("expected tab-containing arg to look like pasted line")
	}
	if LooksLikePastedErrorLine("--json") {
		t.Error("--json must not look like a pasted line")
	}
}
