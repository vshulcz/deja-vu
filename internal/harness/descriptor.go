package harness

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
)

// Descriptor binds a target name, its aliases, application-owned detection
// sentinels, and the declarative Specs it manages. Keeping AppSentinels separate
// from Spec.TargetPath ensures deja-created config files never make an absent
// harness look installed (#6016).
type Descriptor struct {
	Name         string
	Aliases      []string
	HasAutoAlias bool
	AppSentinels func() []string
	MCPSpec      func(exe string) Spec
	MCPSpecs     func(exe string) []Spec
	Specs        func() []Spec
}

// AllMCPSpecs returns all non-nil MCP specs declared by MCPSpec and MCPSpecs.
func (d Descriptor) AllMCPSpecs(exe string) []Spec {
	var out []Spec
	if d.MCPSpec != nil {
		if spec := d.MCPSpec(exe); spec != nil {
			out = append(out, spec)
		}
	}
	if d.MCPSpecs != nil {
		for _, spec := range d.MCPSpecs(exe) {
			if spec != nil {
				out = append(out, spec)
			}
		}
	}
	return out
}

// AppInstalled reports whether any application sentinel path returned by
// AppSentinels exists according to stat (defaulting to os.Stat when nil).
func (d Descriptor) AppInstalled(stat func(string) (os.FileInfo, error)) bool {
	if d.AppSentinels == nil {
		return false
	}
	if stat == nil {
		stat = os.Stat
	}
	for _, p := range d.AppSentinels() {
		if p == "" {
			continue
		}
		if _, err := stat(p); err == nil {
			return true
		}
	}
	return false
}

// Registry indexes harness Descriptors and their canonical aliases so target
// detection, alias resolution, MCP wiring, and doctor share one source of truth.
type Registry struct {
	descs   []Descriptor
	byName  map[string]int
	aliases map[string]string
}

// NewRegistry validates and indexes descs into a Registry.
func NewRegistry(descs ...Descriptor) (*Registry, error) {
	reg := &Registry{
		descs:   slices.Clone(descs),
		byName:  make(map[string]int, len(descs)),
		aliases: make(map[string]string),
	}
	for i, d := range reg.descs {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			return nil, fmt.Errorf("harness descriptor at index %d has empty name", i)
		}
		if _, dup := reg.byName[name]; dup {
			return nil, fmt.Errorf("duplicate harness descriptor name %q", name)
		}
		reg.descs[i].Name = name
		reg.descs[i].Aliases = slices.Clone(d.Aliases)
		reg.byName[name] = i
	}
	for _, d := range reg.descs {
		for _, rawAlias := range d.Aliases {
			alias := strings.TrimSpace(rawAlias)
			if alias == "" {
				return nil, fmt.Errorf("harness %q has empty alias", d.Name)
			}
			if _, collides := reg.byName[alias]; collides {
				return nil, fmt.Errorf("harness %q alias %q collides with canonical name", d.Name, alias)
			}
			if prev, dup := reg.aliases[alias]; dup {
				return nil, fmt.Errorf("duplicate alias %q on %q and %q", alias, prev, d.Name)
			}
			reg.aliases[alias] = d.Name
		}
	}
	return reg, nil
}

// MustRegistry constructs a Registry or panics if descriptor definitions conflict.
func MustRegistry(descs ...Descriptor) *Registry {
	reg, err := NewRegistry(descs...)
	if err != nil {
		panic(err)
	}
	return reg
}

// Descriptors returns a slice copy of all registered descriptors in declaration order.
func (r *Registry) Descriptors() []Descriptor {
	if r == nil {
		return nil
	}
	return slices.Clone(r.descs)
}

// Lookup resolves a canonical harness name or alias to its Descriptor.
func (r *Registry) Lookup(nameOrAlias string) (Descriptor, bool) {
	if r == nil {
		return Descriptor{}, false
	}
	if idx, ok := r.byName[nameOrAlias]; ok {
		return r.descs[idx], true
	}
	if canonical, ok := r.aliases[nameOrAlias]; ok {
		return r.descs[r.byName[canonical]], true
	}
	return Descriptor{}, false
}

// CanonicalName resolves a canonical harness name or alias to its canonical Name.
func (r *Registry) CanonicalName(nameOrAlias string) (string, bool) {
	d, ok := r.Lookup(nameOrAlias)
	if !ok {
		return "", false
	}
	return d.Name, true
}

// Aliases returns a copy of the alias-to-canonical-name mapping.
func (r *Registry) Aliases() map[string]string {
	if r == nil {
		return nil
	}
	return maps.Clone(r.aliases)
}

// InstallAliases returns alias mappings including "<alias>-auto" -> "<Name>-auto"
// for descriptors with HasAutoAlias set.
func (r *Registry) InstallAliases() map[string]string {
	if r == nil {
		return nil
	}
	out := make(map[string]string, len(r.aliases)*2)
	for _, d := range r.descs {
		for _, rawAlias := range d.Aliases {
			alias := strings.TrimSpace(rawAlias)
			if alias == "" {
				continue
			}
			out[alias] = d.Name
			if d.HasAutoAlias {
				out[alias+"-auto"] = d.Name + "-auto"
			}
		}
	}
	return out
}

// DetectedNames returns sorted canonical names whose application sentinel exists
// according to stat (defaulting to os.Stat when nil).
func (r *Registry) DetectedNames(stat func(string) (os.FileInfo, error)) []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, d := range r.descs {
		if d.AppInstalled(stat) {
			out = append(out, d.Name)
		}
	}
	sort.Strings(out)
	return out
}
