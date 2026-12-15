package sources

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
)

// gajae-code (`gjc`) is another pi descendant: a `session` header carrying the
// id and the cwd, then one `message` line per turn, so parsePiShaped reads it.
//
//	~/.gjc/agent/sessions/<project>/<session>.jsonl          the session
//	~/.gjc/agent/sessions/<project>/<session>/N-*.jsonl      its sub-agents
//
// <project> is `v2-<identity digest>` from gjc 0.18 on, with a
// `.gjc-managed-session-scope.v2.json` beside the sessions naming the
// directory; earlier builds used a slug of the path. The reader takes the
// project from the header's cwd, so either layout files the same.
//
// The second layout is a pass run by a sub-agent, one file per pass. Those are
// skipped the way Claude Code's and Cursor's are: a sub-agent's transcript
// repeats the parent's work in its own words and, indexed as a session of its
// own, competes with the parent for the same recall slot.
// DEJA_INCLUDE_SUBAGENTS=1 takes them, the same switch as everywhere else
// (#3647).

// GjcConfigDir is the agent directory; GJC_CODING_AGENT_DIR moves it.
func GjcConfigDir() string {
	if p := strings.TrimSpace(os.Getenv("GJC_CODING_AGENT_DIR")); p != "" {
		return filepath.Clean(expandTilde(p))
	}
	return filepath.Join(Home(), ".gjc", "agent")
}

// GjcRoot is the session store root. DEJA_GJC_ROOT wins.
func GjcRoot() string {
	if p := strings.TrimSpace(os.Getenv("DEJA_GJC_ROOT")); p != "" {
		return filepath.Clean(expandTilde(p))
	}
	return filepath.Join(GjcConfigDir(), "sessions")
}

// GjcSessionFiles lists the transcripts, sub-agent passes excluded unless they
// are asked for.
func GjcSessionFiles() []string {
	return walkFiles(GjcRoot(), gjcWanted)
}

func gjcWanted(p string) bool {
	if !strings.EqualFold(filepath.Ext(p), ".jsonl") {
		return false
	}
	if gjcSubagentPath(p) && !SubagentsWhole() {
		return false
	}
	return true
}

// gjcSubagentPath reports whether a transcript is a sub-agent pass: those sit
// one directory deeper than a session, under a directory named for the session
// they belong to.
func gjcSubagentPath(p string) bool {
	rel, err := filepath.Rel(filepath.Clean(GjcRoot()), filepath.Clean(p))
	if err != nil {
		return false
	}
	slashed := filepath.ToSlash(rel)
	if slashed == "." || slashed == ".." || strings.HasPrefix(slashed, "../") {
		return false
	}
	return len(strings.Split(slashed, "/")) > 2
}

// GjcSubagentPath is gjcSubagentPath for doctor, which names the passes as a
// skip rather than as files it could not read (#4393).
func GjcSubagentPath(p string) bool {
	return strings.EqualFold(filepath.Ext(p), ".jsonl") && gjcSubagentPath(p)
}

// GjcScopeFiles lists the scope file gjc 0.18 keeps in each project directory.
// It is gjc's bookkeeping, not a conversation, and is listed so doctor can
// leave it out of the files it reports as unread (#4393).
func GjcScopeFiles() []string {
	return walkFiles(GjcRoot(), func(p string) bool {
		return strings.HasPrefix(filepath.Base(p), ".gjc-managed-session-scope")
	})
}

// GjcUnderRoot lets the registry claim a path for incremental ingest.
func GjcUnderRoot(p string) bool {
	root := filepath.Clean(GjcRoot())
	cleanP := filepath.Clean(p)
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(cleanP, prefix) && gjcWanted(cleanP)
}

// LoadGjc reads every gjc session on this machine.
func LoadGjc() []model.Session { return parseFiles(GjcSessionFiles(), ParseGjcFile) }

// ParseGjcFile reads one transcript.
func ParseGjcFile(path string) ([]model.Session, error) {
	return ParseGjcFileFromOffset(path, 0)
}

// ParseGjcFileFromOffset is the incremental read.
func ParseGjcFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parsePiShaped(path, offset, "gjc", gjcProject(path), true)
}

func gjcProject(path string) string {
	dir := projectDir(GjcRoot(), path)
	if dir == "" || dir == GjcRoot() {
		return ""
	}
	return claudeProjectName(dir)
}
