package sources

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// Orca (github.com/stablyai/orca) is an Electron agent orchestrator that
// persists its unified session journal in a SQLite database under Electron's
// `userData` directory. Current builds write `agent-session-domain.db`:
//
//	agent_session_records(session_id TEXT PRIMARY KEY, record_json TEXT NOT NULL,
//	                      adopted_native_id TEXT GENERATED ...)
//	agent_session_store_meta(key TEXT PRIMARY KEY, value TEXT NOT NULL)
//	journal_chat_state(session_id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL,
//	                   epoch TEXT, last_sequence INTEGER, last_activity_at INTEGER)
//	journal_items(session_id, epoch, item_id, ordinal, revision, sequence,
//	              sequence_index, hidden, root, kind, message_role, payload_json,
//	              PRIMARY KEY(session_id, epoch, item_id))
//	journal_item_tombstones(session_id, epoch, item_id, revision, ...)
//	journal_text_tail(session_id, epoch, item_id, seq, text, ...)
//	journal_events(session_id, epoch, sequence, saved_at, changes_json, ...)
//
// Older builds wrote `agent-session-journal.db` with `agent_session_records`,
// `journal_sessions`, and `journal_rows`. Both stores are supported.
//
// `record_json` carries `{id, launchDirectory, location:{workspaceId,
// workspaceKind}, conversationName, createdAt, updatedAt}` (or legacy
// `{id, workspaceId, cwd, title, createdAt, updatedAt}`) with millisecond
// timestamps. Message blocks use `"type"` in domain stores and `"kind"` in
// legacy rows; streamed assistant text tails with `seq > revision` live in
// `journal_text_tail`.

// OrcaRoot returns Orca's `userData` directory on this platform.
// `DEJA_ORCA_ROOT` overrides it.
func OrcaRoot() string {
	if p := strings.TrimSpace(os.Getenv("DEJA_ORCA_ROOT")); p != "" {
		return expandTilde(p)
	}
	return orcaDataDir(runtime.GOOS)
}

func orcaDataDir(goos string) string {
	var base string
	switch goos {
	case "darwin":
		base = filepath.Join(Home(), "Library", "Application Support")
	case "windows":
		base = os.Getenv("APPDATA")
		if base == "" {
			base = filepath.Join(Home(), "AppData", "Roaming")
		}
	default:
		base = ospaths.EnvForOS(goos).XDGConfigHome()
		if base == "" {
			base = filepath.Join(Home(), ".config")
		}
	}
	lower := filepath.Join(base, "orca")
	if _, err := os.Stat(lower); err == nil {
		return lower
	}
	if upper := filepath.Join(base, "Orca"); goos != "darwin" {
		if _, err := os.Stat(upper); err == nil {
			return upper
		}
	}
	return lower
}

// OrcaDomainDB returns the path to Orca's current `agent-session-domain.db`.
// `DEJA_ORCA_DB` overrides it outright.
func OrcaDomainDB() string {
	return EnvPath("DEJA_ORCA_DB", filepath.Join(OrcaRoot(), "agent-session-domain.db"))
}

// OrcaLegacyDB returns the path to Orca's legacy `agent-session-journal.db`.
func OrcaLegacyDB() string {
	return filepath.Join(OrcaRoot(), "agent-session-journal.db")
}

// OrcaDBPaths returns every candidate Orca SQLite store path in priority order.
// When `DEJA_ORCA_DB` is set, only that explicit path is returned.
func OrcaDBPaths() []string {
	if strings.TrimSpace(os.Getenv("DEJA_ORCA_DB")) != "" {
		return []string{OrcaDomainDB()}
	}
	return []string{OrcaDomainDB(), OrcaLegacyDB()}
}

// OrcaDB returns Orca's primary SQLite store path. When `DEJA_ORCA_DB` is
// unset, it prefers `agent-session-domain.db` and falls back to legacy
// `agent-session-journal.db` when only the legacy store exists.
func OrcaDB() string {
	domain := OrcaDomainDB()
	if strings.TrimSpace(os.Getenv("DEJA_ORCA_DB")) != "" {
		return domain
	}
	if _, err := os.Stat(domain); err == nil {
		return domain
	}
	legacy := OrcaLegacyDB()
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return domain
}

// OrcaFiles returns every existing non-empty Orca store in priority order.
func OrcaFiles() []string {
	var out []string
	for _, p := range OrcaDBPaths() {
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
			out = append(out, p)
		}
	}
	return out
}

func orcaDBMatch(p string) bool {
	return slices.Contains(OrcaDBPaths(), p)
}

// LoadOrca reads every Orca session on this machine, preferring
// `agent-session-domain.db` over legacy `agent-session-journal.db` when both
// exist and keeping chats marked forgotten in `agent_session_store_meta` hidden.
func LoadOrca() []model.Session {
	files := OrcaFiles()
	if len(files) == 0 {
		return nil
	}
	var all []model.Session
	seen := map[string]bool{}
	for _, db := range files {
		for _, id := range orcaForgottenSessionIDs(db) {
			seen[id] = true
		}
		ss, err := ParseOrcaDB(db)
		for _, s := range dbRead(db, ss, err) {
			if seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			all = append(all, s)
		}
	}
	return all
}

// ParseOrcaDB reads every session in Orca's journal database at db.
func ParseOrcaDB(db string) ([]model.Session, error) {
	return parseOrcaDB(db, time.Time{})
}

// ParseOrcaDBSince reads Orca sessions updated after t.
func ParseOrcaDBSince(db string, t time.Time) ([]model.Session, error) {
	return parseOrcaDB(db, t)
}

type orcaSchema struct {
	hasChatState  bool
	hasItems      bool
	hasRows       bool
	hasJS         bool
	hasMeta       bool
	hasTombstones bool
	hasTextTail   bool
	hasEvents     bool
}

func probeOrcaSchema(db string) orcaSchema {
	q := `select name from sqlite_master where type='table' and name in (` +
		`'journal_chat_state','journal_items','journal_rows','journal_sessions',` +
		`'agent_session_store_meta','journal_item_tombstones','journal_text_tail','journal_events')`
	out, err := sqliteOutput(db, q)
	if err != nil {
		return orcaSchema{}
	}
	var sc orcaSchema
	for line := range strings.SplitSeq(string(out), "\n") {
		switch strings.TrimSpace(line) {
		case "journal_chat_state":
			sc.hasChatState = true
		case "journal_items":
			sc.hasItems = true
		case "journal_rows":
			sc.hasRows = true
		case "journal_sessions":
			sc.hasJS = true
		case "agent_session_store_meta":
			sc.hasMeta = true
		case "journal_item_tombstones":
			sc.hasTombstones = true
		case "journal_text_tail":
			sc.hasTextTail = true
		case "journal_events":
			sc.hasEvents = true
		}
	}
	return sc
}

const orcaForgottenKeyPrefix = "journal.forgotten-chat:"

func orcaForgottenSessionIDs(db string) []string {
	if !devinDBTableExists(db, "agent_session_store_meta") {
		return nil
	}
	q := `select json_object('key',key) from agent_session_store_meta where key like 'journal.forgotten-chat:%'`
	out, err := sqliteOutput(db, q)
	if err != nil {
		return nil
	}
	type metaRow struct {
		Key string `json:"key"`
	}
	rows, err := sqliteObjects[metaRow](out)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		if id, ok := strings.CutPrefix(r.Key, orcaForgottenKeyPrefix); ok && strings.TrimSpace(id) != "" {
			ids = append(ids, strings.TrimSpace(id))
		}
	}
	return ids
}

func orcaWorkspaceDir(ws, kind string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	if _, rest, ok := strings.Cut(ws, "::"); ok {
		if idx := strings.LastIndex(rest, "::workspace:"); idx >= 0 {
			rest = rest[:idx]
		}
		return strings.TrimSpace(rest)
	}
	if strings.EqualFold(strings.TrimSpace(kind), "folder") && !strings.ContainsAny(ws, `/\`) {
		return ""
	}
	return ws
}

func orcaResolveDir(launchDir, cwd, locWS, locKind, recWS, chatWS string) string {
	if d := strings.TrimSpace(launchDir); d != "" {
		return d
	}
	if d := strings.TrimSpace(cwd); d != "" {
		return d
	}
	if ws := strings.TrimSpace(locWS); ws != "" {
		return orcaWorkspaceDir(ws, locKind)
	}
	if ws := strings.TrimSpace(recWS); ws != "" {
		return orcaWorkspaceDir(ws, "")
	}
	return orcaWorkspaceDir(chatWS, "")
}

func parseOrcaDB(db string, since time.Time) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil
	}
	sc := probeOrcaSchema(db)
	epochExpr := "''"
	unreadyExpr := "0"
	chatWSExpr := "''"
	lastActExpr := "0"
	joinClause := ""
	switch {
	case sc.hasChatState:
		epochExpr = "coalesce(c.epoch,'')"
		unreadyExpr = "case when c.session_id is not null and c.epoch is null then 1 else 0 end"
		chatWSExpr = "coalesce(c.workspace_id,'')"
		lastActExpr = "coalesce(c.last_activity_at,0)"
		joinClause = " left join journal_chat_state c on c.session_id = r.session_id"
	case sc.hasJS:
		epochExpr = "coalesce(js.epoch,'')"
		chatWSExpr = "coalesce(js.workspace_id,'')"
		joinClause = " left join journal_sessions js on js.session_id = r.session_id"
	}
	var conds []string
	if sc.hasMeta {
		conds = append(conds, "not exists (select 1 from agent_session_store_meta m where m.key = 'journal.forgotten-chat:' || r.session_id)")
	}
	if !since.IsZero() {
		ms := since.Add(-time.Second).UnixMilli()
		sinceParts := []string{
			fmt.Sprintf("coalesce(case when json_valid(r.record_json) then json_extract(r.record_json,'$.updatedAt') end,0) > %d", ms),
		}
		if sc.hasChatState {
			sinceParts = append(sinceParts, fmt.Sprintf("coalesce(c.last_activity_at,0) > %d", ms))
		}
		if sc.hasEvents {
			sinceParts = append(sinceParts, fmt.Sprintf("exists (select 1 from journal_events je where je.session_id = r.session_id and je.saved_at > %d)", ms))
		}
		if sc.hasRows {
			sinceParts = append(sinceParts, fmt.Sprintf("exists (select 1 from journal_rows jr where jr.session_id = r.session_id and jr.ts > %d)", ms))
		}
		conds = append(conds, "("+strings.Join(sinceParts, " or ")+")")
	}
	where := ""
	if len(conds) > 0 {
		where = " where " + strings.Join(conds, " and ")
	}
	q := `select json_object(` +
		`'id',r.session_id,` +
		`'epoch',` + epochExpr + `,` +
		`'unready',` + unreadyExpr + `,` +
		`'chatWs',` + chatWSExpr + `,` +
		`'lastAct',` + lastActExpr + `,` +
		`'rec',r.record_json)` +
		` from agent_session_records r` + joinClause + where + ` order by r.rowid`

	cmd, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}
	var out []model.Session
	rows := 0
	for dec.More() {
		var r struct {
			ID      string `json:"id"`
			Epoch   string `json:"epoch"`
			Unready int    `json:"unready"`
			ChatWS  string `json:"chatWs"`
			LastAct int64  `json:"lastAct"`
			Rec     string `json:"rec"`
		}
		if derr := dec.Decode(&r); derr != nil {
			return nil, sqliteRowError(cmd, derr)
		}
		rows++
		if r.Unready != 0 {
			continue
		}
		var rec struct {
			ID               string `json:"id"`
			Workspace        string `json:"workspaceId"`
			LaunchDirectory  string `json:"launchDirectory"`
			Cwd              string `json:"cwd"`
			Title            string `json:"title"`
			ConversationName string `json:"conversationName"`
			CreatedAt        int64  `json:"createdAt"`
			UpdatedAt        int64  `json:"updatedAt"`
			Location         struct {
				WorkspaceID   string `json:"workspaceId"`
				WorkspaceKind string `json:"workspaceKind"`
			} `json:"location"`
		}
		_ = json.Unmarshal([]byte(r.Rec), &rec)
		sid := strings.TrimSpace(r.ID)
		if sid == "" {
			sid = strings.TrimSpace(rec.ID)
		}
		if sid == "" {
			continue
		}
		proj := "orca"
		if dir := orcaResolveDir(rec.LaunchDirectory, rec.Cwd, rec.Location.WorkspaceID, rec.Location.WorkspaceKind, rec.Workspace, r.ChatWS); dir != "" {
			proj = projectName(dir)
		}
		title := strings.TrimSpace(rec.Title)
		if title == "" {
			title = strings.TrimSpace(rec.ConversationName)
		}
		s := model.Session{
			Harness: "orca",
			ID:      sid,
			Path:    db,
			Project: proj,
			Title:   title,
		}
		if sc.hasItems {
			err = orcaLoadDomainItems(&s, db, sid, r.Epoch, sc)
		} else {
			err = orcaLoadJournalRows(&s, db, sid, r.Epoch)
		}
		if err != nil {
			_, _ = cmd.abortWait()
			return nil, err
		}
		if len(s.Messages) == 0 {
			continue
		}
		if rec.CreatedAt > 0 {
			s.Touch(time.UnixMilli(rec.CreatedAt).UTC())
		}
		if rec.UpdatedAt > 0 {
			s.Touch(time.UnixMilli(rec.UpdatedAt).UTC())
		}
		if r.LastAct > 0 {
			s.Touch(time.UnixMilli(r.LastAct).UTC())
		}
		if s.Title == "" {
			for _, m := range s.Messages {
				if m.Role == "user" && strings.TrimSpace(m.Text) != "" {
					s.Title = strings.TrimSpace(strings.SplitN(strings.TrimSpace(m.Text), "\n", 2)[0])
					break
				}
			}
		}
		out = append(out, s)
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return nil, sqliteRowError(cmd, err)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			if !orcaDBHasTable(db) {
				return nil, nil
			}
			return nil, schemaChanged("orca", err)
		}
		return nil, err
	}
	return ApplySubagentSwitch(out), nil
}

func orcaDBHasTable(db string) bool {
	out, err := sqliteOutput(db, "select count(*) from sqlite_master where type='table' and name='agent_session_records'")
	return err != nil || strings.TrimSpace(string(out)) != "0"
}

type orcaTailChunk struct {
	Seq  int64  `json:"seq"`
	Text string `json:"text"`
}

func orcaJoinTail(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return ""
	}
	if trimmed[0] == '"' {
		var inner string
		if json.Unmarshal(raw, &inner) != nil {
			return ""
		}
		trimmed = strings.TrimSpace(inner)
		if trimmed == "" || trimmed == "[]" {
			return ""
		}
	}
	var chunks []orcaTailChunk
	if json.Unmarshal([]byte(trimmed), &chunks) != nil || len(chunks) == 0 {
		return ""
	}
	sort.SliceStable(chunks, func(i, j int) bool {
		return chunks[i].Seq < chunks[j].Seq
	})
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString(c.Text)
	}
	return b.String()
}

func orcaLoadDomainItems(s *model.Session, db, sid, epoch string, sc orcaSchema) error {
	where := fmt.Sprintf("ji.session_id = '%s' and coalesce(ji.hidden,0) = 0", sqlEscape(sid))
	if epoch != "" {
		where += fmt.Sprintf(" and ji.epoch = '%s'", sqlEscape(epoch))
	}
	if sc.hasTombstones {
		where += " and not exists (select 1 from journal_item_tombstones jt where jt.session_id = ji.session_id and jt.epoch = ji.epoch and jt.item_id = ji.item_id and jt.revision >= ji.revision)"
	}
	tailExpr := "'[]'"
	if sc.hasTextTail {
		tailExpr = "(select json_group_array(json_object('seq',t.seq,'text',t.text)) from journal_text_tail t where t.session_id = ji.session_id and t.epoch = ji.epoch and t.item_id = ji.item_id and t.seq > ji.revision)"
	}
	q := `select json_object('id',ji.item_id,'rev',ji.revision,'seq',ji.sequence,'payload',ji.payload_json,'tail',coalesce(` + tailExpr + `,'[]'))` +
		` from journal_items ji where ` + where + ` order by ji.sequence asc, ji.sequence_index asc, ji.ordinal asc`
	out, err := sqliteOutput(db, q)
	if err != nil {
		return err
	}
	type rawDomainRow struct {
		ID      string          `json:"id"`
		Rev     int64           `json:"rev"`
		Seq     int64           `json:"seq"`
		Payload string          `json:"payload"`
		Tail    json.RawMessage `json:"tail"`
	}
	rows, err := sqliteObjects[rawDomainRow](out)
	if err != nil {
		return err
	}
	for _, r := range rows {
		var item struct {
			ObservedAt int64          `json:"observedAt"`
			Body       map[string]any `json:"body"`
		}
		if json.Unmarshal([]byte(r.Payload), &item) != nil || item.Body == nil {
			continue
		}
		var t time.Time
		if item.ObservedAt > 0 {
			t = time.UnixMilli(item.ObservedAt).UTC()
		}
		orcaEmitBodyWithTail(s, item.Body, t, orcaJoinTail(r.Tail))
	}
	return nil
}

func orcaLoadJournalRows(s *model.Session, db, sid, epoch string) error {
	where := fmt.Sprintf("session_id = '%s'", sqlEscape(sid))
	if epoch != "" {
		where += fmt.Sprintf(" and epoch = '%s'", sqlEscape(epoch))
	}
	q := `select json_object('seq',seq,'ts',ts,'row',row_json) from journal_rows where ` + where + ` order by seq asc`
	out, err := sqliteOutput(db, q)
	if err != nil {
		return err
	}
	type rawRow struct {
		Seq int64  `json:"seq"`
		TS  int64  `json:"ts"`
		Row string `json:"row"`
	}
	rows, err := sqliteObjects[rawRow](out)
	if err != nil {
		return err
	}
	type settledItem struct {
		firstSeq int64
		lastSeq  int64
		revision int64
		ts       int64
		body     map[string]any
	}
	byID := map[string]*settledItem{}
	var order []string
	for _, r := range rows {
		var item struct {
			ItemID     string         `json:"itemId"`
			Revision   int64          `json:"revision"`
			ObservedAt int64          `json:"observedAt"`
			Sequence   int64          `json:"sequence"`
			Body       map[string]any `json:"body"`
		}
		if json.Unmarshal([]byte(r.Row), &item) != nil || item.Body == nil {
			continue
		}
		key := strings.TrimSpace(item.ItemID)
		if key == "" {
			key = fmt.Sprintf("__seq_%d", r.Seq)
		}
		ts := item.ObservedAt
		if ts <= 0 {
			ts = r.TS
		}
		seq := item.Sequence
		if seq <= 0 {
			seq = r.Seq
		}
		cur, ok := byID[key]
		if !ok {
			byID[key] = &settledItem{
				firstSeq: seq,
				lastSeq:  r.Seq,
				revision: item.Revision,
				ts:       ts,
				body:     item.Body,
			}
			order = append(order, key)
			continue
		}
		if item.Revision > cur.revision || (item.Revision == cur.revision && r.Seq >= cur.lastSeq) {
			cur.revision = item.Revision
			cur.lastSeq = r.Seq
			if ts > 0 {
				cur.ts = ts
			}
			cur.body = item.Body
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		return byID[order[i]].firstSeq < byID[order[j]].firstSeq
	})
	for _, key := range order {
		it := byID[key]
		var t time.Time
		if it.ts > 0 {
			t = time.UnixMilli(it.ts).UTC()
		}
		orcaEmitBody(s, it.body, t)
	}
	return nil
}

func orcaEmitBody(s *model.Session, body map[string]any, t time.Time) {
	orcaEmitBodyWithTail(s, body, t, "")
}

func orcaEmitBodyWithTail(s *model.Session, body map[string]any, t time.Time, tailSuffix string) {
	kind, _ := body["kind"].(string)
	switch kind {
	case "message":
		orcaEmitMessage(s, body, t, tailSuffix)
	case "tool-call":
		orcaEmitToolCall(s, body, t)
	case "diff":
		orcaEmitDiff(s, body, t)
	}
}

func orcaEmitMessage(s *model.Session, body map[string]any, t time.Time, tailSuffix string) {
	role, _ := body["role"].(string)
	role = strings.ToLower(strings.TrimSpace(role))
	if role != "user" && role != "assistant" {
		return
	}
	blocks, _ := body["blocks"].([]any)
	var rawTexts []string
	var calls []any
	var outputs []string
	for _, b := range blocks {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		bkind, _ := bm["type"].(string)
		if bkind == "" {
			bkind, _ = bm["kind"].(string)
		}
		switch bkind {
		case "text":
			if txt, _ := bm["text"].(string); txt != "" {
				rawTexts = append(rawTexts, txt)
			}
		case "tool-call":
			name, _ := bm["name"].(string)
			args := devinCallArgs(bm["input"])
			if name != "" && args != nil {
				call := map[string]any{"type": "tool_use", "name": strings.ToLower(name), "input": args}
				id, _ := bm["callId"].(string)
				if id == "" {
					id, _ = bm["toolCallId"].(string)
				}
				if id != "" {
					call["id"] = id
				}
				calls = append(calls, call)
			}
		case "tool-result":
			if out, _ := bm["output"].(string); strings.TrimSpace(out) != "" {
				outputs = append(outputs, strings.TrimSpace(out))
			}
		}
	}
	if role == "assistant" && tailSuffix != "" && len(rawTexts) == 1 {
		rawTexts[0] += tailSuffix
	}
	var texts []string
	for _, txt := range rawTexts {
		if trimmed := strings.TrimSpace(txt); trimmed != "" {
			texts = append(texts, trimmed)
		}
	}
	if joined := strings.Join(texts, "\n"); joined != "" {
		if !t.IsZero() {
			s.Touch(t)
		}
		s.Messages = append(s.Messages, model.Message{Role: role, Text: joined, Time: t})
	}
	if len(calls) > 0 {
		if work := omnigentWorkRecords(calls, t); len(work) > 0 {
			if !t.IsZero() {
				s.Touch(t)
			}
			s.Messages = append(s.Messages, work...)
		}
	}
	if IndexToolOutput() {
		for _, out := range outputs {
			if !t.IsZero() {
				s.Touch(t)
			}
			s.Messages = append(s.Messages, model.Message{Role: RoleToolOutput, Text: capParsedMessage(out), Time: t})
		}
	}
}

func orcaEmitToolCall(s *model.Session, body map[string]any, t time.Time) {
	name, _ := body["name"].(string)
	args := devinCallArgs(body["input"])
	if name != "" && args != nil {
		call := map[string]any{"type": "tool_use", "name": strings.ToLower(name), "input": args}
		if work := omnigentWorkRecords([]any{call}, t); len(work) > 0 {
			if !t.IsZero() {
				s.Touch(t)
			}
			s.Messages = append(s.Messages, work...)
		}
	}
	if IndexToolOutput() {
		if outMap, ok := body["output"].(map[string]any); ok {
			if head, _ := outMap["head"].(string); strings.TrimSpace(head) != "" {
				if !t.IsZero() {
					s.Touch(t)
				}
				s.Messages = append(s.Messages, model.Message{Role: RoleToolOutput, Text: capParsedMessage(strings.TrimSpace(head)), Time: t})
			}
		}
	}
}

func orcaEmitDiff(s *model.Session, body map[string]any, t time.Time) {
	var paths []string
	seenPath := map[string]bool{}
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seenPath[p] {
			return
		}
		seenPath[p] = true
		paths = append(paths, p)
	}
	if path, ok := body["path"].(string); ok {
		addPath(path)
	}
	if rawPaths, ok := body["paths"].([]any); ok {
		for _, entry := range rawPaths {
			if p, ok := entry.(string); ok {
				addPath(p)
			}
		}
	}
	var patch string
	if pm, ok := body["patch"].(map[string]any); ok {
		patch, _ = pm["head"].(string)
	}
	if IndexToolPaths() {
		for _, path := range paths {
			if !t.IsZero() {
				s.Touch(t)
			}
			s.Messages = append(s.Messages, model.Message{Role: RoleFiles, Text: path, Time: t})
		}
	}
	if strings.TrimSpace(patch) != "" {
		firstPath := ""
		if len(paths) > 0 {
			firstPath = paths[0]
		}
		call := map[string]any{
			"type":  "tool_use",
			"name":  "apply_patch",
			"input": map[string]any{"file_path": firstPath, "patch": patch},
		}
		for _, m := range omnigentWorkRecords([]any{call}, t) {
			if m.Role == RoleFiles {
				continue
			}
			if !t.IsZero() {
				s.Touch(t)
			}
			s.Messages = append(s.Messages, m)
		}
	}
}

// OrcaSessionDir returns the working directory recorded for session id in db.
func OrcaSessionDir(db, id string) string {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 || !orcaDBHasTable(db) {
		return ""
	}
	joinClause := ""
	chatWSExpr := "''"
	if devinDBTableExists(db, "journal_chat_state") {
		joinClause = " left join journal_chat_state c on c.session_id = r.session_id"
		chatWSExpr = "coalesce(c.workspace_id,'')"
	}
	q := `select json_object(` +
		`'launchDir',coalesce(json_extract(r.record_json,'$.launchDirectory'),''),` +
		`'cwd',coalesce(json_extract(r.record_json,'$.cwd'),''),` +
		`'locWs',coalesce(json_extract(r.record_json,'$.location.workspaceId'),''),` +
		`'locKind',coalesce(json_extract(r.record_json,'$.location.workspaceKind'),''),` +
		`'ws',coalesce(json_extract(r.record_json,'$.workspaceId'),''),` +
		`'chatWs',` + chatWSExpr + `)` +
		` from agent_session_records r` + joinClause + ` where r.session_id = '` + sqlEscape(id) + `' limit 1`
	out, err := sqliteOutput(db, q)
	if err != nil {
		return ""
	}
	type row struct {
		LaunchDir string `json:"launchDir"`
		Cwd       string `json:"cwd"`
		LocWS     string `json:"locWs"`
		LocKind   string `json:"locKind"`
		WS        string `json:"ws"`
		ChatWS    string `json:"chatWs"`
	}
	rows, err := sqliteObjects[row](out)
	if err != nil || len(rows) == 0 {
		return ""
	}
	r := rows[0]
	return orcaResolveDir(r.LaunchDir, r.Cwd, r.LocWS, r.LocKind, r.WS, r.ChatWS)
}
