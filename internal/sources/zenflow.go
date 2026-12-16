package sources

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// Zenflow (https://zencoder.ai/zenflow, by Zencoder) keeps tasks, projects,
// chats, execution processes, and streamed JsonPatch normalized logs in a
// single SQLite database (WAL mode):
//
//	Linux:   ~/.local/share/zenflow/db.sqlite ($XDG_DATA_HOME/zenflow/db.sqlite)
//	macOS:   ~/Library/Application Support/zenflow/db.sqlite
//	Windows: %LOCALAPPDATA%\zenflow\db.sqlite
//
// `DEJA_ZENFLOW_ROOT` moves the directory and `DEJA_ZENFLOW_DB` overrides the
// database path outright (used by tests).
//
// Schema (Zenflow 2.5.x):
//
//	projects(id, git_repo_path, ...)
//	tasks(id, title, project_id, ...)
//	chats(id, task_id, chat_role, container_ref, created_at)
//	execution_processes(id, chat_id, run_reason, executor_action, created_at, completed_at, status)
//	execution_process_normalized_logs(execution_id, logs)
//	executor_sessions(execution_process_id | chat_id, session_id, ...)

// ZenflowRoot returns Zenflow's data directory on this platform.
// `DEJA_ZENFLOW_ROOT` overrides it.
func ZenflowRoot() string {
	if p := strings.TrimSpace(os.Getenv("DEJA_ZENFLOW_ROOT")); p != "" {
		return expandTilde(p)
	}
	return zenflowDataDir(runtime.GOOS)
}

func zenflowDataDir(goos string) string {
	return ospaths.Env{
		GOOS:   goos,
		Home:   Home(),
		Getenv: os.Getenv,
	}.AppDataDir("zenflow")
}

// ZenflowDB returns the path to Zenflow's `db.sqlite`.
// `DEJA_ZENFLOW_DB` overrides it outright.
func ZenflowDB() string {
	return EnvPath("DEJA_ZENFLOW_DB", filepath.Join(ZenflowRoot(), "db.sqlite"))
}

// ZenflowFiles returns ZenflowDB when it exists and is non-empty.
func ZenflowFiles() []string {
	if fi, err := os.Stat(ZenflowDB()); err == nil && fi.Size() > 0 {
		return []string{ZenflowDB()}
	}
	return nil
}

// LoadZenflow reads every Zenflow chat session on this machine.
func LoadZenflow() []model.Session {
	db := ZenflowDB()
	ss, err := ParseZenflowDB(db)
	return dbRead(db, ss, err)
}

// ParseZenflowDB reads every eligible chat session in Zenflow's SQLite store at db.
func ParseZenflowDB(db string) ([]model.Session, error) {
	return parseZenflowDBWhere(db, "")
}

// ParseZenflowDBSince reads Zenflow chat sessions whose max(completed_at) is after t.
func ParseZenflowDBSince(db string, t time.Time) ([]model.Session, error) {
	if t.IsZero() {
		return ParseZenflowDB(db)
	}
	cutoff := t.Add(-time.Second).Unix()
	where := fmt.Sprintf(
		" and c.id in (select ep2.chat_id from execution_processes ep2"+
			" where ep2.run_reason = 'codingagent'"+
			" and ep2.completed_at is not null and ep2.completed_at <> ''"+
			" group by ep2.chat_id having max(%s) > %d)",
		zenflowUnixSecExpr("ep2.completed_at"), cutoff,
	)
	return parseZenflowDBWhere(db, where)
}

func zenflowUnixSecExpr(col string) string {
	return fmt.Sprintf(
		"case when typeof(%s) in ('integer','real') then"+
			" case when %s > 1000000000000 then %s / 1000.0 else %s end"+
			" else coalesce(cast(strftime('%%s', %s) as real), 0) end",
		col, col, col, col, col,
	)
}

func zenflowDBHasTable(db string) bool {
	return devinDBTableExists(db, "chats") && devinDBTableExists(db, "execution_processes")
}

type zenflowExecSessionCol int

const (
	zenflowExecNone zenflowExecSessionCol = iota
	zenflowExecByProcess
	zenflowExecByChat
)

func zenflowDetectExecutorSessions(db string) zenflowExecSessionCol {
	if !devinDBTableExists(db, "executor_sessions") {
		return zenflowExecNone
	}
	out, err := sqliteOutput(db, "select name from pragma_table_info('executor_sessions')")
	if err != nil {
		return zenflowExecNone
	}
	var hasProc, hasChat, hasSess bool
	for line := range strings.SplitSeq(string(out), "\n") {
		switch strings.TrimSpace(line) {
		case "execution_process_id":
			hasProc = true
		case "chat_id":
			hasChat = true
		case "session_id":
			hasSess = true
		}
	}
	if !hasSess {
		return zenflowExecNone
	}
	if hasProc {
		return zenflowExecByProcess
	}
	if hasChat {
		return zenflowExecByChat
	}
	return zenflowExecNone
}

func zenflowClaudeSessionIDs() map[string]bool {
	files := claudeTranscriptFiles()
	if len(files) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(files))
	for _, p := range files {
		base := filepath.Base(p)
		if id := strings.TrimSuffix(base, ".jsonl"); id != "" && id != base {
			ids[id] = true
		}
	}
	return ids
}

func zenflowMatchedClaudeIDsSQL(db string) string {
	claudeIDs := zenflowClaudeSessionIDs()
	if len(claudeIDs) == 0 {
		return ""
	}
	out, err := sqliteOutput(db, "select distinct session_id from executor_sessions where session_id is not null and session_id <> ''")
	if err != nil {
		return ""
	}
	var matched []string
	for line := range strings.SplitSeq(string(out), "\n") {
		id := strings.TrimSpace(line)
		if id != "" && claudeIDs[id] {
			matched = append(matched, "'"+sqlEscape(id)+"'")
		}
	}
	return strings.Join(matched, ",")
}

func parseZenflowDBWhere(db, extraWhere string) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil
	}

	hasTasks := devinDBTableExists(db, "tasks")
	hasProjects := devinDBTableExists(db, "projects")
	hasLogs := devinDBTableExists(db, "execution_process_normalized_logs")

	titleExpr := "''"
	cwdExpr := "coalesce(c.container_ref, '')"
	joins := ""
	if hasTasks {
		titleExpr = "coalesce(t.title, '')"
		joins += " left join tasks t on t.id = c.task_id"
		if hasProjects {
			cwdExpr = "coalesce(nullif(p.git_repo_path, ''), nullif(c.container_ref, ''), '')"
			joins += " left join projects p on p.id = t.project_id"
		}
	}

	logsExpr := "''"
	logsOrder := ""
	if hasLogs {
		logsExpr = "coalesce(l.logs, '')"
		joins += " left join execution_process_normalized_logs l on l.execution_id = ep.id"
		logsOrder = ", l.rowid"
	}

	dedupFilter := ""
	switch zenflowDetectExecutorSessions(db) {
	case zenflowExecNone:
	case zenflowExecByProcess:
		if inList := zenflowMatchedClaudeIDsSQL(db); inList != "" {
			dedupFilter = " and coalesce((select es.session_id from executor_sessions es where es.execution_process_id = ep.id and es.session_id is not null and es.session_id <> '' limit 1), '') not in (" + inList + ")"
		}
	case zenflowExecByChat:
		if inList := zenflowMatchedClaudeIDsSQL(db); inList != "" {
			dedupFilter = " and coalesce((select es.session_id from executor_sessions es where es.chat_id = c.id and es.session_id is not null and es.session_id <> '' limit 1), '') not in (" + inList + ")"
		}
	}

	roleFilter := " and coalesce(c.chat_role, 'main') = 'main'"
	if os.Getenv("DEJA_ZENFLOW_INCLUDE_REVIEWER") == "1" {
		roleFilter = ""
	}

	q := `select json_object(` +
		`'chat_id',coalesce(cast(c.id as text),''),` +
		`'chat_created',coalesce(cast(c.created_at as text),''),` +
		`'title',` + titleExpr + `,` +
		`'cwd',` + cwdExpr + `,` +
		`'exec_id',coalesce(cast(ep.id as text),''),` +
		`'exec_created',coalesce(cast(ep.created_at as text),''),` +
		`'exec_completed',coalesce(cast(ep.completed_at as text),''),` +
		`'prompt',coalesce(json_extract(ep.executor_action,'$.typ.prompt'),''),` +
		`'action_type',coalesce(json_extract(ep.executor_action,'$.typ.type'),''),` +
		`'logs',` + logsExpr + `)` +
		` from execution_processes ep` +
		` join chats c on c.id = ep.chat_id` +
		joins +
		` where ep.run_reason = 'codingagent'` +
		` and ep.completed_at is not null and ep.completed_at <> ''` +
		roleFilter +
		dedupFilter +
		extraWhere +
		` order by c.created_at, c.id, ep.created_at, ep.rowid` + logsOrder

	cmd, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}

	var out []model.Session
	var cur *model.Session
	var curExecID string
	var curPatch *zenflowPatchState
	var curExecCreated time.Time
	var curExecCompleted time.Time
	var curPrompt string
	var curActionType string

	flushExec := func() {
		if cur == nil || curExecID == "" {
			return
		}
		if !curExecCreated.IsZero() {
			cur.Touch(curExecCreated)
		}
		if !curExecCompleted.IsZero() {
			cur.Touch(curExecCompleted)
		}
		emitZenflowTurn(cur, curPrompt, curActionType, curExecCreated, curExecCompleted, curPatch)
		curExecID = ""
		curPatch = nil
		curPrompt = ""
		curActionType = ""
	}

	flushChat := func() {
		flushExec()
		if cur == nil {
			return
		}
		if len(cur.Messages) > 0 {
			if cur.Title == "" {
				for _, m := range cur.Messages {
					if m.Role == "user" && strings.TrimSpace(m.Text) != "" {
						cur.Title = strings.TrimSpace(strings.SplitN(strings.TrimSpace(m.Text), "\n", 2)[0])
						break
					}
				}
			}
			out = append(out, *cur)
		}
		cur = nil
	}

	rows := 0
	for dec.More() {
		var r struct {
			ChatID        string `json:"chat_id"`
			ChatCreated   string `json:"chat_created"`
			Title         string `json:"title"`
			CWD           string `json:"cwd"`
			ExecID        string `json:"exec_id"`
			ExecCreated   string `json:"exec_created"`
			ExecCompleted string `json:"exec_completed"`
			Prompt        string `json:"prompt"`
			ActionType    string `json:"action_type"`
			Logs          string `json:"logs"`
		}
		if err := dec.Decode(&r); err != nil {
			return nil, sqliteRowError(cmd, err)
		}
		rows++
		if r.ChatID == "" || r.ExecID == "" {
			continue
		}

		if cur == nil || cur.ID != r.ChatID {
			flushChat()
			proj := "zenflow"
			if cwd := strings.TrimSpace(r.CWD); cwd != "" {
				proj = projectName(cwd)
			}
			cur = &model.Session{
				Harness: "zenflow",
				ID:      r.ChatID,
				Path:    db,
				Project: proj,
				Title:   strings.TrimSpace(r.Title),
			}
			if t := parseZenflowTime(r.ChatCreated); !t.IsZero() {
				cur.Touch(t)
			}
		}

		if curExecID != r.ExecID {
			flushExec()
			curExecID = r.ExecID
			curExecCreated = parseZenflowTime(r.ExecCreated)
			curExecCompleted = parseZenflowTime(r.ExecCompleted)
			curPrompt = r.Prompt
			curActionType = r.ActionType
			curPatch = &zenflowPatchState{}
		}

		if r.Logs != "" {
			curPatch.FoldLogs(r.Logs)
		}
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return nil, sqliteRowError(cmd, err)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			if !zenflowDBHasTable(db) {
				return nil, nil
			}
			return nil, schemaChanged("zenflow", err)
		}
		return nil, err
	}
	flushChat()
	return out, nil
}

func emitZenflowTurn(s *model.Session, prompt, actionType string, created, completed time.Time, patch *zenflowPatchState) {
	if p := strings.TrimSpace(prompt); p != "" && (actionType == "" || actionType == "CodingAgentInitialRequest" || actionType == "CodingAgentFollowUpRequest") {
		s.Messages = append(s.Messages, model.Message{
			Role: "user",
			Text: p,
			Time: created,
		})
	}
	if patch == nil {
		return
	}
	var assistantParts []string
	var assistantTime time.Time
	flushAssistant := func() {
		if len(assistantParts) == 0 {
			return
		}
		txt := strings.TrimSpace(strings.Join(assistantParts, "\n"))
		if txt != "" {
			ts := assistantTime
			if ts.IsZero() {
				ts = completed
			}
			if !ts.IsZero() {
				s.Touch(ts)
			}
			s.Messages = append(s.Messages, model.Message{
				Role: "assistant",
				Text: txt,
				Time: ts,
			})
		}
		assistantParts = nil
		assistantTime = time.Time{}
	}

	var toolCalls []any
	var toolTime time.Time
	for _, e := range patch.entries {
		if e.dropped {
			continue
		}
		switch e.kind {
		case "assistant_message":
			if strings.TrimSpace(e.text) != "" {
				if assistantTime.IsZero() {
					assistantTime = e.ts
				}
				assistantParts = append(assistantParts, e.text)
			}
		case "tool_use":
			if toolTime.IsZero() {
				toolTime = e.ts
			}
			if call := e.toToolCallMap(); call != nil {
				toolCalls = append(toolCalls, call)
			}
		}
	}
	flushAssistant()
	if len(toolCalls) > 0 {
		if toolTime.IsZero() {
			toolTime = completed
		}
		if work := zenflowWorkRecords(toolCalls, toolTime); len(work) > 0 {
			s.Messages = append(s.Messages, work...)
		}
	}
}

var zenflowDialect = toolDialect{
	pathKey:    "file_path",
	pathKeyAlt: "path",
	pathTools: map[string]bool{
		"read": true, "read_file": true, "file_read": true,
		"write": true, "write_file": true, "file_write": true,
		"edit": true, "edit_file": true, "file_edit": true, "apply_patch": true,
	},
	shellTools: map[string]bool{
		"bash": true, "shell": true, "exec_command": true, "terminal": true, "command_run": true,
	},
	editTools: map[string]bool{
		"edit": true, "edit_file": true, "file_edit": true,
		"write": true, "write_file": true, "file_write": true, "apply_patch": true,
	},
}

func zenflowWorkRecords(calls []any, t time.Time) []model.Message {
	var out []model.Message
	if p := toolPathsIn(calls, zenflowDialect); p != "" {
		out = append(out, model.Message{Role: RoleFiles, Text: p, Time: t})
	}
	for _, w := range wroteRecordsIn(calls, zenflowDialect) {
		out = append(out, model.Message{Role: RoleWrote, Text: w, Time: t})
	}
	for _, span := range editSpansIn(calls, zenflowDialect) {
		out = append(out, model.Message{Role: RoleEdit, Text: span, Time: t})
	}
	for _, cmd := range commandsIn(calls, zenflowDialect) {
		out = append(out, model.Message{Role: RoleCommand, Text: cmd, Time: t})
	}
	return out
}

// zenflowEntry is the compact folded representation of one NORMALIZED_ENTRY.
// Thinking deltas and non-transcript entries are marked dropped during patch
// folding so their text is never retained in memory.
type zenflowEntry struct {
	dropped  bool
	kind     string // "assistant_message" | "tool_use"
	ts       time.Time
	text     string
	toolName string
	action   string
	path     string
	command  string
}

func (e zenflowEntry) toToolCallMap() map[string]any {
	name := strings.ToLower(strings.TrimSpace(e.toolName))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(e.action))
	}
	if name == "" {
		return nil
	}
	input := map[string]any{}
	if e.path != "" {
		input["file_path"] = e.path
	}
	if e.command != "" {
		input["command"] = e.command
	}
	return map[string]any{
		"type":  "tool_use",
		"name":  name,
		"input": input,
	}
}

// zenflowPatchState folds JsonPatch lines for one execution_id's normalized logs.
type zenflowPatchState struct {
	entries []zenflowEntry
}

type zenflowPatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

type zenflowNormalizedValue struct {
	Type    string `json:"type"`
	Content *struct {
		Timestamp string `json:"timestamp"`
		EntryType *struct {
			Type       string         `json:"type"`
			ToolName   string         `json:"tool_name"`
			ActionType map[string]any `json:"action_type"`
		} `json:"entry_type"`
		Content string `json:"content"`
	} `json:"content"`
}

// FoldLogs streams a JSONL blob of JsonPatch operations line by line and folds
// each patch into s.
func (s *zenflowPatchState) FoldLogs(logs string) {
	r := bufio.NewReaderSize(strings.NewReader(logs), 32<<10)
	for {
		line, err := r.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			s.applyLine(trimmed)
		}
		if err != nil {
			break
		}
	}
}

func (s *zenflowPatchState) applyLine(line string) {
	if line[0] == '[' {
		var ops []zenflowPatchOp
		if err := json.Unmarshal([]byte(line), &ops); err != nil {
			return
		}
		for _, op := range ops {
			s.applyOp(op)
		}
		return
	}
	if line[0] == '{' {
		var op zenflowPatchOp
		if err := json.Unmarshal([]byte(line), &op); err != nil {
			return
		}
		s.applyOp(op)
	}
}

func (s *zenflowPatchState) applyOp(op zenflowPatchOp) {
	const prefix = "/entries/"
	if !strings.HasPrefix(op.Path, prefix) {
		return
	}
	rest := op.Path[len(prefix):]
	if rest == "" {
		return
	}
	idxStr, subPath, hasSub := strings.Cut(rest, "/")

	var idx int
	if idxStr == "-" {
		idx = len(s.entries)
	} else {
		n, err := strconv.Atoi(idxStr)
		if err != nil || n < 0 || n > 100000 {
			return
		}
		idx = n
	}

	if hasSub {
		if idx >= len(s.entries) || s.entries[idx].dropped {
			return
		}
		switch subPath {
		case "content/content":
			if op.Op == "remove" {
				s.entries[idx].text = ""
				return
			}
			var txt string
			if json.Unmarshal(op.Value, &txt) == nil {
				s.entries[idx].text = txt
			}
		case "content/timestamp":
			var ts string
			if json.Unmarshal(op.Value, &ts) == nil {
				if parsed := parseZenflowTime(ts); !parsed.IsZero() {
					s.entries[idx].ts = parsed
				}
			}
		}
		return
	}

	if op.Op == "remove" {
		if idx < len(s.entries) {
			s.entries = slices.Delete(s.entries, idx, idx+1)
		}
		return
	}
	if op.Op != "add" && op.Op != "replace" {
		return
	}

	entry := parseZenflowNormalizedEntry(op.Value)
	if op.Op == "add" {
		if idx < len(s.entries) {
			s.entries = slices.Insert(s.entries, idx, entry)
			return
		}
		for len(s.entries) < idx {
			s.entries = append(s.entries, zenflowEntry{dropped: true})
		}
		s.entries = append(s.entries, entry)
		return
	}
	if idx < len(s.entries) {
		s.entries[idx] = entry
	}
}

func parseZenflowNormalizedEntry(raw json.RawMessage) zenflowEntry {
	if len(raw) == 0 {
		return zenflowEntry{dropped: true}
	}
	var v zenflowNormalizedValue
	if err := json.Unmarshal(raw, &v); err != nil {
		return zenflowEntry{dropped: true}
	}
	if v.Type != "NORMALIZED_ENTRY" || v.Content == nil || v.Content.EntryType == nil {
		return zenflowEntry{dropped: true}
	}
	et := v.Content.EntryType
	switch et.Type {
	case "assistant_message":
		return zenflowEntry{
			kind: "assistant_message",
			ts:   parseZenflowTime(v.Content.Timestamp),
			text: v.Content.Content,
		}
	case "tool_use":
		e := zenflowEntry{
			kind:     "tool_use",
			ts:       parseZenflowTime(v.Content.Timestamp),
			toolName: et.ToolName,
		}
		if et.ActionType != nil {
			if a, _ := et.ActionType["action"].(string); a != "" {
				e.action = a
			}
			if p, _ := et.ActionType["path"].(string); p != "" {
				e.path = p
			} else if p, _ := et.ActionType["file_path"].(string); p != "" {
				e.path = p
			}
			if c, _ := et.ActionType["command"].(string); c != "" {
				e.command = c
			}
		}
		return e
	default:
		// Drop thinking deltas, loading indicators, system/user duplicates, etc.
		return zenflowEntry{dropped: true}
	}
}

func parseZenflowTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n > 1_000_000_000_000 {
			return time.UnixMilli(n).UTC()
		}
		return time.Unix(n, 0).UTC()
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// ZenflowSessionDir returns the workspace directory recorded for chat id in db.
func ZenflowSessionDir(db, id string) string {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 || !zenflowDBHasTable(db) {
		return ""
	}
	hasTasks := devinDBTableExists(db, "tasks")
	hasProjects := devinDBTableExists(db, "projects")
	cwdExpr := "coalesce(c.container_ref, '')"
	joins := ""
	if hasTasks {
		joins += " left join tasks t on t.id = c.task_id"
		if hasProjects {
			cwdExpr = "coalesce(nullif(p.git_repo_path, ''), nullif(c.container_ref, ''), '')"
			joins += " left join projects p on p.id = t.project_id"
		}
	}
	q := `select json_object('dir',` + cwdExpr + `) from chats c` + joins +
		` where cast(c.id as text)='` + sqlEscape(id) + `' limit 1`
	out, err := sqliteOutput(db, q)
	if err != nil {
		return ""
	}
	var row struct {
		Dir string `json:"dir"`
	}
	if rows, err := sqliteObjects[struct {
		Dir string `json:"dir"`
	}](out); err == nil && len(rows) > 0 {
		row = rows[0]
	}
	return strings.TrimSpace(row.Dir)
}
