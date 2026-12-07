package harness_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

func TestJSONMCPSpecDeclarativeCapabilities(t *testing.T) {
	t.Run("PathFn and WritePathFn", func(t *testing.T) {
		dir := t.TempDir()
		readPath := filepath.Join(dir, "ext.json")
		writePath := filepath.Join(dir, "cli.json")

		spec := &harness.JSONMCPSpec{
			HarnessName: "split-paths",
			PathFn: func() string {
				if _, err := os.Stat(writePath); err == nil {
					return writePath
				}
				return readPath
			},
			WritePathFn: func() string { return writePath },
			BlockKey:    "mcp",
			EntryKey:    "deja",
			Entry:       map[string]any{"type": "local", "command": []string{"/bin/deja", "mcp"}},
		}

		if got := spec.TargetPath(); got != readPath {
			t.Fatalf("TargetPath before Wire = %q, want %q", got, readPath)
		}
		det, err := spec.Detect()
		if err != nil || det.Present || det.Path != readPath {
			t.Fatalf("Detect before Wire = (%+v, %v), want Present=false Path=%q", det, err, readPath)
		}

		wres, err := spec.Wire()
		if err != nil {
			t.Fatalf("Wire: %v", err)
		}
		if wres.Path != writePath {
			t.Fatalf("Wire Path = %q, want %q", wres.Path, writePath)
		}
		if got := spec.TargetPath(); got != writePath {
			t.Fatalf("TargetPath after Wire = %q, want %q", got, writePath)
		}
		pr, err := spec.Probe()
		if err != nil || !pr.Wired || pr.Path != writePath {
			t.Fatalf("Probe after Wire = (%+v, %v), want Wired=true Path=%q", pr, err, writePath)
		}

		ures, err := spec.Unwire()
		if err != nil {
			t.Fatalf("Unwire: %v", err)
		}
		if ures.Path != writePath || ures.Action == harness.ActionUnchanged {
			t.Fatalf("Unwire = %+v, want Path=%q and changed action", ures, writePath)
		}
		pr, err = spec.Probe()
		if err != nil || pr.Wired {
			t.Fatalf("Probe after Unwire = (%+v, %v), want Wired=false", pr, err)
		}
	})

	t.Run("FallbackBlockKeys, RefuseConflictingBlocks, ConflictError, and SeedEmptyDoc", func(t *testing.T) {
		conflictErr := errors.New("conflicting mcpServers and mcp_servers blocks")
		seed := []byte("{\n  \"schema_version\": 1\n}\n")

		t.Run("SeedEmptyDoc passes original empty old to WriteFile", func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "settings.json")
			var seenOldLen int
			spec := &harness.JSONMCPSpec{
				HarnessName:             "muse",
				Path:                    p,
				BlockKey:                "mcpServers",
				FallbackBlockKeys:       []string{"mcp_servers"},
				RefuseConflictingBlocks: true,
				ConflictError:           conflictErr,
				SeedEmptyDoc:            seed,
				EntryKey:                "deja",
				Entry:                   map[string]any{"type": "stdio", "command": "/bin/deja", "args": []string{"mcp"}, "mode": "optional"},
				Ops: &harness.Ops{
					WriteFile: func(path string, old, next []byte) (string, error) {
						seenOldLen = len(old)
						if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
							return "", err
						}
						if err := os.WriteFile(path, next, 0o600); err != nil {
							return "", err
						}
						return "created", nil
					},
				},
			}

			wres, err := spec.Wire()
			if err != nil {
				t.Fatalf("Wire empty with SeedEmptyDoc: %v", err)
			}
			if wres.Action != "created" || seenOldLen != 0 {
				t.Fatalf("Wire Action=%q seenOldLen=%d, want Action=created seenOldLen=0", wres.Action, seenOldLen)
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			var root map[string]any
			if unmarshalErr := json.Unmarshal(raw, &root); unmarshalErr != nil {
				t.Fatal(unmarshalErr)
			}
			if root["schema_version"] != float64(1) {
				t.Fatalf("seeded schema_version = %v, want 1", root["schema_version"])
			}
		})

		t.Run("writes into existing fallback block and detects/unwires across conflict", func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(p, []byte("{\n  \"schema_version\": 1,\n  \"mcp_servers\": {\n    \"other\": {\"command\": \"x\"}\n  }\n}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			spec := &harness.JSONMCPSpec{
				HarnessName:             "muse",
				Path:                    p,
				BlockKey:                "mcpServers",
				FallbackBlockKeys:       []string{"mcp_servers"},
				RefuseConflictingBlocks: true,
				ConflictError:           conflictErr,
				SeedEmptyDoc:            seed,
				EntryKey:                "deja",
				Entry:                   map[string]any{"type": "stdio", "command": "/bin/deja", "args": []string{"mcp"}},
			}

			if _, err := spec.Wire(); err != nil {
				t.Fatalf("Wire fallback block: %v", err)
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			var root map[string]any
			if unmarshalErr := json.Unmarshal(raw, &root); unmarshalErr != nil {
				t.Fatal(unmarshalErr)
			}
			if _, hasPrimary := root["mcpServers"]; hasPrimary {
				t.Fatalf("created primary mcpServers alongside fallback: %s", raw)
			}
			fb, _ := root["mcp_servers"].(map[string]any)
			if fb == nil || fb["deja"] == nil {
				t.Fatalf("missing deja inside mcp_servers: %s", raw)
			}
			pr, err := spec.Probe()
			if err != nil || !pr.Wired {
				t.Fatalf("Probe fallback = (%+v, %v), want Wired=true", pr, err)
			}

			// Introducing both blocks causes Probe Wired=false and Wire ConflictError,
			// while Unwire cleans deja out of both blocks without refusing.
			both := []byte("{\n  \"mcpServers\": {\"deja\": {\"command\": \"/bin/deja\", \"args\": [\"mcp\"]}},\n  \"mcp_servers\": {\"deja\": {\"command\": \"/bin/deja\", \"args\": [\"mcp\"]}}\n}\n")
			if writeErr := os.WriteFile(p, both, 0o644); writeErr != nil {
				t.Fatal(writeErr)
			}
			pr, err = spec.Probe()
			if err != nil || pr.Wired {
				t.Fatalf("Probe with conflict = (%+v, %v), want Wired=false", pr, err)
			}
			if _, wireErr := spec.Wire(); !errors.Is(wireErr, conflictErr) {
				t.Fatalf("Wire with conflict error = %v, want %v", wireErr, conflictErr)
			}
			ures, err := spec.Unwire()
			if err != nil {
				t.Fatalf("Unwire with conflict: %v", err)
			}
			if ures.Action == harness.ActionUnchanged {
				t.Fatalf("Unwire with conflict returned unchanged")
			}
			raw, _ = os.ReadFile(p)
			var after map[string]map[string]any
			if unmarshalErr := json.Unmarshal(raw, &after); unmarshalErr != nil {
				t.Fatal(unmarshalErr)
			}
			if after["mcpServers"]["deja"] != nil || after["mcp_servers"]["deja"] != nil {
				t.Fatalf("deja left behind after conflict Unwire: %s", raw)
			}
		})
	})

	t.Run("NestedServersKey with FallbackBlockKeys", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "kilo.json")
		if err := os.WriteFile(p, []byte("{\n  \"mcp\": {\n    \"servers\": {\n      \"other\": {\"type\": \"local\", \"command\": [\"x\"]}\n    }\n  }\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := &harness.JSONMCPSpec{
			HarnessName:       "kilocode-cli",
			Path:              p,
			BlockKey:          "mcp",
			NestedServersKey:  "servers",
			FallbackBlockKeys: []string{"mcpServers"},
			EntryKey:          "deja",
			Entry:             map[string]any{"type": "local", "command": []string{"/bin/deja", "mcp"}},
		}

		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire nested: %v", err)
		}
		pr, err := spec.Probe()
		if err != nil || !pr.Wired {
			t.Fatalf("Probe nested = (%+v, %v), want Wired=true", pr, err)
		}
		raw, _ := os.ReadFile(p)
		var root map[string]any
		if unmarshalErr := json.Unmarshal(raw, &root); unmarshalErr != nil {
			t.Fatal(unmarshalErr)
		}
		mcpMap, _ := root["mcp"].(map[string]any)
		serversMap, _ := mcpMap["servers"].(map[string]any)
		if serversMap["deja"] == nil || mcpMap["deja"] != nil {
			t.Fatalf("expected deja under mcp.servers, got: %s", raw)
		}

		// Direct server running deja alongside servers object keeps 1.x flat placement.
		flatP := filepath.Join(t.TempDir(), "flat.json")
		if writeErr := os.WriteFile(flatP, []byte("{\n  \"mcp\": {\n    \"servers\": {\"other\": {}},\n    \"deja-vu\": {\"command\": \"/bin/deja\", \"args\": [\"mcp\"]}\n  }\n}\n"), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		flatSpec := *spec
		flatSpec.Path = flatP
		if _, wireErr := flatSpec.Wire(); wireErr != nil {
			t.Fatalf("Wire direct alongside servers: %v", wireErr)
		}
		flatRaw, _ := os.ReadFile(flatP)
		var flatRoot map[string]any
		_ = json.Unmarshal(flatRaw, &flatRoot)
		flatMCP, _ := flatRoot["mcp"].(map[string]any)
		flatServers, _ := flatMCP["servers"].(map[string]any)
		if flatServers["deja"] != nil {
			t.Fatalf("unexpectedly wrote into mcp.servers when direct deja-vu exists: %s", flatRaw)
		}

		// FallbackBlockKeys in mcpServers still probes and reports dupes.
		extP := filepath.Join(t.TempDir(), "ext.json")
		if writeErr := os.WriteFile(extP, []byte("{\n  \"mcpServers\": {\n    \"deja\": {\"command\": \"/bin/deja\", \"args\": [\"mcp\"]},\n    \"deja-vu\": {\"command\": \"/opt/deja\", \"args\": [\"mcp\"]}\n  }\n}\n"), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		extSpec := *spec
		extSpec.Path = extP
		prExt, err := extSpec.Probe()
		if err != nil || !prExt.Wired || !slices.Equal(prExt.DejaKeys, []string{"deja", "deja-vu"}) {
			t.Fatalf("Probe fallback mcpServers = (%+v, %v), want Wired=true DejaKeys=[deja deja-vu]", prExt, err)
		}

		if _, unwireErr := spec.Unwire(); unwireErr != nil {
			t.Fatalf("Unwire nested: %v", unwireErr)
		}
		pr, err = spec.Probe()
		if err != nil || pr.Wired {
			t.Fatalf("Probe nested after Unwire = (%+v, %v), want Wired=false", pr, err)
		}
	})

	t.Run("DefaultEntryFields and DropEmptyBlock", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "roo.json")
		spec := &harness.JSONMCPSpec{
			HarnessName:        "roo",
			Path:               p,
			BlockKey:           "mcpServers",
			EntryKey:           "deja",
			Entry:              map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
			DefaultEntryFields: map[string]any{"alwaysAllow": []any{"deja"}},
			DropEmptyBlock:     true,
		}

		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire fresh: %v", err)
		}
		raw, _ := os.ReadFile(p)
		if !strings.Contains(string(raw), `"alwaysAllow"`) {
			t.Fatalf("DefaultEntryFields missing from fresh JSON: %s", raw)
		}

		// User-cleared alwaysAllow: [] must be preserved.
		userCleared := []byte("{\n  \"mcpServers\": {\n    \"deja\": {\n      \"command\": \"/bin/deja\",\n      \"args\": [\"mcp\"],\n      \"alwaysAllow\": []\n    }\n  }\n}\n")
		if err := os.WriteFile(p, userCleared, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := spec.Wire(); err != nil {
			t.Fatalf("Wire preserving alwaysAllow []: %v", err)
		}
		raw, _ = os.ReadFile(p)
		var root map[string]map[string]map[string]any
		if err := json.Unmarshal(raw, &root); err != nil {
			t.Fatal(err)
		}
		aa, ok := root["mcpServers"]["deja"]["alwaysAllow"].([]any)
		if !ok || len(aa) != 0 {
			t.Fatalf("expected preserved empty alwaysAllow [], got %#v in %s", root["mcpServers"]["deja"]["alwaysAllow"], raw)
		}

		// JSONC update skips injecting DefaultEntryFields when existing entry is present.
		jsoncPath := filepath.Join(t.TempDir(), "roo.jsonc")
		jsoncIn := []byte("// user comment\n{\n  \"mcpServers\": {\n    \"deja\": {\n      \"command\": \"/old/deja\",\n      \"args\": [\"mcp\"]\n    }\n  }\n}\n")
		if err := os.WriteFile(jsoncPath, jsoncIn, 0o644); err != nil {
			t.Fatal(err)
		}
		jsoncSpec := *spec
		jsoncSpec.Path = jsoncPath
		if _, err := jsoncSpec.Wire(); err != nil {
			t.Fatalf("Wire JSONC: %v", err)
		}
		jsoncOut, _ := os.ReadFile(jsoncPath)
		if strings.Contains(string(jsoncOut), `"alwaysAllow"`) {
			t.Fatalf("DefaultEntryFields unexpectedly injected into existing JSONC entry:\n%s", jsoncOut)
		}

		// Fresh Spec instance (empty in-memory block tracker) still drops empty mcpServers due to DropEmptyBlock.
		freshSpec := *spec
		if _, err := freshSpec.Unwire(); err != nil {
			t.Fatalf("Unwire with DropEmptyBlock: %v", err)
		}
		after, _ := os.ReadFile(p)
		var afterRoot map[string]any
		_ = json.Unmarshal(after, &afterRoot)
		if _, exists := afterRoot["mcpServers"]; exists {
			t.Fatalf("DropEmptyBlock did not remove empty mcpServers: %s", after)
		}
	})

	t.Run("LegacyEntryKeys, DisableRawFallback, SuppressDupes, and EditText", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "zed.json")
		if err := os.WriteFile(p, []byte(`{"context_servers": {"deja": {}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := &harness.JSONMCPSpec{
			HarnessName:        "zed",
			Path:               p,
			BlockKey:           "context_servers",
			EntryKey:           "deja-context-server",
			LegacyEntryKeys:    []string{"deja"},
			DisableRawFallback: true,
			SuppressDupes:      true,
			Entry:              map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
		}

		if !spec.DisableRawFallback || !spec.SuppressDupes {
			t.Fatal("expected DisableRawFallback and SuppressDupes to be set")
		}
		pr, err := spec.Probe()
		if err != nil || !pr.Wired {
			t.Fatalf("Probe legacy key = (%+v, %v), want Wired=true", pr, err)
		}
		ures, err := spec.Unwire()
		if err != nil {
			t.Fatalf("Unwire legacy key: %v", err)
		}
		if ures.Action == harness.ActionUnchanged || !slices.Contains(ures.RemovedKeys, "deja") {
			t.Fatalf("Unwire legacy = %+v, want deja removed", ures)
		}

		// EditText handles custom text transforms and falls through when handled == false.
		editPath := filepath.Join(t.TempDir(), "custom.jsonc")
		var fallthroughCalled bool
		editSpec := &harness.JSONMCPSpec{
			HarnessName: "custom-edit",
			Path:        editPath,
			BlockKey:    "context_servers",
			EntryKey:    "deja-context-server",
			Entry:       map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
			EditText: func(old []byte, uninstall bool) ([]byte, string, bool, error) {
				if uninstall && len(bytes.TrimSpace(old)) == 0 {
					return nil, "", true, nil
				}
				if bytes.Contains(old, []byte("// fallthrough")) {
					fallthroughCalled = true
					return nil, "", false, nil
				}
				if uninstall {
					return []byte("{\n  // kept\n}\n"), "unwired-note", true, nil
				}
				return []byte("{\n  \"context_servers\": {\"deja-context-server\": {\"command\": \"/bin/deja\"}}\n}\n"), "custom-note", true, nil
			},
		}

		// Uninstalling missing file via EditText returns ActionUnchanged without writing.
		uresEmpty, err := editSpec.Unwire()
		if err != nil || uresEmpty.Action != harness.ActionUnchanged {
			t.Fatalf("EditText Unwire empty = (%+v, %v), want unchanged", uresEmpty, err)
		}
		if _, statErr := os.Stat(editPath); !os.IsNotExist(statErr) {
			t.Fatalf("EditText Unwire created %s", editPath)
		}

		wresEdit, err := editSpec.Wire()
		if err != nil || wresEdit.Note != "custom-note" {
			t.Fatalf("EditText Wire = (%+v, %v), want Note=custom-note", wresEdit, err)
		}
		uresEdit, err := editSpec.Unwire()
		if err != nil || uresEdit.Note != "unwired-note" {
			t.Fatalf("EditText Unwire = (%+v, %v), want Note=unwired-note", uresEdit, err)
		}

		if writeErr := os.WriteFile(editPath, []byte("// fallthrough\n{\"context_servers\": {}}\n"), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		if _, wireErr := editSpec.Wire(); wireErr != nil {
			t.Fatalf("EditText fallthrough Wire: %v", wireErr)
		}
		if !fallthroughCalled {
			t.Fatal("expected EditText returning handled=false to fall through to standard Wire")
		}
	})
}
