package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

func TestHarnessRegistryCoversAllInstallPresenceAndDoctorRows(t *testing.T) {
	hermeticEnv(t)

	reg := harnessRegistry()
	descs := reg.Descriptors()
	if len(descs) != 51 {
		t.Fatalf("len(harnessRegistry().Descriptors()) = %d, want 51", len(descs))
	}

	checks := existingTargetChecks()
	if len(checks) != len(descs) {
		t.Fatalf("len(existingTargetChecks()) = %d, want %d", len(checks), len(descs))
	}
	for _, d := range descs {
		if d.AppSentinels == nil {
			t.Fatalf("descriptor %q missing AppSentinels", d.Name)
		}
		sentinels := d.AppSentinels()
		if len(sentinels) == 0 {
			t.Fatalf("descriptor %q returned empty AppSentinels", d.Name)
		}
		if got := checks[d.Name]; got != sentinels[0] {
			t.Errorf("existingTargetChecks[%q] = %q, want %q", d.Name, got, sentinels[0])
		}
	}

	if !maps.Equal(installTargetAliases, reg.InstallAliases()) {
		t.Fatalf("installTargetAliases = %v, want %v", installTargetAliases, reg.InstallAliases())
	}

	doctorRows := map[string]doctorMCPConfig{}
	for _, row := range doctorMCPConfigs() {
		doctorRows[row.name] = row
	}

	var mcpCount int
	for _, d := range descs {
		if d.MCPSpec == nil {
			continue
		}
		mcpCount++
		spec := d.MCPSpec("/bin/deja")
		switch spec.(type) {
		case *harness.JSONMCPSpec, *harness.TOMLMCPSpec, *harness.YAMLSectionSpec, *harness.FileAssetSpec:
		default:
			t.Fatalf("descriptor %q MCPSpec returned unsupported type %T", d.Name, spec)
		}
		row, hasRow := doctorRows[d.Name]
		if !hasRow {
			t.Fatalf("doctorMCPConfigs missing row for registered descriptor %q", d.Name)
		}
		if row.path != spec.TargetPath() {
			t.Errorf("doctorMCPConfigs[%q].path = %q, want %q", d.Name, row.path, spec.TargetPath())
		}
		if _, err := wireRegisteredMCP(d.Name, "/bin/deja", false); err != nil {
			t.Fatalf("wireRegisteredMCP(%q, install): %v", d.Name, err)
		}
		pr, err := spec.Probe()
		if err != nil || !pr.Wired {
			t.Fatalf("%s Probe after wire = (%+v, %v), want Wired=true", d.Name, pr, err)
		}
		if !row.wired(spec.TargetPath()) {
			t.Errorf("%s doctorRow.wired(%q) = false after wire", d.Name, spec.TargetPath())
		}
		if _, err = wireRegisteredMCP(d.Name, "/bin/deja", true); err != nil {
			t.Fatalf("wireRegisteredMCP(%q, uninstall): %v", d.Name, err)
		}
		pr, err = spec.Probe()
		if err != nil || pr.Wired {
			t.Fatalf("%s Probe after unwire = (%+v, %v), want Wired=false", d.Name, pr, err)
		}
		if row.wired(spec.TargetPath()) {
			t.Errorf("%s doctorRow.wired(%q) = true after unwire", d.Name, spec.TargetPath())
		}
	}
	if mcpCount != 38 {
		t.Fatalf("registered MCPSpec count = %d, want 38", mcpCount)
	}

	t.Run("spec-probe-without-exe-has-no-disk-side-effects", func(t *testing.T) {
		hermeticEnv(t)
		for _, name := range []string{"codex", "grok", "hermes", "openclaw", "cherrystudio"} {
			d, ok := harnessRegistry().Lookup(name)
			if !ok || d.MCPSpec == nil {
				t.Fatalf("harnessRegistry().Lookup(%q) missing MCPSpec", name)
			}
			_ = d.MCPSpec("")
		}
		var created []string
		home := os.Getenv("HOME")
		if _, err := os.Stat(home); err == nil {
			if werr := filepath.WalkDir(home, func(p string, _ fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if p != home {
					created = append(created, p)
				}
				return nil
			}); werr != nil {
				t.Fatalf("walk %s: %v", home, werr)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("stat %s: %v", home, err)
		}
		if len(created) > 0 {
			t.Fatalf("MCPSpec(\"\") wrote files under HOME: %v", created)
		}
	})

	separateStoreTargets := []string{
		"codebuddy", "workbuddy", "devin", "omnigent", "orca",
		"senpi", "kimchi", "codewhale", "junie", "jetbrains",
		"gjc", "clawcode", "ante",
		"amp", "prime", "mcode", "trae", "goose", "cherrystudio", "kiro", "windsurf", "crush",
	}
	for _, name := range separateStoreTargets {
		if _, err := wireRegisteredMCP(name, "/bin/deja", false); err != nil {
			t.Fatalf("wireRegisteredMCP(%q): %v", name, err)
		}
		if slices.Contains(existingTargets(), name) {
			t.Errorf("%q appeared in existingTargets() merely after wiring its MCP config", name)
		}
	}
}
