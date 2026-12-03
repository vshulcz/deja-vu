package main

import (
	"errors"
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

	prevReasonixCLI := reasonixCLI
	reasonixCLI = func() string { return "" }
	t.Cleanup(func() { reasonixCLI = prevReasonixCLI })

	indexDoctorRows := func() map[string][]doctorMCPConfig {
		rows := map[string][]doctorMCPConfig{}
		for _, row := range doctorMCPConfigs() {
			rows[row.name] = append(rows[row.name], row)
		}
		return rows
	}
	findRowByPath := func(rows []doctorMCPConfig, targetPath string) (doctorMCPConfig, bool) {
		for _, r := range rows {
			if r.path == targetPath {
				return r, true
			}
		}
		return doctorMCPConfig{}, false
	}

	doctorRows := indexDoctorRows()

	var mcpCount int
	var withoutMCP []string
	for _, d := range descs {
		specs := d.AllMCPSpecs("/bin/deja")
		if len(specs) == 0 {
			withoutMCP = append(withoutMCP, d.Name)
			continue
		}
		mcpCount++
		rows := doctorRows[d.Name]
		if len(rows) != len(specs) {
			t.Fatalf("descriptor %q doctorMCPConfigs row count = %d, want %d", d.Name, len(rows), len(specs))
		}
		for i, spec := range specs {
			switch spec.(type) {
			case *harness.JSONMCPSpec, *harness.TOMLMCPSpec, *harness.YAMLSectionSpec, *harness.FileAssetSpec, *harness.CustomSpec:
			default:
				t.Fatalf("descriptor %q MCPSpec[%d] returned unsupported type %T", d.Name, i, spec)
			}
			if rows[i].path != spec.TargetPath() {
				t.Errorf("doctorMCPConfigs[%q][%d].path = %q, want %q", d.Name, i, rows[i].path, spec.TargetPath())
			}
		}
		if _, err := wireRegisteredMCP(d.Name, "/bin/deja", false); err != nil {
			t.Fatalf("wireRegisteredMCP(%q, install): %v", d.Name, err)
		}
		wiredRows := indexDoctorRows()[d.Name]
		for _, spec := range specs {
			pr, err := spec.Probe()
			if err != nil || !pr.Wired {
				t.Fatalf("%s Probe after wire = (%+v, %v), want Wired=true", d.Name, pr, err)
			}
			row, hasRow := findRowByPath(wiredRows, spec.TargetPath())
			if !hasRow {
				t.Fatalf("%s doctorMCPConfigs after wire missing path %q (have %v)", d.Name, spec.TargetPath(), wiredRows)
			}
			if !row.wired(spec.TargetPath()) {
				t.Errorf("%s doctorRow.wired(%q) = false after wire", d.Name, spec.TargetPath())
			}
		}
		if _, err := wireRegisteredMCP(d.Name, "/bin/deja", true); err != nil {
			t.Fatalf("wireRegisteredMCP(%q, uninstall): %v", d.Name, err)
		}
		unwiredRows := indexDoctorRows()[d.Name]
		for _, spec := range specs {
			pr, err := spec.Probe()
			if err != nil || pr.Wired {
				t.Fatalf("%s Probe after unwire = (%+v, %v), want Wired=false", d.Name, pr, err)
			}
			row, hasRow := findRowByPath(unwiredRows, spec.TargetPath())
			if !hasRow {
				t.Fatalf("%s doctorMCPConfigs after unwire missing path %q", d.Name, spec.TargetPath())
			}
			if row.wired(spec.TargetPath()) {
				t.Errorf("%s doctorRow.wired(%q) = true after unwire", d.Name, spec.TargetPath())
			}
		}
	}
	if mcpCount != 50 {
		t.Fatalf("registered MCPSpec count = %d, want 50", mcpCount)
	}
	slices.Sort(withoutMCP)
	if !slices.Equal(withoutMCP, []string{"aider"}) {
		t.Fatalf("descriptors without MCP specs = %v, want [aider]", withoutMCP)
	}

	t.Run("spec-probe-without-exe-has-no-disk-side-effects", func(t *testing.T) {
		hermeticEnv(t)
		for _, d := range harnessRegistry().Descriptors() {
			_ = d.AllMCPSpecs("")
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
			t.Fatalf("AllMCPSpecs(\"\") wrote files under HOME: %v", created)
		}
	})

	separateStoreTargets := []string{
		"codebuddy", "workbuddy", "devin", "omnigent", "orca",
		"senpi", "kimchi", "codewhale", "junie", "jetbrains",
		"gjc", "clawcode", "ante",
		"amp", "prime", "mcode", "trae", "goose", "cherrystudio", "kiro", "windsurf", "crush",
		"continue", "trae-ide", "mimo", "zed", "kilocode", "reasonix",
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

func TestCustomBridgeAndRegistryEdgeCases(t *testing.T) {
	hermeticEnv(t)

	if _, err := runCustomSpec(nil, false); err == nil {
		t.Fatal("runCustomSpec(nil, false) succeeded, want error")
	}
	boom := errors.New("boom")
	failingSpec := &harness.CustomSpec{
		HarnessName: "failing",
		Path:        filepath.Join(t.TempDir(), "mcp.json"),
		ProbeFn:     func(string) (harness.ProbeResult, error) { return harness.ProbeResult{}, boom },
		WireFn:      func() (harness.WireResult, error) { return harness.WireResult{}, boom },
		UnwireFn:    func() (harness.UnwireResult, error) { return harness.UnwireResult{}, boom },
	}
	if _, err := runCustomSpec(failingSpec, false); !errors.Is(err, boom) {
		t.Fatalf("runCustomSpec wire error = %v, want %v", err, boom)
	}
	if _, err := runCustomSpec(failingSpec, true); !errors.Is(err, boom) {
		t.Fatalf("runCustomSpec unwire error = %v, want %v", err, boom)
	}
	if probeDoctorCustomWired(nil, "/tmp/x") {
		t.Fatal("probeDoctorCustomWired(nil) = true, want false")
	}
	if got := probeDoctorCustomKeys(nil, "/tmp/x"); got != nil {
		t.Fatalf("probeDoctorCustomKeys(nil) = %v, want nil", got)
	}
	if got := probeDoctorCustomKeys(failingSpec, failingSpec.Path); got != nil {
		t.Fatalf("probeDoctorCustomKeys(failing) = %v, want nil", got)
	}

	wrappedErrSpec := customMCPSpec(
		"wrapped",
		func() string { return failingSpec.Path },
		func(string) bool { return false },
		nil,
		func(string, bool) (installResult, error) { return installResult{}, boom },
	)("/bin/deja")
	if _, err := wrappedErrSpec.Wire(); !errors.Is(err, boom) {
		t.Fatalf("customMCPSpec Wire() error = %v, want %v", err, boom)
	}
	if _, err := wrappedErrSpec.Unwire(); !errors.Is(err, boom) {
		t.Fatalf("customMCPSpec Unwire() error = %v, want %v", err, boom)
	}

	if _, err := wireRegisteredMCP("no-such-harness", "/bin/deja", false); err == nil {
		t.Fatal("wireRegisteredMCP(no-such-harness) succeeded, want error")
	}
	if _, err := wireRegisteredMCP("aider", "/bin/deja", false); err == nil {
		t.Fatal("wireRegisteredMCP(aider) succeeded, want error")
	}

	for _, e := range traeIDEEditions {
		if err := os.MkdirAll(filepath.Join(e.userDir(), "globalStorage"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := wireRegisteredMCP("trae-ide", "/bin/deja", false); err != nil {
		t.Fatalf("wireRegisteredMCP(trae-ide, multi): %v", err)
	}
	for _, e := range traeIDEEditions {
		if _, err := os.Stat(e.mcpPath()); err != nil {
			t.Fatalf("missing trae-ide mcp path %s: %v", e.mcpPath(), err)
		}
	}
	secondMCP := traeIDEEditions[1].mcpPath()
	if err := os.Remove(secondMCP); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secondMCP, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := wireRegisteredMCP("trae-ide", "/bin/deja", false); err == nil {
		t.Fatal("wireRegisteredMCP(trae-ide) with unwritable second target succeeded, want error")
	}

	mustPanic := func(label string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s did not panic", label)
			}
		}()
		fn()
	}
	mustPanic("doctorMCPRows(unknown)", func() { _ = doctorMCPRows("no-such-harness") })
	mustPanic("doctorMCPRows(aider)", func() { _ = doctorMCPRows("aider") })
	mustPanic("doctorMCPRowForSpec(nil)", func() { _ = doctorMCPRowForSpec(harness.Descriptor{Name: "x"}, nil) })
}
