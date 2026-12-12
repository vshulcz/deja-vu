package hookengine

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// SubagentSessionQuery carries session metadata needed to determine whether a
// prompt belongs to a spawned child agent rather than an interactive user turn.
type SubagentSessionQuery struct {
	SessionID       string
	ParentSessionID string
	TranscriptPath  string
	Harness         string
}

// IsSpawnedReaderSessionID reports whether sid identifies an internal spawned
// reader session created for child recall rather than an interactive turn.
func IsSpawnedReaderSessionID(sid string) bool {
	return strings.HasPrefix(sid, SpawnReaderPrefix)
}

// IsSubagentTranscriptPath reports whether path belongs to a spawned child agent
// transcript rather than a parent interactive session.
func IsSubagentTranscriptPath(path string) bool {
	raw := strings.TrimSpace(path)
	if raw == "" {
		return false
	}
	if sources.IsSubagentPath(raw) ||
		sources.IsPrimeChildPath(raw) ||
		sources.KimiSubagentRun(raw) ||
		sources.MuseSubagentFile(raw) ||
		sources.AntigravitySubagentFile(raw) {
		return true
	}
	p := strings.ToLower(filepath.ToSlash(raw))
	if strings.Contains(p, "/subagents/") {
		return true
	}
	base := filepath.Base(p)
	return strings.HasPrefix(base, "agent-") && strings.HasSuffix(base, ".jsonl")
}

// IsSubagentPromptSession reports whether q identifies a spawned child session
// rather than the interactive user conversation.
func IsSubagentPromptSession(dir string, q SubagentSessionQuery) bool {
	if strings.TrimSpace(q.ParentSessionID) != "" || IsSpawnedReaderSessionID(q.SessionID) {
		return true
	}
	if IsSubagentTranscriptPath(q.TranscriptPath) {
		return true
	}
	sid := strings.TrimSpace(q.SessionID)
	if sid == "" {
		return false
	}
	hName := strings.ToLower(strings.TrimSpace(q.Harness))
	resolvedPath := strings.TrimSpace(q.TranscriptPath)
	if dir != "" && hName != "" {
		if meta, ok := index.MetaForKey(dir, model.SessionKey(hName, sid)); ok {
			if meta.IsSpawned() || IsSubagentTranscriptPath(meta.Path) {
				return true
			}
			if resolvedPath == "" && meta.Path != "" && sources.CompactionTranscriptHarness(meta.Path) == hName {
				if info, err := os.Stat(meta.Path); err == nil && info.Mode().IsRegular() {
					resolvedPath = meta.Path
				}
			}
		}
	}
	if dir != "" {
		st := NewCoordStore(dir).LoadState()
		if sess := st.Sessions[sid]; sess != nil && sess.ParentID != "" {
			return true
		}
	}
	if resolvedPath != "" {
		if s, err := sources.TranscriptHead(resolvedPath, sid); err == nil && s.IsSpawned() {
			return true
		}
	}
	return false
}

// IsSubagentOrProbePrompt reports whether text looks like an automated probe,
// internal harness tag wrapper, or delegated subagent prompt instead of user speech.
func IsSubagentOrProbePrompt(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return true
	}
	low := strings.ToLower(t)
	for _, tag := range []string{
		"<system_message>", "<system-message>", "<system-reminder>",
		"<local-command-caveat>", "<task-notification>", "<task_notification>",
		"<deja-recall>", "<additional_metadata>", "<command-name>",
		"[plan review due]", "[cron:",
	} {
		if strings.Contains(low, tag) {
			return true
		}
	}
	for _, prefix := range []string{
		"you are a ", "you are an ", "act as a ", "acting as a ",
		"your role is", "your task is", "task prompt:", "subagent brief:",
		"probe:", "eval:",
	} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	for _, marker := range []string{
		"as a subagent", "subagent task", "return only json", "output only json",
		"respond only with", "reply only with", "do not edit any files",
		"do not modify any files", "never modify any files", "without editing any files",
		"read-only audit", "read-only verification",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}
