package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/vshulcz/deja-vu/internal/wiring"
)

// removingWiring is set for the length of an uninstall run. Thirty-seven call
// sites write configs through writeIfChanged, and on the uninstall path each
// one computes "the file without deja in it" â€” which, for a file that does not
// exist, is an empty config it then creates (#676). The flag is process-wide
// because the command is: one run, one direction.
var removingWiring bool

// removingTargets names the targets the current uninstall run is removing.
var removingTargets map[string]bool

// forceGuidance is set by `deja install --force`: replace a skill deja can see
// has been edited since it wrote it.
var forceGuidance bool

// skippingGuidance is set by `deja install --no-guidance` for the length of the
// run.
var skippingGuidance bool

// createdDirsByThisRun collects the directories this process had to make.
var createdDirsByThisRun []string

// createdByThisRun collects the configs this process created.
var createdByThisRun []string

// evalSymlinks is filepath.EvalSymlinks for the lookups that run once per
// recorded file, swappable so a test can count them.
var evalSymlinks = filepath.EvalSymlinks

var utf8BOM = wiring.UTF8BOM

func cmdWiringIO() *wiring.ConfigIO {
	return &wiring.ConfigIO{
		Removing:                        removingWiring,
		DryRun:                          installDryRun,
		EvalSymlinks:                    evalSymlinks,
		ReadFileBytes:                   installReadFile,
		RemoveFile:                      installRemove,
		RecordStep:                      recordInstallStep,
		PreviewWrite:                    previewWrite,
		RememberRead:                    rememberRead,
		ForgetRead:                      forgetRead,
		ChangedSinceRead:                changedSinceRead,
		BeforeConfigReplace:             beforeConfigReplace,
		NoteRunWrite:                    noteRunWrite,
		RememberSnapshot:                rememberSnapshot,
		SnapshotTaken:                   snapshotTaken,
		OwnSnapshot:                     ownSnapshot,
		WiringCreated:                   wiringCreated,
		DirWiringCreated:                dirWiringCreated,
		TrackCreatedFile:                func(p string) { createdByThisRun = append(createdByThisRun, p) },
		TrackCreatedDir:                 func(d string) { createdDirsByThisRun = append(createdDirsByThisRun, d) },
		HasCreatedDir:                   func(d string) bool { return slices.Contains(createdDirsByThisRun, d) },
		CreatedFiles:                    func() []string { return createdByThisRun },
		YAMLWriteBreaks:                 yamlWriteBreaks,
		SnapshotIfOnlyEmptyBlocksDiffer: snapshotIfOnlyEmptyBlocksDiffer,
		DecodeJSONCExact:                decodeJSONCExact,
		JSONCommentText:                 jsonCommentText,
		MentionsDeja:                    snapshotHoldsDejaWiring,
		HoldsForeignDejaEntry:           holdsForeignDejaEntry,
	}
}

func pruneGuidanceDirs(path string) {
	cmdWiringIO().PruneGuidanceDirs(path)
}

func isRealDir(p string) bool {
	return wiring.IsRealDir(p)
}

func pruneCreatedDir(dir string) {
	cmdWiringIO().PruneCreatedDir(dir)
}

func noteCreatedDirs(dir string) {
	cmdWiringIO().NoteCreatedDirs(dir)
}

func backupOnce(path string) (bool, error) {
	return cmdWiringIO().BackupOnce(path)
}

func backupOnceUnlessCreated(path string) (bool, error) {
	return cmdWiringIO().BackupOnceUnlessCreated(path)
}

func configParseError(path string, err error) error {
	return wiring.ConfigParseError(path, err)
}

func mcpBlock(root map[string]any, key, path string) (map[string]any, bool, error) {
	return wiring.MCPBlock(root, key, path)
}

func snapshotIfSameJSON(path string, old, next []byte) []byte {
	return cmdWiringIO().SnapshotIfSameJSON(path, old, next)
}

func decodeJSONExact(b []byte) (any, bool) {
	return wiring.DecodeJSONExact(b)
}

func dropOwnBackup(path string) {
	cmdWiringIO().DropOwnBackup(path)
}

func snapshotHoldsDejaWiring(b []byte) bool {
	v, ok := decodeJSONCExact(bytes.TrimPrefix(b, utf8BOM))
	if !ok {
		return mentionsDeja(b)
	}
	out, err := json.MarshalIndent(withoutDejaListNames(v), "", " ")
	if err != nil {
		return mentionsDeja(b)
	}
	return mentionsDeja(out)
}

func withoutDejaListNames(v any) any {
	return wiring.WithoutDejaListNames(v)
}

func holdsForeignDejaEntry(b []byte) bool {
	v, ok := decodeJSONCExact(bytes.TrimPrefix(b, utf8BOM))
	if !ok {
		return holdsForeignTOMLDejaEntry(lfText(b))
	}
	var walk func(any) bool
	walk = func(v any) bool {
		switch t := v.(type) {
		case map[string]any:
			for k, c := range t {
				if e, ok := c.(map[string]any); ok && k == "deja" && foreignEntry(e) {
					return true
				}
				if walk(c) {
					return true
				}
			}
		case []any:
			if slices.ContainsFunc(t, walk) {
				return true
			}
		}
		return false
	}
	return walk(v)
}

func foreignEntry(e map[string]any) bool {
	return wiring.ForeignEntry(e, entryRunsDeja, entryCommandName, commandListRunsMCP)
}

func holdsForeignTOMLDejaEntry(s string) bool {
	lines := tomlCodeLines(s)
	for _, b := range tomlMCPBlocks(s) {
		if b.key == "deja" && tomlBlockIsForeign(lines, b) {
			return true
		}
	}
	return false
}

func tomlBlockIsForeign(lines []string, b tomlMCPBlock) bool {
	if tomlBlockRunsDeja(lines, b) {
		return false
	}
	command, url, mcp := false, false, false
	for i := b.start + 1; i < b.end; i++ {
		key, value, ok := tomlLineKeyValue(lines[i])
		if !ok {
			continue
		}
		switch key {
		case "url":
			url = true
		case "command", "args":
			command = command || key == "command"
			value, i = tomlArrayValue(lines, i, b.end, value)
			for _, w := range tomlStringValues(value) {
				mcp = mcp || w == "mcp"
			}
		}
	}
	return (url && !command) || (command && !mcp)
}

func mentionsDeja(b []byte) bool {
	for _, marker := range []string{
		"hook-prompt", "hook-context", "hook-tool", "hook-ext", "hook-goose", "hook-plan",
		"hook-precompact", "hook-antigravity", "hook-codewhale", "deja:", "\"deja\"", "deja-recall",
		zedServerID, dshBlockStart, "[mcp_servers.deja]", "aider-context.md",
	} {
		if bytes.Contains(b, []byte(marker)) {
			return true
		}
	}
	return linesRunDeja(b)
}

func linesRunDeja(b []byte) bool {
	return wiring.LinesRunDeja(b, dejaSubcommandInConfigs, hookTokenIsDejas)
}

var dejaSubcommandInConfigs = func() map[string]bool {
	m := map[string]bool{"statusline": true, "mcp": true}
	for name := range hookNames {
		m[name] = true
	}
	return m
}()

func lfText(b []byte) string {
	return wiring.LFText(b)
}

func matchLineEndings(old, next []byte) []byte {
	return wiring.MatchLineEndings(old, next)
}

func structurallyEmptyConfig(b []byte) bool {
	return wiring.StructurallyEmptyConfig(b)
}

func matchFinalNewline(old, next []byte) []byte {
	return wiring.MatchFinalNewline(old, next)
}

func readConfig(path string) ([]byte, error) {
	return cmdWiringIO().ReadConfig(path)
}

func matchByteOrderMark(old, next []byte) []byte {
	return wiring.MatchByteOrderMark(old, next)
}

func fileStartsWithBOM(path string) bool {
	return wiring.FileStartsWithBOM(path)
}

func configWritable(path string) error {
	return wiring.ConfigWritable(path)
}

func configCreatable(path string) error {
	return wiring.ConfigCreatableFor(path, installDryRun)
}

func writeIfChanged(path string, old, next []byte) (string, error) {
	return cmdWiringIO().WriteIfChanged(path, old, next)
}

// installWriteFile is the plain write a few install steps already made, held
// back under --dry-run like writeIfChanged. It lives here, beside it, because
// every caller was already on the atomicfile guard's allowlist (#6786).
func installWriteFile(path string, b []byte, perm os.FileMode) error {
	if !installDryRun {
		return os.WriteFile(path, b, perm)
	}
	old, err := installReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && bytes.Equal(old, b) {
		recordInstallStep("unchanged", path)
	} else {
		previewWrite(path, b, err != nil)
	}
	return nil
}
