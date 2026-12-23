package harness

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
)

var _ Spec = (*JSONMCPSpec)(nil)

// JSONMCPSpec manages a JSON or JSONC MCP server entry inside a nested object
// path (e.g. "mcpServers" or "mcp.servers").
type JSONMCPSpec struct {
	HarnessName             string
	Path                    string
	PathFn                  func() string
	WritePathFn             func() string
	BlockKey                string
	FallbackBlockKeys       []string
	RefuseConflictingBlocks bool
	ConflictError           error
	SeedEmptyDoc            []byte
	NestedServersKey        string
	EntryKey                string
	LegacyEntryKeys         []string
	Entry                   map[string]any
	DefaultEntryFields      map[string]any
	IgnoreSwitchOff         bool
	StrictJSON              bool
	DropEmptyBlock          bool
	DisableRawFallback      bool
	SuppressDupes           bool
	EditText                func(old []byte, uninstall bool) (next []byte, note string, handled bool, err error)
	Ops                     *Ops

	mem *memoryState
}

type jsonBlockTarget struct {
	blockPath string
	block     map[string]any
	chain     []jsonChainFrame
}

func (s *JSONMCPSpec) parseRoot(raw []byte) (map[string]any, error) {
	if s.StrictJSON {
		return parseStrictJSONObject(raw)
	}
	return parseJSONObject(raw)
}

// Name returns the harness name.
func (s *JSONMCPSpec) Name() string {
	return s.HarnessName
}

// TargetPath returns the config file path, evaluating PathFn when set.
func (s *JSONMCPSpec) TargetPath() string {
	if s.PathFn != nil {
		return s.PathFn()
	}
	return s.Path
}

func (s *JSONMCPSpec) writePath() string {
	if s.WritePathFn != nil {
		return s.WritePathFn()
	}
	return s.TargetPath()
}

// Detect reports whether the target config file exists on disk.
func (s *JSONMCPSpec) Detect() (DetectResult, error) {
	return detectPath(s.TargetPath())
}

func (s *JSONMCPSpec) blockPath() string {
	if strings.TrimSpace(s.BlockKey) == "" {
		return "mcpServers"
	}
	return s.BlockKey
}

func (s *JSONMCPSpec) primaryKey() string {
	if strings.TrimSpace(s.EntryKey) == "" {
		return "deja"
	}
	return s.EntryKey
}

func (s *JSONMCPSpec) resolveBlock(root map[string]any, blockPath, target string, allowNull bool) (jsonBlockTarget, error) {
	block, chain, err := lookupJSONBlock(root, blockPath, false, allowNull, nil, target)
	if err != nil {
		return jsonBlockTarget{}, err
	}
	return jsonBlockTarget{blockPath: blockPath, block: block, chain: chain}, nil
}

func (s *JSONMCPSpec) resolveBlocks(ops resolvedOps, root map[string]any, target string, allowNull, optional bool) (jsonBlockTarget, []jsonBlockTarget, bool, error) {
	bp := s.blockPath()
	var primary jsonBlockTarget
	var err error
	if optional {
		b, c := lookupJSONBlockOptional(root, bp, allowNull, target)
		primary = jsonBlockTarget{blockPath: bp, block: b, chain: c}
	} else {
		primary, err = s.resolveBlock(root, bp, target, allowNull)
		if err != nil {
			return jsonBlockTarget{}, nil, false, err
		}
	}
	if primary.block != nil && s.NestedServersKey != "" {
		if sub, ok := nestedJSONBlock(ops, primary.block, s.primaryKey(), s.NestedServersKey); ok {
			nestedPath := bp + "." + s.NestedServersKey
			chain := append(slices.Clone(primary.chain), jsonChainFrame{
				parent: primary.block,
				key:    s.NestedServersKey,
				path:   nestedPath,
				obj:    sub,
			})
			primary = jsonBlockTarget{blockPath: nestedPath, block: sub, chain: chain}
		}
	}

	candidates := []jsonBlockTarget{primary}
	nonNil := 0
	if primary.block != nil {
		nonNil++
	}
	for _, fb := range s.FallbackBlockKeys {
		var cand jsonBlockTarget
		if optional {
			b, c := lookupJSONBlockOptional(root, fb, allowNull, target)
			cand = jsonBlockTarget{blockPath: fb, block: b, chain: c}
		} else {
			cand, err = s.resolveBlock(root, fb, target, allowNull)
			if err != nil {
				return jsonBlockTarget{}, nil, false, err
			}
		}
		if cand.block != nil {
			nonNil++
		}
		candidates = append(candidates, cand)
	}
	return primary, candidates, s.RefuseConflictingBlocks && nonNil > 1, nil
}

func (s *JSONMCPSpec) conflictErr(target string) error {
	if s.ConflictError != nil {
		return s.ConflictError
	}
	return fmt.Errorf("%s: conflicting %s and fallback blocks (%v)", target, s.blockPath(), s.FallbackBlockKeys)
}

// Probe parses the JSON/JSONC file and inspects deja MCP server entries.
func (s *JSONMCPSpec) Probe() (ProbeResult, error) {
	ops := resolveOps(s.Ops, &s.mem)
	target := s.TargetPath()
	det, err := detectPath(target)
	if err != nil {
		return ProbeResult{Path: target}, err
	}
	res := ProbeResult{Path: target, Present: det.Present}
	if !det.Present {
		return res, nil
	}
	old, err := ops.readConfig(target)
	if err != nil {
		return ProbeResult{Path: target, Present: true}, ops.formatErr(target, err)
	}
	if len(bytes.TrimSpace(old)) == 0 {
		return res, nil
	}
	root, err := s.parseRoot(old)
	if err != nil {
		return ProbeResult{Path: target, Present: true}, ops.formatErr(target, err)
	}
	_, candidates, conflicting, err := s.resolveBlocks(ops, root, target, true, false)
	if err != nil {
		return ProbeResult{Path: target, Present: true}, wrapJSONErr(ops, target, err)
	}
	if conflicting {
		return res, nil
	}
	seenKeys := map[string]bool{}
	seenFlags := map[string]bool{}
	for _, cand := range candidates {
		if cand.block == nil {
			continue
		}
		for _, k := range findJSONProbeKeys(ops, s.primaryKey(), s.LegacyEntryKeys, cand.block) {
			if !seenKeys[k] {
				seenKeys[k] = true
				res.DejaKeys = append(res.DejaKeys, k)
			}
			for _, f := range jsonEntryDisabledFlags(cand.block[k]) {
				if !seenFlags[f] {
					seenFlags[f] = true
					res.Disabled = true
					res.DisabledFor = append(res.DisabledFor, f)
				}
			}
		}
	}
	res.Wired = len(res.DejaKeys) > 0
	return res, nil
}

// Wire writes or updates the deja MCP entry in the JSON/JSONC config.
func (s *JSONMCPSpec) Wire() (WireResult, error) {
	ops := resolveOps(s.Ops, &s.mem)
	target := s.writePath()
	old, err := ops.readConfig(target)
	if err != nil {
		return WireResult{}, ops.formatErr(target, err)
	}
	if s.EditText != nil {
		next, note, handled, editErr := s.EditText(old, false)
		if editErr != nil {
			return WireResult{}, ops.formatErr(target, editErr)
		}
		if handled {
			action, writeErr := ops.writeConfig(target, old, next)
			if writeErr != nil {
				return WireResult{}, ops.formatErr(target, writeErr)
			}
			return WireResult{Path: target, Action: action, Note: note}, nil
		}
	}

	parseSrc := old
	if len(bytes.TrimSpace(old)) == 0 && len(s.SeedEmptyDoc) > 0 {
		parseSrc = s.SeedEmptyDoc
	}
	useJSONC := !s.StrictJSON && len(bytes.TrimSpace(parseSrc)) > 0 && isJSONC(parseSrc)
	root, err := s.parseRoot(parseSrc)
	if err != nil {
		return WireResult{}, ops.formatErr(target, err)
	}
	primary, candidates, conflicting, err := s.resolveBlocks(ops, root, target, !useJSONC, false)
	if err != nil {
		return WireResult{}, wrapJSONErr(ops, target, err)
	}
	if conflicting {
		return WireResult{}, s.conflictErr(target)
	}
	chosen := primary
	if chosen.block == nil && s.RefuseConflictingBlocks {
		for _, cand := range candidates[1:] {
			if cand.block != nil {
				chosen = cand
				break
			}
		}
	}
	blockPath := chosen.blockPath
	existingBlock := chosen.block
	chain := chosen.chain

	activeKey, adoptedKey, leftKeys := resolveJSONTargetKey(ops, target, blockPath, s.primaryKey(), existingBlock)

	var existingEntry any
	if existingBlock != nil {
		existingEntry = existingBlock[activeKey]
	}
	merged, preserved, disabledFor := mergeJSONEntry(ops, existingEntry, s.Entry, s.IgnoreSwitchOff, s.DefaultEntryFields, !useJSONC)

	var next []byte
	if useJSONC {
		if existingBlock == nil {
			recordMissingJSONCBlocks(ops, target, blockPath, len(chain))
		}
		if ops.ops != nil && ops.ops.EditJSONC != nil {
			next, err = ops.ops.EditJSONC(parseSrc, blockPath, activeKey, merged, false, len(splitDotPath(blockPath)))
		} else {
			next, err = setJSONCEntry(parseSrc, blockPath, activeKey, merged, func(bp string) {
				ops.recordBlockAdded(target, bp)
			})
		}
		if err != nil {
			return WireResult{}, ops.formatErr(target, err)
		}
	} else {
		var block map[string]any
		block, _, err = lookupJSONBlock(root, blockPath, true, true, &ops, target)
		if err != nil {
			return WireResult{}, wrapJSONErr(ops, target, err)
		}
		block[activeKey] = merged
		next, err = ops.marshalJSON(old, root)
		if err != nil {
			return WireResult{}, ops.formatErr(target, err)
		}
	}
	action, err := ops.writeConfig(target, old, next)
	if err != nil {
		return WireResult{}, ops.formatErr(target, err)
	}
	return WireResult{
		Path:              target,
		Action:            action,
		AdoptedKey:        adoptedKey,
		LeftKeys:          leftKeys,
		PreservedDisabled: preserved,
		DisabledFor:       disabledFor,
		PrevEntry:         existingEntry,
		Entry:             merged,
	}, nil
}

// Unwire removes the deja entry (and any adopted or legacy deja keys) from the config.
func (s *JSONMCPSpec) Unwire() (UnwireResult, error) {
	ops := resolveOps(s.Ops, &s.mem)
	target := s.writePath()
	old, err := ops.readConfig(target)
	if err != nil {
		return UnwireResult{}, ops.formatErr(target, err)
	}
	if s.EditText != nil {
		next, note, handled, editErr := s.EditText(old, true)
		if editErr != nil {
			return UnwireResult{}, ops.formatErr(target, editErr)
		}
		if handled {
			if len(bytes.TrimSpace(old)) == 0 && len(bytes.TrimSpace(next)) == 0 {
				return UnwireResult{Path: target, Action: ActionUnchanged, Note: note}, nil
			}
			action, writeErr := ops.writeConfig(target, old, next)
			if writeErr != nil {
				return UnwireResult{}, ops.formatErr(target, writeErr)
			}
			return UnwireResult{Path: target, Action: action, Note: note}, nil
		}
	}
	if len(bytes.TrimSpace(old)) == 0 {
		return UnwireResult{Path: target, Action: ActionUnchanged}, nil
	}
	useJSONC := !s.StrictJSON && isJSONC(old)
	root, err := s.parseRoot(old)
	if err != nil {
		return UnwireResult{}, ops.formatErr(target, err)
	}
	_, candidates, _, err := s.resolveBlocks(ops, root, target, !useJSONC, true)
	if err != nil {
		return UnwireResult{}, ops.formatErr(target, err)
	}

	curOld := old
	var removed []string
	var leftKeys []string
	var forgetBlocks []string
	var forgetAdopted []string
	seenLeft := map[string]bool{}
	for _, cand := range candidates {
		if cand.block == nil {
			continue
		}
		keysToRemove := collectRemoveKeys(ops, s.primaryKey(), s.LegacyEntryKeys, ops.adoptedKeys(target, cand.blockPath), cand.block)
		for _, lk := range findRemainingJSONDejaKeys(ops, cand.block, keysToRemove) {
			if !seenLeft[lk] {
				seenLeft[lk] = true
				leftKeys = append(leftKeys, lk)
			}
		}
		if len(keysToRemove) == 0 {
			forgetAdopted = append(forgetAdopted, cand.blockPath)
			continue
		}
		if useJSONC {
			var blockRemoved []string
			if ops.ops != nil && ops.ops.EditJSONC != nil {
				curOld, blockRemoved, err = unwireJSONCWithHook(
					ops,
					target,
					cand.blockPath,
					curOld,
					cand.block,
					cand.chain,
					keysToRemove,
					func(bp string) { forgetBlocks = append(forgetBlocks, bp) },
				)
			} else {
				curOld, blockRemoved, err = removeJSONCKeys(
					curOld,
					cand.blockPath,
					keysToRemove,
					func(bp string) bool { return ops.wasBlockAdded(target, bp) },
					func(bp string) { forgetBlocks = append(forgetBlocks, bp) },
				)
			}
			if err != nil {
				return UnwireResult{}, ops.formatErr(target, err)
			}
			removed = append(removed, blockRemoved...)
		} else {
			for _, k := range keysToRemove {
				if _, ok := cand.block[k]; ok {
					delete(cand.block, k)
					removed = append(removed, k)
				}
			}
			collapseAddedJSONChain(cand.chain, &ops, target, s.DropEmptyBlock, func(bp string) {
				forgetBlocks = append(forgetBlocks, bp)
			})
		}
		forgetAdopted = append(forgetAdopted, cand.blockPath)
	}
	if len(removed) == 0 {
		for _, bp := range forgetAdopted {
			ops.forgetAdoptedKeys(target, bp)
		}
		return UnwireResult{Path: target, Action: ActionUnchanged, LeftKeys: leftKeys}, nil
	}
	next := curOld
	if !useJSONC {
		next, err = ops.marshalJSON(old, root)
		if err != nil {
			return UnwireResult{}, ops.formatErr(target, err)
		}
	}
	action, err := ops.writeConfig(target, old, next)
	if err != nil {
		return UnwireResult{}, ops.formatErr(target, err)
	}
	for _, bp := range forgetBlocks {
		ops.forgetBlockAdded(target, bp)
	}
	for _, bp := range forgetAdopted {
		ops.forgetAdoptedKeys(target, bp)
	}
	return UnwireResult{
		Path:        target,
		Action:      action,
		RemovedKeys: removed,
		LeftKeys:    leftKeys,
	}, nil
}
