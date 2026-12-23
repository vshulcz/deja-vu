package harness_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

func TestUnwirePreservesForeignPrimaryAndLegacyJSONEntries(t *testing.T) {
	t.Run("foreign command and url stay untouched", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "mcp.json")
		seed := `{
  "mcpServers": {
    "deja": {"command": "/usr/local/bin/other-tool", "args": ["serve"]},
    "deja-vu": {"url": "https://other.example/mcp"},
    "mine": {"command": "/bin/deja", "args": ["mcp"]}
  }
}`
		if err := os.WriteFile(p, []byte(seed), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := &harness.JSONMCPSpec{
			HarnessName:     "demo",
			Path:            p,
			BlockKey:        "mcpServers",
			EntryKey:        "deja",
			LegacyEntryKeys: []string{"deja-vu"},
			Entry:           map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
		}
		res, err := spec.Unwire()
		if err != nil {
			t.Fatalf("Unwire: %v", err)
		}
		if res.Action != harness.ActionUnchanged {
			t.Fatalf("Action = %q, want unchanged (removed=%v)", res.Action, res.RemovedKeys)
		}
		raw, _ := os.ReadFile(p)
		var root map[string]any
		if err := json.Unmarshal(raw, &root); err != nil {
			t.Fatal(err)
		}
		servers, ok := root["mcpServers"].(map[string]any)
		if !ok {
			t.Fatalf("mcpServers = %T, want map[string]any", root["mcpServers"])
		}
		if _, ok := servers["deja"]; !ok {
			t.Fatalf("foreign primary entry deja was removed: %s", raw)
		}
		if _, ok := servers["deja-vu"]; !ok {
			t.Fatalf("foreign legacy entry deja-vu was removed: %s", raw)
		}
	})

	t.Run("empty placeholder entry stays removable", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "zed.json")
		if err := os.WriteFile(p, []byte(`{"context_servers": {"deja": {}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := &harness.JSONMCPSpec{
			HarnessName:     "zed",
			Path:            p,
			BlockKey:        "context_servers",
			EntryKey:        "deja-context-server",
			LegacyEntryKeys: []string{"deja"},
			Entry:           map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
		}
		res, err := spec.Unwire()
		if err != nil {
			t.Fatalf("Unwire: %v", err)
		}
		if res.Action == harness.ActionUnchanged || !slices.Contains(res.RemovedKeys, "deja") {
			t.Fatalf("Unwire empty placeholder = %+v, want deja removed", res)
		}
	})
}

func TestUnwirePreservesForeignPrimaryAndLegacyTOMLBlocks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	seed := `[mcp_servers.deja]
command = "other-tool"
args = ["serve"]

[mcp_servers.deja.env]
TOKEN = "keep"

[mcp_servers.deja-vu]
url = "https://other.example/mcp"
`
	if err := os.WriteFile(p, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := &harness.TOMLMCPSpec{
		HarnessName: "codex",
		Path:        p,
		BlockHeader: "[mcp_servers.deja]",
		Block:       "[mcp_servers.deja]\ncommand = \"/bin/deja\"\nargs = [\"mcp\"]\n",
		LegacyKeys:  []string{"deja-vu"},
	}
	res, err := spec.Unwire()
	if err != nil {
		t.Fatalf("Unwire: %v", err)
	}
	if res.Action != harness.ActionUnchanged {
		t.Fatalf("Action = %q, want unchanged (removed=%v)", res.Action, res.RemovedKeys)
	}
	raw, _ := os.ReadFile(p)
	text := string(raw)
	if !strings.Contains(text, "other-tool") || !strings.Contains(text, "TOKEN = \"keep\"") || !strings.Contains(text, "https://other.example/mcp") {
		t.Fatalf("foreign TOML blocks were modified:\n%s", text)
	}

	// Deja's own block is still removed.
	own := "[mcp_servers.deja]\ncommand = \"/bin/deja\"\nargs = [\"mcp\"]\n"
	if wErr := os.WriteFile(p, []byte(own), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	res, err = spec.Unwire()
	if err != nil {
		t.Fatalf("Unwire own: %v", err)
	}
	if res.Action == harness.ActionUnchanged || !slices.Contains(res.RemovedKeys, "deja") {
		t.Fatalf("Unwire own = %+v, want deja removed", res)
	}
}

func TestUnwireWriteFailurePreservesAddedBlocksAndAdoptedKeys(t *testing.T) {
	writeErr := errors.New("disk full")

	t.Run("JSON", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "cfg.json")
		if err := os.WriteFile(p, []byte(`{"theme": "dark"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		blocks := map[string]bool{}
		adopted := map[string][]string{}
		failWrite := false
		ops := &harness.Ops{
			WriteFile: func(path string, _, next []byte) (string, error) {
				if failWrite {
					return "", writeErr
				}
				if err := os.WriteFile(path, next, 0o644); err != nil {
					return "", err
				}
				return harness.ActionUpdated, nil
			},
			RecordBlockAdded: func(path, bp string) { blocks[path+"#"+bp] = true },
			WasBlockAdded:    func(path, bp string) bool { return blocks[path+"#"+bp] },
			ForgetBlockAdded: func(path, bp string) { delete(blocks, path+"#"+bp) },
			RecordAdoptedKey: func(path, bp, k string) { adopted[path+"#"+bp] = append(adopted[path+"#"+bp], k) },
			AdoptedKeys:      func(path, bp string) []string { return adopted[path+"#"+bp] },
			ForgetAdoptedKeys: func(path, bp string) {
				delete(adopted, path+"#"+bp)
			},
		}
		spec := &harness.JSONMCPSpec{
			HarnessName: "demo",
			Path:        p,
			BlockKey:    "mcp.servers",
			EntryKey:    "deja",
			Entry:       map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
			Ops:         ops,
		}
		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire: %v", err)
		}
		// Seed an adopted key as well (e.g. deja-renamed).
		ops.RecordAdoptedKey(p, "mcp.servers", "deja-custom")
		failWrite = true
		if _, err := spec.Unwire(); !errors.Is(err, writeErr) {
			t.Fatalf("Unwire err = %v, want %v", err, writeErr)
		}
		if !ops.WasBlockAdded(p, "mcp") || !ops.WasBlockAdded(p, "mcp.servers") {
			t.Fatalf("added blocks forgotten on failed write: %v", blocks)
		}
		if got := ops.AdoptedKeys(p, "mcp.servers"); !slices.Contains(got, "deja-custom") {
			t.Fatalf("adopted keys forgotten on failed write: %v", got)
		}
	})

	t.Run("JSONC", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "cfg.jsonc")
		if err := os.WriteFile(p, []byte("{\n  // keep\n  \"theme\": \"dark\"\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		blocks := map[string]bool{}
		adopted := map[string][]string{}
		failWrite := false
		ops := &harness.Ops{
			WriteFile: func(path string, _, next []byte) (string, error) {
				if failWrite {
					return "", writeErr
				}
				if err := os.WriteFile(path, next, 0o644); err != nil {
					return "", err
				}
				return harness.ActionUpdated, nil
			},
			RecordBlockAdded: func(path, bp string) { blocks[path+"#"+bp] = true },
			WasBlockAdded:    func(path, bp string) bool { return blocks[path+"#"+bp] },
			ForgetBlockAdded: func(path, bp string) { delete(blocks, path+"#"+bp) },
			RecordAdoptedKey: func(path, bp, k string) { adopted[path+"#"+bp] = append(adopted[path+"#"+bp], k) },
			AdoptedKeys:      func(path, bp string) []string { return adopted[path+"#"+bp] },
			ForgetAdoptedKeys: func(path, bp string) {
				delete(adopted, path+"#"+bp)
			},
		}
		spec := &harness.JSONMCPSpec{
			HarnessName: "demo",
			Path:        p,
			BlockKey:    "mcp.servers",
			EntryKey:    "deja",
			Entry:       map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
			Ops:         ops,
		}
		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire JSONC: %v", err)
		}
		ops.RecordAdoptedKey(p, "mcp.servers", "deja-custom")
		failWrite = true
		if _, err := spec.Unwire(); !errors.Is(err, writeErr) {
			t.Fatalf("Unwire JSONC err = %v, want %v", err, writeErr)
		}
		if !ops.WasBlockAdded(p, "mcp.servers") {
			t.Fatalf("JSONC added block forgotten on failed write: %v", blocks)
		}
		if got := ops.AdoptedKeys(p, "mcp.servers"); !slices.Contains(got, "deja-custom") {
			t.Fatalf("JSONC adopted keys forgotten on failed write: %v", got)
		}
	})

	t.Run("TOML", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(p, []byte("[mcp_servers.custom-deja]\ncommand = \"/bin/deja\"\nargs = [\"mcp\"]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		adopted := map[string][]string{}
		failWrite := false
		ops := &harness.Ops{
			WriteFile: func(path string, _, next []byte) (string, error) {
				if failWrite {
					return "", writeErr
				}
				if err := os.WriteFile(path, next, 0o644); err != nil {
					return "", err
				}
				return harness.ActionUpdated, nil
			},
			RecordAdoptedKey:  func(path, bp, k string) { adopted[path+"#"+bp] = append(adopted[path+"#"+bp], k) },
			AdoptedKeys:       func(path, bp string) []string { return adopted[path+"#"+bp] },
			ForgetAdoptedKeys: func(path, bp string) { delete(adopted, path+"#"+bp) },
		}
		spec := &harness.TOMLMCPSpec{
			HarnessName: "codex",
			Path:        p,
			BlockHeader: "[mcp_servers.deja]",
			Block:       "[mcp_servers.deja]\ncommand = \"/bin/deja\"\nargs = [\"mcp\"]\n",
			Ops:         ops,
		}
		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire TOML: %v", err)
		}
		failWrite = true
		if _, err := spec.Unwire(); !errors.Is(err, writeErr) {
			t.Fatalf("Unwire TOML err = %v, want %v", err, writeErr)
		}
		if got := ops.AdoptedKeys(p, "mcp_servers"); !slices.Contains(got, "custom-deja") {
			t.Fatalf("TOML adopted keys forgotten on failed write: %v", got)
		}
	})
}

func TestDecodeJSONObjectPreservesLargeInt64AndRejectsTrailingData(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.json")
	if err := os.WriteFile(p, []byte(`{"bigId": 9007199254740993}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := &harness.JSONMCPSpec{
		HarnessName: "demo",
		Path:        p,
		BlockKey:    "mcpServers",
		EntryKey:    "deja",
		Entry:       map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
	}
	if _, err := spec.Wire(); err != nil {
		t.Fatalf("Wire: %v", err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "9007199254740993") {
		t.Fatalf("large int64 rounded during Wire:\n%s", raw)
	}

	bad := filepath.Join(dir, "trailing.json")
	if err := os.WriteFile(bad, []byte(`{"a": 1}{"b": 2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	badSpec := &harness.JSONMCPSpec{
		HarnessName: "demo",
		Path:        bad,
		BlockKey:    "mcpServers",
		EntryKey:    "deja",
		Entry:       map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
	}
	if _, err := badSpec.Wire(); err == nil {
		t.Fatal("Wire accepted trailing JSON object after root")
	}
}
