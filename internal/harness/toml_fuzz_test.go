package harness_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

// TestTOMLDottedKeyEdgeCases is a regression suite for the fixed parser bugs.
func TestTOMLDottedKeyEdgeCases(t *testing.T) {
	t.Run("invalid headers must not be treated as valid blocks", func(t *testing.T) {
		cases := []struct {
			name   string
			header string
		}{
			{"consecutive dots", "[a..b]"},
			{"leading dot", "[.a]"},
			{"trailing dot", "[a.]"},
			{"double leading dots", "[..a]"},
			{"unknown escape in quoted key", `["bad\qesc"]`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "config.toml")
				raw := tc.header + "\ncommand = \"/deja\"\nargs = [\"mcp\"]\n"
				if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
					t.Fatal(err)
				}
				spec := &harness.TOMLMCPSpec{
					HarnessName: "test",
					Path:        path,
					BlockHeader: tc.header,
					Block:       tc.header + "\ncommand = \"/deja\"\nargs = [\"mcp\"]\n",
				}
				// Must not panic. Invalid TOML headers may return an error or
				// simply report not wired; both are acceptable outcomes.
				probe, _ := spec.Probe()
				if probe.Wired {
					t.Errorf("Probe(%q) reported Wired=true for a malformed header", tc.header)
				}
			})
		}
	})

	t.Run("quoted key with TOML escape sequences", func(t *testing.T) {
		cases := []struct {
			escape string
		}{
			{`\n`},
			{`\t`},
			{`\r`},
			{`\f`},
			{`\b`},
			{`\\`},
			{`\"`},
			{`\e`},
			{`/`},
			{`\U0000002F`},
		}
		for _, tc := range cases {
			t.Run(tc.escape, func(t *testing.T) {
				// A key containing this escape lives under mcp_servers.
				quotedKey := `"key` + tc.escape + `val"`
				hdr := "[mcp_servers." + quotedKey + "]"
				path := filepath.Join(t.TempDir(), "config.toml")
				raw := hdr + "\ncommand = \"/deja\"\nargs = [\"mcp\"]\n"
				if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
					t.Fatal(err)
				}
				spec := &harness.TOMLMCPSpec{
					HarnessName: "test",
					Path:        path,
					BlockHeader: hdr,
					Block:       hdr + "\ncommand = \"/deja\"\nargs = [\"mcp\"]\n",
				}
				// Must not panic and must handle the escape without error.
				_, err := spec.Probe()
				if err != nil {
					t.Errorf("Probe(%q) returned unexpected error: %v", hdr, err)
				}
			})
		}
	})

	t.Run("Wire and Unwire roundtrip with quoted segment", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.toml")
		raw := "[mcp_servers.other]\ncommand = \"npx\"\n"
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		// Use a quoted segment so Wire/Probe/Unwire exercise the quoted-key path.
		spec := &harness.TOMLMCPSpec{
			HarnessName: "test",
			Path:        path,
			BlockHeader: `[mcp_servers."deja"]`,
			Block:       "[mcp_servers.\"deja\"]\ncommand = \"/deja\"\nargs = [\"mcp\"]\n",
		}
		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire: %v", err)
		}
		probe, err := spec.Probe()
		if err != nil || !probe.Wired {
			t.Fatalf("Probe after Wire = (%+v, %v), want Wired=true", probe, err)
		}
		if _, err = spec.Unwire(); err != nil {
			t.Fatalf("Unwire: %v", err)
		}
		probe2, err := spec.Probe()
		if err != nil || probe2.Wired {
			t.Fatalf("Probe after Unwire = (%+v, %v), want Wired=false", probe2, err)
		}
	})
}

// FuzzTOMLParseAndWire fuzzes the TOML parser and TOMLMCPSpec lifecycle
// (Probe, Wire, Unwire) on arbitrary byte input, checking for panics and
// idempotency of Wire.
func FuzzTOMLParseAndWire(f *testing.F) {
	seeds := []string{
		"",
		"[mcp_servers.deja]\ncommand = \"/deja\"\nargs = [\"mcp\"]\n",
		"[mcp_servers.\"deja-vu\"]\ncommand = \"/deja\"\nargs = [\"mcp\"]\n",
		"[mcp_servers.deja]\ncommand = \"/deja\"\nargs = [\"mcp\"]\n\n[mcp_servers.deja.env]\nFOO = \"bar\"\n",
		"[other]\nnote = \"\"\"[unclosed inside triple quote\"\"\"\n",
		"[a..b]\nkey = \"val\"\n",
		"[.a]\nkey = \"val\"\n",
		"[a.]\nkey = \"val\"\n",
		"[mcp_servers.deja]\ncommand = \"/deja\"\ndisabled = true\n",
		"[[mcp_servers.deja]]\ncommand = \"/deja\"\n",
		"not toml at all",
		"[mcp_servers.deja]\ncommand = \"/deja\"\nenabled = false\n\n[mcp_servers.deja.env]\nFOO = \"bar\"\n",
		// Seed from removed fuzz corpus (42cac7236511167f).
		`0"""`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
			t.Skip()
		}

		spec := &harness.TOMLMCPSpec{
			HarnessName: "fuzz",
			Path:        path,
			BlockHeader: "[mcp_servers.deja]",
			Block:       "[mcp_servers.deja]\ncommand = \"/deja\"\nargs = [\"mcp\"]\n",
		}

		// All operations must not panic.
		_, _ = spec.Probe()

		w1, err := spec.Wire()
		if err != nil {
			return
		}

		// A second Wire must be idempotent when the first actually changed the file.
		if w1.Action != harness.ActionUnchanged {
			w2, err2 := spec.Wire()
			if err2 != nil {
				return
			}
			if w2.Action != harness.ActionUnchanged {
				t.Errorf("second Wire not idempotent: first=%s second=%s", w1.Action, w2.Action)
			}
		}

		// After Wire, Probe must report Wired.
		probe, err2 := spec.Probe()
		if err2 == nil && !probe.Wired {
			t.Errorf("Probe after Wire reported Wired=false")
		}

		// Unwire and re-Probe must not panic.
		_, _ = spec.Unwire()
		_, _ = spec.Probe()
	})
}
