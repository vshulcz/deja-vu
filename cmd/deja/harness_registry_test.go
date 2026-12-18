package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

func TestHarnessRegistryCoversAllInstallPresenceAndDoctorRows(t *testing.T) {
	hermeticEnv(t)

	reg := harnessRegistry()
	descs := reg.Descriptors()
	if len(descs) != 52 {
		t.Fatalf("len(harnessRegistry().Descriptors()) = %d, want 52", len(descs))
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
	if mcpCount != 51 {
		t.Fatalf("registered MCPSpec count = %d, want 51", mcpCount)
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
		"continue", "trae-ide", "mimo", "zed", "kilocode", "reasonix", "gigacode",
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

func TestAllRegisteredMCPSpecsRoundTripAndDeclarativeCoverage(t *testing.T) {
	hermeticEnv(t)

	prevReasonixCLI := reasonixCLI
	reasonixCLI = func() string { return "" }
	t.Cleanup(func() { reasonixCLI = prevReasonixCLI })

	descs := harnessRegistry().Descriptors()
	var customNames []string
	var mcpDescs []harness.Descriptor
	for _, d := range descs {
		specs := d.AllMCPSpecs("/bin/deja")
		if len(specs) == 0 {
			continue
		}
		mcpDescs = append(mcpDescs, d)
		for _, spec := range specs {
			if _, isCustom := spec.(*harness.CustomSpec); isCustom {
				customNames = append(customNames, d.Name)
				break
			}
		}
	}
	slices.Sort(customNames)
	if len(customNames) > 4 {
		t.Fatalf("CustomSpec count = %d (%v), want <= 4", len(customNames), customNames)
	}
	wantCustom := []string{"continue", "deepseek", "reasonix", "zcode"}
	if !slices.Equal(customNames, wantCustom) {
		t.Fatalf("CustomSpec harnesses = %v, want %v", customNames, wantCustom)
	}

	findDoctorRow := func(name, targetPath string) (doctorMCPConfig, bool) {
		for _, r := range doctorMCPRows(name) {
			if r.path == targetPath {
				return r, true
			}
		}
		return doctorMCPConfig{}, false
	}

	for _, d := range mcpDescs {
		t.Run("roundtrip/"+d.Name, func(t *testing.T) {
			if _, err := wireRegisteredMCP(d.Name, "/bin/deja", true); err != nil {
				t.Fatalf("initial unwire(%s): %v", d.Name, err)
			}
			res1, err := wireRegisteredMCP(d.Name, "/bin/deja", false)
			if err != nil {
				t.Fatalf("wire(%s): %v", d.Name, err)
			}
			if res1.Action == "unchanged" {
				t.Errorf("first wire(%s) Action = unchanged, want write/create/update", d.Name)
			}

			specs := d.AllMCPSpecs("/bin/deja")
			for _, spec := range specs {
				pr, probeErr := spec.Probe()
				if probeErr != nil || !pr.Wired {
					t.Fatalf("%s Probe after wire = (%+v, %v), want Wired=true", d.Name, pr, probeErr)
				}
				row, ok := findDoctorRow(d.Name, spec.TargetPath())
				if !ok || !row.wired(spec.TargetPath()) {
					t.Fatalf("%s doctor row missing or unwired at %s (found=%v)", d.Name, spec.TargetPath(), ok)
				}
			}

			res2, err := wireRegisteredMCP(d.Name, "/bin/deja", false)
			if err != nil {
				t.Fatalf("second wire(%s): %v", d.Name, err)
			}
			if _, isJSON := specs[0].(*harness.JSONMCPSpec); isJSON && res2.Action != "unchanged" {
				t.Errorf("second wire(%s) JSONMCPSpec Action = %q, want unchanged", d.Name, res2.Action)
			}

			if _, unwireErr := wireRegisteredMCP(d.Name, "/bin/deja", true); unwireErr != nil {
				t.Fatalf("unwire(%s): %v", d.Name, unwireErr)
			}
			for _, spec := range d.AllMCPSpecs("") {
				pr, probeErr := spec.Probe()
				if probeErr != nil || pr.Wired {
					t.Fatalf("%s Probe after unwire = (%+v, %v), want Wired=false", d.Name, pr, probeErr)
				}
				row, ok := findDoctorRow(d.Name, spec.TargetPath())
				if !ok || row.wired(spec.TargetPath()) {
					t.Fatalf("%s doctor row missing or still wired at %s after unwire (found=%v)", d.Name, spec.TargetPath(), ok)
				}
			}
		})
	}

	t.Run("multi-host/roo-kilocode-vscode", func(t *testing.T) {
		hermeticEnv(t)
		rootDir := t.TempDir()

		// Roo with 2 hosts.
		roo1 := filepath.Join(rootDir, "roo1")
		roo2 := filepath.Join(rootDir, "roo2")
		for _, r := range []string{roo1, roo2} {
			if err := os.MkdirAll(r, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("DEJA_ROO_ROOTS", strings.Join([]string{roo1, roo2}, string(os.PathListSeparator)))
		if _, err := installTarget("roo", "/bin/deja", false); err != nil {
			t.Fatalf("installTarget(roo): %v", err)
		}
		if rows := doctorMCPRows("roo"); len(rows) != 2 {
			t.Fatalf("len(doctorMCPRows(roo)) = %d, want 2", len(rows))
		} else {
			for _, r := range rows {
				if !r.wired(r.path) {
					t.Errorf("roo row %s not wired after install", r.path)
				}
				raw, err := os.ReadFile(r.path)
				if err != nil {
					t.Fatal(err)
				}
				var root map[string]map[string]map[string]any
				if err := json.Unmarshal(raw, &root); err != nil {
					t.Fatal(err)
				}
				if root["mcpServers"]["deja"]["alwaysAllow"] == nil {
					t.Errorf("roo %s missing alwaysAllow default: %s", r.path, raw)
				}
			}
		}
		if res2, err := installTarget("roo", "/bin/deja", false); err != nil || res2.Action != "unchanged" {
			t.Fatalf("second installTarget(roo) = (%+v, %v), want unchanged", res2, err)
		}
		if _, err := installTarget("roo", "/bin/deja", true); err != nil {
			t.Fatalf("uninstall(roo): %v", err)
		}

		// Kilo Code with 2 IDE hosts + 1 CLI host.
		kilo1 := filepath.Join(rootDir, "kilo1")
		kilo2 := filepath.Join(rootDir, "kilo2")
		for _, k := range []string{kilo1, kilo2} {
			if err := os.MkdirAll(k, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("DEJA_KILO_ROOTS", strings.Join([]string{kilo1, kilo2}, string(os.PathListSeparator)))
		if _, err := installKilocodeMCP("/bin/deja", false); err != nil {
			t.Fatalf("installKilocodeMCP: %v", err)
		}
		if rows := doctorMCPRows("kilocode"); len(rows) != 3 {
			t.Fatalf("len(doctorMCPRows(kilocode)) = %d, want 3 (2 IDE + 1 CLI)", len(rows))
		} else {
			for _, r := range rows {
				if !r.wired(r.path) {
					t.Errorf("kilocode row %s not wired after install", r.path)
				}
			}
		}
		if res2, err := installKilocodeMCP("/bin/deja", false); err != nil || res2.Action != "unchanged" {
			t.Fatalf("second installKilocodeMCP = (%+v, %v), want unchanged", res2, err)
		}
		if _, err := installKilocodeMCP("/bin/deja", true); err != nil {
			t.Fatalf("uninstall kilocode MCP: %v", err)
		}

		// VS Code with 2 User directories.
		vs1 := filepath.Join(rootDir, "vs1")
		vs2 := filepath.Join(rootDir, "vs2")
		for _, v := range []string{vs1, vs2} {
			if err := os.MkdirAll(v, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("DEJA_VSCODE_USER_DIRS", strings.Join([]string{vs1, vs2}, string(os.PathListSeparator)))
		if _, err := installVSCodeMCP("/bin/deja", false); err != nil {
			t.Fatalf("installVSCodeMCP: %v", err)
		}
		if rows := doctorMCPRows("vscode"); len(rows) != 2 {
			t.Fatalf("len(doctorMCPRows(vscode)) = %d, want 2", len(rows))
		} else {
			for _, r := range rows {
				if !r.wired(r.path) {
					t.Errorf("vscode row %s not wired after install", r.path)
				}
			}
		}
		if res2, err := installVSCodeMCP("/bin/deja", false); err != nil || res2.Action != "unchanged" {
			t.Fatalf("second installVSCodeMCP = (%+v, %v), want unchanged", res2, err)
		}
		if _, err := installVSCodeMCP("/bin/deja", true); err != nil {
			t.Fatalf("uninstall vscode MCP: %v", err)
		}
	})
}

func TestNilPathFnMCPSpecGuards(t *testing.T) {
	if spec := kilocodeCLIMCPSpec(nil, ""); spec == nil || spec.Path != "" {
		t.Fatalf("kilocodeCLIMCPSpec(nil, \"\") = %+v, want non-nil spec with empty Path", spec)
	}
	if wired := doctorKilocodeWired(filepath.Join(t.TempDir(), "missing.json")); wired {
		t.Fatal("doctorKilocodeWired on missing file reported true")
	}
	if spec := stdJSONMCPSpec("test-std", "mcpServers", nil)(""); spec == nil {
		t.Fatal("stdJSONMCPSpec(..., nil) returned nil")
	}
	if spec := stdioJSONMCPSpec("test-stdio", "mcpServers", nil)(""); spec == nil {
		t.Fatal("stdioJSONMCPSpec(..., nil) returned nil")
	}
}
