package sources

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// Gemini CLI records chats under ~/.gemini/tmp/<projectId>/chats/ in two
// generations: whole-session JSON files and newer JSONL logs where the first
// line is metadata and later lines are messages, "$set" metadata patches, or
// "$rewindTo" truncation markers. Project ids are either path-hashes or
// slugs; ~/.gemini/projects.json maps real paths to ids.

// GeminiHome honors GEMINI_CLI_HOME, the home-dir override Gemini CLI itself
// implements (it appends .gemini). The often-cited GEMINI_CONFIG_DIR only
// exists in upstream feature requests and is deliberately not read.
func GeminiHome() string {
	if h := os.Getenv("GEMINI_CLI_HOME"); h != "" {
		return filepath.Join(h, ".gemini")
	}
	return filepath.Join(Home(), ".gemini")
}

// GeminiRoot is the session-reading root; DEJA_GEMINI_ROOT overrides it
// without affecting where install writes.
func GeminiRoot() string {
	return EnvPath("DEJA_GEMINI_ROOT", GeminiHome())
}

// GeminiRoots returns GeminiRoot() followed by any readable .gemini stores
// under DEJA_HOME_ROOTS when DEJA_GEMINI_ROOT is not pinned.
func GeminiRoots() []string {
	roots := []string{GeminiRoot()}
	if os.Getenv("DEJA_GEMINI_ROOT") == "" {
		for _, h := range extraHomeRoots() {
			r := filepath.Join(h, ".gemini")
			if _, err := os.ReadDir(filepath.Join(r, "tmp")); err == nil && !slices.Contains(roots, r) {
				roots = append(roots, r)
			}
		}
	}
	return roots
}

// UnderGeminiRoot reports whether p sits inside any Gemini tmp directory.
func UnderGeminiRoot(p string) bool {
	if ingestio.UnderRoot(p, filepath.Join(GeminiRoot(), "tmp")) {
		return true
	}
	if os.Getenv("DEJA_GEMINI_ROOT") == "" {
		for _, h := range rawExtraHomeRoots() {
			if ingestio.UnderRoot(p, filepath.Join(h, ".gemini", "tmp")) {
				return true
			}
		}
	}
	return false
}

// GeminiSidecarFiles lists what a Gemini store keeps under `tmp` beside the
// chats: the per-project log the CLI writes for itself. Everything outside
// `tmp` is out of the walk entirely, because Antigravity's store lives in a
// sibling directory of the same root and has its own row (#3397).
//
// Gemini 0.60 also keeps, per project, `/chat save` checkpoints
// (checkpoint-<tag>.json), restore points (checkpoints/*.json) and task lists
// (<session>/tasks/*.json). None is a chat log the reader takes (#4474).
func GeminiSidecarFiles() []string {
	var out []string //nolint:prealloc // each root adds an unknown number of files
	for _, gRoot := range GeminiRoots() {
		out = append(out, walkFiles(filepath.Join(gRoot, "tmp"), func(p string) bool {
			base, dir := filepath.Base(p), filepath.Base(filepath.Dir(p))
			switch {
			case strings.EqualFold(base, "logs.json"):
				return true
			case strings.HasPrefix(base, "checkpoint-") && ingestio.HasExt(base, ".json"):
				return true
			case dir == "checkpoints" || dir == "tasks":
				return true
			}
			return false
		})...)
	}
	return out
}

// IsGeminiChatPath reports a path inside a Gemini CLI project's chats, the way
// a hook payload's transcript_path names one: under Gemini's home or deja's
// read root, or any .gemini/tmp/<project>/chats when a home override hides
// which one.
func IsGeminiChatPath(p string) bool {
	if p == "" {
		return false
	}
	slash := filepath.ToSlash(filepath.Clean(p))
	if !strings.Contains(slash, "/chats/") {
		return false
	}
	for _, root := range []string{GeminiHome(), GeminiRoot()} {
		tmp := filepath.ToSlash(filepath.Join(root, "tmp")) + "/"
		if strings.HasPrefix(slash, tmp) {
			return true
		}
	}
	return strings.Contains(slash, "/.gemini/tmp/")
}

// GeminiChatFiles lists every Gemini CLI chat file.
func GeminiChatFiles() []string {
	var out []string
	for _, gRoot := range GeminiRoots() {
		root := filepath.Join(gRoot, "tmp")
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			chats := filepath.Join(root, e.Name(), "chats")
			walked, under := walkRoot(chats)
			_ = filepath.WalkDir(walked, func(p string, d os.DirEntry, err error) error {
				// Regular files only: a FIFO matching the glob would block the
				// parser's Open forever (same hang walkFiles guards against).
				if err == nil && isRegularWalkEntry(d) && ingestio.HasExt(p, ".json", ".jsonl") {
					out = append(out, under(p))
				}
				return nil
			})
		}
	}
	return out
}

// LoadGemini reads every Gemini CLI session on this machine.
func LoadGemini() []model.Session {
	ss := parseFiles(GeminiChatFiles(), ParseGeminiFile)
	return dedupeGeminiSessions(ss)
}

// A session resumed from an old .json gets rewritten as .jsonl — keep the
// jsonl (richer, current) when both exist, whatever it holds: a rewind can
// leave it shorter than the stale .json. Two files of the same format are both
// kept: resuming a .jsonl session leaves a second .jsonl under the same id
// holding only the preamble, and keeping the later one dropped the whole
// conversation (#4213). The index decides which of those owns the row. A .json
// named after no .jsonl is weighed against the largest .jsonl of its id and
// replaces it only with more messages; weighing it against the first one read
// let it replace a resume stub and sit beside the real transcript. Decided per
// id over every file, so the answer does not depend on read order.
func dedupeGeminiSessions(ss []model.Session) []model.Session {
	byKey := map[string][]int{}
	for i, s := range ss {
		key := s.Key()
		byKey[key] = append(byKey[key], i)
	}
	drop := map[int]bool{}
	for _, idx := range byKey {
		if len(idx) < 2 {
			continue
		}
		jsonlStems := map[string]bool{}
		for _, i := range idx {
			if ingestio.HasExt(ss[i].Path, ".jsonl") {
				jsonlStems[ingestio.TrimExt(ss[i].Path, ".jsonl")] = true
			}
		}
		bestJ, bestN := -1, -1
		var jsons []int
		for _, i := range idx {
			if ingestio.HasExt(ss[i].Path, ".jsonl") {
				if bestJ < 0 || larger(ss[i], ss[bestJ]) { //nolint:gosec // bestJ indexes ss once set
					bestJ = i
				}
				continue
			}
			if ingestio.HasExt(ss[i].Path, ".json") && jsonlStems[ingestio.TrimExt(ss[i].Path, ".json")] {
				// Its own rewrite is held.
				drop[i] = true
				continue
			}
			jsons = append(jsons, i)
			if bestN < 0 || larger(ss[i], ss[bestN]) { //nolint:gosec // bestN indexes ss once set
				bestN = i
			}
		}
		if bestJ < 0 {
			continue
		}
		for _, i := range jsons {
			drop[i] = true
		}
		if bestN >= 0 && len(ss[bestN].Messages) > len(ss[bestJ].Messages) { //nolint:gosec // both index ss: bestJ >= 0 past the check above
			drop[bestN] = false
			drop[bestJ] = true
		}
	}
	out := make([]model.Session, 0, len(ss))
	for i, s := range ss {
		if !drop[i] {
			out = append(out, s)
		}
	}
	return out
}

// larger orders two files of one id by message count, then by path, so the
// pick does not depend on which was read first.
func larger(a, b model.Session) bool {
	if len(a.Messages) != len(b.Messages) {
		return len(a.Messages) > len(b.Messages)
	}
	return a.Path < b.Path
}

// ParseGeminiFile reads one Gemini CLI chat, .json or .jsonl.
func ParseGeminiFile(path string) ([]model.Session, error) {
	if ingestio.HasExt(path, ".jsonl") {
		return parseGeminiJSONL(path)
	}
	return parseGeminiJSON(path)
}

type geminiMessage struct {
	ID            string          `json:"id"`
	Timestamp     string          `json:"timestamp"`
	Type          string          `json:"type"`
	Content       json.RawMessage `json:"content"`
	Model         string          `json:"model"`
	Tokens        map[string]any  `json:"tokens"`
	UsageMetadata map[string]any  `json:"usageMetadata"`
	Usage         map[string]any  `json:"usage"`
	// ToolCalls is what the model ran: id, name, args and the result the
	// tool answered with. The reply also arrives as the next user record,
	// content [{functionResponse}], which is where the output is read from
	// so it is indexed once (#3293).
	ToolCalls json.RawMessage `json:"toolCalls"`
}

func parseGeminiJSON(path string) ([]model.Session, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, _ = ingestio.StripUTF8BOM(b)
	var doc struct {
		SessionID   string          `json:"sessionId"`
		StartTime   string          `json:"startTime"`
		LastUpdated string          `json:"lastUpdated"`
		Messages    []geminiMessage `json:"messages"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, nil //nolint:nilerr // not a session file (e.g. checkpoint) — skip quietly
	}
	if doc.SessionID == "" {
		return nil, nil
	}
	s := geminiSessionShell(path, doc.SessionID, doc.StartTime, doc.LastUpdated)
	appendGeminiMessages(&s, doc.Messages)
	if len(s.Messages) == 0 {
		return nil, nil
	}
	resolveHomeOrEmptyProject(&s)
	return []model.Session{s}, nil
}

func parseGeminiJSONL(path string) ([]model.Session, error) {
	return parseGeminiJSONLWith(path, func(fn func(map[string]any)) error {
		return scanJSONLFromOffset(path, 0, fn)
	})
}

// parseGeminiJSONLWith reads Gemini records from scan; path only names the
// session and finds its project.
func parseGeminiJSONLWith(path string, scan func(func(map[string]any)) error) ([]model.Session, error) {
	var s model.Session
	started := false
	var msgs []geminiMessage
	calls := map[string]json.RawMessage{} // a gemini turn's toolCalls, by id
	msgAt := map[string]int{}             // id -> index in msgs, rebuilt when msgs is
	reindex := func() {
		msgAt = make(map[string]int, len(msgs))
		for i, m := range msgs {
			if m.ID != "" {
				msgAt[m.ID] = i
			}
		}
	}
	err := scan(func(m map[string]any) {
		if !started {
			id, _ := m["sessionId"].(string)
			if id == "" {
				return
			}
			st, _ := m["startTime"].(string)
			lu, _ := m["lastUpdated"].(string)
			s = geminiSessionShell(path, id, st, lu)
			// Gemini 0.64 writes a sub-agent's run to chats/<parent>/<child>.jsonl
			// and says so in the header. Without the parent, recall from the
			// live session answered with its own sub-agents (#5134).
			if kind, _ := m["kind"].(string); kind == "subagent" {
				s.Kind = "subagent"
				if parent := filepath.Base(filepath.Dir(path)); parent != "chats" {
					s.Parent = parent
				}
			}
			started = true
			return
		}
		if patch, ok := m["$set"].(map[string]any); ok {
			if lu, _ := patch["lastUpdated"].(string); lu != "" {
				if t, err := time.Parse(time.RFC3339Nano, lu); err == nil {
					s.Touch(t)
				}
			}
			// Newer Gemini CLI builds write the message state inside $set
			// snapshots (sometimes the only message-bearing lines in the
			// file). A snapshot is merged by id rather than taken whole:
			// on --resume Gemini writes back its rebuilt history, which
			// leaves out every user turn starting with <hook_context> —
			// the prompts deja's own recall was attached to — and they
			// left the index with it (#4214). $rewindTo is the record that
			// takes turns out.
			if list, ok := patch["messages"].([]any); ok {
				var snap []geminiMessage
				for _, item := range list {
					raw, err := json.Marshal(item)
					if err != nil {
						continue
					}
					var gm geminiMessage
					if json.Unmarshal(raw, &gm) == nil && gm.Type != "" {
						snap = append(snap, gm)
					}
				}
				msgs = mergeGeminiSnapshot(msgs, snap, calls)
				reindex()
			}
			return
		}
		if rid, ok := m["$rewindTo"].(string); ok {
			for i, msg := range slices.Backward(msgs) {
				if msg.ID == rid {
					msgs = msgs[:i]
					reindex()
					break
				}
			}
			return
		}
		raw, _ := json.Marshal(m) //nolint:errchkjson // m was decoded from JSON, so it encodes
		var gm geminiMessage
		if json.Unmarshal(raw, &gm) == nil && gm.Type != "" {
			if gm.ID != "" && gm.Type == "gemini" && geminiHasCalls(gm.ToolCalls) {
				calls[gm.ID] = gm.ToolCalls
			}
			// A turn written again under its id — a gemini turn once its
			// toolCalls arrive — replaces the earlier line, as Gemini's own
			// loader does.
			if i, ok := msgAt[gm.ID]; ok && gm.ID != "" && i < len(msgs) && msgs[i].ID == gm.ID {
				msgs[i] = gm
			} else {
				msgAt[gm.ID] = len(msgs)
				msgs = append(msgs, gm)
			}
		}
	})
	if !started {
		return nil, err
	}
	msgs = dedupeGeminiFunctionResponses(msgs)
	appendGeminiMessages(&s, msgs)
	if len(s.Messages) == 0 {
		return nil, err
	}
	resolveHomeOrEmptyProject(&s)
	return []model.Session{s}, err
}

// dedupeGeminiFunctionResponses removes response parts Gemini writes again
// when a session is resumed. Gemini 0.64 gives those records new message ids,
// so the normal turn-id replacement above cannot recognize them as repeats.
func dedupeGeminiFunctionResponses(msgs []geminiMessage) []geminiMessage {
	seen := map[string]bool{}
	out := msgs[:0]
	for _, m := range msgs {
		var parts []json.RawMessage
		if json.Unmarshal(m.Content, &parts) != nil {
			out = append(out, m)
			continue
		}
		kept := parts[:0]
		removed := false
		for _, raw := range parts {
			var part struct {
				FunctionResponse *struct {
					ID string `json:"id"`
				} `json:"functionResponse"`
			}
			if json.Unmarshal(raw, &part) == nil && part.FunctionResponse != nil && part.FunctionResponse.ID != "" {
				if seen[part.FunctionResponse.ID] {
					removed = true
					continue
				}
				seen[part.FunctionResponse.ID] = true
			}
			kept = append(kept, raw)
		}
		if !removed {
			out = append(out, m)
			continue
		}
		if len(kept) == 0 {
			continue
		}
		m.Content, _ = json.Marshal(kept) //nolint:errchkjson // kept elements came from valid JSON
		out = append(out, m)
	}
	return out
}

// mergeGeminiSnapshot applies a $set snapshot to the turns read so far. The
// snapshot is Gemini's own history and is taken in its order — compression,
// rollback and masking all rewrite it that way — with one exception: on
// --resume Gemini rebuilds history without the user turns its loader ignores
// (isIgnoredUserContent: empty, or starting with <hook_context>,
// <session_context>, / or ?), and a prompt deja's recall was prepended to is
// one of them (#4214). Those turns go back in, before the next turn read
// earlier that the snapshot kept.
func mergeGeminiSnapshot(msgs, snap []geminiMessage, calls map[string]json.RawMessage) []geminiMessage {
	inSnap := map[string]bool{}
	for _, m := range snap {
		if m.ID != "" {
			inSnap[m.ID] = true
		}
	}
	// Each dropped turn waits for the next old turn the snapshot still holds.
	before := map[string][]geminiMessage{}
	var tail, pending []geminiMessage
	for _, m := range msgs {
		switch {
		case m.ID != "" && inSnap[m.ID]:
			if len(pending) > 0 {
				before[m.ID] = append(before[m.ID], pending...)
				pending = nil
			}
		case geminiResumeDrops(m):
			pending = append(pending, m)
		}
	}
	tail = pending
	// A snapshot is history-shaped: a turn that ran a tool holds the
	// functionCall in its content and no toolCalls, so taken as is it lost the
	// command and its exit — every one before a resume or a compaction. The
	// record written earlier under the same id still has them; calls keeps
	// them by id across snapshots, since a resume first writes one that holds
	// only the opening context.
	var out []geminiMessage
	for _, m := range snap {
		if c, ok := calls[m.ID]; ok && m.Type == "gemini" && !geminiHasCalls(m.ToolCalls) {
			m.ToolCalls = c
		}
		out = append(out, before[m.ID]...)
		out = append(out, m)
	}
	return append(out, tail...)
}

func geminiHasCalls(raw json.RawMessage) bool {
	var calls []any
	return json.Unmarshal(raw, &calls) == nil && len(calls) > 0
}

// geminiResumeDrops mirrors Gemini's isIgnoredUserContent: the user turns its
// resume leaves out of the history it writes back.
func geminiResumeDrops(m geminiMessage) bool {
	if m.Type != "user" || m.ID == "" {
		return false
	}
	t := strings.TrimSpace(geminiContentText(m.Content))
	return t == "" || strings.HasPrefix(t, "/") || strings.HasPrefix(t, "?") ||
		strings.HasPrefix(t, "<session_context>") || strings.HasPrefix(t, "<hook_context>")
}

func geminiSessionShell(path, id, startTime, lastUpdated string) model.Session {
	s := model.Session{Harness: "gemini", ID: id, Project: geminiProjectName(path), Path: path}
	if t, err := time.Parse(time.RFC3339Nano, startTime); err == nil {
		s.Touch(t)
	}
	if t, err := time.Parse(time.RFC3339Nano, lastUpdated); err == nil {
		s.Touch(t)
	}
	return s
}

func appendGeminiMessages(s *model.Session, msgs []geminiMessage) {
	// A shell call's command record, by call id, so the exit status its
	// result reports can ride on it.
	shellAt := map[string]int{}
	errCounted := map[string]bool{}
	// The directory the session ran in, read once and only when a call
	// names a relative path.
	dir, dirRead := "", false
	projectDir := func() string {
		if !dirRead {
			dir, dirRead = GeminiProjectDir(s.Path), true
		}
		return dir
	}
	for _, m := range msgs {
		var role string
		switch m.Type {
		case "user":
			role = "user"
		case "gemini", "model":
			role = "assistant"
		default:
			continue // info/error/warning noise
		}
		t, _ := time.Parse(time.RFC3339Nano, m.Timestamp)
		if t.IsZero() {
			t = s.Started
		}
		if role == "assistant" {
			if m.Model != "" {
				s.SetModel("", m.Model)
			}
			switch {
			case len(m.Tokens) > 0:
				applyUsageMap(s, m.Tokens)
			case len(m.UsageMetadata) > 0:
				applyUsageMap(s, m.UsageMetadata)
			case len(m.Usage) > 0:
				applyUsageMap(s, m.Usage)
			}
			geminiCountToolCalls(s, m, errCounted)
		}
		// The work rides on the same records as the talk: a gemini record's
		// toolCalls name the command and the file, a user record made of
		// functionResponse parts carries what came back. Read as text only,
		// a Gemini store yielded no command, no tool output and no fix pair
		// (#3293). Qwen's dialect follows Gemini's tool names, so the same
		// reader serves both.
		if work := geminiWorkRecords(m, projectDir, t); len(work) > 0 {
			s.Touch(t)
			start := len(s.Messages)
			s.Messages = append(s.Messages, work...)
			geminiNoteShellCalls(s, m, start, shellAt)
		}
		geminiNoteExits(s, m, shellAt, errCounted)
		text := geminiContentText(m.Content)
		if text == "" {
			continue
		}
		// Compression hands the model its own summary back as a user turn.
		if role == "user" && strings.HasPrefix(strings.TrimSpace(text), "<state_snapshot>") {
			role = RoleSummary
		}
		s.Touch(t)
		s.Messages = append(s.Messages, model.Message{Role: role, Text: text, Time: t})
	}
}

// geminiExit is the status run_shell_command reports in its result:
// "Exit Code: 128". Codex, opencode and Cursor commands carry `→ exit N` on a
// non-zero exit, which is what the failed-command recall reads; a Gemini
// failure read like a success without it (#4208).
var geminiExit = regexp.MustCompile(`^Exit Code: (\d+)$`)

// geminiExitCode reads the status from the footer Gemini writes after the
// output — Exit Code (only when non-zero), then Signal, Background PIDs and
// the process group — so a line the command printed itself is not taken for
// it. 0 when the footer carries none.
//
// Qwen writes the same footer, Exit Code and process group always, at the end
// of a block that starts "Command: " (or "Tool output was too large…" when it
// truncated the block, keeping its tail). After it, past a blank line, come
// notes — a hint for a long foreground run, an attribution warning on git
// commit — and the context deja's own failure hook adds, in any number of
// paragraphs (#4255). So on Qwen's block every paragraph under the footer is
// skipped. Anywhere else — Gemini, or a Qwen timeout or cancel, which have no
// footer — the footer is the tail or there is none, and one the command
// printed further up is its output.
func geminiExitCode(out string) int {
	code, _ := geminiExitCodeKnown(out)
	return code
}

func geminiExitCodeKnown(out string) (int, bool) {
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	qwenBlock := false
	for _, l := range lines {
		if l == "" || l == "<untrusted_context>" {
			continue
		}
		qwenBlock = strings.HasPrefix(l, "Command: ") || strings.HasPrefix(l, qwenTruncatedPrefix)
		break
	}
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if l == "" || l == "</untrusted_context>" || l == qwenSaveFailedNote {
			continue
		}
		if !qwenBlock {
			if geminiFooterRank(l) < 0 {
				return 0, false
			}
			return geminiFooterExitKnown(lines[:i+1])
		}
		if strings.HasPrefix(l, "Process Group PGID: ") {
			return geminiFooterExitKnown(lines[:i+1])
		}
		// Not the footer's last line: skip this paragraph.
		for i > 0 && lines[i-1] != "" {
			i--
		}
	}
	return 0, false
}

// qwenTruncatedPrefix opens a shell result Qwen cut down to its head and tail.
const qwenTruncatedPrefix = "Tool output was too large and has been truncated"

// qwenSaveFailedNote is the line Qwen puts straight under a truncated result
// when it could not save the whole output to a file.
const qwenSaveFailedNote = "[Note: Could not save full output to file]"

// geminiFooterOrder is the order the footer's lines are written in.
var geminiFooterOrder = []string{"Exit Code: ", "Signal: ", "Background PIDs: ", "Process Group PGID: "}

// geminiFooterRank is a line's place in geminiFooterOrder, -1 when it is not
// a footer line.
func geminiFooterRank(l string) int {
	if geminiExit.MatchString(l) {
		return 0
	}
	for r, label := range geminiFooterOrder[1:] {
		if strings.HasPrefix(l, label) {
			return r + 1
		}
	}
	return -1
}

// geminiFooterExit reads the footer that ends lines: walking up, each line
// must come earlier in the written order than the one below it, so a line of
// output that happens to look like a footer line is not taken into it.
func geminiFooterExitKnown(lines []string) (int, bool) {
	below := len(geminiFooterOrder)
	for _, line := range slices.Backward(lines) {
		r := geminiFooterRank(line)
		if r < 0 || r >= below {
			return 0, false
		}
		if r == 0 {
			m := geminiExit.FindStringSubmatch(line)
			code, err := strconv.Atoi(m[1])
			if err != nil {
				return 0, false
			}
			return code, true
		}
		below = r
	}
	return 0, false
}

type geminiCall struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Status string         `json:"status"`
	Args   map[string]any `json:"args"`
	Result []struct {
		FunctionResponse *geminiResponse `json:"functionResponse"`
	} `json:"result"`
}

func geminiCountToolCalls(s *model.Session, m geminiMessage, errCounted map[string]bool) {
	var calls []geminiCall
	if len(m.ToolCalls) == 0 || json.Unmarshal(m.ToolCalls, &calls) != nil {
		return
	}
	for _, c := range calls {
		if c.Name != "" {
			s.AddToolCall(c.Name, false)
		}
		if failedCall(c.Status) {
			s.ToolErrors++
			if c.ID != "" {
				errCounted[c.ID] = true
			}
		}
	}
}

type geminiResponse struct {
	ID       string `json:"id"`
	Response struct {
		Output string `json:"output"`
		Error  string `json:"error"`
	} `json:"response"`
}

// geminiNoteShellCalls maps each shell call in m to the command record it
// produced among s.Messages[start:].
func geminiNoteShellCalls(s *model.Session, m geminiMessage, start int, shellAt map[string]int) {
	var calls []geminiCall
	if len(m.ToolCalls) == 0 || json.Unmarshal(m.ToolCalls, &calls) != nil {
		return
	}
	used := map[int]bool{}
	for _, c := range calls {
		if c.ID == "" {
			continue
		}
		// An id seen again belongs to this call now, recorded or not.
		delete(shellAt, c.ID)
		cmd, _ := c.Args["command"].(string)
		if !qwenDialect.isShellTool(c.Name) || cmd == "" {
			continue
		}
		for i := start; i < len(s.Messages); i++ {
			if !used[i] && s.Messages[i].Role == RoleCommand && s.Messages[i].Text == "$ "+cmd {
				shellAt[c.ID], used[i] = i, true
				break
			}
		}
	}
}

// geminiNoteExits counts tool failures and appends a command's exit status from
// the call's own result or from the functionResponse record that follows.
func geminiNoteExits(s *model.Session, m geminiMessage, shellAt map[string]int, errCounted map[string]bool) {
	var resps []*geminiResponse
	var calls []geminiCall
	if len(m.ToolCalls) > 0 && json.Unmarshal(m.ToolCalls, &calls) == nil {
		for _, c := range calls {
			for _, r := range c.Result {
				resps = append(resps, r.FunctionResponse)
			}
		}
	}
	var blocks []struct {
		FunctionResponse *geminiResponse `json:"functionResponse"`
	}
	if json.Unmarshal(m.Content, &blocks) == nil {
		for _, b := range blocks {
			resps = append(resps, b.FunctionResponse)
		}
	}
	for _, r := range resps {
		if r == nil {
			continue
		}
		code, hasExit := geminiExitCodeKnown(r.Response.Output)
		if !hasExit {
			code, hasExit = geminiExitCodeKnown(r.Response.Error)
		}
		errTrim := strings.TrimSpace(r.Response.Error)
		failed := (hasExit && code != 0) || (errTrim != "" && errTrim != "(none)")
		if failed && (r.ID == "" || !errCounted[r.ID]) {
			s.ToolErrors++
		}
		if r.ID != "" {
			errCounted[r.ID] = true
		}
		i, ok := shellAt[r.ID]
		if !ok {
			continue
		}
		if hasExit && code >= 0 && !strings.Contains(s.Messages[i].Text, "  → exit ") {
			s.Messages[i].Text += fmt.Sprintf("  → exit %d", code)
		}
		delete(shellAt, r.ID) // once: the result arrives on both records
	}
}

// geminiReadManyPaths puts read_many_files' include in the form the other
// tools' paths take: a directory ("docs/") is not a file the session read,
// and a path is relative to the project (#4494).
func geminiReadManyPaths(args map[string]any, projectDir func() string) {
	items, ok := args["include"].([]any)
	if !ok {
		return
	}
	var out []any
	for _, it := range items {
		p, _ := it.(string)
		if p == "" || strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`) {
			continue
		}
		if !isAbsolutePath(p) && !strings.ContainsAny(p, "*?[{") {
			p = resolveToolPath(p, projectDir())
		}
		out = append(out, p)
	}
	args["include"] = out
}

// geminiWorkRecords turns a record's toolCalls (the calls, without their
// results) and its functionResponse parts (the results) into work records.
func geminiWorkRecords(m geminiMessage, projectDir func() string, t time.Time) []model.Message {
	var parts []any
	if len(m.ToolCalls) > 0 {
		var calls []struct {
			Name   string         `json:"name"`
			Status string         `json:"status"`
			Args   map[string]any `json:"args"`
		}
		if json.Unmarshal(m.ToolCalls, &calls) == nil {
			for _, c := range calls {
				if failedCall(c.Status) && !qwenDialect.isShellTool(c.Name) {
					continue
				}
				if c.Name == "read_many_files" {
					geminiReadManyPaths(c.Args, projectDir)
				}
				if c.Name != "" && c.Args != nil {
					parts = append(parts, map[string]any{"functionCall": map[string]any{"name": c.Name, "args": c.Args}})
				}
			}
		}
	}
	var blocks []map[string]any
	if json.Unmarshal(m.Content, &blocks) == nil {
		for _, p := range blocks {
			if resp, ok := p["functionResponse"]; ok {
				parts = append(parts, map[string]any{"functionResponse": resp})
			}
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return qwenWorkRecords(parts, t)
}

// content is a string or an array of Part objects ({"text": ...} и др.)
func geminiContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var parts []map[string]any
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if t, _ := p["text"].(string); t != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(t)
			}
		}
		return b.String()
	}
	return ""
}

// geminiProjectName resolves .gemini/tmp/<id>/chats/x -> a display name:
// projects.json reverse mapping first, then a .project_root marker, then the
// raw id (slug or hash).
func geminiProjectName(path string) string {
	if dir := GeminiProjectDir(path); dir != "" {
		return projectName(dir)
	}
	return filepath.Base(geminiIDDir(path))
}

// GeminiProjectDir is the directory a Gemini CLI session ran in, from the
// store's own records: the project folder keeps it in .project_root, and
// projects.json maps it to the folder. "" when neither names one — older stores
// key the folder by a hash of the path and keep nothing to invert.
func GeminiProjectDir(path string) string {
	idDir := geminiIDDir(path)
	// .project_root first: Gemini treats it as the authority and deletes a
	// projects.json entry that disagrees with it.
	if b, err := os.ReadFile(filepath.Join(idDir, ".project_root")); err == nil {
		b, _ = ingestio.StripUTF8BOM(b)
		if dir := strings.TrimSpace(string(b)); dir != "" {
			return dir
		}
	}
	return geminiProjectFromRegistry(filepath.Base(idDir))
}

// geminiIDDir is .../tmp/<id> for a chat file under it.
func geminiIDDir(path string) string {
	idDir := filepath.Dir(filepath.Dir(path)) // .../tmp/<id>
	// subagent files nest one deeper: chats/<parent>/<sid>.jsonl
	if filepath.Base(filepath.Dir(path)) != "chats" && filepath.Base(idDir) == "chats" {
		idDir = filepath.Dir(idDir)
	}
	return idDir
}

// geminiProjectFromRegistry is the directory projects.json maps to this
// project id.
func geminiProjectFromRegistry(id string) string {
	b, err := os.ReadFile(filepath.Join(GeminiRoot(), "projects.json"))
	if err != nil {
		return ""
	}
	b, _ = ingestio.StripUTF8BOM(b)
	var doc struct {
		Projects map[string]string `json:"projects"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return ""
	}
	for path, pid := range doc.Projects {
		if pid == id {
			return path
		}
	}
	return ""
}
