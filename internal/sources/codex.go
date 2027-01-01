package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// CodexHome is where the Codex CLI itself keeps state; CODEX_HOME relocates
// the whole tree (config.toml, sessions, history). Install and doctor use it.
func CodexHome() string {
	return EnvPath("CODEX_HOME", filepath.Join(Home(), ".codex"))
}

// CodexRoot is the session-reading root; DEJA_CODEX_ROOT overrides it without
// affecting where install writes.
func CodexRoot() string {
	return EnvPath("DEJA_CODEX_ROOT", CodexHome())
}

// XcodeCodexRoot is the Codex store used by Xcode-hosted coding sessions.
// Xcode writes rollout files under the same sessions layout as the Codex CLI,
// but keeps the store beside its other CodingAssistant state.
func XcodeCodexRoot() string {
	return EnvPath("DEJA_XCODE_CODEX_ROOT", filepath.Join(Home(), "Library", "Developer", "Xcode", "CodingAssistant", "codex"))
}

// codexCandidateRoots returns the roots a path may belong to. As in
// UnderClaudeRoot, membership depends on the path alone, without disk
// access, so KindForPath recognises CLI and Xcode rollouts whichever
// store exists on this machine. CodexRoots filters these roots by existence.
func codexCandidateRoots() []string {
	roots := []string{filepath.Clean(CodexRoot())}
	add := func(root string) {
		root = filepath.Clean(root)
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	// DEJA_CODEX_ROOT pins the store for an isolated run, as DEJA_CLAUDE_ROOT
	// does in ClaudeRoots. This excludes peer homes and the host's default
	// Xcode store. Only DEJA_XCODE_CODEX_ROOT can add an Xcode store here.
	isolated := os.Getenv("DEJA_CODEX_ROOT") != ""
	if !isolated || os.Getenv("DEJA_XCODE_CODEX_ROOT") != "" {
		add(XcodeCodexRoot())
	}
	if !isolated {
		for _, h := range rawExtraHomeRoots() {
			add(filepath.Join(h, ".codex"))
		}
	}
	return roots
}

// CodexRoots returns existing stores to scan, primary first when present,
// so doctor omits the absent macOS Xcode store on Linux. If none exist,
// doctor still reports the primary path Codex will use.
func CodexRoots() []string {
	candidates := codexCandidateRoots()
	primary, xcode := candidates[0], filepath.Clean(XcodeCodexRoot())
	var roots []string
	for _, root := range candidates {
		if root != primary && root != xcode {
			// Peer discovery requires a readable home and store.
			if _, err := os.ReadDir(filepath.Dir(root)); err != nil {
				continue
			}
			if _, err := os.ReadDir(root); err != nil {
				continue
			}
		}
		if fi, err := os.Stat(root); err == nil && fi.IsDir() {
			roots = append(roots, root)
		}
	}
	if len(roots) == 0 {
		return []string{primary}
	}
	return roots
}

// LoadCodex reads every Codex rollout on this machine.
func LoadCodex() []model.Session {
	roots := CodexRoots()
	var files []string
	for _, root := range roots {
		for _, dir := range codexSessionDirs(root) {
			files = append(files, walkFiles(dir, codexRolloutWanted)...)
		}
	}
	files = codexOnePerSession(files)
	ss := parseFiles(files, ParseCodexRollout)
	// history.jsonl repeats the prompts of sessions whose rollout deja has
	// already read, with a coarser timestamp — so the ingest de-duplicator,
	// which keys on role+time+text, never collapses them and the same
	// question appears twice in one session. It is only worth reading for
	// sessions with no rollout at all.
	seen := make(map[string]bool, len(ss))
	for _, s := range ss {
		seen[s.ID] = true
	}
	histPath := filepath.Join(CodexRoot(), "history.jsonl")
	if hist, err := ParseCodexHistory(histPath); len(storeRead(histPath, hist, err)) > 0 {
		for _, h := range hist {
			if !seen[h.ID] {
				ss = append(ss, h)
			}
		}
	}
	return ss
}

// codexRolloutSuffixes are the two names one rollout can have. Codex
// compresses a rollout once it is seven days old — `COMPRESSED_SUFFIX = ".zst"`
// and `MIN_ROLLOUT_AGE = 7 days` in its own `rollout/src/compression.rs`, run by
// a background worker — and reads either form through
// `open_rollout_line_reader`, so nothing on its side changes. A matcher that
// wants `.jsonl` alone stops seeing every session older than a week, and says
// nothing about it: the file is not a candidate, so it is not a skip either
// (#3640).
var codexRolloutSuffixes = []string{".jsonl", ".jsonl.zst"}

func codexRolloutWanted(p string) bool {
	if !strings.Contains(filepath.Base(p), "rollout-") {
		return false
	}
	return ingestio.HasExt(p, codexRolloutSuffixes...)
}

// codexSessionDirs are the directories a rollout lives in. `archived_sessions`
// is Codex's own `ARCHIVED_SESSIONS_SUBDIR`, beside `SESSIONS_SUBDIR`, holding
// the same JSONL — so a session moved there left the index on the next pass.
func codexSessionDirs(root string) []string {
	return []string{filepath.Join(root, "sessions"), filepath.Join(root, "archived_sessions")}
}

// codexSessionID is the id the filename carries, without either suffix.
func codexSessionID(path string) string {
	base := strings.TrimPrefix(filepath.Base(path), "rollout-")
	for _, suf := range codexRolloutSuffixes {
		if ingestio.HasExt(base, suf) {
			base = base[:len(base)-len(suf)]
		}
	}
	return base
}

// codexCompressed reports whether this rollout needs the zstd CLI to be read.
func codexCompressed(p string) bool { return ingestio.HasExt(p, ".jsonl.zst") }

// CodexCompressedFiles lists the rollouts that need zstd, for the skip note.
func CodexCompressedFiles() []string {
	var out []string
	for _, f := range CodexFiles() {
		if codexCompressed(f) {
			out = append(out, f)
		}
	}
	return out
}

// CodexSidecarFiles lists what a Codex store keeps beside its transcripts: the
// plugin and app-server caches, the packages it unpacks for itself, and the
// configuration and credentials at the root. doctor counted all of it as transcripts it could not read — 29 of them
// on a store with 35 (#3321). Anything else, a rollout in the wrong place
// included, stays unaccounted for, which is what the row is for.
func CodexSidecarFiles() []string {
	var out []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range CodexRoots() {
		out = append(out, codexSidecarFiles(root)...)
	}
	return out
}

func codexSidecarFiles(root string) []string {
	return walkFiles(root, func(p string) bool {
		// A rollout outside sessions is unknown content and must remain visible
		// to doctor as unrecognised rather than being silently classified away.
		if codexRolloutWanted(p) {
			for _, dir := range codexSessionDirs(root) {
				if underCodexRoot(p, dir) {
					return false
				}
			}
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return false
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		// The caches hold json the CLI wrote for itself, and so does packages/:
		// 0.179 unpacks its app-server daemon there, manifest and voice
		// resources included, which doctor counted as four transcripts it could
		// not read. A .jsonl under any of them is not configuration, and
		// swallowing it would hide a transcript restored into the wrong place,
		// which is the one thing the row is for (review of #3321).
		if len(parts) > 1 && (parts[0] == "plugins" || parts[0] == "cache" || parts[0] == "packages") {
			return strings.EqualFold(filepath.Ext(rel), ".json")
		}
		// The store's own settings sit at the root, and they are named rather
		// than matched by extension: a .json arriving there under a name deja
		// does not know may be a transcript in a format it cannot read yet.
		if len(parts) == 1 {
			switch strings.ToLower(parts[0]) {
			case "version.json", "models_cache.json", "hooks.json", "auth.json", "config.json":
				return true
			}
		}
		return false
	})
}

// CodexFiles lists the rollout transcripts (plus history.jsonl when present)
// without parsing them — a cheap count for diagnostics.
func CodexFiles() []string {
	var files []string
	for _, root := range CodexRoots() {
		for _, dir := range codexSessionDirs(root) {
			files = append(files, walkFiles(dir, codexRolloutWanted)...)
		}
	}
	if hist := filepath.Join(CodexRoot(), "history.jsonl"); fileExists(hist) {
		files = append(files, hist)
	}
	return files
}

func underCodexRoot(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ""
}

func underAnyCodexRoot(path string) bool {
	for _, root := range codexCandidateRoots() {
		if underCodexRoot(path, root) {
			return true
		}
	}
	return false
}

func underAnyCodexSessionsRoot(path string) bool {
	for _, root := range codexCandidateRoots() {
		for _, dir := range codexSessionDirs(root) {
			if underCodexRoot(path, dir) {
				return true
			}
		}
	}
	return false
}

// codexOnePerSession keeps one file per session id. Codex materializes a
// compressed rollout back to `.jsonl` before appending to it, so both names
// exist for the same session while that happens, and upstream's own dedup keys
// on the session rather than on the path for the same reason. The plain file
// wins: it is the one being written to, and reading it needs no external tool.
func codexOnePerSession(files []string) []string {
	best := map[string]string{}
	order := []string{}
	for _, f := range files {
		id := codexSessionID(f)
		prev, ok := best[id]
		if !ok {
			best[id] = f
			order = append(order, id)
			continue
		}
		if codexCompressed(prev) && !codexCompressed(f) {
			best[id] = f
		}
	}
	out := make([]string, 0, len(order))
	for _, id := range order {
		out = append(out, best[id])
	}
	return out
}

// codexRolloutIDs is the set of sessions with a rollout under root, read from
// the file names alone: rollout-<stamp>-<uuid>.jsonl, where the uuid is the
// session id history.jsonl names.
func codexRolloutIDs(root string) map[string]bool {
	const uuidLen = 36
	ids := map[string]bool{}
	for _, dir := range codexSessionDirs(root) {
		for _, f := range walkFiles(dir, codexRolloutWanted) {
			if name := codexSessionID(f); len(name) >= uuidLen {
				ids[name[len(name)-uuidLen:]] = true
			}
		}
	}
	return ids
}

// CodexSessionIDs returns the session IDs recorded across Codex's stores, both
// the full rollout basename IDs and their trailing UUIDs.
func CodexSessionIDs() map[string]bool {
	const uuidLen = 36
	ids := map[string]bool{}
	roots := append(CodexRoots(), CodexHome())
	for _, root := range roots {
		for _, dir := range codexSessionDirs(root) {
			for _, f := range walkFiles(dir, codexRolloutWanted) {
				if name := codexSessionID(f); name != "" {
					ids[name] = true
					if len(name) >= uuidLen {
						ids[name[len(name)-uuidLen:]] = true
					}
				}
			}
		}
		if ss, err := ParseCodexHistory(filepath.Join(root, "history.jsonl")); err == nil {
			for _, s := range ss {
				if s.ID != "" {
					ids[s.ID] = true
				}
			}
		}
	}
	return ids
}

// ParseCodexHistory reads a Codex history.jsonl from the start.
func ParseCodexHistory(path string) ([]model.Session, error) {
	return ParseCodexHistoryFromOffset(path, 0)
}

// ParseCodexHistoryFromOffset reads a Codex history.jsonl from offset on.
func ParseCodexHistoryFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseRolloutHistory(path, offset, "codex")
}

// parseRolloutHistory reads a codex-rs history.jsonl for the harness that
// wrote it: Codex's own, or a fork's beside its own sessions.
func parseRolloutHistory(path string, offset int64, harness string) ([]model.Session, error) {
	// A line whose session has a rollout repeats that rollout's prompt, a
	// moment earlier and to the second, so nothing collapses the pair. The
	// full build has dropped those since history.jsonl was first read; the
	// per-file pass read the file on its own and kept them, and the session
	// came out twice-asked and owned by the history line (#4180).
	rollouts := codexRolloutIDs(filepath.Dir(path))
	// One session per id, not per line: the full build keeps the row of the
	// last session it is handed under a key, so a session of two prompts was
	// derived from its second alone (#4449).
	var out []model.Session
	at := map[string]int{}
	err := scanJSONLFromOffset(path, offset, func(m map[string]any) {
		id, _ := m["session_id"].(string)
		txt, _ := m["text"].(string)
		if id == "" || txt == "" || rollouts[id] {
			return
		}
		t := parseTimeAny(m["ts"])
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			out = append(out, model.Session{Harness: harness, ID: id, Project: "history", Path: path})
		}
		out[i].Touch(t)
		out[i].Messages = append(out[i].Messages, model.Message{Role: "user", Text: txt, Time: t})
	})
	return out, err
}

// ParseCodexRollout reads one Codex rollout.
func ParseCodexRollout(path string) ([]model.Session, error) {
	return ParseCodexRolloutFromOffset(path, 0)
}

// ParseCodexRolloutFromOffset reads a Codex rollout from offset on.
func ParseCodexRolloutFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseRolloutFile(path, offset, "codex")
}

// parseRolloutFile reads one codex-rs rollout, plain or compressed, as the
// sessions of the harness that wrote it.
func parseRolloutFile(path string, offset int64, harness string) ([]model.Session, error) {
	// A compressed rollout is read through the same scanner as a plain one,
	// from zstd's stdout. The frame is immutable: Codex materializes a rollout
	// back to `.jsonl` before appending, so the offset the incremental pass
	// carries for a compressed file is a whole-file read (#3640).
	if codexCompressed(path) {
		s := model.Session{Harness: harness, ID: codexSessionID(path), Project: filepath.Base(filepath.Dir(path)), Path: path}
		var ss []model.Session
		err := zstdScan(path, harness, func(r io.Reader) error {
			var err error
			ss, err = parseCodexRolloutWithScanner(s, false, "", func(fn func(map[string]any)) error {
				return scanJSONLReader(path, r, fn)
			}, nil)
			return err
		})
		if err != nil {
			return nil, err
		}
		// As parseCodexRolloutPath: a rollout with no message is no session.
		if len(ss) == 1 && len(ss[0].Messages) == 0 {
			return nil, err
		}
		return ss, err
	}
	return parseCodexRolloutPath(path, offset, codexSessionID(path), filepath.Base(filepath.Dir(path)), harness)
}

func parseCodexRolloutPath(path string, offset int64, id, project, harness string) ([]model.Session, error) {
	s := model.Session{Harness: harness, ID: id, Project: project, Path: path}
	// An appended rollout is parsed from where the last read stopped, so the
	// session_meta line at the top is never seen again and the id falls back
	// to the filename — which matches the real ThreadId in 0 of 28 rollouts on
	// this machine. The session then splits in two and every further turn
	// lands in the second half, undoing #635 for exactly the sessions someone
	// is still talking in. One line re-read is cheaper than carrying state.
	head := ""
	headID := ""
	var seedProvider string
	var seedBranchState *codexBranchTracker
	var seedLastTokens int64
	if offset > 0 {
		var seedBranch string
		if id, cwd, payload, at := codexRolloutHead(path); payload != nil {
			if id != "" {
				s.ID, headID = id, id
			}
			// The read from the start touches the meta line's time too. A
			// rollout first read with nothing but its meta held no session,
			// so its start would come from the tail alone.
			s.Touch(at)
			s.Kind, s.Parent = codexLineage(s.Harness, payload)
			seedProvider, _ = payload["model_provider"].(string)
			seedBranch = codexGitBranch(payload)
			if cwd != "" {
				s.Project = projectName(cwd)
				// And carried into the parse: a patch names its files relative
				// to the session's directory, and the record that says which
				// directory that is sits before the offset.
				head = cwd
			}
		}
		if tc := codexLastTurnContextBefore(path, offset); tc != nil {
			codexTurnContext(&s, tc, seedProvider)
		}
		seedBranchState = codexBranchStateBefore(path, offset, head, seedBranch)
		seedLastTokens = codexLastTokenTotalBefore(path, offset)
	}
	// An append is parsed from an offset, so the head above already settled the
	// identity; a parent's session_meta sitting in the new bytes must not take
	// it over (#3933).
	ss, err := parseCodexRolloutWithSeed(s, offset > 0, head, seedProvider, seedBranchState, seedLastTokens, func(fn func(map[string]any)) error {
		return scanJSONLFromOffset(path, offset, fn)
	}, func() bool { return offset > 0 && codexRoledBefore(path, offset) })
	// A tail with no message carries only its time (below). Without the head's
	// id it would land on a row named after the file, which holds nothing.
	if len(ss) == 1 && len(ss[0].Messages) == 0 && headID == "" {
		return nil, err
	}
	return ss, err
}

// parseCodexRolloutWithScanner normalizes a rollout supplied by the ordinary
// file scanner or by a bounded in-memory capture. Keeping the latter in memory
// avoids writing raw transcript content to a temporary file on compaction.
//
// roledBefore says whether the bytes before an appended tail already carry
// the roled stream; nil when the scan covers the whole rollout.
func parseCodexRolloutWithScanner(s model.Session, idSettled bool, knownCWD string, scan func(func(map[string]any)) error, roledBefore func() bool) ([]model.Session, error) {
	return parseCodexRolloutWithSeed(s, idSettled, knownCWD, "", nil, 0, scan, roledBefore)
}

func parseCodexRolloutWithSeed(s model.Session, idSettled bool, knownCWD, seedProvider string, seedBranchState *codexBranchTracker, seedLastTokens int64, scan func(func(map[string]any)) error, roledBefore func() bool) ([]model.Session, error) {
	// A command and its exit code arrive in separate records joined by call_id,
	// so the command line is annotated after the fact — the same shape opencode
	// gets for free from a column.
	calls := map[string]int{}
	edits := codexEditCalls{}
	cwd := knownCWD
	branchState := seedBranchState
	if branchState == nil {
		branchState = &codexBranchTracker{}
	}
	// A fork copies the history it branched from, the parent's session_meta
	// included, so a rollout can carry more than one identity. The first one is
	// the file's own; the rest are inherited. Letting a later record win filed
	// a child's turns under its parent and left the child unreachable (#3933).
	metaSeen := idSettled
	// Where a copy of another thread's history begins in s.Messages and in
	// events, or -1. A sub-agent spawned with fork_context starts with its
	// parent's conversation stamped at spawn time, and read as its own the
	// child took the parent's first prompt for its title and every parent word
	// for its own (#5210). Codex 0.149 leaves thread_settings_applied out of
	// the copy and writes one before the child's first turn, so that record
	// ends it; a rollout that never writes one keeps everything, as before.
	inheritedAt := -1
	var inheritedTokens *model.Tokens
	var inheritedTools map[string]int
	var inheritedToolErrs int
	var inheritedBranch string
	modelProvider := seedProvider
	lastTokenTotal := seedLastTokens
	var events, inheritedEvents codexEventStream
	var trae *traeTurns
	if s.Harness == "trae" {
		trae = newTraeTurns()
	}
	err := scan(func(m map[string]any) {
		t := parseTimeAny(m["timestamp"])
		s.Touch(t)
		payload, _ := m["payload"].(map[string]any)
		if payload == nil {
			return
		}
		if typ, _ := m["type"].(string); typ == "session_meta" {
			if metaSeen {
				// Identity is settled, but a directory is still worth having:
				// a patch names its files relative to it, and an append whose
				// own head carried none would otherwise resolve them nowhere.
				if cwd == "" {
					cwd, _ = payload["cwd"].(string)
				}
				if id, _ := payload["id"].(string); id != "" && id != s.ID && inheritedAt < 0 {
					inheritedAt, inheritedEvents = len(s.Messages), events
					inheritedTokens = s.Tokens.Clone()
					inheritedTools = maps.Clone(s.ToolCalls)
					inheritedToolErrs = s.ToolErrors
					inheritedBranch = branchState.branch
				}
				return
			}
			metaSeen = true
			codexApplySessionMeta(&s, payload, &cwd, &modelProvider)
			if b := codexGitBranch(payload); b != "" {
				branchState.setBranch(b)
			}
			return
		}
		if pt, _ := payload["type"].(string); pt == "thread_settings_applied" && inheritedAt >= 0 {
			s.Messages, events = s.Messages[:inheritedAt], inheritedEvents
			s.Tokens = inheritedTokens
			s.ToolCalls = inheritedTools
			s.ToolErrors = inheritedToolErrs
			branchState.resetTo(inheritedBranch)
			for id, i := range calls {
				if i >= inheritedAt {
					delete(calls, id)
				}
			}
			edits.truncate(inheritedAt)
			inheritedAt = -1
			return
		}
		if typ, _ := m["type"].(string); typ == "turn_context" {
			codexTurnContext(&s, payload, modelProvider)
			if b := codexGitBranch(payload); b != "" {
				branchState.setBranch(b)
			}
			return
		}
		if typ, _ := m["type"].(string); typ == "event_msg" {
			if pt, _ := payload["type"].(string); pt == "token_count" {
				codexTokenCount(&s, payload, &lastTokenTotal)
				return
			}
		}
		if trae != nil {
			trae.record(&s, m, payload, cwd, t, calls)
			return
		}
		// A local compaction writes {"type":"compacted","payload":{"message":
		// <summary>,"replacement_history":[…]}} (RolloutItem::Compacted, 0.149).
		// Read as a bare message it was filed as something the person said. A
		// remote compaction leaves message empty: its summary is encrypted.
		if typ, _ := m["type"].(string); typ == "compacted" {
			if msg, _ := payload["message"].(string); strings.TrimSpace(msg) != "" {
				events.appendStandalone(&s, model.Message{Role: RoleSummary, Text: msg, Time: t})
			}
			return
		}
		switch pt, _ := payload["type"].(string); pt {
		case "function_call":
			from := len(s.Messages)
			codexCallWithBranch(&s, payload, calls, cwd, t, branchState)
			edits.note(s.Messages, from, payload)
			return
		case "function_call_output", "custom_tool_call_output":
			edits.settle(s.Messages, payload)
			codexCallOutputWithBranch(&s, payload, calls, t, branchState)
			return
		case "custom_tool_call":
			from := len(s.Messages)
			codexCustomCallWithBranch(&s, payload, calls, cwd, t, branchState)
			edits.note(s.Messages, from, payload)
			return
		}
		role, _ := payload["role"].(string)
		if HarnessAuthored(role) {
			return
		}
		txt := textFromContent(payload["content"])
		if txt == "" {
			if msg, _ := payload["message"].(string); msg != "" {
				txt = msg
				// The event stream names the speaker in its payload type, and
				// reading it as "user" regardless stored every assistant answer
				// a second time as something the person said: 40 mis-roled and
				// 28 duplicated across 25 of 28 rollouts, 35% of indexed codex
				// messages, and `--role user` returned the agent's own words.
				if role == "" {
					switch pt, _ := payload["type"].(string); pt {
					case "agent_message":
						role = "assistant"
					default:
						// user_message, and any shape that names no speaker:
						// a bare message with no type has been read as the
						// person's since the first parser, and only the agent
						// stream was ever wrong.
						role = "user"
					}
				}
			}
		}
		// The VS Code extension wraps every real input in an IDE-context
		// envelope; only the '## My request:' body is the person's words
		// (codexStripIdeSetupPreamble). After the event-stream role inference
		// so both streams unwrap the same way; an empty result drops a
		// context-only wrapper through the txt != "" guards below.
		if role == "user" && txt != "" {
			txt = codexUserText(payload["content"], txt)
		}
		// Collected rather than appended: a rollout that also carries roled
		// response_items has each turn twice, and the two copies differ by
		// microseconds so the ingest de-duplicator never collapses them.
		// Async replies are the exception: only the event carries them.
		if typ, _ := m["type"].(string); typ == "event_msg" {
			if async := codexAsyncText(payload); async != "" {
				events.appendStandalone(&s, model.Message{Role: "assistant", Text: async, Time: t})
			} else if role != "" && txt != "" {
				events.appendFallback(&s, model.Message{Role: role, Text: txt, Time: t})
			}
			return
		}
		// Codex Desktop imported external-agent sessions flatten the foreign
		// tool calls into text envelopes inside assistant output_text. Split
		// them back out (codexExternalAgentText): prose stays prose, calls and
		// results become deja's tool shapes. Roled stream only — the event
		// fallback keeps envelopes as prose rather than losing the session.
		if role == "assistant" && txt != "" && strings.Contains(txt, "[external_agent_tool_") {
			codexExternalAgentTextWithBranch(&s, txt, cwd, t, branchState)
			return
		}
		if role != "" && txt != "" {
			s.Messages = append(s.Messages, model.Message{Role: role, Text: txt, Time: t})
		}
	})
	if trae != nil {
		trae.finish(&s)
	}
	// Only when the roled stream said nothing: an older rollout that carries
	// its turns as events alone still has to be readable.
	// Decided for the rollout, not for the read: a tail written between an
	// event and the response_item that repeats it holds only the event, and
	// keeping it stored the turn twice once the response_item came in.
	if len(s.Messages) == events.standalone && len(events.turns) > events.standalone &&
		(roledBefore == nil || !roledBefore()) {
		s.Messages = events.turns
		sort.SliceStable(s.Messages, func(i, j int) bool { return s.Messages[i].Time.Before(s.Messages[j].Time) })
	}
	s.Messages = slices.DeleteFunc(s.Messages, func(m model.Message) bool { return m.Role == codexRefusedEdit })
	if len(s.Messages) == 0 {
		// An appended tail of records with a time and no message, such as
		// thread_settings_applied, still moves Updated: a full read touches
		// every record, and returning nothing left the row behind a rebuild
		// of the same file (#4166).
		if idSettled && !s.Updated.IsZero() {
			return []model.Session{s}, err
		}
		return nil, err
	}
	resolveHomeOrEmptyProject(&s)
	return []model.Session{s}, err
}

// codexEventStream tracks the fallback turns and the number of standalone
// messages in s.Messages. A fork restores both together.
type codexEventStream struct {
	turns      []model.Message
	standalone int
}

// Keep ordinary events only while the fallback can still be used.
func (events *codexEventStream) appendFallback(s *model.Session, msg model.Message) {
	if len(s.Messages) == events.standalone {
		events.turns = append(events.turns, msg)
	}
}

// Summaries and async replies have no matching response item. Put them
// in both streams in file order so equal timestamps keep that order.
func (events *codexEventStream) appendStandalone(s *model.Session, msg model.Message) {
	events.appendFallback(s, msg)
	s.Messages = append(s.Messages, msg)
	events.standalone++
}

// Codex persists an async message as a completed AgentMessage in paginated
// history or an agent_message in legacy history. Both include any questions
// and options in the text. Ordinary completions also have a response_item.
func codexAsyncText(payload map[string]any) string {
	switch payload["type"] {
	case "item_completed":
		item, _ := payload["item"].(map[string]any)
		if item["type"] == "AgentMessage" && item["delivery"] == "async" {
			return rolloutItemText(item, "Text")
		}
	case "agent_message":
		if payload["delivery"] == "async" {
			msg, _ := payload["message"].(string)
			return msg
		}
	}
	return ""
}

// The VS Code extension wraps every real input in a fixed two-part envelope:
//
//	# Context from my IDE setup:
//	## Active file: src/main.cpp   (sometimes absent)
//	## Open tabs:
//	- a.cpp: src/a.cpp
//	## My request:
//	<the words the person actually typed>
//
// Only the request body is the person's words. Stored whole, the envelope
// becomes the prompt and the session title. Measured on a real store of 19
// rollouts / 716 wrapped messages (Nwflower/dsh-chat-import#114): 58 of the
// envelopes carry no '## Active file:' line, request bodies sometimes bring
// their own '##' headings (pasted PR templates), and some rollouts are CRLF.
// A wrapper with no request section carries nothing the person said and is
// dropped; text that does not start with the envelope comes back unchanged.
var codexIdeSetupPrefix = "# context from my ide setup:"

// Go's '$' matches before '\n' only; JS multiline '$' also matched before
// '\r', which is how the reference converter tolerated CRLF rollouts. The
// trailing class eats the '\r' explicitly instead.
var codexMyRequestRe = regexp.MustCompile(`(?i)^[ \t]*##[ \t]*my request(?:[ \t]+for[ \t]+codex)?[ \t]*:[ \t\r]*$`)

func codexStripIdeSetupPreamble(text string) string {
	if !strings.HasPrefix(strings.ToLower(text), codexIdeSetupPrefix) {
		return text
	}
	pos := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		if codexMyRequestRe.MatchString(strings.TrimSuffix(line, "\n")) {
			return strings.TrimSpace(text[pos+len(line):])
		}
		pos += len(line)
	}
	return ""
}

// stripCodexAppsTags strips paired <external_codex_apps_<name>>...</external_codex_apps_<name>>
// context blocks that Codex Desktop injects into user messages, preserving any
// surrounding user prose. Unclosed tags are left untouched.
func stripCodexAppsTags(text string) string {
	const prefix = "<external_codex_apps_"
	if !strings.Contains(text, prefix) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	pos := 0
	for {
		rel := strings.Index(text[pos:], prefix)
		if rel < 0 {
			b.WriteString(text[pos:])
			break
		}
		start := pos + rel
		nameStart := start + len(prefix)
		gtRel := strings.IndexByte(text[nameStart:], '>')
		if gtRel < 0 {
			b.WriteString(text[pos:])
			break
		}
		if gtRel == 0 {
			b.WriteString(text[pos : nameStart+1])
			pos = nameStart + 1
			continue
		}
		name := text[nameStart : nameStart+gtRel]
		valid := true
		for i := range len(name) {
			c := name[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
				valid = false
				break
			}
		}
		if !valid {
			b.WriteString(text[pos : nameStart+gtRel+1])
			pos = nameStart + gtRel + 1
			continue
		}
		closeTag := "</external_codex_apps_" + name + ">"
		bodyStart := nameStart + gtRel + 1
		closeRel := strings.Index(text[bodyStart:], closeTag)
		if closeRel < 0 {
			b.WriteString(text[pos:bodyStart])
			pos = bodyStart
			continue
		}
		b.WriteString(text[pos:start])
		pos = bodyStart + closeRel + len(closeTag)
	}
	return strings.TrimSpace(b.String())
}

// isCodexEncryptedToken reports whether s is a single opaque Fernet ciphertext
// token (gAAAAA... URL-safe base64, >= 64 bytes) emitted by Codex collaboration
// send_message payloads.
func isCodexEncryptedToken(s string) bool {
	t := strings.TrimSpace(s)
	if len(t) < 64 || !strings.HasPrefix(t, "gAAAAA") {
		return false
	}
	for i := range len(t) {
		c := t[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '=' {
			return false
		}
	}
	return true
}

// codexUserText unwraps the IDE envelope and Codex app context tags from a user
// message's content. Blocks unwrap one by one so a mixed message — an
// annotation block beside a wrapped request — keeps both: joined first, the
// annotation header would hide the envelope from the prefix check and the whole
// wrapper would be stored as the person's words. joined is the textFromContent
// result used when the content is not a block array (plain strings,
// event-stream fallbacks).
func codexUserText(content any, joined string) string {
	blocks, ok := content.([]any)
	if !ok {
		return codexStripIdeSetupPreamble(stripCodexAppsTags(joined))
	}
	parts := make([]string, 0, len(blocks))
	for _, it := range blocks {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		s, _ := m["text"].(string)
		if s == "" {
			s, _ = m["content"].(string)
		}
		if s = codexStripIdeSetupPreamble(stripCodexAppsTags(s)); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

// Codex Desktop's "import an external agent session" flattens the foreign
// tool calls into text envelopes inside assistant output_text blocks:
//
//	[external_agent_tool_call: <Name>]
//	<payload>
//	[/external_agent_tool_call]
//	[external_agent_tool_result[: <marker>]]
//	<body>
//	[/external_agent_tool_result]
//
// Measured on a real store of 45 imported rollouts / 18,036 assistant
// messages (Nwflower/dsh-chat-import, 2026-09): 7,690 calls, 7,689 results,
// the only marker seen is `error` (638 of them), 14,477 blocks are
// envelope-only, 776 mix envelopes with prose, and 102 carry several — so
// the block is scanned line by line and cut into segments, never assumed to
// be one envelope. Envelopes appear on the assistant side only. Calls carry
// no call_id and results are not guaranteed to pair, so a result pairs with
// the earliest unpaired call. Restoration invents nothing: payload keys are
// kept verbatim (Codex itself flattens file_path to file and drops Edit/Write
// bodies — nothing to restore them from), and an unclosed envelope, an
// unrecognized payload, or an unknown marker stays in the prose rather than
// being dropped silently.
var (
	codexExtCallHead   = regexp.MustCompile(`^\[external_agent_tool_call:\s*([^\]]*?)\s*\]$`)
	codexExtCallTail   = "[/external_agent_tool_call]"
	codexExtResultHead = regexp.MustCompile(`^\[external_agent_tool_result(?::\s*([^\]]*?))?\s*\]$`)
	codexExtResultTail = "[/external_agent_tool_result]"
	codexExtInputLine  = regexp.MustCompile(`^input:\s*([\s\S]*)$`)
	codexExtKeyLine    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*):(?:[ \t]([\s\S]*))?$`)
)

type codexExtSegment struct {
	kind    string // "text", "call", or "result"
	text    string // text segment, or the body of a result
	name    string // call name
	payload string // call payload body
	raw     string // the raw envelope of a result, kept for orphans
	isError bool   // result marker was `error`
}

func codexSplitExternalAgentEnvelopes(text string) ([]codexExtSegment, int) {
	if !strings.Contains(text, "[external_agent_tool_") {
		return []codexExtSegment{{kind: "text", text: text}}, 0
	}
	lines := strings.Split(text, "\n")
	strip := func(l string) string { return strings.TrimSuffix(l, "\r") }
	segments := []codexExtSegment{}
	malformed := 0
	var buf []string
	flush := func() {
		if t := strings.TrimSpace(strings.Join(buf, "\n")); t != "" {
			segments = append(segments, codexExtSegment{kind: "text", text: t})
		}
		buf = nil
	}
	noCallTail := false
	noResultTail := false
	for i := 0; i < len(lines); i++ {
		head := strings.TrimSpace(strip(lines[i]))
		call := codexExtCallHead.FindStringSubmatch(head)
		result := ([]string)(nil)
		if call == nil {
			result = codexExtResultHead.FindStringSubmatch(head)
		}
		if call == nil && result == nil {
			buf = append(buf, lines[i])
			continue
		}
		tail := codexExtResultTail
		noTail := &noResultTail
		if call != nil {
			tail = codexExtCallTail
			noTail = &noCallTail
		}
		end := -1
		if !*noTail {
			for j := i + 1; j < len(lines); j++ {
				if strings.TrimSpace(strip(lines[j])) == tail {
					end = j
					break
				}
			}
			if end == -1 {
				*noTail = true
			}
		}
		if end == -1 {
			// Unclosed: the whole envelope stays in the prose (content is not
			// dropped), which is the loud part in deja's model.
			malformed++
			buf = append(buf, lines[i])
			continue
		}
		bodyParts := make([]string, 0, end-i-1)
		for j := i + 1; j < end; j++ {
			bodyParts = append(bodyParts, strip(lines[j]))
		}
		body := strings.Join(bodyParts, "\n")
		raw := head + "\n" + body + "\n" + tail
		if call != nil {
			name := strings.TrimSpace(call[1])
			if name == "" {
				malformed++
				buf = append(buf, raw)
			} else {
				flush()
				segments = append(segments, codexExtSegment{kind: "call", name: name, payload: body, raw: raw})
			}
		} else {
			marker := strings.TrimSpace(result[1])
			if marker != "" && !strings.EqualFold(marker, "error") {
				malformed++
			}
			flush()
			segments = append(segments, codexExtSegment{kind: "result", text: body,
				isError: strings.EqualFold(marker, "error"), raw: raw})
		}
		i = end
	}
	flush()
	return segments, malformed
}

// externalAgentArguments turns an envelope payload into tool arguments JSON.
// Three shapes, all seen in the measured store: an `input: {…}` line (Codex
// copies the foreign tool_use input verbatim, single- or multi-line JSON),
// `key: value` lines (Bash's command, Read/Edit/Write's file — values may
// span lines until the next key line), and anything else, which becomes
// {"input": <raw>} and reports malformed rather than dropping the payload.
// Key lines need an identifier followed by a colon, so a Windows path line
// (`D:\…`) is never read as a key.
func codexExternalAgentArguments(payload string) (string, bool) {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return "{}", false
	}
	rawLines := strings.Split(trimmed, "\n")
	lines := make([]string, len(rawLines))
	for i, l := range rawLines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	if m := codexExtInputLine.FindStringSubmatch(lines[0]); m != nil {
		candidate := strings.TrimSpace(strings.Join(append([]string{m[1]}, lines[1:]...), "\n"))
		if codexJSONObjectText(candidate) {
			return candidate, false
		}
	}
	if pairs, ok := codexExternalAgentKeyValuePairs(lines); ok {
		b, err := json.Marshal(pairs)
		if err == nil {
			return string(b), false
		}
	}
	b, err := json.Marshal(map[string]string{"input": payload})
	if err != nil {
		// json.Marshal on a map of strings does not fail in practice; an
		// empty argument leaves the call counted with no command line, which
		// is the honest shape for a payload nothing could read.
		return "", true
	}
	return string(b), true
}

// codexJSONObjectText reports whether the text parses as a JSON object or
// array, the shapes usable as tool arguments verbatim; scalars do not count.
func codexJSONObjectText(text string) bool {
	var v any
	if json.Unmarshal([]byte(text), &v) != nil {
		return false
	}
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func codexExternalAgentKeyValuePairs(lines []string) (map[string]string, bool) {
	out := map[string]string{}
	key := ""
	var value []string
	commit := func() {
		if key != "" {
			out[key] = strings.TrimRight(strings.Join(value, "\n"), "\n")
		}
	}
	for _, line := range lines {
		m := codexExtKeyLine.FindStringSubmatch(line)
		if m != nil {
			commit()
			key = m[1]
			value = []string{}
			if m[2] != "" {
				value = append(value, m[2])
			}
			continue
		}
		if key == "" {
			return nil, false
		}
		value = append(value, line)
	}
	commit()
	if key == "" {
		return nil, false
	}
	return out, true
}

// codexExternalAgentText splits one assistant message's envelope text into
// deja's shapes, in order: prose stays assistant text; a call counts via
// AddToolCall and a shell-style payload becomes a command line through
// codexRecordCommand (the same gates as a native exec_command); a result
// becomes a tool-output line, and an `error` marker bumps ToolErrors; a
// result with no pending call keeps its raw envelope as assistant text.
func codexExternalAgentShellIn(payload string) codexShellIn {
	args, _ := codexExternalAgentArguments(payload)
	var in codexShellIn
	if json.Unmarshal([]byte(args), &in) == nil && in.Cmd == "" {
		in.Cmd = in.Command
	}
	return in
}

func codexWalkExternalAgent(text string, onText func(string), onCall func(codexExtSegment, codexShellIn), onResult func(codexExtSegment)) {
	segments, _ := codexSplitExternalAgentEnvelopes(text)
	for _, seg := range segments {
		switch seg.kind {
		case "text":
			if onText != nil {
				onText(seg.text)
			}
		case "call":
			if onCall != nil {
				onCall(seg, codexExternalAgentShellIn(seg.payload))
			}
		case "result":
			if onResult != nil {
				onResult(seg)
			}
		}
	}
}

func codexExternalAgentTextWithBranch(s *model.Session, text, cwd string, t time.Time, branchState *codexBranchTracker) {
	pending := 0
	codexWalkExternalAgent(text,
		func(prose string) {
			s.Messages = append(s.Messages, model.Message{Role: "assistant", Text: prose, Time: t})
		},
		func(seg codexExtSegment, in codexShellIn) {
			s.AddToolCall(seg.name, false)
			if in.Cmd != "" {
				codexRecordCommandWithBranch(s, in, "", cwd, nil, t, branchState)
			}
			pending++
		},
		func(seg codexExtSegment) {
			if pending == 0 {
				// No call to pair with: the raw envelope stays as assistant
				// text so no content is lost.
				s.Messages = append(s.Messages, model.Message{Role: "assistant", Text: seg.raw, Time: t})
				return
			}
			pending--
			if out := strings.TrimSpace(seg.text); out != "" && IndexToolOutput() {
				s.Messages = append(s.Messages, model.Message{Role: RoleToolOutput, Text: out, Time: t})
			}
			if seg.isError {
				s.ToolErrors++
			}
		},
	)
}

func codexApplySessionMeta(s *model.Session, payload map[string]any, cwd, modelProvider *string) {
	// The ThreadId, not the SessionId. One rollout file is one thread;
	// a session groups every thread that branched from it, so keying on
	// session_id merges the whole fork tree into a single deja session
	// and every thread but one becomes unreachable. Measured by a
	// contributor on a fork-heavy store: 811 rollouts, 811 ThreadIds,
	// 74 SessionIds — 91% of threads collapsed (#635).
	if id, ok := payload["id"].(string); ok {
		if id != "" {
			s.ID = id
		}
	} else if _, present := payload["id"]; !present {
		// Absent, not malformed. Rollouts written before Codex split the two
		// carry only a SessionId, and without threads there is nothing to
		// collapse (#635).
		if id, _ := payload["session_id"].(string); id != "" {
			s.ID = id
		}
	}
	if c, _ := payload["cwd"].(string); c != "" {
		*cwd = c
		s.Project = projectName(c)
	}
	s.Kind, s.Parent = codexLineage(s.Harness, payload)
	if prov, _ := payload["model_provider"].(string); prov != "" {
		*modelProvider = prov
		s.SetModel(prov, "")
	}
	if mod, _ := payload["model"].(string); mod != "" {
		s.SetModel(*modelProvider, mod)
	}
}

func codexTurnContext(s *model.Session, payload map[string]any, modelProvider string) {
	if mod, _ := payload["model"].(string); mod != "" {
		s.SetModel(modelProvider, mod)
	}
	cm, _ := payload["collaboration_mode"].(map[string]any)
	if cm == nil {
		return
	}
	if mode, _ := cm["mode"].(string); mode != "" {
		s.Agent = mode
	}
	if settings, _ := cm["settings"].(map[string]any); settings != nil {
		if mod, _ := settings["model"].(string); mod != "" {
			s.SetModel(modelProvider, mod)
		}
	}
}

func codexTokenCount(s *model.Session, payload map[string]any, lastTokenTotal *int64) {
	info, _ := payload["info"].(map[string]any)
	if info == nil {
		return
	}
	tot, _ := info["total_token_usage"].(map[string]any)
	last, _ := info["last_token_usage"].(map[string]any)
	total := int64Of(tot["total_tokens"])
	if last == nil || (total > 0 && total == *lastTokenTotal) {
		return
	}
	if total > 0 {
		*lastTokenTotal = total
	}
	s.AddTokens(
		int64Of(last["input_tokens"]),
		int64Of(last["output_tokens"]),
		int64Of(last["reasoning_output_tokens"]),
		int64Of(last["cached_input_tokens"]),
	)
}

// Codex records a shell run as a function_call named exec_command whose
// arguments are a JSON string, and its result as a separate function_call_output
// joined by call_id. Both were read off rollouts the Codex CLI had just
// written; an earlier note in #595 that Codex carries no exit code came from a
// sample that happened to be all MCP calls.
//
// shell_command is the other shell, taking `command` where exec_command takes
// `cmd`. Codex falls back to it whenever unified exec is off, and on those
// setups a session read for exec_command alone had no commands (#4490).
type codexShellIn struct {
	Cmd     string `json:"cmd"`
	Command string `json:"command"`
	Workdir string `json:"workdir"`
	Cwd     string `json:"cwd"`
}

func codexCall(s *model.Session, payload map[string]any, calls map[string]int, cwd string, t time.Time) {
	codexCallWithBranch(s, payload, calls, cwd, t, nil)
}

func codexCallWithBranch(s *model.Session, payload map[string]any, calls map[string]int, cwd string, t time.Time, branchState *codexBranchTracker) {
	name, _ := payload["name"].(string)
	args, _ := payload["arguments"].(string)
	if name == "send_message" {
		var in struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(args), &in) == nil && strings.TrimSpace(in.Message) != "" && !isCodexEncryptedToken(in.Message) {
			s.Messages = append(s.Messages, model.Message{Role: "assistant", Text: in.Message, Time: t})
		}
		return
	}
	if name != "" {
		s.AddToolCall(name, false)
	}
	if name != "exec_command" && name != "shell_command" {
		return
	}
	var in codexShellIn
	if json.Unmarshal([]byte(args), &in) != nil {
		return
	}
	if name == "shell_command" {
		in.Cmd = in.Command
	}
	id, _ := payload["call_id"].(string)
	codexRecordCommandWithBranch(s, in, id, cwd, calls, t, branchState)
}

func codexCommandDir(in codexShellIn, cwd string) string {
	dir := cwd
	if w := strings.TrimSpace(in.Workdir); w != "" {
		dir = resolveToolPath(w, cwd)
	} else if w := strings.TrimSpace(in.Cwd); w != "" {
		dir = resolveToolPath(w, cwd)
	}
	return dir
}

func codexTrackCommandBranch(in codexShellIn, callID, cwd string, branchState *codexBranchTracker) string {
	runDir := codexCommandDir(in, cwd)
	repoDir := cwd
	if repoDir == "" {
		repoDir = runDir
	}
	kind := classifyRefSwitchInDirs(in.Cmd, repoDir, runDir)
	if kind != RefSwitchNone {
		branchState.onRefSwitch(callID, kind == RefSwitchStandalone)
		return ""
	}
	return branchState.current()
}

func codexRecordCommandWithBranch(s *model.Session, in codexShellIn, callID, cwd string, calls map[string]int, t time.Time, branchState *codexBranchTracker) {
	if in.Cmd == "" {
		return
	}
	// A model with no apply_patch tool of its own runs it through the shell
	// with the patch in a heredoc, and Codex applies it all the same. Read as
	// a command only, the edit left no files or wrote record (#5211). Codex
	// applies it in the call's workdir, which may not be the session's.
	if strings.Contains(in.Cmd, "apply_patch") && strings.Contains(in.Cmd, "*** Begin Patch") {
		dir := ShellPatchDir(in.Cmd, codexCommandDir(in, cwd))
		for _, body := range patchTexts(in.Cmd, 0) {
			codexPatchText(s, body, dir, t)
		}
	}
	branch := codexTrackCommandBranch(in, callID, cwd, branchState)
	if !IndexCommands() || !worthIndexing(in.Cmd) {
		return
	}
	s.Messages = append(s.Messages, model.Message{Role: RoleCommand, Text: "$ " + in.Cmd, Time: t, Branch: branch})
	if callID != "" && calls != nil {
		calls[callID] = len(s.Messages) - 1
	}
}

// ShellPatchDir is the directory a shell apply_patch runs in: dir, moved by
// the `cd <dir> &&` (or `cd <dir>;`) steps the command opens with. A model
// that runs `cd sub && apply_patch <<'EOF'` instead of setting the call's
// workdir has its patch headers read against sub, and filing them under dir
// credited the edit to a file of the same name there (#5306). A target the
// shell would expand — ~, $VAR, - — is not followed, and dir stays as it was.
func ShellPatchDir(cmd, dir string) string {
	rest := strings.TrimLeft(cmd, " \t")
	for {
		target, after, ok := leadingCD(rest)
		if !ok {
			return dir
		}
		dir = resolveToolPath(target, dir)
		rest = after
	}
}

// ShellPatchPath is the file a shell apply_patch header names, for a caller
// that keeps the session's cwd for everything else: the header put under the
// directory a leading cd moved to, or left as written when nothing moved it.
func ShellPatchPath(cmd, cwd, header string) string {
	dir := ShellPatchDir(cmd, cwd)
	if dir == cwd {
		return header
	}
	return resolveToolPath(header, dir)
}

// leadingCD splits `cd <target> && rest` (or `;`) into target and rest. The
// target may be quoted with either quote; ok is false for anything else.
func leadingCD(cmd string) (target, rest string, ok bool) {
	if !strings.HasPrefix(cmd, "cd ") && !strings.HasPrefix(cmd, "cd\t") {
		return "", "", false
	}
	s := strings.TrimLeft(cmd[2:], " \t")
	if s == "" {
		return "", "", false
	}
	if q := s[0]; q == '"' || q == '\'' {
		end := strings.IndexByte(s[1:], q)
		if end < 0 {
			return "", "", false
		}
		target, s = s[1:1+end], s[2+end:]
	} else {
		end := strings.IndexAny(s, " \t;&|\n")
		if end < 0 {
			return "", "", false
		}
		target, s = s[:end], s[end:]
	}
	if target == "" || strings.ContainsAny(target[:1], "~-") || strings.Contains(target, "$") {
		return "", "", false
	}
	s = strings.TrimLeft(s, " \t")
	switch {
	case strings.HasPrefix(s, "&&"):
		s = s[2:]
	case strings.HasPrefix(s, ";"):
		s = s[1:]
	default:
		return "", "", false
	}
	return target, strings.TrimLeft(s, " \t"), true
}

// codexResumes sends a rollout back for a whole read when its tail holds the
// resolved exit (non-zero, or 0 for a command) of a call emitted before it (#4443).
func codexResumes(path string, offset int64) bool {
	if offset <= 0 {
		return true
	}
	applied := false
	_ = scanJSONLHinted(path, offset, []byte("thread_settings_applied"), func(m map[string]any) {
		payload, _ := m["payload"].(map[string]any)
		if str(payload["type"]) == "thread_settings_applied" {
			applied = true
		}
	})
	if applied {
		return false
	}
	return codexSettlingResumes(path, offset)
}

var codexSettlingResumes = resumesUnlessSettling(`_call`, func(m map[string]any) (calls, failed, clean []string) {
	payload, _ := m["payload"].(map[string]any)
	if payload == nil {
		return nil, nil, nil
	}
	var items []map[string]any
	if str(m["type"]) == "history_mutation" {
		if op := str(payload["operation"]); op != "" && op != "append" {
			return nil, nil, nil
		}
		if rawItems, ok := payload["items"].([]any); ok {
			for _, it := range rawItems {
				if im, _ := it.(map[string]any); im != nil {
					items = append(items, im)
				}
			}
		}
	} else {
		items = []map[string]any{payload}
	}
	for _, it := range items {
		id, _ := it["call_id"].(string)
		if id == "" {
			continue
		}
		switch typ, _ := it["type"].(string); typ {
		case "function_call", "custom_tool_call":
			calls = append(calls, id)
		case "function_call_output", "custom_tool_call_output":
			out := textFromContent(traeOutput(it)["output"])
			if c := codexExit.FindStringSubmatch(out); len(c) > 1 {
				if c[1] == "0" {
					clean = append(clean, id)
				} else {
					failed = append(failed, id)
				}
			} else if codexPatchRefused(out, typ == "custom_tool_call_output") {
				// No exit code to stamp, but the span stored for the call
				// has to go.
				failed = append(failed, id)
			}
		}
	}
	return calls, failed, clean
}, func(line []byte) []string {
	var m map[string]any
	if json.Unmarshal(line, &m) != nil {
		return nil
	}
	payload, _ := m["payload"].(map[string]any)
	if payload == nil {
		return nil
	}
	var items []map[string]any
	if str(m["type"]) == "history_mutation" {
		if rawItems, ok := payload["items"].([]any); ok {
			for _, it := range rawItems {
				if im, _ := it.(map[string]any); im != nil {
					items = append(items, im)
				}
			}
		}
	} else {
		items = []map[string]any{payload}
	}
	var ids []string
	for _, it := range items {
		id, _ := it["call_id"].(string)
		if id == "" {
			continue
		}
		switch str(it["type"]) {
		case "custom_tool_call":
			if str(it["name"]) == "exec" {
				body, _ := it["input"].(string)
				for _, in := range codexExecCalls(body) {
					if in.Cmd != "" && worthIndexing(in.Cmd) {
						ids = append(ids, id)
						break
					}
				}
			}
			continue
		case "function_call":
		default:
			continue
		}
		norm := traeShellCall(it)
		name := str(norm["name"])
		switch name {
		case "exec_command", "shell_command":
			var in codexShellIn
			if args, _ := norm["arguments"].(string); json.Unmarshal([]byte(args), &in) == nil {
				cmd := in.Cmd
				if name == "shell_command" {
					cmd = in.Command
				}
				if cmd != "" && worthIndexing(cmd) {
					ids = append(ids, id)
				}
			}
		case "Bash":
			in := map[string]any{}
			switch a := norm["arguments"].(type) {
			case string:
				_ = json.Unmarshal([]byte(a), &in)
			case map[string]any:
				in = a
			}
			if cmd := strings.TrimSpace(str(in["command"])); cmd != "" && worthIndexing(cmd) {
				ids = append(ids, id)
			}
		}
	}
	return ids
})

// codexExit reads the outcome Codex prints above the output. exec_command says
// "Process exited with code N" on every run including zero; apply_patch says
// "Exit code: N".
var codexExit = regexp.MustCompile(`(?m)^(?:Process exited with code|Exit code:) (\d+)`)

func codexCallOutput(s *model.Session, payload map[string]any, calls map[string]int, t time.Time) {
	codexCallOutputWithBranch(s, payload, calls, t, nil)
}

func codexCallOutputWithBranch(s *model.Session, payload map[string]any, calls map[string]int, t time.Time, branchState *codexBranchTracker) {
	out := textFromContent(payload["output"])
	if out == "" {
		return
	}
	// The id is read with the comma-ok form on purpose: a record without a
	// call_id is not an error, and asserting it bare turns one into a panic
	// that takes the whole parse down.
	id, _ := payload["call_id"].(string)
	if m := codexExit.FindStringSubmatch(out); m != nil {
		if code, err := strconv.Atoi(m[1]); err == nil && code >= 0 {
			if code != 0 {
				s.ToolErrors++
			}
			if id != "" {
				branchState.onSwitchExit(id, code)
				if i, ok := calls[id]; ok && i < len(s.Messages) && !strings.Contains(s.Messages[i].Text, "  → exit ") {
					s.Messages[i].Text += fmt.Sprintf("  → exit %d", code)
				}
			}
		}
	}
	if !IndexToolOutput() {
		return
	}
	// Everything above "Output:" is Codex's own framing — a chunk id, a wall
	// time, a token count. Keeping it would put four lines of plumbing in front
	// of every result in the index.
	if i := strings.Index(out, "\nOutput:\n"); i >= 0 {
		out = out[i+len("\nOutput:\n"):]
	}
	if out = strings.TrimSpace(out); out == "" {
		return
	}
	s.Messages = append(s.Messages, model.Message{Role: RoleToolOutput, Text: out, Time: t})
}

// codexPatchFile matches the file headers of the apply_patch format Codex uses
// for every edit it makes; it has no Read or Edit tool of its own. A rename is
// "*** Update File: a" then "*** Move to: b", and the hunks after it are
// written to b (codex-rs/apply-patch parser.rs change_move), so b is the file
// they go under.
var codexPatchFile = regexp.MustCompile(`(?m)^\*\*\* (?:(?:Update|Add|Delete) File|Move to): (.+)$`)

// codexPatch turns an apply_patch call into the files it touched and the lines
// it removed. Paths in the patch are relative to the session's cwd.
func codexPatch(s *model.Session, payload map[string]any, cwd string, t time.Time) {
	if name, _ := payload["name"].(string); name != "apply_patch" {
		return
	}
	body, _ := payload["input"].(string)
	codexPatchText(s, body, cwd, t)
}

func codexCustomCallWithBranch(s *model.Session, payload map[string]any, calls map[string]int, cwd string, t time.Time, branchState *codexBranchTracker) {
	name, _ := payload["name"].(string)
	if name != "" {
		s.AddToolCall(name, false)
	}
	switch name {
	case "apply_patch":
		codexPatch(s, payload, cwd, t)
	case "exec":
		body, _ := payload["input"].(string)
		if body == "" {
			return
		}
		id, _ := payload["call_id"].(string)
		patched := false
		for _, in := range codexExecCalls(body) {
			if strings.Contains(in.Cmd, "apply_patch") && strings.Contains(in.Cmd, "*** Begin Patch") {
				patched = true
			}
			codexRecordCommandWithBranch(s, in, id, cwd, calls, t, branchState)
		}
		for _, msg := range codexExecMessages(body) {
			s.Messages = append(s.Messages, model.Message{Role: "assistant", Text: msg, Time: t})
		}
		if !patched && strings.Contains(body, "*** Begin Patch") {
			codexPatchText(s, body, cwd, t)
		}
	}
}

func codexExecCalls(body string) []codexShellIn {
	var out []codexShellIn
	for _, fn := range []string{"exec_command", "shell_command"} {
		for _, obj := range codexJSCallObjects(body, fn) {
			cmd := codexJSStringField(obj, "cmd")
			if cmd == "" {
				cmd = codexJSStringField(obj, "command")
			}
			if cmd == "" {
				continue
			}
			out = append(out, codexShellIn{
				Cmd:     cmd,
				Workdir: codexJSStringField(obj, "workdir"),
				Cwd:     codexJSStringField(obj, "cwd"),
			})
		}
	}
	return out
}

func codexExecMessages(body string) []string {
	var out []string
	for _, obj := range codexJSCallObjects(body, "send_message") {
		if msg := strings.TrimSpace(codexJSStringField(obj, "message")); msg != "" && !isCodexEncryptedToken(msg) {
			out = append(out, msg)
		}
	}
	return out
}

func codexJSCallObjects(body, funcName string) []string {
	var out []string
	needle := funcName + "("
	rest := body
	for {
		idx := strings.Index(rest, needle)
		if idx < 0 {
			break
		}
		rest = strings.TrimLeft(rest[idx+len(needle):], " \t\r\n")
		if rest == "" || rest[0] != '{' {
			continue
		}
		end := codexJSMatchBrace(rest)
		if end <= 0 {
			break
		}
		out = append(out, rest[:end])
		rest = rest[end:]
	}
	return out
}

func codexJSMatchBrace(s string) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func codexJSStringField(obj, field string) string {
	for i := 0; i+len(field) < len(obj); i++ {
		if obj[i:i+len(field)] != field {
			continue
		}
		if i > 0 {
			prev := obj[i-1]
			if prev == '"' || prev == '\'' {
				if i >= 2 && isJSIdentByte(obj[i-2]) {
					continue
				}
			} else if isJSIdentByte(prev) {
				continue
			}
		}
		rest := obj[i+len(field):]
		if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
			rest = rest[1:]
		} else if rest != "" && isJSIdentByte(rest[0]) {
			continue
		}
		rest = strings.TrimLeft(rest, " \t\r\n")
		if rest == "" || rest[0] != ':' {
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if val, ok := codexJSQuotedString(rest); ok {
			return val
		}
	}
	return ""
}

func isJSIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$'
}

func codexJSQuotedString(s string) (string, bool) {
	if s == "" || (s[0] != '"' && s[0] != '\'' && s[0] != '`') {
		return "", false
	}
	q := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		if c == q {
			return b.String(), true
		}
		b.WriteByte(c)
	}
	return "", false
}

// codexPatchText records one apply_patch text, from the tool or the shell.
func codexPatchText(s *model.Session, body, cwd string, t time.Time) {
	if body == "" {
		return
	}
	var files []string
	seen := map[string]bool{}
	removed := map[string][]string{}
	added := map[string][]string{}
	current := ""
	for line := range strings.SplitSeq(body, "\n") {
		if m := codexPatchFile.FindStringSubmatch(line); m != nil {
			current = resolveToolPath(strings.TrimSpace(m[1]), cwd)
			if !seen[current] {
				seen[current] = true
				files = append(files, current)
			}
			continue
		}
		// A removed line, not the "--- a/x" header of a unified diff: this
		// format has no such header, so a single leading minus is unambiguous.
		if current != "" && strings.HasPrefix(line, "-") {
			removed[current] = append(removed[current], strings.TrimPrefix(line, "-"))
		}
		// And the written side, which is what attribution needs: this format
		// has no "+++ b/x" header either, so a single leading plus is a line
		// the patch adds (#3773).
		if current != "" && strings.HasPrefix(line, "+") {
			added[current] = append(added[current], strings.TrimPrefix(line, "+"))
		}
	}
	if len(files) == 0 {
		return
	}
	if IndexToolPaths() {
		s.Messages = append(s.Messages, model.Message{Role: RoleFiles, Text: strings.Join(files, "\n"), Time: t})
	}
	if IndexWrites() {
		for _, f := range files {
			if rec := WroteRecord(f, strings.Join(added[f], "\n")); rec != "" {
				s.Messages = append(s.Messages, model.Message{Role: RoleWrote, Text: rec, Time: t})
			}
		}
	}
	if !IndexEdits() {
		return
	}
	for _, f := range files {
		span := strings.Join(removed[f], "\n")
		if span == "" {
			continue
		}
		span = capEditSpan(span)
		s.Messages = append(s.Messages, model.Message{Role: RoleEdit, Text: f + "\n" + span, Time: t})
	}
}

// codexRefusedEdit stands in for the role of a replaced span whose patch was
// not applied, until the parse is over and the span is dropped: the calls map
// holds positions in the same slice, so nothing can be cut out before that.
const codexRefusedEdit = "refused-edit"

// codexEditCalls holds where each call's replaced spans landed, by call_id, so
// the output that says the patch was not applied can take them back: text a
// refused patch wanted to replace is still in the file, or never was there.
type codexEditCalls map[string]codexEditCall

type codexEditCall struct {
	at []int
	// patchTool is a call of the apply_patch tool itself, whose exit code is
	// the patch's. A shell call's belongs to whatever else the command ran.
	patchTool bool
}

// note files the spans payload's call appended to msgs from index from on.
func (e codexEditCalls) note(msgs []model.Message, from int, payload map[string]any) {
	id, _ := payload["call_id"].(string)
	if id == "" {
		return
	}
	c := codexEditCall{patchTool: str(payload["name"]) == "apply_patch"}
	for i := from; i < len(msgs); i++ {
		if msgs[i].Role == RoleEdit {
			c.at = append(c.at, i)
		}
	}
	if len(c.at) > 0 {
		e[id] = c
	}
}

// settle marks the spans of the call payload answers when it was refused.
func (e codexEditCalls) settle(msgs []model.Message, payload map[string]any) {
	id, _ := payload["call_id"].(string)
	c, ok := e[id]
	if !ok {
		return
	}
	delete(e, id)
	if !codexPatchRefused(textFromContent(payload["output"]), c.patchTool) {
		return
	}
	for _, i := range c.at {
		msgs[i].Role = codexRefusedEdit
	}
}

// truncate forgets the calls whose spans were cut off with msgs[n:].
func (e codexEditCalls) truncate(n int) {
	for id, c := range e {
		if c.at[0] >= n {
			delete(e, id)
		}
	}
}

// codexPatchRefused reports whether a call's output says its patch was not
// applied. Codex answers a shell apply_patch it refuses with the refusal
// alone; any other failure of a shell command may come after the patch went in.
func codexPatchRefused(out string, patchTool bool) bool {
	if patchTool {
		return codexCallFailed(out)
	}
	out = strings.TrimSpace(out)
	return strings.HasPrefix(out, "apply_patch verification failed") || strings.HasPrefix(out, codexPatchRejected)
}

// codexRoledBefore reports whether a rollout's first offset bytes hold a
// roled response_item, which makes its event stream a copy. A line is read a
// buffer at a time, so a command's output of a hundred megabytes is not held
// to look for two words in it (#5414).
func codexRoledBefore(path string, offset int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(io.LimitReader(f, offset), 64*1024)
	item, role := lineMatch{pat: []byte(`"response_item"`)}, lineMatch{pat: []byte(`"role":`)}
	for {
		chunk, err := r.ReadSlice('\n')
		item.feed(chunk)
		role.feed(chunk)
		if item.seen && role.seen {
			return true
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return false
		}
		item.reset()
		role.reset()
	}
}

// lineMatch looks for pat in a line fed to it a piece at a time, a match
// across two pieces included.
type lineMatch struct {
	pat  []byte
	tail []byte
	seen bool
}

func (m *lineMatch) feed(chunk []byte) {
	if m.seen || len(m.pat) == 0 {
		m.seen = true
		return
	}
	keep := len(m.pat) - 1
	join := append(m.tail, chunk[:min(len(chunk), keep)]...) //nolint:gocritic // reuses the tail's buffer, rewritten below
	if bytes.Contains(join, m.pat) || bytes.Contains(chunk, m.pat) {
		m.seen = true
		return
	}
	if len(chunk) >= keep {
		m.tail = append(m.tail[:0], chunk[len(chunk)-keep:]...)
	} else {
		m.tail = append(m.tail[:0], join[max(len(join)-keep, 0):]...)
	}
}

func (m *lineMatch) reset() { m.tail, m.seen = m.tail[:0], false }

// codexRolloutHead reads the identity a rollout declares in its first record.
func codexRolloutHead(path string) (id, cwd string, payload map[string]any, at time.Time) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", nil, time.Time{}
	}
	defer func() { _ = f.Close() }()
	// Read by line with no cap, as the parse itself reads: a session_meta
	// carrying long instructions runs past a megabyte, and a capped scanner
	// lost the id, so a resumed tail was filed as a session of its own. A line
	// past the buffer is streamed, as the parse streams it, so a command's
	// output of a hundred megabytes near the top is not held whole (#5391).
	r := jsonlReader()
	defer func() { r.Reset(nil); jsonlReaders.Put(r) }()
	r.Reset(f)
	// The meta record is the first line in every rollout Codex writes; a few
	// lines of slack costs nothing and covers a format that adds a preamble.
	for range 8 {
		l, err := readJSONLine(r)
		var rec struct {
			Timestamp any            `json:"timestamp"`
			Type      string         `json:"type"`
			Payload   map[string]any `json:"payload"`
		}
		var ok bool
		if l.long {
			rec.Type, _ = l.m["type"].(string)
			rec.Payload, _ = l.m["payload"].(map[string]any)
			rec.Timestamp = l.m["timestamp"]
			ok = l.ok
		} else {
			ok = json.Unmarshal(bytes.TrimPrefix(trimJSONSpace(l.raw), []byte("\xef\xbb\xbf")), &rec) == nil
		}
		if !ok || rec.Type != "session_meta" {
			if err != nil {
				break
			}
			continue
		}
		cwd, _ = rec.Payload["cwd"].(string)
		if id, _ = rec.Payload["id"].(string); id == "" {
			id, _ = rec.Payload["session_id"].(string)
		}
		return id, cwd, rec.Payload, parseTimeAny(rec.Timestamp)
	}
	return "", "", nil, time.Time{}
}

// codexLineage is what a rollout's own session_meta says about where the thread
// came from. A sub-agent's names the thread that spawned it, as
// source.subagent.thread_spawn.parent_thread_id on codex 0.149.0; recall reads
// the edge to leave a live session's sub-agents out of it (#4547). A fork's
// names the thread it was forked from, as forked_from_id, and a fork is not
// told about its own source as if it were earlier work (#4549).
func codexLineage(harness string, payload map[string]any) (kind, parent string) {
	src, _ := payload["source"].(map[string]any)
	sub, _ := src["subagent"].(map[string]any)
	spawn, _ := sub["thread_spawn"].(map[string]any)
	if p, _ := spawn["parent_thread_id"].(string); p != "" {
		return "subagent", p
	}
	// Guardian reviews use source.subagent.other and put the parent on
	// session_meta itself. Treat every subagent variant as a child even when
	// its parent is absent, so the subagent indexing switch still applies.
	if sub != nil {
		p, _ := payload["parent_thread_id"].(string)
		return "subagent", p
	}
	if p, _ := payload["forked_from_id"].(string); p != "" {
		return "fork", p
	}
	if harness == "codex" {
		if srcStr, _ := payload["source"].(string); srcStr == "exec" {
			return model.KindHeadless, ""
		}
	}
	return "", ""
}

// codexLastTokenTotalBefore finds the last cumulative token_count total in the
// bounded window before offset so cumulative duplicates across an append cut
// are skipped cleanly.
func codexLastTokenTotalBefore(path string, offset int64) int64 {
	buf := readAlignedWindowBefore(path, offset)
	for _, raw := range slices.Backward(bytes.Split(buf, []byte("\n"))) {
		if !bytes.Contains(raw, []byte("token_count")) {
			continue
		}
		m, ok, _ := decodeJSONObjectLine(raw)
		if !ok || str(m["type"]) != "event_msg" {
			continue
		}
		payload, _ := m["payload"].(map[string]any)
		if str(payload["type"]) != "token_count" {
			continue
		}
		info, _ := payload["info"].(map[string]any)
		tot, _ := info["total_token_usage"].(map[string]any)
		if total := int64Of(tot["total_tokens"]); total > 0 {
			return total
		}
	}
	return 0
}

// codexLastTurnContextBefore returns the payload of the last turn_context
// record before offset so an incremental tail read inherits model and mode.
func codexLastTurnContextBefore(path string, offset int64) map[string]any {
	var found map[string]any
	eachLineBefore(path, offset, func(raw []byte) bool {
		if !bytes.Contains(raw, []byte("turn_context")) {
			return true
		}
		m, ok, _ := decodeJSONObjectLine(raw)
		if !ok || str(m["type"]) != "turn_context" {
			return true
		}
		payload, _ := m["payload"].(map[string]any)
		if payload == nil {
			return true
		}
		if str(payload["model"]) != "" {
			found = payload
			return false
		}
		if cm, _ := payload["collaboration_mode"].(map[string]any); cm != nil {
			found = payload
			return false
		}
		return true
	})
	return found
}

func codexGitBranch(payload map[string]any) string {
	gitMap, _ := payload["git"].(map[string]any)
	if gitMap == nil {
		return ""
	}
	b, _ := gitMap["branch"].(string)
	return strings.TrimSpace(b)
}

type codexPendingSwitch struct {
	prev string
	gen  int
}

type codexBranchTracker struct {
	branch  string
	gen     int
	pending map[string]codexPendingSwitch
}

func (t *codexBranchTracker) current() string {
	if t == nil {
		return ""
	}
	return t.branch
}

func (t *codexBranchTracker) setBranch(b string) {
	if t == nil {
		return
	}
	t.branch = b
	t.gen++
}

func (t *codexBranchTracker) resetTo(b string) {
	if t == nil {
		return
	}
	t.branch = b
	t.gen++
	t.pending = nil
}

func (t *codexBranchTracker) onRefSwitch(callID string, standalone bool) {
	if t == nil {
		return
	}
	prev := t.branch
	t.branch = ""
	t.gen++
	if standalone && callID != "" && prev != "" {
		if t.pending == nil {
			t.pending = map[string]codexPendingSwitch{}
		}
		t.pending[callID] = codexPendingSwitch{prev: prev, gen: t.gen}
	}
}

func (t *codexBranchTracker) onSwitchExit(callID string, code int) {
	if t == nil || callID == "" {
		return
	}
	ps, ok := t.pending[callID]
	if !ok {
		return
	}
	delete(t.pending, callID)
	if code != 0 && ps.gen == t.gen {
		t.branch = ps.prev
	}
}

type codexBranchReplay struct {
	tracker         *codexBranchTracker
	cwd             string
	ownID           string
	metaSeen        bool
	inherited       bool
	inheritedBranch string
}

// codexBranchStateBefore replays branch-affecting records in 0..offset in
// forward transcript order so incremental tail parses match full-file parses
// even across call/output boundaries and fork thread_settings_applied resets.
func codexBranchStateBefore(path string, offset int64, headCWD, headBranch string) *codexBranchTracker {
	r := &codexBranchReplay{
		tracker: &codexBranchTracker{branch: headBranch},
		cwd:     headCWD,
		ownID:   codexSessionID(path),
	}
	if offset <= 0 {
		return r.tracker
	}
	_ = scanJSONLBeforeSilent(path, offset, r.step)
	return r.tracker
}

func scanJSONLBeforeSilent(path string, offset int64, fn func(map[string]any)) error {
	dek, err := personalNotesDEK(path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	r := jsonlReader()
	defer func() { r.Reset(nil); jsonlReaders.Put(r) }()
	r.Reset(newVaultLineReader(io.LimitReader(f, offset), dek, len(dek) == 0 && path == NotesFile()))
	for {
		l, err := readJSONLine(r)
		m, ok := l.m, l.ok
		if !l.long {
			m, ok, _ = decodeJSONObjectLine(l.raw)
		}
		if ok {
			fn(m)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (r *codexBranchReplay) step(m map[string]any) {
	payload, _ := m["payload"].(map[string]any)
	if payload == nil {
		return
	}
	typ, _ := m["type"].(string)
	if typ == "session_meta" {
		r.stepSessionMeta(payload)
		return
	}
	pt, _ := payload["type"].(string)
	if pt == "thread_settings_applied" && r.inherited {
		r.tracker.resetTo(r.inheritedBranch)
		r.inherited = false
		return
	}
	if typ == "turn_context" {
		if b := codexGitBranch(payload); b != "" {
			r.tracker.setBranch(b)
		}
		return
	}
	if typ == "event_msg" || typ == "compacted" {
		return
	}
	if r.stepToolItem(pt, payload) {
		return
	}
	role, _ := payload["role"].(string)
	if HarnessAuthored(role) || role != "assistant" {
		return
	}
	txt := textFromContent(payload["content"])
	if txt == "" {
		txt, _ = payload["message"].(string)
	}
	if txt == "" || !strings.Contains(txt, "[external_agent_tool_") {
		return
	}
	codexWalkExternalAgent(txt, nil, func(_ codexExtSegment, in codexShellIn) {
		if in.Cmd != "" {
			codexTrackCommandBranch(in, "", r.cwd, r.tracker)
		}
	}, nil)
}

func (r *codexBranchReplay) stepSessionMeta(payload map[string]any) {
	if r.metaSeen {
		if r.cwd == "" {
			r.cwd, _ = payload["cwd"].(string)
		}
		if id, _ := payload["id"].(string); id != "" && id != r.ownID && !r.inherited {
			r.inherited = true
			r.inheritedBranch = r.tracker.branch
		}
		return
	}
	r.metaSeen = true
	if id, ok := payload["id"].(string); ok {
		if id != "" {
			r.ownID = id
		}
	} else if _, present := payload["id"]; !present {
		if id, _ := payload["session_id"].(string); id != "" {
			r.ownID = id
		}
	}
	if c, _ := payload["cwd"].(string); c != "" {
		r.cwd = c
	}
	if b := codexGitBranch(payload); b != "" {
		r.tracker.setBranch(b)
	}
}

func (r *codexBranchReplay) stepToolItem(pt string, payload map[string]any) bool {
	switch pt {
	case "function_call":
		name, _ := payload["name"].(string)
		if name != "exec_command" && name != "shell_command" {
			return true
		}
		var in codexShellIn
		if args, _ := payload["arguments"].(string); json.Unmarshal([]byte(args), &in) != nil {
			return true
		}
		if name == "shell_command" {
			in.Cmd = in.Command
		}
		if in.Cmd != "" {
			callID, _ := payload["call_id"].(string)
			codexTrackCommandBranch(in, callID, r.cwd, r.tracker)
		}
		return true
	case "function_call_output", "custom_tool_call_output":
		out := textFromContent(payload["output"])
		callID, _ := payload["call_id"].(string)
		if out != "" && callID != "" {
			if match := codexExit.FindStringSubmatch(out); match != nil {
				if code, err := strconv.Atoi(match[1]); err == nil && code >= 0 {
					r.tracker.onSwitchExit(callID, code)
				}
			}
		}
		return true
	case "custom_tool_call":
		if str(payload["name"]) != "exec" {
			return true
		}
		body, _ := payload["input"].(string)
		if body == "" {
			return true
		}
		callID, _ := payload["call_id"].(string)
		for _, in := range codexExecCalls(body) {
			if in.Cmd != "" {
				codexTrackCommandBranch(in, callID, r.cwd, r.tracker)
			}
		}
		return true
	default:
		return false
	}
}
