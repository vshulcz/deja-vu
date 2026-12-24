package sources

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// OpenClaw's SQLite flip (openclaw/openclaw#98236, shipped in 2026.8.x) made
// agents/<agent>/agent/openclaw-agent.sqlite the runtime store: session rows
// and transcript events live there, and the JSONL files under sessions/ are
// migration inputs or archives. transcript_events.event_json carries the same
// lines the JSONL held, so the pi-shaped line reader is shared; what changes is
// where the lines come from and that reset/rollover boundaries keep the earlier
// session in the store rather than renaming a file.

// OpenClawAgentDBs lists the per-agent SQLite stores under the agents root.
func OpenClawAgentDBs() []string {
	root := OpenClawRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dbs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		db := filepath.Join(root, e.Name(), "agent", "openclaw-agent.sqlite")
		if fi, err := os.Stat(db); err == nil && !fi.IsDir() {
			dbs = append(dbs, db)
		}
	}
	return dbs
}

// OpenClawNewestSession is the OpenClaw session written to last, after since,
// across the transcript files and the per-agent stores, and when. Read off
// the stores rather than the index, which can be a pass behind the turn being
// written (#5271).
func OpenClawNewestSession(since time.Time) (string, time.Time) {
	var id string
	var at time.Time
	for _, p := range OpenClawSessionFiles() {
		fi, err := os.Stat(p)
		if err != nil || !fi.ModTime().After(since) || !fi.ModTime().After(at) {
			continue
		}
		id, at = strings.TrimSuffix(filepath.Base(p), ".jsonl"), fi.ModTime()
	}
	for _, db := range OpenClawAgentDBs() {
		out, err := sqliteOutput(db, fmt.Sprintf("select cast(session_id as text) || char(9) || max(created_at) from transcript_events"+
			" where created_at > %d group by session_id order by max(created_at) desc limit 1", since.UnixMilli()))
		if err != nil {
			continue
		}
		sid, ms, ok := strings.Cut(strings.TrimSpace(string(out)), "\t")
		n, perr := strconv.ParseInt(ms, 10, 64)
		if !ok || perr != nil || sid == "" {
			continue
		}
		if t := time.UnixMilli(n); t.After(at) {
			id, at = sid, t
		}
	}
	return id, at
}

// OpenClawStoreFiles is every OpenClaw store deja reads: the legacy transcript
// files and the per-agent SQLite databases.
func OpenClawStoreFiles() []string {
	return append(OpenClawSessionFiles(), OpenClawAgentDBs()...)
}

// openclawDBAgent is the agent id a store belongs to: agents/<agent>/agent/db.
func openclawDBAgent(db string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(db)))
}

// openclawDBSessionKey resolves the current window, not merely any historical
// window with the same key: a reset keeps the old transcript in the database,
// but `openclaw chat --session <key>` opens only the current one.
func openclawDBSessionKey(db, id string) (string, error) {
	known, err := sqliteOutput(db, `select name from sqlite_master where type='table' `+
		`and name in ('session_nodes','session_windows','sessions','session_routes')`)
	if err != nil {
		return "", fmt.Errorf("openclaw: read session schema: %w", err)
	}
	tables := make(map[string]bool)
	for name := range strings.FieldsSeq(string(known)) {
		tables[name] = true
	}
	quotedID := strings.ReplaceAll(id, "'", "''")
	var query string
	switch {
	case tables["session_windows"] && tables["session_nodes"]:
		query = `select json_object('key', w.session_key) from session_windows w ` +
			`join session_nodes n on n.session_key = w.session_key ` +
			`and n.current_session_id = w.session_id where w.session_id = '` + quotedID + `'`
	case tables["sessions"] && tables["session_routes"]:
		// The first 2026.8 schema called windows `sessions` and kept the
		// current id for each key in session_routes.
		query = `select json_object('key', s.session_key) from sessions s ` +
			`join session_routes r on r.session_key = s.session_key ` +
			`and r.session_id = s.session_id where s.session_id = '` + quotedID + `'`
	default:
		return "", errors.New("openclaw: store has no supported current-session mapping")
	}
	raw, err := sqliteOutput(db, query)
	if err != nil {
		return "", fmt.Errorf("openclaw: read current session key: %w", err)
	}
	type keyRow struct {
		Key string `json:"key"`
	}
	rows, err := sqliteObjects[keyRow](raw)
	if err != nil {
		return "", fmt.Errorf("openclaw: decode current session key: %w", err)
	}
	if len(rows) != 1 {
		return "", nil
	}
	return rows[0].Key, nil
}

// ParseOpenClawDB reads every session held in a per-agent store.
func ParseOpenClawDB(db string) ([]model.Session, error) {
	return parseOpenClawDBWhere(db, "")
}

// ParseOpenClawDBSince reads the sessions that gained an event after t, whole:
// the cursor is session-scoped so what comes back replaces the session in the
// index rather than adding a tail to it.
func ParseOpenClawDBSince(db string, t time.Time) ([]model.Session, error) {
	return parseOpenClawDBWhere(db, fmt.Sprintf(
		" where e.session_id in (select session_id from transcript_events where created_at > %d)",
		t.Add(-time.Second).UnixMilli()))
}

const openclawSetCap = 2000

var openclawDBTables = []sqliteTableSpec{
	{Name: "transcript_events", KeyExpr: "cast(session_id as text)||':'||cast(seq as text)"},
}

// CaptureOpenClawDBCursor snapshots rowid anchors for an OpenClaw SQLite store.
func CaptureOpenClawDBCursor(db string) string {
	return captureSQLiteTableCursor(db, openclawDBTables)
}

// ParseOpenClawDBDelta reads OpenClaw sessions touched after (t, cursor) and returns the next cursor token.
func ParseOpenClawDBDelta(db string, t time.Time, cursor string) ([]model.Session, string, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, "", nil //nolint:nilerr // a missing or empty store holds no sessions
	}
	prev, nextCursor, canDelta := prepareSQLiteDelta(db, cursor, openclawDBTables)
	if !canDelta || t.IsZero() {
		var ss []model.Session
		var err error
		if cursor == "" && !t.IsZero() {
			ss, err = ParseOpenClawDBSince(db, t)
		} else {
			ss, err = ParseOpenClawDB(db)
		}
		if err != nil {
			return nil, "", err
		}
		return ss, nextCursor, nil
	}
	prevMax := prev.Tables["transcript_events"].MaxRowID
	set := fmt.Sprintf(
		"select session_id from transcript_events where rowid > %d union select session_id from transcript_events where created_at > %d",
		prevMax, t.Add(-time.Second).UnixMilli())
	var where string
	if ids, ok := sqliteBoundedIDs(db, set, openclawSetCap); ok {
		if len(ids) == 0 {
			return nil, nextCursor, nil
		}
		where = " where e.session_id in (" + sqlInValues(ids) + ")"
	} else {
		where = " where e.session_id in (" + set + ")"
	}
	ss, err := parseOpenClawDBWhere(db, where)
	if err != nil {
		return nil, "", err
	}
	return ss, nextCursor, nil
}

func parseOpenClawDBWhere(db, where string) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil
	}
	// json_object rather than the shell's -json mode, which is quadratic in
	// what it escapes — see sqliteRows. An event_json is nothing but quotes
	// and backslashes.
	q := `select json_object('session_id',cast(e.session_id as text),'event_json',cast(e.event_json as text)` +
		openclawZstdColumns(db) + `) from transcript_events e` + where + ` order by e.session_id, e.seq`
	cmd, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	// Rows stream through the decoder rather than landing in one buffer: a
	// store of a few gigabytes is normal for a daily-reset agent, and
	// holding every event_json in memory before the first session is built
	// is what the hermes reader was written to avoid.
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}
	rows := 0
	project := "openclaw-" + openclawDBAgent(db)
	var out []model.Session
	var s *model.Session
	var pending []openclawEventRow
	flush := func() error {
		if s == nil {
			return nil
		}
		if err := openclawInflate(db, pending); err != nil {
			return err
		}
		r := newPiReader(s, true)
		r.openclaw = true
		for _, row := range pending {
			var m map[string]any
			if err := json.Unmarshal([]byte(row.Event), &m); err != nil {
				continue
			}
			r.line(m)
		}
		r.finish()
		if len(s.Messages) > 0 {
			out = append(out, *s)
		}
		s, pending = nil, nil
		return nil
	}
	for dec.More() {
		var row openclawEventRow
		if err := sqliteDecodeRow(dec, &row); err != nil {
			return nil, sqliteRowError(cmd, err)
		}
		rows++
		if s == nil || s.ID != row.SessionID {
			if err := flush(); err != nil {
				return nil, err
			}
			s = &model.Session{Harness: "openclaw", ID: row.SessionID, Project: project, Path: db}
		}
		pending = append(pending, row)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return nil, sqliteRowError(cmd, err)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			// No stdout is a query that matched nothing or one sqlite3 refused
			// to run; the second must not read as an empty store, or a whole
			// harness vanishes from recall while doctor calls it healthy.
			return nil, schemaChanged("openclaw", err)
		}
		return nil, err
	}
	if len(out) > 0 {
		if where != "" && len(out) <= openclawSetCap {
			ids := make([]string, len(out))
			for i := range out {
				ids[i] = out[i].ID
			}
			applyOpenClawSpawns(out, openclawDBSpawnsWhere(db, " and w.session_id in ("+sqlInValues(ids)+")"))
		} else {
			applyOpenClawSpawns(out, openclawDBSpawns(db))
		}
	}
	return out, nil
}

// openclawEventRow is one transcript event. Since 2026.9.9 an event of 1 KiB
// or more is stored zstd-compressed when that saves a tenth of it: event_json
// is null, event_zstd holds one frame, and event_utf8_bytes its decoded size
// (src/config/sessions/transcript-payload.ts prepareTranscriptPayload). A
// compaction summary is usually one of those.
type openclawEventRow struct {
	SessionID string `json:"session_id"`
	Event     string `json:"event_json"`
	Zstd      string `json:"zstd"`
	RawBytes  int    `json:"raw"`
}

// openclawZstdColumns selects the compressed payload, on a store that has one.
func openclawZstdColumns(db string) string {
	out, err := sqliteOutput(db, "select count(*) from pragma_table_info('transcript_events') where name in ('event_zstd','event_utf8_bytes')")
	if err != nil || strings.TrimSpace(string(out)) != "2" {
		return ""
	}
	return `,'zstd',case when e.event_json is null then hex(e.event_zstd) end,'raw',e.event_utf8_bytes`
}

const maxOpenClawBatchRawBytes = 128 << 20

// openclawInflate fills in the events a session stored compressed. Their frames
// go through one zstd run and the output is cut at each event's recorded size;
// a run that fails, or whose sizes do not add up or exceed the batch cap, falls
// back to one frame at a time, so a corrupt frame costs only its own event.
// Without zstd the store is recorded as unreadable and returns errNoZstd so it
// remains retryable once zstd is installed.
func openclawInflate(db string, rows []openclawEventRow) error {
	var at []int
	var frames [][]byte
	total := 0
	canBatch := true
	for i, r := range rows {
		if r.Event != "" || r.Zstd == "" {
			continue
		}
		frame, err := hex.DecodeString(r.Zstd)
		if err != nil || len(frame) == 0 {
			continue
		}
		at = append(at, i)
		frames = append(frames, frame)
		if r.RawBytes < 0 || r.RawBytes > maxOpenClawBatchRawBytes-total {
			canBatch = false
		} else {
			total += r.RawBytes
		}
	}
	if len(frames) == 0 {
		return nil
	}
	if !ZstdAvailable() {
		diagNoZstd(db)
		return fmt.Errorf("openclaw: %s: %w", filepath.Base(db), errNoZstd)
	}
	if canBatch {
		if out, _, err := zstdRun(bytes.Join(frames, nil)); err == nil && len(out) == total {
			for _, i := range at {
				n := rows[i].RawBytes
				rows[i].Event, out = string(out[:n]), out[n:]
			}
			return nil
		}
	}
	for k, i := range at {
		if out, _, err := zstdRun(frames[k]); err == nil {
			rows[i].Event = string(out)
		}
	}
	return nil
}
