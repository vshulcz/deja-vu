package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// The generic scanner decodes every transcript line into map[string]any behind a
// per-line json.Decoder. On a real corpus that path allocated 4.4 GB of the
// 8.6 GB a full rebuild spends, and 96.9% of it came from this parser alone —
// claude transcripts are the bulk of most stores.
//
// Four fields are wanted out of a line that carries twenty. Declaring them costs
// −39% time and −89% bytes against decoding into a map, measured on a real line;
// reusing the decoder instead, which is the obvious fix, buys 3%.
//
// The two fields whose type varies stay raw and are decoded by hand, because
// that variance is the reason the generic path existed:
//
//	timestamp:  "2026-01-02T03:04:05Z"  or  1767323045
//	content:    "plain text"            or  [{"type":"text","text":"…"}, …]
type claudeLine struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId"`
	GitBranch string          `json:"gitBranch"`
	Timestamp json.RawMessage `json:"timestamp"`
	Message   *claudeMessage  `json:"message"`
	// A sidechain file is a subagent's own run. Every line in it repeats the
	// parent's sessionId, so keying on that folded the child's work into the
	// parent and one of the two won (#1384). agentId is what identifies the
	// child, and attributionAgent names which agent it was.
	IsSidechain      bool   `json:"isSidechain"`
	AgentID          string `json:"agentId"`
	AttributionAgent string `json:"attributionAgent"`
	// IsMeta marks a user-role record Claude Code wrote itself — a loaded
	// skill's body, a prompt a cron job re-fired, the /fork notice, an image
	// placeholder. Indexed as the person's words, a skill body became 52
	// questions nobody asked on one machine (#3267).
	IsMeta bool `json:"isMeta"`
	// Entrypoint is how the session was started: "cli" for a person at the
	// interactive prompt, "sdk-cli" for `claude -p` and the SDK, where the
	// "user" turns are whatever a script or a parent agent sent.
	Entrypoint string `json:"entrypoint"`
	// IsCompactSummary marks the user-role record Claude Code writes after a
	// compaction: the model's summary of the turns it dropped. Filed as user
	// speech it named every topic a marathon touched, and on 453 real recall
	// questions 191 of 622 first-hit quotes came out of 41 such records.
	IsCompactSummary bool `json:"isCompactSummary"`
	// RequestID is the API call this record reports on. A store that appends a
	// snapshot per stream chunk repeats it, which is how a run of prefixes is
	// recognised as one reply (#3644).
	RequestID string `json:"requestId"`
	// UUID is the record's own id, the fallback identity when neither
	// requestId nor message.id is present.
	UUID string `json:"uuid"`
	// Subtype and URL carry remote control's bridge_status record, whose URL
	// ends in the session_01… id a person copies from claude.ai/code (#4667).
	Subtype string `json:"subtype"`
	URL     string `json:"url"`
	// ForkedFrom is stamped on every record a /branch copied out of its
	// source (2.1.302); its sessionId is the session the branch came from.
	ForkedFrom *struct {
		SessionID string `json:"sessionId"`
	} `json:"forkedFrom"`
	// Origin carries peer provenance, e.g. a subagent hand-back report sent
	// to the parent session with isMeta: true (#5985).
	Origin *claudeOrigin `json:"origin"`
}

type claudeOrigin struct {
	Kind         string `json:"kind"`
	From         string `json:"from"`
	SenderTaskID string `json:"senderTaskId"`
	Name         string `json:"name"`
	Body         string `json:"body"`
}

func isClaudeSubagentReport(body, msgText string) bool {
	return strings.Contains(body, "hand-back") || strings.Contains(msgText, "hand-back")
}

// stripSubagentFrame removes the subagent hand-back envelope prefix line,
// preserving the report content indented or unindented (#5985).
func stripSubagentFrame(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[Subagent hand-back]") {
		_, s, _ = strings.Cut(s, "\n")
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if after, ok := strings.CutPrefix(l, "  "); ok {
			lines[i] = after
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

type claudeMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	// ID identifies the API call a streaming snapshot belongs to, beside the
	// line's own requestId. Used only where a store writes snapshots.
	ID    string       `json:"id"`
	Model string       `json:"model"`
	Usage *claudeUsage `json:"usage"`
}

type claudeUsage struct {
	InputTokens          int64 `json:"input_tokens"`
	OutputTokens         int64 `json:"output_tokens"`
	CacheReadInputTokens int64 `json:"cache_read_input_tokens"`
	OutputTokensDetails  struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

func parseClaudeTypedFromOffset(path string, offset int64) ([]model.Session, error) {
	priorUsage, priorExplicit, priorFork := seedClaudeBefore(path, offset)
	return parseClaudeTypedWithOptions(path, func(fn func([]byte)) error {
		return scanJSONLBytes(path, offset, fn)
	}, claudeParseOptions{
		Harness:       "claude",
		priorUsage:    priorUsage,
		priorExplicit: priorExplicit,
		priorFork:     priorFork,
	})
}

// seedClaudeBefore opens path once before offset to seed per-call token totals
// and entrypoint/forkedFrom lineage from the trailing window and, when offset
// exceeds callWindow, the first 16 lines. When offset <= callWindow the
// trailing window already starts at byte 0, avoiding a second read.
func seedClaudeBefore(path string, offset int64) (map[string]model.Tokens, int, string) {
	if offset <= 0 {
		return nil, 0, ""
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, ""
	}
	defer func() { _ = f.Close() }()

	var usage map[string]model.Tokens
	var explicit int
	var forkedFrom string
	noteLine := func(raw []byte) {
		wantFork := forkedFrom == "" && bytes.Contains(raw, []byte(`"forkedFrom"`))
		wantEP := explicit != -1 && bytes.Contains(raw, []byte(`"entrypoint"`))
		if !wantFork && !wantEP {
			return
		}
		var v struct {
			Entrypoint string `json:"entrypoint"`
			ForkedFrom *struct {
				SessionID string `json:"sessionId"`
			} `json:"forkedFrom"`
		}
		if json.Unmarshal(trimJSONSpace(raw), &v) != nil {
			return
		}
		explicit = claudeNoteHeadless(explicit, "claude", v.Entrypoint)
		if forkedFrom == "" && v.ForkedFrom != nil && v.ForkedFrom.SessionID != "" {
			forkedFrom = v.ForkedFrom.SessionID
		}
	}

	for raw := range bytes.SplitSeq(readAlignedWindowFrom(f, offset), []byte("\n")) {
		noteLine(raw)
		usage = seedClaudeUsageLine(usage, raw)
	}
	if offset <= callWindow || (explicit == -1 && forkedFrom != "") {
		return usage, explicit, forkedFrom
	}

	r := jsonlReader()
	r.Reset(io.LimitReader(f, offset))
	for range 16 {
		line, _, readErr := readLineBytes(r)
		if len(line) > 0 {
			noteLine(line)
		}
		if readErr != nil {
			break
		}
	}
	r.Reset(nil)
	jsonlReaders.Put(r)
	return usage, explicit, forkedFrom
}

func seedClaudeUsageBefore(path string, offset int64) map[string]model.Tokens {
	buf := readAlignedWindowBefore(path, offset)
	if len(buf) == 0 {
		return nil
	}
	var out map[string]model.Tokens
	for raw := range bytes.SplitSeq(buf, []byte("\n")) {
		out = seedClaudeUsageLine(out, raw)
	}
	return out
}

func seedClaudeUsageLine(out map[string]model.Tokens, raw []byte) map[string]model.Tokens {
	if !bytes.Contains(raw, []byte(`"usage"`)) {
		return out
	}
	var v claudeLine
	if json.Unmarshal(trimJSONSpace(raw), &v) != nil || (v.Type != "assistant" && v.Type != "user") || v.Message == nil || v.Message.Usage == nil {
		return out
	}
	key := claudeCallIdentity(v)
	if key == "" {
		return out
	}
	if out == nil {
		out = map[string]model.Tokens{}
	}
	u := v.Message.Usage
	cur := out[key]
	cur.Input = max(cur.Input, u.InputTokens)
	cur.Output = max(cur.Output, u.OutputTokens)
	cur.Reasoning = max(cur.Reasoning, u.OutputTokensDetails.ThinkingTokens)
	cur.CacheRead = max(cur.CacheRead, u.CacheReadInputTokens)
	out[key] = cur
	return out
}

// parseClaudeTypedWithScanner keeps normalization independent from where a
// bounded caller obtained its records. The normal file parser above remains
// the sole owner of filesystem I/O; compaction supplies its already-read
// memory slice so no unredacted temporary transcript reaches disk.
func parseClaudeTypedWithScanner(path string, scan func(func([]byte)) error) ([]model.Session, error) {
	return parseClaudeTypedWithOptions(path, scan, claudeParseOptions{Harness: "claude"})
}

// claudeParseOptions are the differences between the stores that share Claude
// Code's transcript format.
type claudeParseOptions struct {
	// Harness names the store on every session it produces.
	Harness string
	// CollapseSnapshots keeps one record per API call where the store appends a
	// snapshot per stream chunk, as Cherry Studio does (#3644).
	CollapseSnapshots bool
	// priorUsage seeds max per-call token totals seen before an append offset so
	// trailing content blocks contribute only deltas above prior totals.
	priorUsage    map[string]model.Tokens
	priorExplicit int
	priorFork     string
}

func parseClaudeTypedWithOptions(path string, scan func(func([]byte)) error,
	opts claudeParseOptions) ([]model.Session, error) {
	harness := opts.Harness
	if harness == "" {
		harness = "claude"
	}
	// index of the message a request id last wrote, for the collapse
	snapshotAt := map[string]int{}
	// Where each Bash call's record landed, so the result that arrives later
	// can stamp its outcome onto it.
	commandAt := map[string][]int{}
	// Where each Edit call's RoleEdit records landed, by tool_use id, so a
	// matching tool_result with is_error: true can drop them (#6785).
	editAt := map[string][]int{}
	droppedEdits := map[int]bool{}
	var pendingInlineSlots [][]int
	var pendingInlineEditSlots [][]int
	// Claude Code writes one JSONL record per content block of an API reply and
	// repeats the reply's usage block on each line, so token totals are keyed
	// by API call identity before summing across the session (#5996).
	usageByCall := map[string]model.Tokens{}
	var usageOrder []string
	seenTools := map[string]bool{}
	seenToolResults := map[string]bool{}
	lineSeq := 0
	forkedFrom := opts.priorFork
	headlessExplicit := opts.priorExplicit
	s := model.Session{
		Harness: harness,
		ID:      strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Project: claudeProjectNameFor(path),
		Path:    path,
	}
	err := scan(func(line []byte) {
		var v claudeLine
		if json.Unmarshal(line, &v) != nil {
			diagMalformedLine(path)
			return
		}
		headlessExplicit = claudeNoteHeadless(headlessExplicit, harness, v.Entrypoint)
		if v.Type == "system" && v.Subtype == "bridge_status" {
			if id := RemoteSessionID(v.URL); id != "" {
				s.RemoteID = id
			}
			return
		}
		if v.ForkedFrom != nil && forkedFrom == "" {
			forkedFrom = v.ForkedFrom.SessionID
		}
		if v.Type != "user" && v.Type != "assistant" {
			return
		}
		isPeer := v.Type == "user" && v.IsMeta && v.Origin != nil && v.Origin.Kind == "peer"
		if v.Type == "user" && v.IsMeta && !isPeer {
			return
		}
		claudeStampIdentity(&s, &v)
		t := claudeTime(v.Timestamp)
		s.Touch(t)
		role := v.Type
		txt := ""
		// Split once: each reader below used to decode the content array
		// itself, six copies of every tool output per line (#5586).
		var content *claudeContent
		if v.Message != nil {
			lineSeq++
			if v.Message.Model != "" {
				s.SetModel("", v.Message.Model)
			}
			if u := v.Message.Usage; u != nil {
				key := claudeCallIdentity(v)
				if key == "" {
					key = strconv.Itoa(lineSeq)
				}
				cur, ok := usageByCall[key]
				if !ok {
					usageOrder = append(usageOrder, key)
					if prior, hasPrior := opts.priorUsage[key]; hasPrior {
						cur = prior
					}
				}
				cur.Input = max(cur.Input, u.InputTokens)
				cur.Output = max(cur.Output, u.OutputTokens)
				cur.Reasoning = max(cur.Reasoning, u.OutputTokensDetails.ThinkingTokens)
				cur.CacheRead = max(cur.CacheRead, u.CacheReadInputTokens)
				usageByCall[key] = cur
			}
			content = splitClaudeContent(v.Message.Content)
			if v.Message.Role != "" {
				role = v.Message.Role
			}
			var toolOut bool
			txt, toolOut = claudeTextKindIn(content)
			if toolOut {
				role = RoleToolOutput
			}
		}
		if isPeer {
			if txt == "" {
				txt = v.Origin.Body
			}
			if !isClaudeSubagentReport(v.Origin.Body, txt) {
				return
			}
			role = "assistant"
			txt = stripSubagentFrame(txt)
		}
		if v.Type == "user" && v.IsCompactSummary && role == "user" {
			role = RoleSummary
		}
		if role == "user" {
			typed := claudeTyped(&v, content, txt, harness, path)
			if typed != "" {
				s.Typed = append(s.Typed, typed)
			}
			s.Planted = append(s.Planted, claudePlanted(&v, txt, harness, path)...)
			txt = UnwrapPastedContent(txt)
		}
		if txt != "" {
			// A snapshot run is one reply: the later record carries the longer
			// text, so it replaces the earlier rather than following it.
			if key := claudeCallIdentity(v); opts.CollapseSnapshots && key != "" {
				if at, ok := snapshotAt[key]; ok && at < len(s.Messages) &&
					s.Messages[at].Role == role {
					if len(txt) >= len(s.Messages[at].Text) {
						s.Messages[at].Text = txt
						s.Messages[at].Time = t
					}
					return
				}
				snapshotAt[key] = len(s.Messages)
			}
			s.Messages = append(s.Messages, model.Message{Role: role, Text: txt, Time: t})
		}
		if v.Message != nil {
			claudeCountToolsIn(&s, content, seenTools, seenToolResults)
			claudeAppendToolRecords(&s, content, t, strings.TrimSpace(v.GitBranch), commandAt, editAt, droppedEdits, &pendingInlineSlots, &pendingInlineEditSlots)
		}
		if role == "user" {
			pendingInlineSlots = nil
			pendingInlineEditSlots = nil
		}
	})
	if len(droppedEdits) > 0 {
		kept := s.Messages[:0]
		for i, m := range s.Messages {
			if !droppedEdits[i] {
				kept = append(kept, m)
			}
		}
		s.Messages = kept
	}
	for _, k := range usageOrder {
		u := usageByCall[k]
		prior := opts.priorUsage[k]
		s.AddTokens(u.Input-prior.Input, u.Output-prior.Output, u.Reasoning-prior.Reasoning, u.CacheRead-prior.CacheRead)
	}
	if len(s.Messages) == 0 {
		return nil, err
	}
	markClaudeBranch(&s, forkedFrom)
	claudeMarkHeadless(&s, path, headlessExplicit)
	// A child run comes in as the task it was handed, the answer it came back
	// with and what it changed, unless the reader asked for the whole thing
	// (#3009, #4163).
	if IsSubagentPath(path) && !SubagentsWhole() {
		s.Messages = KeepSubagentTail(s.Messages)
	}
	// The directory a session was started from is a weak guess at what it was
	// about; the files it touched are a strong one.
	resolveDirProject(&s)
	return []model.Session{s}, err
}

// claudeTyped is what a person typed in this record, when the record can
// say so: a user turn of an interactive session (entrypoint "cli"), not a
// sub-agent's prompt, not a turn that also carries a tool result, with what
// was pasted into it cut out. Anything else is "".
func claudeTyped(v *claudeLine, c *claudeContent, txt, harness, path string) string {
	if harness != "claude" || v.Type != "user" || v.Entrypoint != "cli" || v.IsSidechain || v.IsCompactSummary ||
		IsSubagentPath(path) || c == nil {
		return ""
	}
	// An item that is a tool result, or whose type does not decode, makes
	// the record something other than speech.
	for i := range c.items {
		if !c.notType(i, "tool_result") {
			return ""
		}
	}
	return StripPastedContent(txt)
}

// claudePlanted are the orders in a user record that no person typed: the
// pasted part of an interactive turn, or the whole turn of a headless run
// (`claude -p`, an SDK). A record without an entrypoint cannot tell, and
// gives none: its text is shown as the person's.
func claudePlanted(v *claudeLine, txt, harness, path string) []string {
	if harness != "claude" || v.Entrypoint == "" || v.IsSidechain || v.IsCompactSummary || IsSubagentPath(path) {
		return nil
	}
	if v.Entrypoint != "cli" {
		return evidence.OrderSentences(UnwrapPastedContent(txt))
	}
	return evidence.OrderSentences(PastedContent(txt))
}

// claudeIsHeadlessPath reports whether a Claude Code transcript lives under
// one of Claude's bare headless/SDK transcripts roots (`<config>/transcripts`).
func claudeIsHeadlessPath(harness, path string) bool {
	if harness != "claude" {
		return false
	}
	if ingestio.UnderRoot(path, filepath.Join(ClaudeConfigDir(), "transcripts")) {
		return true
	}
	for _, h := range rawExtraHomeRoots() {
		if ingestio.UnderRoot(path, filepath.Join(h, ".claude", "transcripts")) {
			return true
		}
	}
	return false
}

// claudeNoteHeadless records explicit entrypoints stamped by Claude Code:
// sdk-cli / sdk-ts mark headless (1); cli / desktop / vscode mark interactive
// (-1) and take precedence over path-only inference.
func claudeNoteHeadless(cur int, harness, ep string) int {
	if harness != "claude" || ep == "" {
		return cur
	}
	switch ep {
	case "sdk-cli", "sdk-ts":
		if cur == 0 {
			return 1
		}
	case "cli", "claude-desktop", "claude-desktop-3p", "claude-vscode":
		return -1
	}
	return cur
}

// claudeMarkHeadless stamps KindHeadless on non-interactive Claude sessions
// without overriding subagent, sidechain, or fork lineage.
func claudeMarkHeadless(s *model.Session, path string, explicit int) {
	if s.Kind != "" || IsSubagentPath(path) {
		return
	}
	if explicit == 1 || (explicit == 0 && claudeIsHeadlessPath(s.Harness, path)) {
		s.Kind = model.KindHeadless
	}
}

// claudeStampIdentity takes the session's id from a line, and for a subagent's
// line the parent that spawned it.
func claudeStampIdentity(s *model.Session, v *claudeLine) {
	if v.IsSidechain && v.AgentID != "" {
		// The child is its own session, spawned by the parent whose id
		// every one of these lines carries.
		s.ID = v.AgentID
		s.Kind = "sidechain"
		s.Parent = v.SessionID
		if v.AttributionAgent != "" {
			s.Agent = v.AttributionAgent
		}
	} else if v.SessionID != "" {
		s.ID = v.SessionID
	}
}

// claudeCountToolsIn records tool call counts by tool name and failed tool
// results on s, deduplicating by tool_use id across snapshot runs (#5996).
func claudeCountToolsIn(s *model.Session, c *claudeContent, seenTools, seenResults map[string]bool) {
	if c == nil || !c.array {
		return
	}
	for i, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' {
			continue
		}
		if !c.notType(i, "tool_use") {
			var u struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			if json.Unmarshal(item, &u) == nil && u.Type == "tool_use" && u.Name != "" {
				if u.ID != "" && u.ID != inlineToolID {
					if seenTools[u.ID] {
						continue
					}
					seenTools[u.ID] = true
				}
				s.AddToolCall(u.Name, false)
				continue
			}
		}
		if !c.notType(i, "tool_result") {
			var r struct {
				Type      string `json:"type"`
				ToolUseID string `json:"tool_use_id"`
				IsError   bool   `json:"is_error"`
			}
			if json.Unmarshal(item, &r) == nil && r.Type == "tool_result" && r.IsError {
				if r.ToolUseID != "" && r.ToolUseID != inlineToolID {
					if seenResults[r.ToolUseID] {
						continue
					}
					seenResults[r.ToolUseID] = true
				}
				s.ToolErrors++
			}
		}
	}
}

// claudeAppendToolRecords appends the paths, edits, writes and commands a
// record's content carries, stamps the outcome of earlier commands whose
// results it holds, and drops edits whose tool_result failed.
func claudeAppendToolRecords(s *model.Session, content *claudeContent, t time.Time, gitBranch string, commandAt, editAt map[string][]int, droppedEdits map[int]bool, pendingInlineSlots, pendingInlineEditSlots *[][]int) {
	if IndexToolPaths() {
		if p := claudeToolPathsIn(content); p != "" {
			s.Messages = append(s.Messages, model.Message{Role: RoleFiles, Text: p, Time: t})
		}
	}
	if IndexEdits() {
		edits, inlineSeq := claudeEditItemsWithInlineIn(content)
		base := len(s.Messages)
		for _, e := range edits {
			if e.ID != "" && e.ID != inlineToolID {
				editAt[e.ID] = append(editAt[e.ID], len(s.Messages))
			}
			s.Messages = append(s.Messages, model.Message{Role: RoleEdit, Text: e.Text, Time: t})
		}
		if pendingInlineEditSlots != nil {
			for _, relIdxs := range inlineSeq {
				if len(relIdxs) == 0 {
					*pendingInlineEditSlots = append(*pendingInlineEditSlots, nil)
					continue
				}
				slot := make([]int, len(relIdxs))
				for i, r := range relIdxs {
					slot[i] = base + r
				}
				*pendingInlineEditSlots = append(*pendingInlineEditSlots, slot)
			}
		}
	}
	if IndexWrites() {
		for _, w := range claudeWroteRecordsIn(content) {
			s.Messages = append(s.Messages, model.Message{Role: RoleWrote, Text: w, Time: t})
		}
	}
	if IndexCommands() {
		cmds, inlineSeq := claudeCommandItemsIn(content)
		base := len(s.Messages)
		for _, cmd := range cmds {
			if cmd.ID != "" && cmd.ID != inlineToolID {
				// One call can carry a batch of commands, and the
				// filter drops some of them, so the indexes under one
				// id are neither one nor contiguous.
				commandAt[cmd.ID] = append(commandAt[cmd.ID], len(s.Messages))
			}
			s.Messages = append(s.Messages, model.Message{Role: RoleCommand, Text: cmd.Text, Time: t, Branch: gitBranch})
		}
		if pendingInlineSlots != nil {
			for _, cmdIdx := range inlineSeq {
				if cmdIdx >= 0 {
					*pendingInlineSlots = append(*pendingInlineSlots, []int{base + cmdIdx})
				} else {
					*pendingInlineSlots = append(*pendingInlineSlots, nil)
				}
			}
		}
	}
	if !IndexCommands() && len(editAt) == 0 && (pendingInlineEditSlots == nil || len(*pendingInlineEditSlots) == 0) {
		return
	}
	// The result arrives in a later record and names the call, in
	// the marker every other harness writes. A failure is stamped
	// only with the code its result names; nothing is invented for
	// one that names none.
	for _, res := range claudeToolOutcomesIn(content) {
		if res.ID == inlineToolID {
			claudeApplyInlineOutcome(s.Messages, res, droppedEdits, pendingInlineSlots, pendingInlineEditSlots)
			continue
		}
		if idxs, ok := editAt[res.ID]; ok {
			if res.IsError {
				for _, idx := range idxs {
					droppedEdits[idx] = true
				}
			}
			delete(editAt, res.ID)
		}
		if !IndexCommands() {
			continue
		}
		if _, ok := commandAt[res.ID]; !ok || !res.Known {
			continue
		}
		commandExits(commandAt).stamp(s.Messages, res.ID, "", res.Code)
		delete(commandAt, res.ID)
	}
}

func claudeApplyInlineOutcome(msgs []model.Message, res claudeToolOutcome, droppedEdits map[int]bool, pendingInlineSlots, pendingInlineEditSlots *[][]int) {
	if pendingInlineEditSlots != nil && len(*pendingInlineEditSlots) > 0 {
		editSlot := (*pendingInlineEditSlots)[0]
		*pendingInlineEditSlots = (*pendingInlineEditSlots)[1:]
		if res.IsError {
			for _, idx := range editSlot {
				droppedEdits[idx] = true
			}
		}
	}
	if !IndexCommands() || pendingInlineSlots == nil || len(*pendingInlineSlots) == 0 {
		return
	}
	slot := (*pendingInlineSlots)[0]
	*pendingInlineSlots = (*pendingInlineSlots)[1:]
	if len(slot) > 0 && res.Known {
		commandExits{inlineToolID: slot}.stamp(msgs, inlineToolID, "", res.Code)
	}
}

// markClaudeBranch records a /branch's source, which the harness wrote on the
// records it copied. Without it the branch read as unrelated work, and blame
// credited it with the edits it had only copied. --fork-session writes no
// marker, so those forks stay unmarked.
func markClaudeBranch(s *model.Session, forkedFrom string) {
	if forkedFrom != "" && forkedFrom != s.ID && s.Kind == "" {
		s.Kind, s.Parent = "fork", forkedFrom
	}
}

// claudeTime accepts the two shapes a transcript uses. Numbers keep going
// through unixGuess rather than being read as float64: the generic scanner set
// UseNumber for exactly this reason, and losing it would shift timestamps
// silently.
func claudeTime(raw json.RawMessage) time.Time {
	raw = trimJSONSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}
	}
	// Both shapes go through parseTimeAny so the claude fast path reads the
	// same timestamp variants every other parser does: a stringified or
	// fractional epoch, or an RFC3339 that dropped its zone or seconds. It used
	// to accept only RFC3339 strings and whole-number epochs, so those turns
	// lost their date to the zero time and sorted as "-".
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return time.Time{}
		}
		return parseTimeAny(s)
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return time.Time{}
	}
	return parseTimeAny(n)
}

// RoleToolOutput marks text a tool produced. Claude Code files tool results
// inside `user` messages, so without this the index labels 89% of its user-role
// content as if a person had typed it — 33,027 of 37,077 messages, 77.8 MB
// (#559). The text is worth keeping and searching; only the attribution was
// wrong.
const RoleToolOutput = "tool-output"

func claudeTextKindIn(c *claudeContent) (string, bool) {
	var sawToolResult, sawSpeech bool
	raw := c.raw
	if len(raw) == 0 {
		return "", false
	}
	if !c.array {
		if raw[0] == '"' {
			var s string
			if json.Unmarshal(raw, &s) != nil {
				return "", false
			}
			return s, false
		}
		return "", false
	}
	var b strings.Builder
	for _, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' {
			continue
		}
		var part struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(item, &part) != nil {
			continue
		}
		chunk := part.Text
		if chunk == "" {
			chunk = claudeContentText(part.Content)
		}
		if part.Type == "tool_result" {
			sawToolResult = true
			if !IndexToolOutput() {
				continue
			}
		} else if chunk != "" {
			sawSpeech = true
		}
		if chunk == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(chunk)
	}
	return b.String(), sawToolResult && !sawSpeech
}

// claudeContent is a message's content with its array split into items once,
// for every reader of one line to share.
type claudeContent struct {
	raw   json.RawMessage
	items []json.RawMessage
	// array is whether raw is an array that decoded.
	array bool
	// kind is each item's "type", decoded on first use; known says whether
	// it decoded.
	kind  []string
	known []bool
}

func splitClaudeContent(raw json.RawMessage) *claudeContent {
	c := &claudeContent{raw: trimJSONSpace(raw)}
	hasBracket := bytes.Contains(c.raw, []byte("["))
	if len(c.raw) > 0 && c.raw[0] == '[' && json.Unmarshal(c.raw, &c.items) == nil {
		c.array = true
		if hasBracket {
			for i, item := range c.items {
				if !bytes.Contains(item, []byte("[")) {
					continue
				}
				var part struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(item, &part) != nil || (part.Type != "" && part.Type != "text") || part.Text == "" {
					continue
				}
				if norm, ok := normalizeInlineClaudeText(part.Text); ok {
					c.items[i] = norm
				}
			}
		}
		return c
	}
	if len(c.raw) > 0 && c.raw[0] == '"' && hasBracket {
		var s string
		if json.Unmarshal(c.raw, &s) == nil {
			if norm, ok := normalizeInlineClaudeText(s); ok {
				c.array = true
				c.items = []json.RawMessage{norm}
			}
		}
	}
	return c
}

// notType reports that item i is an object of another type than want. A
// reader that keeps only one type can skip such an item without decoding it
// into its own struct: that decode reads the same "type" key, so it would
// skip it too. An item whose type does not decode is never skipped here.
func (c *claudeContent) notType(i int, want string) bool {
	if c.kind == nil {
		c.kind = make([]string, len(c.items))
		c.known = make([]bool, len(c.items))
		for j, item := range c.items {
			var part struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(item, &part) == nil {
				c.kind[j], c.known[j] = part.Type, true
			}
		}
	}
	return c.known[i] && c.kind[i] != want
}

// claudeContentText reads an item's content field. Most tool results carry it
// as a plain string, but an MCP tool's result is an array of blocks with the
// text one level down — decoding it as a string failed the whole item, so
// every MCP tool output vanished from the index (76 records on one real
// store). Blocks without text, images among them, contribute nothing.
func claudeContentText(raw json.RawMessage) string {
	raw = trimJSONSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return s
	}
	if raw[0] != '[' {
		return ""
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return ""
	}
	var b strings.Builder
	for _, item := range items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' {
			continue
		}
		var block struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(item, &block) != nil || block.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(block.Text)
	}
	return b.String()
}

func trimJSONSpace(b []byte) []byte {
	// A UTF-8 BOM on the first line of a transcript makes its JSON invalid, so
	// the opening turn — usually the session's own question — was dropped while
	// the rest of the session indexed (some Windows editors write the mark).
	b, _ = ingestio.StripUTF8BOM(b)
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t' || b[0] == '\n' || b[0] == '\r') {
		b = b[1:]
	}
	for len(b) > 0 {
		c := b[len(b)-1]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			break
		}
		b = b[:len(b)-1]
	}
	return b
}

// jsonlReaders keeps the megabyte read buffer alive between files. A history
// is thousands of transcripts, and allocating the buffer per file made the
// buffer itself half of everything a cold index build allocated — 3.7 GB of
// churn over 3745 sessions, for one buffer's worth of actual working memory.
var jsonlReaders = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, 1024*1024) }}

func jsonlReader() *bufio.Reader {
	if r, ok := jsonlReaders.Get().(*bufio.Reader); ok {
		return r
	}
	return bufio.NewReaderSize(nil, 1024*1024)
}

// scanJSONLBytes hands each line to the caller without copying it or building a
// decoder for it. The slice is only valid for the duration of the call.
//
// A line longer than the buffer is decoded as it streams and handed on
// re-encoded, its strings cut at longStringCap: read whole, a 100 MB tool
// output line was held as the line, the decoded content and the joined text
// (#5414).
func scanJSONLBytes(path string, offset int64, fn func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}
	r := jsonlReader()
	// Reset before returning it as well as after taking it: a pooled reader
	// must not keep the last file open through its reference.
	defer func() { r.Reset(nil); jsonlReaders.Put(r) }()
	r.Reset(boundedFrom(path, f, offset))
	for {
		line, partial, err := readLineBytes(r)
		if partial {
			return nil
		}
		if trimmed := trimJSONSpace(line); len(trimmed) > 0 {
			// A last line with no newline that does not parse is the client
			// still writing it, not a broken line: the next pass reads it
			// whole, so it is not handed on to be counted unreadable (#4276).
			if errors.Is(err, io.EOF) && !json.Valid(trimmed) {
				return nil
			}
			fn(trimmed)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// RoleFiles marks a record that lists the files a turn touched, rather than
// anything said. It exists because the reliable answer to "which file is this
// session about" is what the agent opened and edited, and that lives in
// tool_use inputs — measured three times over: #542 works with these paths and
// not with prose mentions, #531 fails its kill condition without them, and #537
// has no material at all.
const RoleFiles = "files"

// IndexToolPaths reports whether file paths from tool calls are indexed. On by
// default: a feature behind a flag does not exist for the people who would
// benefit from it, and this one costs 2% of the index. `DEJA_INDEX_PATHS=0`
// turns it off for anyone who wants the smaller index back.
//
// This is the cheapest slice of #547 — 0.6 MB of path text across a 644 MB
// corpus, against 13.6 MB for commands and 80 MB for the bodies of files that
// were read — and three features rest on it: #542, #531 and #534.
func IndexToolPaths() bool { return os.Getenv("DEJA_INDEX_PATHS") != "0" }

// pathTools are the calls whose input names a file. Bash is deliberately absent:
// a path inside a shell command is guesswork, and guessing is what made the
// prose-mention approach unusable.
var pathTools = map[string]bool{"Read": true, "Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

// claudeShellTools are the calls that run a command. PowerShell is Claude
// Code's shell on Windows and takes `command` the way Bash does; reading Bash
// alone left a Windows session with no command at all (#4489).
var claudeShellTools = map[string]bool{"Bash": true, "PowerShell": true}

// claudeCallPath is the file a call names: `file_path`, or `notebook_path`
// on NotebookEdit, which names nothing under the first (#4489).
func claudeCallPath(filePath, notebookPath string) string {
	if filePath != "" {
		return filePath
	}
	return notebookPath
}

func claudeToolPathsIn(c *claudeContent) string {
	if !c.array {
		return ""
	}
	var out []string
	seen := map[string]bool{}
	for i, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' || c.notType(i, "tool_use") {
			continue
		}
		var part struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			Input struct {
				FilePath     string `json:"file_path"`
				NotebookPath string `json:"notebook_path"`
			} `json:"input"`
		}
		if json.Unmarshal(item, &part) != nil {
			continue
		}
		path := claudeCallPath(part.Input.FilePath, part.Input.NotebookPath)
		if part.Type != "tool_use" || !pathTools[part.Name] || path == "" {
			continue
		}
		// One path per line, split back apart by the index: a path carrying a
		// newline arrives as two files the session never touched (#2042).
		if seen[path] || strings.ContainsAny(path, "\n\r") {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	return strings.Join(out, "\n")
}

// RoleEdit holds a span an agent replaced, with the file it belonged to on the
// first line. It is the one part of a transcript that cannot be reconstructed
// from anything else: `old_string` is the exact bytes that stopped existing,
// and on this corpus it is 3,836 spans across 862 files for 1.09 MB.
const RoleEdit = "edit"

// IndexEdits reports whether replaced spans are indexed. On by default for the
// same reason as paths: a recovery feature nobody enabled recovers nothing.
func IndexEdits() bool { return os.Getenv("DEJA_INDEX_EDITS") != "0" }

// editSpanMax bounds a single stored span. The measured maximum is 8.5 KB and
// p90 is 578 B; the bound is there so one pathological patch cannot put a
// megabyte of someone else's file into the index.
const editSpanMax = 32 * 1024

type claudeEditItem struct {
	ID   string
	Text string
}

func claudeEditItemsWithInlineIn(c *claudeContent) ([]claudeEditItem, [][]int) {
	if !c.array {
		return nil, nil
	}
	var out []claudeEditItem
	var inlineSeq [][]int
	for i, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' || c.notType(i, "tool_use") {
			continue
		}
		var part struct {
			Type  string `json:"type"`
			ID    string `json:"id"`
			Input struct {
				FilePath  string `json:"file_path"`
				OldString string `json:"old_string"`
				Edits     []struct {
					OldString string `json:"old_string"`
				} `json:"edits"`
			} `json:"input"`
		}
		if json.Unmarshal(item, &part) != nil || part.Type != "tool_use" {
			continue
		}
		var slot []int
		path := part.Input.FilePath
		// "path\nspan" cannot hold a path with a newline in it, and restore
		// hands the overflow back as file content (#2042). editSpansIn, the
		// reference parser this one must agree with, drops the same edits.
		if path != "" && !strings.ContainsAny(path, "\n\r") {
			spans := []string{part.Input.OldString}
			for _, e := range part.Input.Edits {
				spans = append(spans, e.OldString)
			}
			for _, span := range spans {
				if span == "" {
					continue
				}
				span = capEditSpan(span)
				slot = append(slot, len(out))
				out = append(out, claudeEditItem{ID: part.ID, Text: path + "\n" + span})
			}
		}
		if part.ID == inlineToolID {
			inlineSeq = append(inlineSeq, slot)
		}
	}
	return out, inlineSeq
}

func claudeEditItemsIn(c *claudeContent) []claudeEditItem {
	items, _ := claudeEditItemsWithInlineIn(c)
	return items
}

func claudeEditSpansIn(c *claudeContent) []string {
	items := claudeEditItemsIn(c)
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Text
	}
	return out
}

func claudeWroteRecordsIn(c *claudeContent) []string {
	if !c.array {
		return nil
	}
	var out []string
	for i, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' || c.notType(i, "tool_use") {
			continue
		}
		var part struct {
			Type  string `json:"type"`
			Input struct {
				FilePath     string `json:"file_path"`
				NotebookPath string `json:"notebook_path"`
				NewString    string `json:"new_string"`
				// NotebookEdit's written side: the cell's new source, which
				// a delete carries too and Claude Code discards (#4489).
				NewSource string `json:"new_source"`
				EditMode  string `json:"edit_mode"`
				// A Write hands over the whole file, which is how a new file
				// enters a repository — and a commit that adds a file is the
				// case the replaced side can say nothing at all about.
				Content string `json:"content"`
				Edits   []struct {
					NewString string `json:"new_string"`
				} `json:"edits"`
			} `json:"input"`
		}
		if json.Unmarshal(item, &part) != nil || part.Type != "tool_use" {
			continue
		}
		path := claudeCallPath(part.Input.FilePath, part.Input.NotebookPath)
		if path == "" {
			continue
		}
		written := []string{part.Input.NewString, part.Input.Content}
		if part.Input.EditMode != "delete" {
			written = append(written, part.Input.NewSource)
		}
		for _, e := range part.Input.Edits {
			written = append(written, e.NewString)
		}
		for _, w := range written {
			if rec := WroteRecord(path, w); rec != "" {
				out = append(out, rec)
			}
		}
	}
	return out
}

// RoleSummary marks a harness's own digest of a conversation it compacted away.
//
// opencode writes one on the message — `summary: true`, with `mode` and `agent`
// both `compaction` — and deja indexed it as ordinary assistant speech: 1,906 of
// them across 23 sessions on one store, 3.97 MB of 20.24 MB of everything
// indexed in those sessions, 19.6%, and 42% in the worst one. Measured over 60
// real questions, none of them ever won a quoted line — so the cost was the read
// budget rather than the answers, and a fifth of the text those sessions offered
// to a per-session bound was speech nobody said (#3384).
//
// Kept rather than dropped: the summary is the only record of the half that was
// compacted away, and it is findable by asking for it. What goes is the claim
// that the agent said it.
const RoleSummary = "summary"

// RoleCommand marks a command that ran. Tool *output* has always been indexed —
// Claude files it under the user role, which is why the index holds megabytes of
// test output — but the invocation that produced it was dropped, so output sat
// there with nothing saying what it came from.
const RoleCommand = "command"

// IndexCommands reports whether commands are indexed. On by default, because a
// flag nobody enables is a feature nobody has; `DEJA_INDEX_COMMANDS=0` turns it
// off. Only the commands worth keeping — see worthIndexing.
func IndexCommands() bool { return os.Getenv("DEJA_INDEX_COMMANDS") != "0" }

// meaningfulCommand is an allowlist on purpose. Inverting it — index anything
// that is not trivial — was measured on an 85,623-command store: 98% of them
// pass, 6.3 MB, and the families it lets through are `if`, `for`, `const`,
// `def` — code from multi-line scripts, not commands anyone ran.
//
// It stays an allowlist and gets wider instead. The narrow version covered one
// ecosystem: `git status` and `git log` missed it 2,270 times, and a person
// working in LaTeX, Python or the JVM saw nothing at all. Widening it takes the
// same store from 6,770 commands to 12,661, and 1.03 MB to 1.41 MB.
//
// The service family — brew services, systemctl, launchctl, service — is here
// for the same reason go mod tidy is: "start the thing that is not running" is
// the answer to a refused connection, and it was the one remedy the list did
// not carry while `brew install`, two words away, was carried (#2373).
// The task runners — just, task, mise — are the same kind of entry as make,
// and they gate more than the command table: the point-of-action hook only
// speaks about a command the ingest kept, so on a repository driven by a
// justfile every deploy and every migration was invisible to it while the same
// work behind a Makefile was not. They are anchored to the start of a segment
// because each is an ordinary English word: `git grep task` names no runner.
// The package installs behind a mirror are the remedy to an index that refuses
// a package: `pip3 install --index-url <mirror>` and `pip config set` were
// dropped while `pip install` was kept, and conda and apt were not listed at
// all (#5599).
var meaningfulCommand = regexp.MustCompile(`\b(go (test|build|vet|run|mod|get|install|generate|work|clean)|brew (install|upgrade|uninstall|reinstall|tap|services)|systemctl|launchctl|service [a-z0-9_.-]+ (start|stop|restart|reload|status)|golangci-lint|gofmt|pytest|python3? -m|uv (run|pip)|pip3? (install|download|config)|conda (install|create|config)|mamba install|apt(-get)? install|ruff|mypy|npm|npx|pnpm|yarn|bun |cargo |make\b|cmake|ctest|ninja|meson|bazel|buck2|gh (pr|run|release|issue|workflow|api)|git [a-z-]+|docker|kubectl|helm|terraform|psql|mysql|latexmk|mvn|gradle|dotnet|swift (build|test)|bundle exec|rails|rake|rspec|phpunit|composer (install|update|require)|tox|nox|jest|vitest|playwright|cypress|deno|tsc|sbt|stack (build|test|run|exec)|cabal|ghc|dune|zig|nix|rustc|clang\+\+|clang|g\+\+|gcc|pdm run|poetry run|deja )`)

var trivialCommand = regexp.MustCompile(`^\s*(ls|cd|pwd|cat|head|tail|echo|grep|rg|find|which|wc|sed|awk|sleep|mkdir|rm|cp|mv|chmod|export|source|touch|open|printf)\b`)

// worthIndexing keeps the commands that say what happened — a test run, a build,
// a deploy, a git or gh operation — and drops navigation. It also keeps the
// subcommands that change a build's inputs (`go mod tidy`, `go get`, `brew
// install`): those are the remedies `deja fix` exists to name, and enumerating
// only `go test|build|vet|run` meant the failure was indexed and the repair was
// not (#1635). On the corpus that set
// the first allowlist, roughly a fifth of command text was worth keeping (5k of
// 24k); the list has since grown to cover more build and test toolchains
// (bazel, jest, deno, sbt, cabal, zig, compilers) that were being dropped.
//
// The dropped ones are not merely cheap to store, they are actively bad to keep:
// `cat internal/index/index.go` matches a query about the index and answers
// nothing.
func worthIndexing(cmd string) bool {
	// One line only: a multi-line command is a heredoc or a pasted script, and
	// what it says about the work is already in what it produced.
	if strings.Contains(cmd, "\n") {
		return false
	}
	// Judge each chained segment, not the whole string. `cd repo && go test` is
	// a test run, not navigation — the leading `cd` must not sink it. Splitting
	// on the shell operators also keeps `grep "go test" log` correctly dropped:
	// its `go test` is an argument, not a segment of its own.
	for _, seg := range commandChain.Split(cmd, -1) {
		if meaningfulCommand.MatchString(seg) && !trivialCommand.MatchString(seg) {
			return true
		}
	}
	// The task runners are judged on statement boundaries rather than on every
	// pipe. Their names are ordinary words, and splitting on a bare `|` cuts
	// inside a quoted alternation too: `grep "worktree names\|task signal" f`
	// yields a fragment beginning "task signal" and nothing else about that
	// line says a runner ran. Nobody pipes into one, so `&&`, `||` and `;` are
	// the only places a run can begin.
	for _, seg := range statementChain.Split(cmd, -1) {
		if (taskRunner.MatchString(seg) || projectScript.MatchString(seg) || pythonAppCommand.MatchString(seg)) && !trivialCommand.MatchString(seg) {
			return true
		}
	}
	return false
}

// projectScript is a repository's own script run by relative path:
// `./scripts/check.sh`, `bash hack/verify.sh`, `python3 tools/gen.py`. A
// repository that keeps its checks in scripts had none of them indexed, so a
// failure there and the command that fixed it never formed a pair. Relative
// only: an absolute path is a one-off file outside the repository. Anchored to
// the start of a statement for the same reason as the task runners.
var projectScript = regexp.MustCompile(`^\s*(?:(?:ba|z)?sh\s+|python3?\s+|node\s+|uv run\s+)?(?:\./|scripts?/|bin/|tools/|hack/|ci/)[\w.-]+(?:/[\w.-]+)*(?:\s|$)`)

// statementChain splits on the operators that start a new command, leaving a
// pipe inside a quoted argument alone.
var statementChain = regexp.MustCompile(`&&|\|\||;`)

// taskRunner is just, task and mise at the head of a statement — the same kind
// of entry as make, kept apart because each name is also an ordinary word.
var taskRunner = regexp.MustCompile(`^\s*(just|task|mise)\s`)

// pythonAppCommand is how a Django, Alembic or Flask-Migrate project runs its
// tests and its migrations: `python manage.py test`, `alembic upgrade head`,
// `flask db upgrade`. `./manage.py migrate` and `python -m alembic` were kept
// by the rules above, and the spelling each tool documents was not. Judged at
// the head of a statement, where a virtualenv's path and environment
// assignments may stand in front, so a file named alembic/env.py is no run.
// A script by absolute path stays out, as it does for projectScript.
var pythonAppCommand = regexp.MustCompile(`^\s*(?:\w+=(?:"[^"]*"|'[^']*'|[^\s"']*)\s+)*(?:(?:[\w.~/-]*/)?python[\d.]*\s+(?:[\w.-]+/)*manage\.py\s+\w|(?:[\w.~/-]*/)?alembic\s+[\w-]|(?:[\w.~/-]*/)?flask\s+(?:--?\w+[ =]\S+\s+)*db\s+\w)`)

// commandChain splits a shell line on the operators that separate commands, so
// each side is judged on its own. Quoted operators are rare in real command
// logs and splitting on them at worst keeps one more command than it should.
var commandChain = regexp.MustCompile(`&&|\|\||;|\|`)

// claudeCommand is one Bash invocation and the call id its result will name.
type claudeCommand struct {
	ID, Text string
}

// claudeCommands pulls the shell commands worth keeping out of a message.
func claudeCommands(raw json.RawMessage) []claudeCommand {
	return claudeCommandsIn(splitClaudeContent(raw))
}

func claudeCommandsIn(c *claudeContent) []claudeCommand {
	cmds, _ := claudeCommandItemsIn(c)
	return cmds
}

func claudeCommandItemsIn(c *claudeContent) ([]claudeCommand, []int) {
	if !c.array {
		return nil, nil
	}
	var out []claudeCommand
	var inlineSeq []int
	for i, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' || c.notType(i, "tool_use") {
			continue
		}
		var part struct {
			Type  string `json:"type"`
			ID    string `json:"id"`
			Name  string `json:"name"`
			Input struct {
				Command string `json:"command"`
			} `json:"input"`
		}
		if json.Unmarshal(item, &part) != nil || part.Type != "tool_use" {
			continue
		}
		if claudeShellTools[part.Name] && part.Input.Command != "" && worthIndexing(part.Input.Command) {
			if part.ID == inlineToolID {
				inlineSeq = append(inlineSeq, len(out))
			}
			out = append(out, claudeCommand{ID: part.ID, Text: "$ " + part.Input.Command})
			continue
		}
		if part.ID == inlineToolID {
			inlineSeq = append(inlineSeq, -1)
		}
	}
	return out, inlineSeq
}

// claudeToolOutcome is one tool_result and the exit code it states. A clean
// result is exit 0: it turns "this session ran X" into evidence that X worked
// here. A failed Bash run opens its content with "Exit code N" — Claude Code
// builds the error as [`Exit code ${code}`, stderr, stdout] — and before #4487
// that line was not read, so a failure was stored like a run whose result
// never came. An error that names no code (a denied or interrupted call) is
// left unknown.
type claudeToolOutcome struct {
	ID      string
	Code    int
	Known   bool
	IsError bool
}

func claudeToolOutcomesIn(c *claudeContent) []claudeToolOutcome {
	if !c.array {
		return nil
	}
	var out []claudeToolOutcome
	for i, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' || c.notType(i, "tool_result") {
			continue
		}
		var part struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(item, &part) != nil || part.Type != "tool_result" || part.ToolUseID == "" {
			continue
		}
		var content any
		if part.IsError {
			_ = json.Unmarshal(part.Content, &content)
		}
		res := claudeOutcome(part.ToolUseID, part.IsError, content)
		res.IsError = part.IsError
		if part.ToolUseID == inlineToolID && part.IsError && !res.Known {
			// Still emit inline errors without an exit code so FIFO pending
			// command queues advance 1-for-1 alongside their result blocks.
			out = append(out, claudeToolOutcome{ID: inlineToolID, Known: false, IsError: true})
			continue
		}
		out = append(out, res)
	}
	return out
}

// claudeOutcome reads the exit code off one tool_result, for both parsers.
func claudeOutcome(id string, failed bool, content any) claudeToolOutcome {
	if !failed {
		return claudeToolOutcome{ID: id, Known: true}
	}
	code, ok := statusCode(firstLine(contentText(content)), "Exit code ", "")
	return claudeToolOutcome{ID: id, Code: code, Known: ok && code != 0}
}

// claudeCallIdentity is which API call a record reports on: the requestId when
// the store writes one, else the message id, else the record's own uuid. A
// store that appends a snapshot per stream chunk repeats the first two and
// changes the third, which is what makes the first two usable and the third a
// last resort (#3644).
func claudeCallIdentity(v claudeLine) string {
	if v.RequestID != "" {
		return "req:" + v.RequestID
	}
	if v.Message != nil && v.Message.ID != "" {
		return "msg:" + v.Message.ID
	}
	if v.UUID != "" {
		return "uuid:" + v.UUID
	}
	return ""
}
