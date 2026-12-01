package harness_test

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

type osLayout struct {
	name      string
	configDir func(root string) string
}

func simulatedOSLayouts() []osLayout {
	return []osLayout{
		{
			name:      "linux",
			configDir: func(root string) string { return filepath.Join(root, "home", ".config") },
		},
		{
			name:      "darwin",
			configDir: func(root string) string { return filepath.Join(root, "home", "Library", "Application Support") },
		},
		{
			name:      "windows",
			configDir: func(root string) string { return filepath.Join(root, "home", "AppData", "Roaming") },
		},
	}
}

func runSpecFullLifecycle(t *testing.T, spec harness.Spec) {
	t.Helper()

	det, err := spec.Detect()
	if err != nil || det.Present {
		t.Fatalf("%s Detect(missing) = (%+v, %v), want Present=false", spec.Name(), det, err)
	}
	probe, err := spec.Probe()
	if err != nil || probe.Present || probe.Wired {
		t.Fatalf("%s Probe(missing) = (%+v, %v), want unwired", spec.Name(), probe, err)
	}

	w1, err := spec.Wire()
	if err != nil || w1.Action != harness.ActionWrote {
		t.Fatalf("%s Wire(1) = (%+v, %v), want ActionWrote", spec.Name(), w1, err)
	}
	det, err = spec.Detect()
	if err != nil || !det.Present {
		t.Fatalf("%s Detect(wired) = (%+v, %v), want Present=true", spec.Name(), det, err)
	}
	probe, err = spec.Probe()
	if err != nil || !probe.Present || !probe.Wired {
		t.Fatalf("%s Probe(wired) = (%+v, %v), want Present=true Wired=true", spec.Name(), probe, err)
	}

	before, err := os.ReadFile(spec.TargetPath())
	if err != nil {
		t.Fatal(err)
	}
	w2, err := spec.Wire()
	if err != nil || w2.Action != harness.ActionUnchanged {
		t.Fatalf("%s Wire(2) = (%+v, %v), want ActionUnchanged", spec.Name(), w2, err)
	}
	after, err := os.ReadFile(spec.TargetPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("%s Wire(2) changed bytes", spec.Name())
	}

	u1, err := spec.Unwire()
	if err != nil || (u1.Action != harness.ActionRemoved && u1.Action != harness.ActionUpdated) {
		t.Fatalf("%s Unwire(1) = (%+v, %v), want removed or updated", spec.Name(), u1, err)
	}
	u2, err := spec.Unwire()
	if err != nil || u2.Action != harness.ActionUnchanged {
		t.Fatalf("%s Unwire(2) = (%+v, %v), want ActionUnchanged", spec.Name(), u2, err)
	}
	probe, err = spec.Probe()
	if err != nil || probe.Wired {
		t.Fatalf("%s Probe(unwired) = (%+v, %v), want Wired=false", spec.Name(), probe, err)
	}
}

func TestMatrix3OSHarnessLifecycleContracts(t *testing.T) {
	for _, layout := range simulatedOSLayouts() {
		t.Run(layout.name, func(t *testing.T) {
			cfg := layout.configDir(t.TempDir())
			specs := []harness.Spec{
				&harness.JSONMCPSpec{
					HarnessName: "json-mcp",
					Path:        filepath.Join(cfg, "claude", "mcp.json"),
					BlockKey:    "mcpServers",
					EntryKey:    "deja",
					Entry:       map[string]any{"command": "/usr/local/bin/deja", "args": []string{"mcp"}},
				},
				&harness.JSONMCPSpec{
					HarnessName: "json-nested-mcp",
					Path:        filepath.Join(cfg, "zcode", "setting.json"),
					BlockKey:    "mcp.servers",
					EntryKey:    "deja",
					Entry:       map[string]any{"type": "stdio", "command": "/usr/local/bin/deja", "args": []string{"mcp"}},
				},
				&harness.TOMLMCPSpec{
					HarnessName: "toml-mcp",
					Path:        filepath.Join(cfg, "codex", "config.toml"),
					BlockHeader: "[mcp_servers.deja]",
					Block:       "[mcp_servers.deja]\ncommand = \"/usr/local/bin/deja\"\nargs = [\"mcp\"]\n",
				},
				&harness.YAMLSectionSpec{
					HarnessName:      "yaml-section",
					Path:             filepath.Join(cfg, "goose", "config.yaml"),
					SectionKey:       "extensions:",
					EntryKey:         "deja",
					DropEmptySection: true,
					RespectDocEnd:    true,
				},
				&harness.MarkedBlockSpec{
					HarnessName: "marked-block",
					Path:        filepath.Join(cfg, "layer", "hooks.yml"),
					StartMarker: "# deja:start",
					EndMarker:   "# deja:end",
					Block:       "# deja:start\n- id: deja\n# deja:end",
				},
				&harness.FileAssetSpec{
					HarnessName:       "file-asset",
					Path:              filepath.Join(cfg, "skills", "deja-history", "SKILL.md"),
					Content:           []byte("---\nname: deja-history\n---\n\nSearch history.\n"),
					OwnedMarker:       "name: deja-history",
					GuardUserEdits:    true,
					PruneEmptyParents: 1,
				},
			}
			for _, spec := range specs {
				t.Run(spec.Name(), func(t *testing.T) {
					runSpecFullLifecycle(t, spec)
				})
			}

			t.Run("jsonc-comments", func(t *testing.T) {
				p := filepath.Join(cfg, "cursor", "mcp.json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				seed := "{\n  // user comment\n  \"mcpServers\": {\n    \"other\": {\"command\": \"npx\"}\n  }\n}\n"
				if err := os.WriteFile(p, []byte(seed), 0o644); err != nil {
					t.Fatal(err)
				}
				spec := &harness.JSONMCPSpec{
					HarnessName: "cursor",
					Path:        p,
					BlockKey:    "mcpServers",
					EntryKey:    "deja",
					Entry:       map[string]any{"command": "/usr/local/bin/deja", "args": []string{"mcp"}},
				}
				if _, err := spec.Wire(); err != nil {
					t.Fatalf("Wire(jsonc): %v", err)
				}
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), "// user comment") {
					t.Fatalf("Wire dropped JSONC comment:\n%s", b)
				}
				if _, uErr := spec.Unwire(); uErr != nil {
					t.Fatalf("Unwire(jsonc): %v", uErr)
				}
				b, err = os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), "// user comment") || strings.Contains(string(b), `"deja"`) {
					t.Fatalf("Unwire corrupted JSONC:\n%s", b)
				}
			})

			t.Run("amp-literal-dotted-jsonc", func(t *testing.T) {
				p := filepath.Join(cfg, "amp", "settings.json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				seed := "{\n  // amp user settings\n  \"amp.notifications.enabled\": false,\n  \"amp.mcpServers\": {\n    \"other\": {\"command\": \"npx\"}\n  }\n}\n"
				if err := os.WriteFile(p, []byte(seed), 0o644); err != nil {
					t.Fatal(err)
				}
				spec := &harness.JSONMCPSpec{
					HarnessName:     "amp",
					Path:            p,
					BlockKey:        `amp\.mcpServers`,
					EntryKey:        "deja",
					IgnoreSwitchOff: true,
					Entry:           map[string]any{"command": "/usr/local/bin/deja", "args": []string{"mcp"}},
				}
				if _, err := spec.Wire(); err != nil {
					t.Fatalf("Wire(amp): %v", err)
				}
				pr, err := spec.Probe()
				if err != nil || !pr.Wired {
					t.Fatalf("Probe(amp after wire) = (%+v, %v), want Wired=true", pr, err)
				}
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				s := string(b)
				if !strings.Contains(s, "// amp user settings") || !strings.Contains(s, `"amp.notifications.enabled"`) || !strings.Contains(s, `"amp.mcpServers"`) {
					t.Fatalf("Wire corrupted dotted literal amp config:\n%s", s)
				}
				if _, err = spec.Unwire(); err != nil {
					t.Fatalf("Unwire(amp): %v", err)
				}
				pr, err = spec.Probe()
				if err != nil || pr.Wired {
					t.Fatalf("Probe(amp after unwire) = (%+v, %v), want Wired=false", pr, err)
				}
				b, err = os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				s = string(b)
				if !strings.Contains(s, "// amp user settings") || !strings.Contains(s, `"other"`) || strings.Contains(s, `"deja"`) {
					t.Fatalf("Unwire corrupted dotted literal amp config:\n%s", s)
				}
			})

			t.Run("prime-stdio-preserves-disabled", func(t *testing.T) {
				p := filepath.Join(cfg, "prime", "settings.json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				seed := "{\n  \"mcpServers\": {\n    \"deja\": {\n      \"command\": \"/old/deja\",\n      \"args\": [\"mcp\"],\n      \"disabled\": true\n    },\n    \"other\": {\"type\": \"http\"}\n  }\n}\n"
				if err := os.WriteFile(p, []byte(seed), 0o644); err != nil {
					t.Fatal(err)
				}
				spec := &harness.JSONMCPSpec{
					HarnessName: "prime",
					Path:        p,
					BlockKey:    "mcpServers",
					EntryKey:    "deja",
					Entry:       map[string]any{"type": "stdio", "command": "/new/deja", "args": []string{"mcp"}},
				}
				wres, err := spec.Wire()
				if err != nil {
					t.Fatalf("Wire(prime): %v", err)
				}
				if !wres.PreservedDisabled {
					t.Fatalf("Wire(prime) PreservedDisabled = false, want true (%+v)", wres)
				}
				pr, err := spec.Probe()
				if err != nil || !pr.Wired || !pr.Disabled {
					t.Fatalf("Probe(prime after wire) = (%+v, %v), want Wired=true Disabled=true", pr, err)
				}
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), `"type": "stdio"`) || !strings.Contains(string(b), `"disabled": true`) {
					t.Fatalf("Wire(prime) lost stdio type or disabled flag:\n%s", b)
				}
				if _, err = spec.Unwire(); err != nil {
					t.Fatalf("Unwire(prime): %v", err)
				}
				pr, err = spec.Probe()
				if err != nil || pr.Wired {
					t.Fatalf("Probe(prime after unwire) = (%+v, %v), want Wired=false", pr, err)
				}
				b, err = os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), `"other"`) || strings.Contains(string(b), `"deja"`) {
					t.Fatalf("Unwire(prime) corrupted sibling entry:\n%s", b)
				}
			})

			t.Run("bom-crlf-and-disabled-and-adopted", func(t *testing.T) {
				bom := "\xef\xbb\xbf"
				p := filepath.Join(cfg, "vscode", "mcp.json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				seed := bom + "{\r\n  \"mcpServers\": {\r\n    \"deja-vu\": {\r\n      \"command\": \"/old/deja\",\r\n      \"args\": [\"mcp\"],\r\n      \"disabled\": true\r\n    }\r\n  }\r\n}\r\n"
				if err := os.WriteFile(p, []byte(seed), 0o644); err != nil {
					t.Fatal(err)
				}
				spec := &harness.JSONMCPSpec{
					HarnessName: "vscode",
					Path:        p,
					BlockKey:    "mcpServers",
					EntryKey:    "deja",
					Entry:       map[string]any{"command": "/new/deja", "args": []string{"mcp"}},
				}
				wres, err := spec.Wire()
				if err != nil {
					t.Fatalf("Wire: %v", err)
				}
				if wres.AdoptedKey != "deja-vu" || !wres.PreservedDisabled {
					t.Fatalf("Wire = %+v, want AdoptedKey=deja-vu PreservedDisabled=true", wres)
				}
				pr, err := spec.Probe()
				if err != nil || !pr.Wired || !pr.Disabled {
					t.Fatalf("Probe = (%+v, %v), want Wired=true Disabled=true", pr, err)
				}
				rawWired, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.HasPrefix(rawWired, []byte(bom)) || !bytes.Contains(rawWired, []byte("\r\n")) {
					t.Fatalf("Wire lost BOM or CRLF: %q", rawWired)
				}
				ures, err := spec.Unwire()
				if err != nil {
					t.Fatalf("Unwire: %v", err)
				}
				if !slices.Contains(ures.RemovedKeys, "deja-vu") {
					t.Fatalf("Unwire RemovedKeys = %v, want deja-vu", ures.RemovedKeys)
				}
				rawUnwired, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.HasPrefix(rawUnwired, []byte(bom)) || !bytes.Contains(rawUnwired, []byte("\r\n")) {
					t.Fatalf("Unwire lost BOM or CRLF: %q", rawUnwired)
				}
			})

			t.Run("descriptor-app-installed-separation", func(t *testing.T) {
				managedCfg := filepath.Join(cfg, "junie", "mcp.json")
				appSentinel := filepath.Join(cfg, "junie", "sessions")
				spec := &harness.JSONMCPSpec{
					HarnessName: "junie",
					Path:        managedCfg,
					BlockKey:    "mcpServers",
					EntryKey:    "deja",
					Entry:       map[string]any{"command": "/usr/local/bin/deja", "args": []string{"mcp"}},
				}
				desc := harness.Descriptor{
					Name:         "junie",
					Aliases:      []string{"jb-junie"},
					AppSentinels: func() []string { return []string{"", appSentinel} },
					Specs:        func() []harness.Spec { return []harness.Spec{spec} },
				}
				if _, err := spec.Wire(); err != nil {
					t.Fatalf("Wire: %v", err)
				}
				if desc.AppInstalled(nil) {
					t.Fatal("AppInstalled became true merely because deja wrote its own config file")
				}
				if err := os.MkdirAll(appSentinel, 0o755); err != nil {
					t.Fatal(err)
				}
				if !desc.AppInstalled(nil) {
					t.Fatal("AppInstalled returned false after app sentinel was created")
				}
			})
		})
	}
}

func TestMatrix3OSRegistryAndMCPSpecContracts(t *testing.T) {
	if _, err := harness.NewRegistry(harness.Descriptor{}); err == nil {
		t.Fatal("NewRegistry accepted empty descriptor name")
	}
	if _, err := harness.NewRegistry(
		harness.Descriptor{Name: "alpha"},
		harness.Descriptor{Name: "alpha"},
	); err == nil {
		t.Fatal("NewRegistry accepted duplicate descriptor name")
	}
	if _, err := harness.NewRegistry(
		harness.Descriptor{Name: "alpha", Aliases: []string{"a"}},
		harness.Descriptor{Name: "beta", Aliases: []string{"a"}},
	); err == nil {
		t.Fatal("NewRegistry accepted duplicate alias")
	}
	if _, err := harness.NewRegistry(
		harness.Descriptor{Name: "alpha"},
		harness.Descriptor{Name: "beta", Aliases: []string{"alpha"}},
	); err == nil {
		t.Fatal("NewRegistry accepted alias colliding with canonical name")
	}

	for _, layout := range simulatedOSLayouts() {
		t.Run(layout.name, func(t *testing.T) {
			root := t.TempDir()
			cfg := layout.configDir(root)
			appDir := filepath.Join(root, "app-data", "alpha")
			claudeAlt := filepath.Join(root, "home", ".claude.json")

			reg, err := harness.NewRegistry(
				harness.Descriptor{
					Name:    "claude-code",
					Aliases: []string{"claude"},
					AppSentinels: func() []string {
						return []string{filepath.Join(cfg, "absent-claude"), claudeAlt}
					},
				},
				harness.Descriptor{
					Name:         "alpha",
					Aliases:      []string{"al"},
					HasAutoAlias: true,
					AppSentinels: func() []string { return []string{appDir} },
					MCPSpec: func(exe string) harness.Spec {
						return &harness.JSONMCPSpec{
							HarnessName: "alpha",
							Path:        filepath.Join(cfg, "alpha", "mcp.json"),
							BlockKey:    "mcpServers",
							EntryKey:    "deja",
							Entry:       map[string]any{"command": exe, "args": []string{"mcp"}},
						}
					},
				},
				harness.Descriptor{
					Name:    "beta",
					Aliases: []string{"b"},
					AppSentinels: func() []string {
						return []string{filepath.Join(root, "app-data", "beta")}
					},
					MCPSpec: func(exe string) harness.Spec {
						return &harness.JSONMCPSpec{
							HarnessName: "beta",
							Path:        filepath.Join(cfg, "beta", "settings.json"),
							BlockKey:    "mcp_servers",
							EntryKey:    "deja",
							Entry:       map[string]any{"command": exe, "args": []string{"mcp"}},
						}
					},
				},
			)
			if err != nil {
				t.Fatalf("NewRegistry: %v", err)
			}
			if d, ok := reg.Lookup("al"); !ok || d.Name != "alpha" {
				t.Fatalf("Lookup(al) = (%q, %v), want alpha, true", d.Name, ok)
			}
			if d, ok := reg.Lookup("alpha"); !ok || d.Name != "alpha" {
				t.Fatalf("Lookup(alpha) = (%q, %v), want alpha, true", d.Name, ok)
			}
			if name, ok := reg.CanonicalName("b"); !ok || name != "beta" {
				t.Fatalf("CanonicalName(b) = (%q, %v), want beta, true", name, ok)
			}
			wantAliases := map[string]string{"claude": "claude-code", "al": "alpha", "b": "beta"}
			if got := reg.Aliases(); !maps.Equal(got, wantAliases) {
				t.Fatalf("Aliases() = %v, want %v", got, wantAliases)
			}
			wantInstallAliases := map[string]string{
				"claude":  "claude-code",
				"al":      "alpha",
				"al-auto": "alpha-auto",
				"b":       "beta",
			}
			if got := reg.InstallAliases(); !maps.Equal(got, wantInstallAliases) {
				t.Fatalf("InstallAliases() = %v, want %v", got, wantInstallAliases)
			}

			alphaDesc, _ := reg.Lookup("alpha")
			runSpecFullLifecycle(t, alphaDesc.MCPSpec("/usr/local/bin/deja"))
			if _, werr := alphaDesc.MCPSpec("/usr/local/bin/deja").Wire(); werr != nil {
				t.Fatal(werr)
			}
			if got := reg.DetectedNames(os.Stat); len(got) != 0 {
				t.Fatalf("DetectedNames after Wire = %v, want empty until app sentinel exists", got)
			}
			if err := os.MkdirAll(appDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(claudeAlt, []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
			wantDetected := []string{"alpha", "claude-code"}
			if got := reg.DetectedNames(os.Stat); !slices.Equal(got, wantDetected) {
				t.Fatalf("DetectedNames = %v, want %v", got, wantDetected)
			}
		})
	}
}
