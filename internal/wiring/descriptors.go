package wiring

import (
	"errors"
	"fmt"
	"slices"

	"github.com/vshulcz/deja-vu/internal/harness"
)

// Result describes the outcome of wiring or unwiring a single target file.
type Result struct {
	Path   string
	Action string
	Note   string
	Also   []string
}

// Touched returns every path affected by this result.
func (r Result) Touched() []string {
	return append([]string{r.Path}, r.Also...)
}

// JoinNotesWith joins non-empty notes with sep.
func JoinNotesWith(sep string, notes ...string) string {
	out := ""
	for _, n := range notes {
		if n == "" {
			continue
		}
		if out != "" {
			out += sep
		}
		out += n
	}
	return out
}

// TargetDescriptor is a declarative descriptor for a harness wiring target.
type TargetDescriptor struct {
	Name         string
	BlockKey     string
	HasAuto      bool
	ConfigPath   func() string
	AppSentinels func() []string
	MCPSpec      func(exe string) harness.Spec
	MCPSpecs     func(exe string) []harness.Spec
}

// AllMCPSpecs returns the declarative MCP specs for this descriptor.
func (d TargetDescriptor) AllMCPSpecs(exe string) []harness.Spec {
	if d.MCPSpecs != nil {
		return d.MCPSpecs(exe)
	}
	if d.MCPSpec != nil {
		if s := d.MCPSpec(exe); s != nil {
			return []harness.Spec{s}
		}
	}
	return nil
}

// JSONMCPRunnerHooks supplies run-level side effects and note formatters when
// executing a harness.JSONMCPSpec.
type JSONMCPRunnerHooks struct {
	Ops          *harness.Ops
	ReplacedNote func(prev, entry any) string
}

// RunJSONSpec wires or unwires a single harness.JSONMCPSpec and returns a
// wiring.Result with user-facing notes populated.
func RunJSONSpec(spec *harness.JSONMCPSpec, uninstall, skippingMCP bool, hooks JSONMCPRunnerHooks) (Result, error) {
	if spec == nil {
		return Result{}, errors.New("missing JSON MCP spec")
	}
	cp := *spec
	if cp.Ops == nil && hooks.Ops != nil {
		cp.Ops = hooks.Ops
	}
	if cp.EntryKey == "" {
		cp.EntryKey = "deja"
	}
	if uninstall || skippingMCP {
		ures, err := cp.Unwire()
		if err != nil {
			return Result{}, err
		}
		if !uninstall && skippingMCP && ures.Action == harness.ActionUnchanged {
			return Result{}, nil
		}
		path := ures.Path
		if path == "" {
			path = cp.TargetPath()
		}
		note := ures.Note
		if note == "" {
			note = LeftNamedDejaEntriesNote(ures.LeftKeys)
		}
		return Result{
			Path:   path,
			Action: ures.Action,
			Note:   note,
		}, nil
	}
	wres, err := cp.Wire()
	if err != nil {
		return Result{}, err
	}
	path := wres.Path
	if path == "" {
		path = cp.TargetPath()
	}
	note := wres.Note
	if note == "" {
		if hooks.ReplacedNote != nil {
			entry := wres.Entry
			if entry == nil {
				entry = cp.Entry
			}
			note = hooks.ReplacedNote(wres.PrevEntry, entry)
		}
		if wres.PreservedDisabled {
			if note != "" {
				note += "; "
			}
			note += SwitchedOffNote
		}
		note = WithOtherDejaNames(note, wres.LeftKeys)
	}
	return Result{
		Path:   path,
		Action: wres.Action,
		Note:   note,
	}, nil
}

// WireRegisteredJSONMCP looks up name in reg and runs all of its registered
// JSONMCPSpec entries.
func WireRegisteredJSONMCP(reg *harness.Registry, name, exe string, uninstall, skippingMCP bool, hooks JSONMCPRunnerHooks) (Result, error) {
	if reg == nil {
		return Result{}, errors.New("missing harness registry")
	}
	d, ok := reg.Lookup(name)
	if !ok {
		return Result{}, fmt.Errorf("harness %q has no registered MCP spec", name)
	}
	specExe := exe
	if uninstall {
		specExe = ""
	}
	specs := d.AllMCPSpecs(specExe)
	if len(specs) == 0 {
		return Result{}, fmt.Errorf("harness %q has no registered MCP spec", name)
	}
	results := make([]Result, 0, len(specs))
	for _, spec := range specs {
		js, ok := spec.(*harness.JSONMCPSpec)
		if !ok {
			return Result{}, fmt.Errorf("harness %q MCP spec has unsupported type %T", name, spec)
		}
		res, err := RunJSONSpec(js, uninstall, skippingMCP, hooks)
		if err != nil {
			return Result{}, err
		}
		results = append(results, res)
	}
	if len(results) == 1 {
		return results[0], nil
	}
	out := results[len(results)-1]
	for _, r := range results {
		if r.Path != "" && r.Action != harness.ActionUnchanged {
			out = r
			break
		}
	}
	for _, r := range results {
		if r.Path != "" && r.Path != out.Path && !slices.Contains(out.Also, r.Path) {
			out.Also = append(out.Also, r.Path)
		}
	}
	return out, nil
}
