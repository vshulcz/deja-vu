package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// ClaudeMemDBPath returns the path to the claude-mem SQLite database.
// Honors DEJA_CLAUDE_MEM_DB, falling back to ~/.claude-mem/claude-mem.db.
func ClaudeMemDBPath() string {
	if p := os.Getenv("DEJA_CLAUDE_MEM_DB"); p != "" {
		return p
	}
	return filepath.Join(Home(), ".claude-mem", "claude-mem.db")
}

// IsClaudeMemDB reports whether path matches the configured claude-mem database.
func IsClaudeMemDB(path string) bool {
	db := ClaudeMemDBPath()
	if db == "" {
		return false
	}
	return filepath.Clean(path) == filepath.Clean(db)
}

// ParseClaudeMemDB reads every session in the claude-mem SQLite database.
func ParseClaudeMemDB(db string) ([]model.Session, error) {
	return ParseClaudeMemDBSince(db, time.Time{})
}

// ParseClaudeMemDBSince reads the sessions in the claude-mem SQLite database touched after t.
func ParseClaudeMemDBSince(db string, t time.Time) ([]model.Session, error) {
	fi, statErr := os.Stat(db)
	if statErr != nil || fi.Size() == 0 {
		return nil, nil //nolint:nilerr // missing or empty optional store is not an error
	}
	cols, err := claudeMemTableCols(db)
	if err != nil {
		return nil, err
	}
	sCols := cols["sdk_sessions"]
	if len(sCols) == 0 {
		return nil, nil
	}
	sdkIDCol := firstCol(sCols, "sdk_session_id", "memory_session_id")
	claudeIDCol := firstCol(sCols, "claude_session_id", "content_session_id")
	sessionIDExpr := claudeMemSessionIDExpr(sCols, sdkIDCol, claudeIDCol)
	if sessionIDExpr == "" {
		return nil, nil
	}
	createdCol := firstCol(sCols, "created_at_epoch", "started_at_epoch")
	completedCol := firstCol(sCols, "completed_at_epoch")
	lastActivityCol := firstCol(sCols, "last_activity_epoch")

	where := ""
	if !t.IsZero() {
		cutoff := t.Add(-time.Second)
		var conds []string
		for _, col := range []string{lastActivityCol, completedCol, createdCol} {
			if col != "" {
				conds = append(conds, newerThanEpoch("s."+col, cutoff))
			}
		}
		for _, child := range []struct {
			table string
			alias string
		}{
			{"user_prompts", "u2"},
			{"observations", "o2"},
			{"session_summaries", "m2"},
		} {
			cCols := cols[child.table]
			if len(cCols) == 0 {
				continue
			}
			cCreated := firstCol(cCols, "created_at_epoch", "started_at_epoch")
			if cCreated == "" {
				continue
			}
			if joinCond, ok := claudeMemJoinCond(child.alias, cCols, sCols, sdkIDCol, claudeIDCol); ok {
				conds = append(conds, "exists (select 1 from "+child.table+" "+child.alias+" where "+joinCond+" and "+newerThanEpoch(child.alias+"."+cCreated, cutoff)+")")
			}
		}
		if len(conds) > 0 {
			where = " where (" + strings.Join(conds, " or ") + ")"
		}
	}

	orderBy := ""
	if createdCol != "" {
		orderBy = " order by s." + createdCol
	}
	qSessions := "select json_object('sdk_session_id'," + sessionIDExpr + "," +
		"'claude_session_id'," + sqlTextCol("s", claudeIDCol) + "," +
		"'project'," + sqlTextCol("s", firstCol(sCols, "project")) + "," +
		"'created_at_epoch'," + sqlEpochCol("s", createdCol) + "," +
		"'completed_at_epoch'," + sqlEpochCol("s", completedCol) + "," +
		"'last_activity_epoch'," + sqlEpochCol("s", lastActivityCol) + ") " +
		"from sdk_sessions s" + where + orderBy
	outSessions, err := sqliteOutput(db, qSessions)
	if err != nil {
		return nil, err
	}

	type sessionRow struct {
		SDKSessionID      string `json:"sdk_session_id"`
		ClaudeSessionID   string `json:"claude_session_id"`
		Project           string `json:"project"`
		CreatedAtEpoch    int64  `json:"created_at_epoch"`
		CompletedAtEpoch  int64  `json:"completed_at_epoch"`
		LastActivityEpoch int64  `json:"last_activity_epoch"`
	}
	sRows, err := sqliteObjects[sessionRow](outSessions)
	if err != nil {
		return nil, err
	}
	if len(sRows) == 0 {
		return nil, nil
	}

	sessionsByID := make(map[string]*model.Session, len(sRows))
	var sessionOrder []string
	for _, r := range sRows {
		if r.SDKSessionID == "" {
			continue
		}
		proj := claudeMemProjectName(r.Project)
		started := unixGuess(r.CreatedAtEpoch)
		updated := claudeMemUpdatedTime(r.LastActivityEpoch, r.CompletedAtEpoch, started)
		sessionsByID[r.SDKSessionID] = &model.Session{
			Harness: "claude",
			ID:      "cm-" + r.SDKSessionID,
			Project: proj,
			Path:    db,
			Started: started,
			Updated: updated,
		}
		sessionOrder = append(sessionOrder, r.SDKSessionID)
	}

	appendClaudeMemPrompts(db, where, sessionIDExpr, sdkIDCol, claudeIDCol, sCols, cols["user_prompts"], sessionsByID)
	appendClaudeMemObservations(db, where, sessionIDExpr, sdkIDCol, claudeIDCol, sCols, cols["observations"], sessionsByID)
	appendClaudeMemSummaries(db, where, sessionIDExpr, sdkIDCol, claudeIDCol, sCols, cols["session_summaries"], sessionsByID)

	var result []model.Session
	for _, id := range sessionOrder {
		s := sessionsByID[id]
		if s == nil || len(s.Messages) == 0 {
			continue
		}
		finalizeClaudeMemSession(s)
		result = append(result, *s)
	}
	return result, nil
}

func claudeMemTableCols(db string) (map[string]map[string]bool, error) {
	out, err := sqliteOutput(db,
		"select m.name || '.' || p.name from sqlite_master m, pragma_table_info(m.name) p "+
			"where m.type='table' and m.name in ('sdk_sessions','user_prompts','observations','session_summaries')")
	if err != nil {
		return nil, err
	}
	cols := map[string]map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		table, col, ok := strings.Cut(line, ".")
		if !ok || table == "" || col == "" {
			continue
		}
		if cols[table] == nil {
			cols[table] = map[string]bool{}
		}
		cols[table][col] = true
	}
	return cols, nil
}

func firstCol(cols map[string]bool, names ...string) string {
	for _, name := range names {
		if cols[name] {
			return name
		}
	}
	return ""
}

func sqlTextCol(alias, col string) string {
	if col == "" {
		return "''"
	}
	return "cast(coalesce(" + alias + "." + col + ",'') as text)"
}

func sqlEpochCol(alias, col string) string {
	if col == "" {
		return "0"
	}
	return "coalesce(" + alias + "." + col + ",0)"
}

func claudeMemSessionIDExpr(sCols map[string]bool, sdkIDCol, claudeIDCol string) string {
	var parts []string
	for _, col := range []string{sdkIDCol, claudeIDCol} {
		if col != "" {
			parts = append(parts, "nullif(cast(s."+col+" as text),'')")
		}
	}
	if sCols["id"] {
		parts = append(parts, "nullif(cast(s.id as text),'')")
	}
	if len(parts) == 0 {
		return ""
	}
	return "coalesce(" + strings.Join(parts, ",") + ",'')"
}

func claudeMemJoinCond(alias string, childCols, sCols map[string]bool, sdkIDCol, claudeIDCol string) (string, bool) {
	if childCols["session_db_id"] && sCols["id"] {
		if childCols["content_session_id"] && claudeIDCol != "" {
			return "(" + alias + ".session_db_id = s.id or (" + alias + ".session_db_id is null and " + alias + ".content_session_id = s." + claudeIDCol + "))", true
		}
		return alias + ".session_db_id = s.id", true
	}
	if childID := firstCol(childCols, "sdk_session_id", "memory_session_id"); childID != "" && sdkIDCol != "" {
		return alias + "." + childID + " = s." + sdkIDCol, true
	}
	if childCols["content_session_id"] && claudeIDCol != "" {
		return alias + ".content_session_id = s." + claudeIDCol, true
	}
	return "", false
}

func claudeMemJoin(alias string, childCols, sCols map[string]bool, sdkIDCol, claudeIDCol string) (string, bool) {
	cond, ok := claudeMemJoinCond(alias, childCols, sCols, sdkIDCol, claudeIDCol)
	if !ok {
		return "", false
	}
	return " join sdk_sessions s on " + cond, true
}

func claudeMemProjectName(raw string) string {
	proj := projectName(raw)
	if (proj == "" || proj == "-") && raw != "" {
		proj = filepath.Base(raw)
	}
	if proj == "" {
		return "claude"
	}
	return proj
}

func claudeMemUpdatedTime(lastActivity, completed int64, started time.Time) time.Time {
	if updated := unixGuess(lastActivity); !updated.IsZero() {
		return updated
	}
	if updated := unixGuess(completed); !updated.IsZero() {
		return updated
	}
	return started
}

func appendClaudeMemPrompts(db, where, sessionIDExpr, sdkIDCol, claudeIDCol string, sCols, uCols map[string]bool, sessionsByID map[string]*model.Session) {
	if len(uCols) == 0 {
		return
	}
	join, ok := claudeMemJoin("u", uCols, sCols, sdkIDCol, claudeIDCol)
	if !ok {
		return
	}
	createdCol := firstCol(uCols, "created_at_epoch", "started_at_epoch")
	orderBy := ""
	if createdCol != "" {
		orderBy = " order by u." + createdCol
	}
	qPrompts := "select json_object('sdk_session_id'," + sessionIDExpr + "," +
		"'prompt_text'," + sqlTextCol("u", firstCol(uCols, "prompt_text")) + "," +
		"'created_at_epoch'," + sqlEpochCol("u", createdCol) + ") " +
		"from user_prompts u" + join + where + orderBy
	outPrompts, err := sqliteOutput(db, qPrompts)
	if err != nil {
		return
	}
	type promptRow struct {
		SDKSessionID   string `json:"sdk_session_id"`
		PromptText     string `json:"prompt_text"`
		CreatedAtEpoch int64  `json:"created_at_epoch"`
	}
	pRows, _ := sqliteObjects[promptRow](outPrompts)
	for _, pr := range pRows {
		s := sessionsByID[pr.SDKSessionID]
		txt := strings.TrimSpace(pr.PromptText)
		if s == nil || txt == "" {
			continue
		}
		s.Messages = append(s.Messages, model.Message{
			Role: "user",
			Text: txt,
			Time: unixGuess(pr.CreatedAtEpoch),
		})
	}
}

func appendClaudeMemObservations(db, where, sessionIDExpr, sdkIDCol, claudeIDCol string, sCols, oCols map[string]bool, sessionsByID map[string]*model.Session) {
	if len(oCols) == 0 {
		return
	}
	join, ok := claudeMemJoin("o", oCols, sCols, sdkIDCol, claudeIDCol)
	if !ok {
		return
	}
	createdCol := firstCol(oCols, "created_at_epoch", "started_at_epoch")
	orderBy := ""
	if createdCol != "" {
		orderBy = " order by o." + createdCol
	}
	qObs := "select json_object('sdk_session_id'," + sessionIDExpr + "," +
		"'title'," + sqlTextCol("o", firstCol(oCols, "title")) + "," +
		"'subtitle'," + sqlTextCol("o", firstCol(oCols, "subtitle")) + "," +
		"'narrative'," + sqlTextCol("o", firstCol(oCols, "narrative")) + "," +
		"'text'," + sqlTextCol("o", firstCol(oCols, "text")) + "," +
		"'facts'," + sqlTextCol("o", firstCol(oCols, "facts")) + "," +
		"'files_modified'," + sqlTextCol("o", firstCol(oCols, "files_modified")) + "," +
		"'created_at_epoch'," + sqlEpochCol("o", createdCol) + ") " +
		"from observations o" + join + where + orderBy
	outObs, err := sqliteOutput(db, qObs)
	if err != nil {
		return
	}
	type obsRow struct {
		SDKSessionID   string `json:"sdk_session_id"`
		Title          string `json:"title"`
		Subtitle       string `json:"subtitle"`
		Narrative      string `json:"narrative"`
		Text           string `json:"text"`
		Facts          string `json:"facts"`
		FilesModified  string `json:"files_modified"`
		CreatedAtEpoch int64  `json:"created_at_epoch"`
	}
	oRows, _ := sqliteObjects[obsRow](outObs)
	indexEdits := IndexEdits()
	for _, orow := range oRows {
		s := sessionsByID[orow.SDKSessionID]
		if s == nil {
			continue
		}
		at := unixGuess(orow.CreatedAtEpoch)
		if text := joinNonEmptyLines(orow.Title, orow.Subtitle, orow.Narrative, orow.Text, orow.Facts); text != "" {
			s.Messages = append(s.Messages, model.Message{
				Role: "assistant",
				Text: text,
				Time: at,
			})
		}
		if !indexEdits {
			continue
		}
		for _, f := range parseClaudeMemFiles(orow.FilesModified) {
			s.Messages = append(s.Messages, model.Message{
				Role: RoleEdit,
				Text: f,
				Time: at,
			})
		}
	}
}

func parseClaudeMemFiles(raw string) []string {
	fm := strings.TrimSpace(raw)
	if fm == "" {
		return nil
	}
	var files []string
	if strings.HasPrefix(fm, "[") {
		_ = json.Unmarshal([]byte(fm), &files)
	}
	if len(files) == 0 {
		for line := range strings.SplitSeq(fm, "\n") {
			for p := range strings.SplitSeq(line, ",") {
				p = strings.TrimSpace(p)
				if p != "" && p != "[" && p != "]" {
					files = append(files, p)
				}
			}
		}
	}
	var out []string
	for _, f := range files {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func appendClaudeMemSummaries(db, where, sessionIDExpr, sdkIDCol, claudeIDCol string, sCols, mCols map[string]bool, sessionsByID map[string]*model.Session) {
	if len(mCols) == 0 {
		return
	}
	join, ok := claudeMemJoin("m", mCols, sCols, sdkIDCol, claudeIDCol)
	if !ok {
		return
	}
	createdCol := firstCol(mCols, "created_at_epoch", "started_at_epoch")
	orderBy := ""
	if createdCol != "" {
		orderBy = " order by m." + createdCol
	}
	qSum := "select json_object('sdk_session_id'," + sessionIDExpr + "," +
		"'request'," + sqlTextCol("m", firstCol(mCols, "request")) + "," +
		"'investigated'," + sqlTextCol("m", firstCol(mCols, "investigated")) + "," +
		"'learned'," + sqlTextCol("m", firstCol(mCols, "learned")) + "," +
		"'completed'," + sqlTextCol("m", firstCol(mCols, "completed")) + "," +
		"'next_steps'," + sqlTextCol("m", firstCol(mCols, "next_steps")) + "," +
		"'notes'," + sqlTextCol("m", firstCol(mCols, "notes")) + "," +
		"'created_at_epoch'," + sqlEpochCol("m", createdCol) + ") " +
		"from session_summaries m" + join + where + orderBy
	outSum, err := sqliteOutput(db, qSum)
	if err != nil {
		return
	}
	type sumRow struct {
		SDKSessionID   string `json:"sdk_session_id"`
		Request        string `json:"request"`
		Investigated   string `json:"investigated"`
		Learned        string `json:"learned"`
		Completed      string `json:"completed"`
		NextSteps      string `json:"next_steps"`
		Notes          string `json:"notes"`
		CreatedAtEpoch int64  `json:"created_at_epoch"`
	}
	sumRows, _ := sqliteObjects[sumRow](outSum)
	for _, sr := range sumRows {
		s := sessionsByID[sr.SDKSessionID]
		if s == nil {
			continue
		}
		if s.Title == "" && strings.TrimSpace(sr.Request) != "" {
			s.Title = strings.TrimSpace(sr.Request)
		}
		if text := joinNonEmptyLines(sr.Investigated, sr.Learned, sr.Completed, sr.NextSteps, sr.Notes); text != "" {
			s.Messages = append(s.Messages, model.Message{
				Role: "assistant",
				Text: text,
				Time: unixGuess(sr.CreatedAtEpoch),
			})
		}
	}
}

func joinNonEmptyLines(fields ...string) string {
	var parts []string
	for _, field := range fields {
		if field = strings.TrimSpace(field); field != "" {
			parts = append(parts, field)
		}
	}
	return strings.Join(parts, "\n")
}

func finalizeClaudeMemSession(s *model.Session) {
	sort.SliceStable(s.Messages, func(i, j int) bool {
		return s.Messages[i].Time.Before(s.Messages[j].Time)
	})
	if s.Title == "" {
		for _, m := range s.Messages {
			if m.Role == "user" && m.Text != "" {
				firstLine, _, _ := strings.Cut(m.Text, "\n")
				s.Title = strings.TrimSpace(firstLine)
				break
			}
		}
	}
	if s.Started.IsZero() {
		s.Started = s.Messages[0].Time
	}
	if last := s.Messages[len(s.Messages)-1].Time; s.Updated.IsZero() || last.After(s.Updated) {
		s.Updated = last
	}
	if s.Updated.Before(s.Started) {
		s.Updated = s.Started
	}
}
