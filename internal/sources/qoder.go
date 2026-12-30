package sources

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// QoderConfigDir is the native Qoder CLI configuration directory. Qoder —
// Alibaba's AI IDE and CLI — writes Claude Code-shaped transcripts: the same
// <root>/projects/<flattened cwd>/<session uuid>.jsonl layout and the same
// per-line format (type, sessionId, parentUuid, uuid, isSidechain,
// message{role,content}, permissionMode, ...). DEJA_QODER_ROOT intentionally
// does not affect this function because that variable only relocates reads,
// the way DEJA_QWEN_ROOT does not affect QwenConfigDir.
func QoderConfigDir() string { return filepath.Join(Home(), ".qoder") }

// QoderWorkConfigDir is the native QoderWork desktop configuration directory.
// QoderWork writes the same Claude Code-shaped JSONL transcripts under
// ~/.qoderwork/projects as Qoder CLI writes under ~/.qoder/projects.
func QoderWorkConfigDir() string { return filepath.Join(Home(), ".qoderwork") }

// QoderRoot is the config dir deja reads Qoder sessions from.
func QoderRoot() string { return EnvPath("DEJA_QODER_ROOT", QoderConfigDir()) }

// QoderProjectRoots lists every Qoder project store directory to read:
// <QoderRoot>/projects, plus ~/.qoderwork/projects when DEJA_QODER_ROOT is not
// pinned and that directory exists.
func QoderProjectRoots() []string {
	primary := filepath.Join(QoderRoot(), "projects")
	roots := []string{primary}
	if os.Getenv("DEJA_QODER_ROOT") != "" {
		return roots
	}
	work := filepath.Join(QoderWorkConfigDir(), "projects")
	if st, err := os.Stat(work); err == nil && st.IsDir() && filepath.Clean(work) != filepath.Clean(primary) {
		roots = append(roots, work)
	}
	return roots
}

// QoderSessionDir is the working directory a Qoder transcript records, or ""
// when its first records name none.
func QoderSessionDir(path string) string {
	return transcriptCWD(path, func(string) bool { return true })
}

// QoderSessionFiles lists every transcript under each Qoder project root.
// Qoder marks sub-agent turns with isSidechain inside the session file itself,
// so there is no separate subagent tree.
func QoderSessionFiles() []string {
	var out []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range QoderProjectRoots() {
		out = append(out, walkFiles(root, func(p string) bool {
			return ingestio.HasExt(p, ".jsonl")
		})...)
	}
	return out
}

// QoderSidecarFiles lists the session state files QoderWork writes beside
// its transcripts (<project>/<session>/state.json and
// <project>/<session>/compression-v2/state.json) so doctor places them instead
// of reporting them as unreadable transcripts.
func QoderSidecarFiles() []string {
	var out []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range QoderProjectRoots() {
		clean := filepath.Clean(root)
		out = append(out, walkFiles(root, func(p string) bool {
			rel, err := filepath.Rel(clean, p)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				return false
			}
			parts := strings.Split(filepath.ToSlash(rel), "/")
			return (len(parts) == 3 && strings.EqualFold(parts[2], "state.json")) ||
				(len(parts) == 4 && parts[2] == "compression-v2" && strings.EqualFold(parts[3], "state.json"))
		})...)
	}
	return out
}

// IsQoderWorkTranscript reports whether p lives under ~/.qoderwork/projects,
// which belongs to the QoderWork desktop app rather than qodercli's ~/.qoder.
func IsQoderWorkTranscript(p string) bool {
	if p == "" {
		return false
	}
	return ingestio.UnderRoot(p, filepath.Join(QoderWorkConfigDir(), "projects"), ".jsonl")
}

// QoderUnderRoot reports whether a path belongs to this store, so the registry
// can claim it without stealing a stock Claude transcript or a sibling folder.
func QoderUnderRoot(p string) bool {
	for _, root := range QoderProjectRoots() {
		if ingestio.UnderRoot(p, root, ".jsonl") {
			return true
		}
	}
	return false
}

// LoadQoder reads every Qoder session on this machine.
func LoadQoder() []model.Session { return parseFiles(QoderSessionFiles(), ParseQoderFile) }

// ParseQoderFile reads one Qoder transcript. The lines are ordinary Claude
// Code JSONL, so the Claude decoder does the work; only the harness
// attribution differs, which keeps Qoder sessions out of Claude's filters,
// stats and writebacks. Cherry Studio's ParseCherryStudioFileFromOffset is
// the precedent for reading Claude-shaped lines under their own name.
func ParseQoderFile(path string) ([]model.Session, error) {
	return parseQoderFromOffset(path, 0)
}

// ParseQoderFileFromOffset reads a Qoder transcript from offset on.
func ParseQoderFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseQoderFromOffset(path, offset)
}

func parseQoderFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseClaudeTypedWithOptions(path, func(fn func([]byte)) error {
		return scanJSONLBytes(path, offset, fn)
	}, claudeParseOptions{
		Harness:    "qoder",
		priorUsage: seedClaudeUsageBefore(path, offset),
	})
}
