package main

import (
	"maps"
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

	doctorRows := map[string]string{}
	for _, row := range doctorMCPConfigs() {
		doctorRows[row.name] = row.path
	}

	var mcpCount int
	for _, d := range descs {
		if d.MCPSpec == nil {
			continue
		}
		mcpCount++
		spec := d.MCPSpec("/bin/deja")
		js, ok := spec.(*harness.JSONMCPSpec)
		if !ok {
			t.Fatalf("descriptor %q MCPSpec returned %T, want *harness.JSONMCPSpec", d.Name, spec)
		}
		if gotPath := doctorRows[d.Name]; gotPath != js.Path {
			t.Errorf("doctorMCPConfigs[%q].path = %q, want %q", d.Name, gotPath, js.Path)
		}
		if _, err := wireRegisteredJSONMCP(d.Name, "/bin/deja", false); err != nil {
			t.Fatalf("wireRegisteredJSONMCP(%q, install): %v", d.Name, err)
		}
		pr, err := js.Probe()
		if err != nil || !pr.Wired {
			t.Fatalf("%s Probe after wire = (%+v, %v), want Wired=true", d.Name, pr, err)
		}
		if _, err := wireRegisteredJSONMCP(d.Name, "/bin/deja", true); err != nil {
			t.Fatalf("wireRegisteredJSONMCP(%q, uninstall): %v", d.Name, err)
		}
		pr, err = js.Probe()
		if err != nil || pr.Wired {
			t.Fatalf("%s Probe after unwire = (%+v, %v), want Wired=false", d.Name, pr, err)
		}
	}
	if mcpCount != 23 {
		t.Fatalf("registered MCPSpec count = %d, want 23", mcpCount)
	}

	separateStoreTargets := []string{
		"codebuddy", "workbuddy", "devin", "omnigent", "orca",
		"senpi", "kimchi", "codewhale", "junie", "jetbrains",
		"gjc", "clawcode", "ante",
	}
	for _, name := range separateStoreTargets {
		if _, err := wireRegisteredJSONMCP(name, "/bin/deja", false); err != nil {
			t.Fatalf("wireRegisteredJSONMCP(%q): %v", name, err)
		}
		if slices.Contains(existingTargets(), name) {
			t.Errorf("%q appeared in existingTargets() merely after wiring its MCP config", name)
		}
	}
}
