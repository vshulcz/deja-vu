package harness_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
)

func testCustomJSONSpec(name, staticPath string, pathFn func() string, exe string) *harness.CustomSpec {
	var spec *harness.CustomSpec
	spec = &harness.CustomSpec{
		HarnessName:   name,
		Path:          staticPath,
		PathFn:        pathFn,
		HasDupesProbe: true,
		ProbeFn: func(p string) (harness.ProbeResult, error) {
			b, err := os.ReadFile(p)
			if err != nil {
				if os.IsNotExist(err) {
					return harness.ProbeResult{Path: p}, nil
				}
				return harness.ProbeResult{Path: p}, err
			}
			var root map[string]any
			if err := json.Unmarshal(b, &root); err != nil {
				return harness.ProbeResult{Path: p, Present: true}, err
			}
			m, _ := root["mcpServers"].(map[string]any)
			var keys []string
			for k, v := range m {
				em, _ := v.(map[string]any)
				if k == "deja" || (em != nil && em["command"] == "/usr/local/bin/deja") {
					keys = append(keys, k)
				}
			}
			return harness.ProbeResult{
				Path:     p,
				Present:  true,
				Wired:    len(keys) > 0,
				DejaKeys: keys,
			}, nil
		},
		WireFn: func() (harness.WireResult, error) {
			p := spec.TargetPath()
			_, err := os.Stat(p)
			if err == nil {
				return harness.WireResult{Path: p, Action: harness.ActionUnchanged}, nil
			}
			if !os.IsNotExist(err) {
				return harness.WireResult{Path: p}, err
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return harness.WireResult{Path: p}, err
			}
			body := `{"mcpServers":{"deja":{"command":"` + exe + `"}}}` + "\n"
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				return harness.WireResult{Path: p}, err
			}
			return harness.WireResult{Path: p, Action: harness.ActionWrote}, nil
		},
		UnwireFn: func() (harness.UnwireResult, error) {
			p := spec.TargetPath()
			err := os.Remove(p)
			if os.IsNotExist(err) {
				return harness.UnwireResult{Path: p, Action: harness.ActionUnchanged}, nil
			}
			if err != nil {
				return harness.UnwireResult{Path: p}, err
			}
			return harness.UnwireResult{Path: p, Action: harness.ActionRemoved, RemovedKeys: []string{"deja"}}, nil
		},
	}
	return spec
}

func TestCustomSpecPathDetectAndErrors(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "a.json")
	dyn := testCustomJSONSpec("dyn", "", func() string { return current }, "/usr/local/bin/deja")
	if got := dyn.TargetPath(); got != current {
		t.Fatalf("TargetPath() = %q, want %q", got, current)
	}
	current = filepath.Join(dir, "b.json")
	if got := dyn.TargetPath(); got != current {
		t.Fatalf("TargetPath() after update = %q, want %q", got, current)
	}
	if !dyn.HasDupesProbe {
		t.Fatal("HasDupesProbe = false, want true")
	}

	customDetectErr := errors.New("custom detect boom")
	override := &harness.CustomSpec{
		HarnessName: "override",
		Path:        filepath.Join(dir, "c.json"),
		DetectFn: func(p string) (harness.DetectResult, error) {
			return harness.DetectResult{Path: p, Present: true}, customDetectErr
		},
		ProbeFn: func(string) (harness.ProbeResult, error) {
			return harness.ProbeResult{Wired: true}, nil
		},
		WireFn: func() (harness.WireResult, error) {
			return harness.WireResult{Action: harness.ActionWrote}, nil
		},
		UnwireFn: func() (harness.UnwireResult, error) {
			return harness.UnwireResult{Action: harness.ActionRemoved}, nil
		},
	}
	if det, err := override.Detect(); !errors.Is(err, customDetectErr) || !det.Present {
		t.Fatalf("Detect() with DetectFn = (%+v, %v), want Present=true and customDetectErr", det, err)
	}
	probe, err := override.Probe()
	if err != nil || !probe.Wired || probe.Path != override.Path {
		t.Fatalf("Probe() fill path = (%+v, %v), want Path=%q Wired=true", probe, err, override.Path)
	}
	wireRes, err := override.Wire()
	if err != nil || wireRes.Path != override.Path {
		t.Fatalf("Wire() fill path = (%+v, %v), want Path=%q", wireRes, err, override.Path)
	}
	unwireRes, err := override.Unwire()
	if err != nil || unwireRes.Path != override.Path {
		t.Fatalf("Unwire() fill path = (%+v, %v), want Path=%q", unwireRes, err, override.Path)
	}

	empty := &harness.CustomSpec{HarnessName: "empty"}
	if _, err := empty.Detect(); err == nil || !strings.Contains(err.Error(), "TargetPath") {
		t.Fatalf("empty.Detect() = %v, want empty TargetPath error", err)
	}
	if _, err := empty.Probe(); err == nil {
		t.Fatal("nil ProbeFn succeeded, want error")
	}
	if _, err := empty.Wire(); err == nil {
		t.Fatal("nil WireFn succeeded, want error")
	}
	if _, err := empty.Unwire(); err == nil {
		t.Fatal("nil UnwireFn succeeded, want error")
	}
}

func TestDescriptorAllMCPSpecs(t *testing.T) {
	if got := (harness.Descriptor{Name: "aider"}).AllMCPSpecs("deja"); got != nil {
		t.Fatalf("empty descriptor AllMCPSpecs = %v, want nil", got)
	}

	single := harness.Descriptor{
		Name: "claude-code",
		MCPSpec: func(exe string) harness.Spec {
			return &harness.JSONMCPSpec{HarnessName: "claude-code", Path: "/tmp/mcp.json", Entry: map[string]any{"command": exe}}
		},
	}
	if specs := single.AllMCPSpecs("deja"); len(specs) != 1 || specs[0].Name() != "claude-code" {
		t.Fatalf("single AllMCPSpecs = %+v, want 1 claude-code spec", specs)
	}

	nilSingle := harness.Descriptor{
		Name:    "none",
		MCPSpec: func(string) harness.Spec { return nil },
		MCPSpecs: func(string) []harness.Spec {
			return []harness.Spec{
				nil,
				&harness.CustomSpec{HarnessName: "trae-ide", Path: "/tmp/one.json"},
				&harness.CustomSpec{HarnessName: "trae-ide", Path: "/tmp/two.json"},
			}
		},
	}
	specs := nilSingle.AllMCPSpecs("deja")
	if len(specs) != 2 || specs[0].TargetPath() != "/tmp/one.json" || specs[1].TargetPath() != "/tmp/two.json" {
		t.Fatalf("multi AllMCPSpecs = %+v, want 2 non-nil specs", specs)
	}
}
