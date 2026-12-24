package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// OpencodeDB mirrors upstream's path logic (core/src/database): the data
// directory is $XDG_DATA_HOME/opencode on every OS, since xdg-basedir has no
// platform check, else ~/.local/share/opencode; OPENCODE_DB names the file,
// absolute or relative to that directory. A shell that exports XDG_DATA_HOME
// while opencode is started without it leaves the store in the default
// directory, so that one is read when the XDG one does not exist.
func OpencodeDB() string {
	if p := os.Getenv("DEJA_OPENCODE_DB"); p != "" {
		return p
	}
	def := filepath.Join(Home(), ".local", "share", "opencode")
	data := def
	if xdg := ospaths.XDGDataHome(); xdg != "" {
		data = filepath.Join(xdg, "opencode")
	}
	if p := os.Getenv("OPENCODE_DB"); p != "" && p != ":memory:" {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(data, p)
	}
	db := filepath.Join(data, "opencode.db")
	if data != def && !fileExists(db) && fileExists(filepath.Join(def, "opencode.db")) {
		return filepath.Join(def, "opencode.db")
	}
	return db
}

// LoadOpencode reads every session in the OpenCode store.
func LoadOpencode() []model.Session {
	// A store that would not open — locked past the timeout by the agent
	// using it, or unreadable — is reported like a transcript that would not
	// parse, so the pass says so and does not record the store as read.
	ss, err := ParseOpencodeDBWhere(OpencodeDB(), "", 0)
	ss = dbRead(OpencodeDB(), ss, err)
	// And the diff store beside it, which is the only record of what most of
	// those sessions changed (#3791). A full pass goes through Load rather
	// than through the file kinds, so registering the kind alone left this
	// store unread on every rebuild — which is how this was found.
	return withOpencodeDiffs(ss)
}

// withOpencodeDiffs folds each session's diff records into the session the
// database gave, by id.
//
// Not as sessions of their own: handing back a second session with the same id
// goes down the collision path, which exists for two different conversations
// that happen to share an id. It filed the pair under one project, dropped the
// other's, and printed "1 session shares an id with another transcript" — a
// line that would read one thousand on this machine. The diff is not another
// conversation, it is the same one's account of what it changed.
//
// A diff whose session the database no longer holds is left out: opencode
// prunes the database and leaves the diff, and with no conversation beside it
// there is nothing to list or blame it on.
func withOpencodeDiffs(ss []model.Session) []model.Session {
	files := OpencodeDiffFiles()
	if len(files) == 0 {
		return ss
	}
	at := map[string]int{}
	for i, s := range ss {
		at[s.ID] = i
	}
	for _, p := range files {
		parsed, err := ParseOpencodeDiff(p)
		if err != nil {
			// One file's problem: a diff opencode is in the middle of writing
			// must not cost the store its other sessions.
			diagFileError(p, err)
			continue
		}
		for _, d := range parsed {
			i, ok := at[d.ID]
			if !ok {
				// A diff whose session the database no longer holds. It is not
				// a session of its own: there is no conversation in it, no
				// project and no title, so every screen that lists sessions
				// would carry a blank row, and blame would answer a question
				// about a line with a session nobody can read. The file stays
				// on disk for whenever that id comes back.
				continue
			}
			ss[i].Messages = append(ss[i].Messages, d.Messages...)
			// The session keeps its own times; a diff is written at the end
			// and would otherwise move the session's last-updated past what
			// the conversation says.
		}
	}
	return ss
}

// LoadOpencodeRecent reads the newest OpenCode history, capped at n*20 rows.
func LoadOpencodeRecent(n int) []model.Session {
	ss, _ := ParseOpencodeDBWhere(OpencodeDB(), "", n*20)
	return ss
}

// LoadOpencodePrefix reads the OpenCode sessions whose id starts with p.
func LoadOpencodePrefix(p string) []model.Session {
	where := fmt.Sprintf(" and s.id like '%s%%' escape '\\'", sqlEscape(sqlLikeEscape(p)))
	ss, _ := ParseOpencodeDBWhere(OpencodeDB(), where, 0)
	return ss
}

// LoadOpencodeSession reads the one session with this exact id, through the
// session index: a new session's lineage is asked for before any build has
// seen it, on the way to the agent's first request (#4951).
func LoadOpencodeSession(id string) []model.Session {
	only := "= '" + sqlEscape(id) + "'"
	where := " and s.id " + only
	ss, _ := parseOpencodeLayouts("opencode", OpencodeDB(), where, where, 0, only)
	return ss
}

// opencodeSetCap is how many session ids a read names one by one. A pass with
// more changed sessions than this reads through the subquery, which costs a
// scan of the store and is what a first build does anyway.
var opencodeSetCap = 2000

// parseOpencodeSet reads the sessions the query set names, with the ids looked
// up first and named inside each 2.x branch, so only their messages are
// decoded. A lookup that fails or names too many reads as before. where1, when
// set, is the 1.x clause of a store that keeps 1.x sessions in their own table;
// empty, the 1.x reader takes the same sessions.
func parseOpencodeSet(harness, db, where1, set string) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil //nolint:nilerr // a missing or empty store holds no sessions
	}
	ids, ok := opencodeIDs(db, set)
	if !ok {
		where := " and s.id in (" + set + ")"
		if where1 == "" {
			where1 = where
		}
		return parseOpencodeLayouts(harness, db, where1, where, 0, "")
	}
	if len(ids) == 0 && (where1 == "" || where1 == " and 1=0") {
		return nil, nil
	}
	if len(ids) == 0 {
		return parseOpencodeLayouts(harness, db, where1, " and 1=0", 0, "")
	}
	only := "in (" + sqlInValues(ids) + ")"
	where := " and s.id " + only
	if where1 == "" {
		where1 = where
	}
	return parseOpencodeLayoutsWithIDs(harness, db, where1, where, 0, only, ids)
}

// opencodeIDs runs set, a query of session ids, and returns them; false when
// the read fails or there are more than opencodeSetCap.
func opencodeIDs(db, set string) ([]string, bool) {
	return sqliteBoundedIDs(db, set, opencodeSetCap)
}

// opencodeCursorSpecs returns the table cursor specs present in an OpenCode store.
func opencodeCursorSpecs(db string) []sqliteTableSpec {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil
	}
	return opencodeSchemaOf(db).tables
}

// CaptureOpencodeDBCursor snapshots rowid anchors for an OpenCode-schema SQLite store.
func CaptureOpencodeDBCursor(db string) string {
	return captureSQLiteTableCursor(db, opencodeCursorSpecs(db))
}

// OpencodeStoreLacks reports whether the store a CLI session of this harness
// lives in holds no session row with this id — deleted with `opencode session
// delete`, or pruned. False whenever that cannot be told: no store, or a read
// that fails. The row is asked for directly, in each session table the store
// has, rather than through the projection, which skips sessions it has
// nothing to read from and takes seconds on a long one.
func OpencodeStoreLacks(harness, id string) bool {
	db := OpencodeDB()
	switch harness {
	case "kilocode":
		db = KiloDB()
	case "mimo":
		db = MimoDB()
	}
	return sqliteStoreLacks(db, id, func(db string) (map[string]bool, bool) {
		query := func(q string) (string, bool) {
			cmd, stop := sqliteReadCmd(db, q)
			defer stop()
			b, err := cmd.Output()
			return strings.TrimSpace(string(b)), err == nil
		}
		names, ok := query(`select name from sqlite_master where type='table' and name in ('session','session_v2')`)
		if !ok || names == "" {
			return nil, false
		}
		ids := map[string]bool{}
		for table := range strings.FieldsSeq(names) {
			out, ok := query("select id from " + table)
			if !ok {
				return nil, false
			}
			for ln := range strings.SplitSeq(out, "\n") {
				if ln = strings.TrimSpace(ln); ln != "" {
					ids[ln] = true
				}
			}
		}
		return ids, true
	})
}

// ParseOpencodeDB reads every session in the OpenCode store at db.
func ParseOpencodeDB(db string) ([]model.Session, error) {
	return ParseOpencodeDBWhere(db, "", 0)
}

// ParseOpencodeDBSince reads the sessions in the OpenCode store at db that changed after t.
func ParseOpencodeDBSince(db string, t time.Time) ([]model.Session, error) {
	if t.IsZero() {
		return ParseOpencodeDBWhere(db, "", 0)
	}
	return parseOpencodeSchemaDBSince("opencode", db, t)
}

// ParseOpencodeDBDelta reads OpenCode sessions touched after (t, cursor) and returns the next cursor token.
func ParseOpencodeDBDelta(db string, t time.Time, cursor string) ([]model.Session, string, error) {
	return parseOpencodeSchemaDBDelta("opencode", db, t, cursor)
}

// parseOpencodeSchemaDBDelta resumes an OpenCode-schema store from (t, cursor)
// via rowid seeks plus timestamp overlap, falling back to full or since reads
// when anchors cannot be validated.
func parseOpencodeSchemaDBDelta(harness, db string, t time.Time, cursor string) ([]model.Session, string, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, "", nil //nolint:nilerr // a missing or empty store holds no sessions
	}
	specs := opencodeCursorSpecs(db)
	if len(specs) == 0 {
		if t.IsZero() {
			ss, err := parseOpencodeSchemaDB(harness, db, "", 0)
			return ss, "", err
		}
		ss, err := parseOpencodeSchemaDBSince(harness, db, t)
		return ss, "", err
	}
	prev, nextCursor, canDelta := prepareSQLiteDelta(db, cursor, specs)
	if !canDelta || t.IsZero() {
		var ss []model.Session
		var err error
		if cursor == "" && !t.IsZero() {
			ss, err = parseOpencodeSchemaDBSince(harness, db, t)
		} else {
			ss, err = parseOpencodeSchemaDB(harness, db, "", 0)
		}
		if err != nil {
			return nil, "", err
		}
		return ss, nextCursor, nil
	}
	t = t.Add(-opencodeSinceSlack)
	schema := opencodeSchemaOf(db)
	var ss []model.Session
	var err error
	switch {
	case schema.mixed:
		touched := opencodeV1DeltaTouched(schema, prev, t) + " union " + opencodeV2DeltaTouched(schema, prev, t)
		set := opencodeDeltaTouchedSet("session", prev.Tables["session"].MaxRowID, t, touched, time.Time{})
		ss, err = parseOpencodeSet(harness, db, "", set)
	case schema.v2:
		where1 := ""
		if schema.legacy {
			set1 := opencodeDeltaTouchedSet("session", prev.Tables["session"].MaxRowID, t, opencodeV1DeltaTouched(schema, prev, t), time.Time{})
			if ids1, ok := sqliteBoundedIDs(db, set1, opencodeSetCap); ok {
				if len(ids1) > 0 {
					where1 = " and s.id in (" + sqlInValues(ids1) + ")"
				} else {
					where1 = " and 1=0"
				}
			} else {
				where1 = " and s.id in (" + set1 + ")"
			}
		}
		var viewedSince time.Time
		if harness == "opencode" && schema.hasTimeViewed && schema.sessionTable == "session_v2" {
			viewedSince = t
		}
		set2 := opencodeDeltaTouchedSet(schema.sessionTable, prev.Tables[schema.sessionTable].MaxRowID, t, opencodeV2DeltaTouched(schema, prev, t), viewedSince)
		ss, err = parseOpencodeSet(harness, db, where1, set2)
	default:
		set1 := opencodeDeltaTouchedSet("session", prev.Tables["session"].MaxRowID, t, opencodeV1DeltaTouched(schema, prev, t), time.Time{})
		ss, err = parseOpencodeSet(harness, db, "", set1)
	}
	if err != nil {
		return nil, "", err
	}
	return ss, nextCursor, nil
}

func opencodeDeltaTouchedSet(table string, prevMax int64, t time.Time, touched string, viewedSince time.Time) string {
	return fmt.Sprintf("select id from %s where rowid > %d union %s",
		table, prevMax, opencodeTouchedSet(table, t, touched, viewedSince))
}

const (
	// opencodeV2ReadBatch bounds each batched 2.x projection query so IN lists
	// stay short and SQLite streams bounded working sets on multi-GB stores.
	opencodeV2ReadBatch = 128
	// opencodeDeltaCandidateWindow narrows in-place timestamp scans in delta
	// mode (where rowid > prevMax already catches all newly inserted rows).
	opencodeDeltaCandidateWindow = 24 * time.Hour
	// opencodeDeltaTailRows re-checks recent tail rows in place even if the
	// parent session row's time_updated was not bumped yet.
	opencodeDeltaTailRows = 512
)

func opencodeTailFloor(maxRowID int64) int64 {
	if maxRowID <= opencodeDeltaTailRows {
		return 0
	}
	return maxRowID - opencodeDeltaTailRows
}

func opencodeDeltaCandidateSessions(table string, t time.Time) string {
	win := t.Add(-opencodeDeltaCandidateWindow)
	rfc := sqlEscape(win.UTC().Format(time.RFC3339Nano))
	return fmt.Sprintf("select id from %s where %s or time_updated > '%s'",
		table, newerThanEpoch("time_updated", win), rfc)
}

func opencodeV1DeltaTouched(schema opencodeSchema, prev dbCursorState, t time.Time) string {
	cand := opencodeDeltaCandidateSessions("session", t)
	msgMax := prev.Tables["message"].MaxRowID
	partMax := prev.Tables["part"].MaxRowID
	msgTail := opencodeTailFloor(msgMax)
	partTail := opencodeTailFloor(partMax)
	if schema.rowsStamped {
		msgNewer := newerThanEpoch("time_created", t) + " or " + newerThanEpoch("time_updated", t)
		partNewer := newerThanEpoch("time_updated", t)
		return fmt.Sprintf(
			"select session_id from message where rowid > %d "+
				"union select session_id from message where rowid > %d and (%s) "+
				"union select session_id from message where session_id in (%s) and (%s) "+
				"union select session_id from part where rowid > %d "+
				"union select session_id from part where rowid > %d and (%s) "+
				"union select session_id from part where session_id in (%s) and (%s)",
			msgMax,
			msgTail, msgNewer,
			cand, msgNewer,
			partMax,
			partTail, partNewer,
			cand, partNewer)
	}
	rfc := sqlEscape(t.UTC().Format(time.RFC3339Nano))
	unstampedNewer := fmt.Sprintf("%s or m2.time_created > '%s' or %s or json_extract(p2.data,'$.time.start') > '%s'",
		newerThanEpoch("m2.time_created", t), rfc,
		newerThanEpoch("json_extract(p2.data,'$.time.start')", t), rfc)
	return fmt.Sprintf(
		"select session_id from message where rowid > %d "+
			"union select m.session_id from part p join message m on m.id=p.message_id where p.rowid > %d "+
			"union select m2.session_id from message m2 join part p2 on p2.message_id=m2.id where m2.rowid > %d and (%s) "+
			"union select m2.session_id from message m2 join part p2 on p2.message_id=m2.id where m2.session_id in (%s) and (%s)",
		msgMax, partMax, msgTail, unstampedNewer, cand, unstampedNewer)
}

func opencodeSessionPartDelta(schema opencodeSchema, prev dbCursorState, cand, rfc string, t time.Time) string {
	if !schema.sessionPartPopulated {
		return ""
	}
	spMax := prev.Tables["session_part"].MaxRowID
	spTail := opencodeTailFloor(spMax)
	spNewer := newerThanEpoch("sp.time_created", t)
	if schema.sessionPartStamped {
		spNewer += " or " + newerThanEpoch("sp.time_updated", t)
	}
	if rfc != "" {
		spAt := "coalesce(json_extract(sp.data,'$.time.start'),json_extract(sp.data,'$.time.created'))"
		spNewer += fmt.Sprintf(" or sp.time_created > '%s' or %s or %s > '%s'", rfc, newerThanEpoch(spAt, t), spAt, rfc)
	}
	if schema.sessionPartSessionID {
		return fmt.Sprintf(
			" union select session_id from session_part where rowid > %d "+
				"union select sp.session_id from session_part sp where sp.rowid > %d and (%s) "+
				"union select sp.session_id from session_part sp where sp.session_id in (%s) and (%s)",
			spMax, spTail, spNewer, cand, spNewer)
	}
	return fmt.Sprintf(
		" union select sm.session_id from session_part sp join session_message sm on sm.id=sp.message_id where sp.rowid > %d "+
			"union select sm.session_id from session_part sp join session_message sm on sm.id=sp.message_id where sp.rowid > %d and (%s) "+
			"union select sm.session_id from session_part sp join session_message sm on sm.id=sp.message_id where sm.session_id in (%s) and (%s)",
		spMax, spTail, spNewer, cand, spNewer)
}

func opencodeV2DeltaTouched(schema opencodeSchema, prev dbCursorState, t time.Time) string {
	smMax := prev.Tables["session_message"].MaxRowID
	smTail := opencodeTailFloor(smMax)
	cand := opencodeDeltaCandidateSessions(schema.sessionTable, t)
	if schema.turnsStamped {
		smNewer := newerThanEpoch("time_created", t) + " or " + newerThanEpoch("time_updated", t)
		base := fmt.Sprintf(
			"select session_id from session_message where rowid > %d "+
				"union select session_id from session_message where rowid > %d and (%s) "+
				"union select session_id from session_message where session_id in (%s) and (%s)",
			smMax, smTail, smNewer, cand, smNewer)
		return base + opencodeSessionPartDelta(schema, prev, cand, "", t)
	}
	rfc := sqlEscape(t.UTC().Format(time.RFC3339Nano))
	partAt := "coalesce(json_extract(data,j.fullkey||'.time.start'),json_extract(data,j.fullkey||'.time.created'))"
	unstampedNewer := fmt.Sprintf(
		"%s or time_created > '%s' or %s or json_extract(data,'$.time.created') > '%s' "+
			"or (json_type(data,'$.content')='array' and exists (select 1 from json_each(data,'$.content') j where %s or %s > '%s'))",
		newerThanEpoch("time_created", t), rfc,
		newerThanEpoch("json_extract(data,'$.time.created')", t), rfc,
		newerThanEpoch(partAt, t), partAt, rfc)
	base := fmt.Sprintf(
		"select session_id from session_message where rowid > %d "+
			"union select session_id from session_message where rowid > %d and (%s) "+
			"union select session_id from session_message where session_id in (%s) and (%s)",
		smMax, smTail, unstampedNewer, cand, unstampedNewer)
	return base + opencodeSessionPartDelta(schema, prev, cand, rfc, t)
}

// parseOpencodeSchemaDBSince is the since read for every store in this schema.
// Each layout is bounded by its own columns, and a store holding both reads
// both.
func parseOpencodeSchemaDBSince(harness, db string, t time.Time) ([]model.Session, error) {
	// A row can be stamped a moment before the pass that missed it, and the
	// comparison is a strict >. A session read twice replaces itself, so going
	// back costs a re-read and nothing else (#4207).
	t = t.Add(-opencodeSinceSlack)
	if opencodeSchemaOf(db).mixed {
		// A session can have turns in both layouts, and a session read again
		// replaces what the index holds, so one touched on either side is read
		// from both.
		return parseOpencodeSet(harness, db, "", opencodeTouchedSet("session", t, opencodeV1Touched(db, t)+" union "+opencodeV2Touched(db, t), time.Time{}))
	}
	if opencodeSchemaOf(db).v2 {
		// The changed sessions are named before the projection runs: an
		// outer s.id in (...) was not pushed into the 2.x branches, and every
		// pass decoded the whole store (#4951).
		where1 := ""
		if opencodeSchemaOf(db).legacy {
			if ids1, ok := opencodeIDs(db, opencodeTouchedSet("session", t, opencodeV1Touched(db, t), time.Time{})); ok {
				if len(ids1) > 0 {
					where1 = " and s.id in (" + sqlInValues(ids1) + ")"
				} else {
					where1 = " and 1=0"
				}
			} else {
				where1 = opencodeSinceWhere(db, t)
			}
		}
		return parseOpencodeSet(harness, db, where1, opencodeV2SinceSet(harness, db, t))
	}
	return parseOpencodeSet(harness, db, "", opencodeTouchedSet("session", t, opencodeV1Touched(db, t), time.Time{}))
}

// opencodeSinceSlack is how far before the watermark a since read starts.
const opencodeSinceSlack = 5 * time.Second

// opencodeCandidateWindow bounds turn-table scans on multi-GB stores to
// sessions whose own row moved within 30 days of the watermark (plus the 64
// most recently updated sessions unconditionally, so small stores and fixtures
// are covered regardless of synthetic timestamps).
const opencodeCandidateWindow = 30 * 24 * time.Hour

func opencodeCandidateSessions(table string, t time.Time) string {
	win := t.Add(-opencodeCandidateWindow)
	rfc := sqlEscape(win.UTC().Format(time.RFC3339Nano))
	return fmt.Sprintf("select id from (select id from %s order by time_updated desc limit 64) "+
		"union select id from %s where %s or time_updated > '%s'",
		table, table, newerThanEpoch("time_updated", win), rfc)
}

// opencodeSinceWhere picks the sessions touched after the watermark and reads
// each of them whole. Shared with the other stores in this schema — Kilo's CLI
// database is one (#3643).
//
// Whole, because opencode creates a reply's message and text part, time.start
// set, before the text streams in: a pass that read the part empty stamped a
// watermark past both, and bounding rows by when they were created never asked
// for the text again (#4207). time_updated is what moves when the text lands,
// and a session read again replaces what the index holds for it
// (rereadsWholeSessions), so the turns it already had are not added twice.
func opencodeSinceWhere(db string, t time.Time) string {
	return opencodeSessionTouched("session", t, opencodeV1Touched(db, t))
}

// opencodeV1Touched names the sessions with a message or part stamped after t.
func opencodeV1Touched(db string, t time.Time) string {
	// Bound by candidate session_id first so SQLite uses message_session_time_created_id_idx
	// and part_session_idx instead of full-scanning multi-GB message/part tables.
	cand := opencodeCandidateSessions("session", t)
	touched := fmt.Sprintf("select session_id from message where session_id in (%s) and (%s or %s) union "+
		"select session_id from part where session_id in (%s) and (%s)",
		cand, newerThanEpoch("time_created", t), newerThanEpoch("time_updated", t),
		cand, newerThanEpoch("time_updated", t))
	if !opencodeSchemaOf(db).rowsStamped {
		// A store from before the columns: the stamps a row is created with.
		rfc := sqlEscape(t.UTC().Format(time.RFC3339Nano))
		touched = fmt.Sprintf("select m2.session_id from message m2 join part p2 on p2.message_id=m2.id "+
			"where %s or m2.time_created > '%s' or %s or json_extract(p2.data,'$.time.start') > '%s'",
			newerThanEpoch("m2.time_created", t), rfc,
			newerThanEpoch("json_extract(p2.data,'$.time.start')", t), rfc)
	}
	return touched
}

// opencodeSessionTouched bounds a read to the sessions in table whose own stamp
// moved past t, and those touched names. One list for s.id to be looked up in:
// an OR beside it made SQLite scan every part instead.
func opencodeSessionTouched(table string, t time.Time, touched string) string {
	return " and s.id in (" + opencodeTouchedSet(table, t, touched, time.Time{}) + ")"
}

// opencodeTouchedSet is the query of those session ids on its own.
func opencodeTouchedSet(table string, t time.Time, touched string, viewedSince time.Time) string {
	cond := fmt.Sprintf("%s or time_updated > '%s'", newerThanEpoch("time_updated", t), sqlEscape(t.UTC().Format(time.RFC3339Nano)))
	if !viewedSince.IsZero() {
		cond += fmt.Sprintf(" or ((typeof(time_viewed) in ('integer','real') and %s) or (typeof(time_viewed) = 'text' and time_viewed > '%s'))",
			newerThanEpoch("time_viewed", viewedSince), sqlEscape(viewedSince.UTC().Format(time.RFC3339Nano)))
	}
	return fmt.Sprintf("select id from %s where %s union %s", table, cond, touched)
}

// ParseOpencodeDBWhere reads the sessions in the OpenCode store at db that match the SQL clause where, capped at limit rows when limit > 0.
func ParseOpencodeDBWhere(db, where string, limit int) ([]model.Session, error) {
	return parseOpencodeSchemaDB("opencode", db, where, limit)
}

// parseOpencodeSchemaDB reads a store in OpenCode's message schema. Kilo's CLI
// writes that schema too — tokscale reads it through the same path under
// `OpenCodeSchemaConfig::kilo` — so the harness a session belongs to is the
// only difference (#3643).
func parseOpencodeSchemaDB(harness, db, where string, limit int) ([]model.Session, error) {
	return parseOpencodeLayouts(harness, db, where, where, limit, "")
}

// parseOpencodeLayouts reads a store with the clause each layout needs: where1
// for the 1.x projection, where2 for the 2.x one. A store upgraded from 1.x
// holds both, and each of its sessions is read from one of them (#4151).
//
// only2, when set, limits the 2.x branches to those sessions before their JSON
// is expanded; see opencodeV2Parts.
func parseOpencodeLayouts(harness, db, where1, where2 string, limit int, only2 string) ([]model.Session, error) {
	return parseOpencodeLayoutsWithIDs(harness, db, where1, where2, limit, only2, nil)
}

func readOpencodeV2Batched(harness, db string, schema opencodeSchema, where2 string, limit int, only2 string, ids2 []string, by map[string]*model.Session) (int, error) {
	streamIDs := func(ids []string) (int, error) {
		total := 0
		for len(ids) > 0 {
			n := min(len(ids), opencodeV2ReadBatch)
			chunk := ids[:n]
			ids = ids[n:]
			batchOnly := "in (" + sqlInValues(chunk) + ")"
			rem := 0
			if limit > 0 {
				rem = limit - total
				if rem <= 0 {
					break
				}
			}
			got, err := readOpencodeRows(harness, db, opencodeV2Query(schema.sessionTable, " and s.id "+batchOnly, rem, batchOnly, schema), by)
			if err != nil {
				return total, err
			}
			total += got
			if limit > 0 && total >= limit {
				break
			}
		}
		return total, nil
	}
	if len(ids2) > 0 {
		return streamIDs(ids2)
	}
	if only2 != "" {
		return readOpencodeRows(harness, db, opencodeV2Query(schema.sessionTable, where2, limit, only2, schema), by)
	}
	if strings.Contains(where2, "p.") || strings.Contains(where2, "m.") {
		return readOpencodeRows(harness, db, opencodeV2Query(schema.sessionTable, where2, limit, "", schema), by)
	}
	// Resolve matching session ids up front when only2 is empty so multi-id IN,
	// LIKE, and full-store reads push session_id into every CTE branch instead
	// of scanning the whole session_message table per branch.
	q := "select s.id from " + schema.sessionTable + " s where exists (select 1 from session_message sm where sm.session_id=s.id and sm.type in " + opencodeTurnTypes + ")" + where2 + " order by s.id"
	b, err := sqliteOutput(db, q)
	if err != nil {
		return readOpencodeRows(harness, db, opencodeV2Query(schema.sessionTable, where2, limit, "", schema), by)
	}
	var resolved []string
	for ln := range strings.SplitSeq(string(b), "\n") {
		if id := strings.TrimSpace(ln); id != "" {
			resolved = append(resolved, id)
		}
	}
	if len(resolved) == 0 {
		return 0, nil
	}
	return streamIDs(resolved)
}

func parseOpencodeLayoutsWithIDs(harness, db, where1, where2 string, limit int, only2 string, ids2 []string) ([]model.Session, error) {
	// The sqlite3 CLI CREATES a missing database file on open — never let it.
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil //nolint:nilerr // a missing or empty store holds no sessions
	}
	schema := opencodeSchemaOf(db)
	by := map[string]*model.Session{}
	rows := 0
	if (!schema.v2 || schema.legacy || schema.mixed) && where1 != " and 1=0" {
		w := where1
		if schema.legacy {
			w = opencodeNotMoved + w
		}
		n, err := readOpencodeRows(harness, db, opencodeV1Query(harness, w, limit), by)
		if err != nil {
			return nil, err
		}
		rows += n
	}
	var v1Turns map[string]int
	if schema.mixed {
		v1Turns = make(map[string]int, len(by))
		for id, s := range by {
			v1Turns[id] = len(s.Messages)
		}
	}
	if schema.v2 && where2 != " and 1=0" {
		n, err := readOpencodeV2Batched(harness, db, schema, where2, limit, only2, ids2, by)
		if err != nil {
			return nil, err
		}
		rows += n
	}
	// A session with turns in both layouts got the old ones first; put them
	// back in the order they were said.
	for id, n := range v1Turns {
		if s := by[id]; n > 0 && len(s.Messages) > n {
			sortTurnsByTime(s.Messages)
		}
	}
	if rows == 0 {
		return nil, nil
	}
	out := make([]model.Session, 0, len(by))
	for _, s := range by {
		resolveHomeOrEmptyProject(s)
		out = append(out, *s)
	}
	metaWhere := ""
	if (where1 != "" || where2 != "" || only2 != "" || limit > 0) && len(out) <= opencodeSetCap {
		ids := make([]string, len(out))
		for i := range out {
			ids[i] = out[i].ID
		}
		metaWhere = " and id in (" + sqlInValues(ids) + ")"
	}
	// A subagent run is its own session with parent_id naming the spawner —
	// 922 of 1472 on one store; read without it, every child listed as a
	// person's own session (#3301). Read beside the rows, best effort: a store
	// from before the column keeps its sessions standalone.
	if parents := opencodeParentsWhere(db, metaWhere); len(parents) > 0 {
		applyOpencodeSubagents(db, out, by, parents)
	}
	// A session without a directory column (for example an orphan subagent or
	// top-level session with directory='') still needs a non-empty SourcePath so
	// replacing incremental passes do not drop its records; attribution treats
	// the database path itself as belonging to this store.
	for i := range out {
		if out[i].Path == "" {
			out[i].Path = db
		}
	}
	// opencode names every session, and for the 922 subagent runs of one real
	// store that name is the only short thing about them — the first user line
	// there is the whole brief (#3315). Read beside the rows, not in the main
	// projection: a store from before the column would fail the whole query
	// and take the harness with it.
	if titles := opencodeTitlesWhere(db, metaWhere); len(titles) > 0 {
		for i := range out {
			if t := titles[out[i].ID]; t != "" {
				out[i].Title = t
			}
		}
	}
	if models := opencodeSessionModelsWhere(db, metaWhere); len(models) > 0 {
		for i := range out {
			if m, ok := models[out[i].ID]; ok && out[i].Model == nil {
				out[i].SetModel(m.Provider, m.ID)
			}
		}
	}
	return out, nil
}

// opencodeV1Query is the 1.x projection: sessions in `session`, turns in
// `message`, their content in `part`.
func opencodeV1Query(harness, where string, limit int) string {
	lim := ""
	if limit > 0 {
		lim = fmt.Sprintf(" limit %d", limit)
	}
	// Narrow projection: shipping full m.data/p.data JSON blobs through the
	// sqlite3 pipe on multi-GB stores takes minutes; extracting just the
	// needed scalars keeps the dump to tens of MB and seconds.
	// The row is assembled by SQLite's own json_object rather than by the
	// sqlite3 shell's -json mode, which is quadratic in what it escapes and
	// turned tool output into a hang — see sqliteRows.
	q := `select json_object(` +
		`'id',cast(s.id as text),'directory',cast(s.directory as text),` +
		`'time_created',s.time_created,'time_updated',s.time_updated,` +
		`'mid',cast(m.id as text),` +
		`'role',json_extract(m.data,'$.role'),` +
		`'agent',coalesce(json_extract(m.data,'$.agent'),json_extract(m.data,'$.mode')),` +
		`'provider',coalesce(json_extract(m.data,'$.providerID'),json_extract(m.data,'$.model.providerID'),json_extract(m.data,'$.model.provider')),` +
		`'model',coalesce(json_extract(m.data,'$.modelID'),json_extract(m.data,'$.model.modelID'),json_extract(m.data,'$.model.id'),case when json_type(m.data,'$.model')='text' then json_extract(m.data,'$.model') end),` +
		`'tok_in',json_extract(m.data,'$.tokens.input'),` +
		`'tok_out',json_extract(m.data,'$.tokens.output'),` +
		`'tok_reason',json_extract(m.data,'$.tokens.reasoning'),` +
		`'tok_cache',coalesce(json_extract(m.data,'$.tokens.cache.read'),json_extract(m.data,'$.tokens.cache_read')),` +
		`'tool',json_extract(p.data,'$.tool'),` +
		`'text',substr(json_extract(p.data,'$.text'),1,262144),` +
		// The text opencode wrote itself under the user role — "Continue if
		// you have next steps…", "The following tool was executed by the
		// user" — carries this flag; 338 of them indexed as the person's words
		// on one store (#3299).
		`'synthetic',json_extract(p.data,'$.synthetic'),` +
		// A part opencode does not feed to the model at all. A compression
		// plugin's status line carries it — `▣ DCP | -100.3K removed, +9K
		// summary — Compression #1` — and those are filed under the user role,
		// so 376 of them on one store were indexed as the person's words. The
		// flag is exact there: every ignored part on that store is one of these
		// banners, and none of the 4,420 real user parts carries it (#3515).
		`'ignored',json_extract(p.data,'$.ignored'),` +
		// opencode's own digest of the turns it compacted away, marked on the
		// message rather than the part. Indexed under RoleSummary: searchable,
		// and not the agent talking (#3384).
		//
		// The type, not the value. Current opencode writes an object of file
		// diffs under the same key — 5,018 of them on a 3.4 GB store, 107 MB
		// summed over the rows this projection ships, and one value of 15.3 MB
		// on another store. None of it can make a truthiness test pass, so all
		// of it was read, piped and parsed to decide nothing (#3556). `true`
		// and a non-zero integer still read as set; a text "1" or "true"
		// survives the truncation, and longer text was never truthy.
		`'summary',case json_type(m.data,'$.summary') ` +
		`when 'true' then 1 ` +
		`when 'integer' then json_extract(m.data,'$.summary') ` +
		`when 'text' then substr(json_extract(m.data,'$.summary'),1,8) end,` +
		`'path',` + opencodeV1Path(harness) + `,` +
		`'cmd',` + opencodeV1Command(harness) + `,` +
		`'patch',case when json_extract(p.data,'$.tool')='apply_patch' then json_extract(p.data,'$.state.input.patchText') end,` +
		opencodeV1EditFields(harness) + opencodeV1CompactSummary(harness) +
		// The output of a bash call and its exit status. Only bash: `read`
		// output is 119 MB of file contents on this store against 49 MB of
		// command output, and #547 measured file bodies as the weakest slice
		// deja could index. What a command printed is where the errors live.
		`'out',case when json_extract(p.data,'$.tool') in ('bash','Bash') ` +
		`then substr(json_extract(p.data,'$.state.output'),1,262144) end,` +
		`'exit',json_extract(p.data,'$.state.metadata.exit'),` +
		`'pt',json_extract(p.data,'$.time.start'),` +
		`'mt',json_extract(m.data,'$.time.created'),` +
		// The row's own column, which is what the since clause filters on. A
		// store that fills it and leaves the blob's time out handed back
		// messages dated to the year zero (#2086).
		`'mc',m.time_created) ` +
		`from session s join message m on m.session_id=s.id join part p on p.message_id=m.id ` +
		// The type test is written twice on purpose. json_extract on its own
		// parses every blob in the table — parts average ~12 KB and are mostly
		// tool output — while the substring test reads only the head of the
		// row, which for a large blob means SQLite never follows the overflow
		// pages. `"type"` sits within the first 80 bytes of every part opencode
		// writes. The exact test still decides: the cheap one only avoids
		// parsing rows that cannot match. Measured on a 2.8 GB store: 6.9s to
		// 5.6s, byte-identical output.
		`where ((instr(substr(p.data,1,120),'"type":"text"')>0 ` +
		`and json_extract(p.data,'$.type')='text')` +
		` or (instr(substr(p.data,1,120),'"type":"tool"')>0 ` +
		`and json_extract(p.data,'$.type')='tool'))` +
		where + ` order by s.id,m.time_created,p.id` + lim
	return q
}

// opencodeV1CompactSummary marks ZCode's compaction summary: a user message
// whose semantics.kind is compact_summary, with the raw summary under
// summary.body and a synthetic text part (zcode-app-cli 3.14.4
// persistCompactSummary). opencode's own summary flag is a different thing
// there, so the kind decides.
func opencodeV1CompactSummary(harness string) string {
	if harness != "zcode" {
		return ""
	}
	return `'zsum',case when json_extract(m.data,'$.semantics.kind')='compact_summary' ` +
		`then coalesce(json_extract(m.data,'$.summary.body'),1) end,`
}

// opencodeV1EditFields read the two sides of an edit. opencode's own edit
// takes {filePath, oldString, newString} and its write {filePath, content};
// the 1.x reader took neither, so a session whose changes went through them
// had nothing for restore or blame (#4495). ZCode's tool parts sit in the same
// schema under Claude Code's names and arguments, Edit {file_path, old_string,
// new_string} and Write {file_path, content} (#4428).
func opencodeV1EditFields(harness string) string {
	path := `when json_extract(p.data,'$.tool') in ('edit','write') then json_extract(p.data,'$.state.input.filePath') `
	old := `case when json_extract(p.data,'$.tool') in ('edit','write') then json_extract(p.data,'$.state.input.oldString') end`
	nw := `case when json_extract(p.data,'$.tool') in ('edit','write') then json_extract(p.data,'$.state.input.newString') end,` +
		`case when json_extract(p.data,'$.tool')='write' then json_extract(p.data,'$.state.input.content') end`
	if harness == "zcode" {
		path += `when json_extract(p.data,'$.tool') in ('Edit','Write') then json_extract(p.data,'$.state.input.file_path') `
		old = `coalesce(` + old + `,case when json_extract(p.data,'$.tool') in ('Edit','Write') then json_extract(p.data,'$.state.input.old_string') end)`
		nw += `,case when json_extract(p.data,'$.tool') in ('Edit','Write') then json_extract(p.data,'$.state.input.new_string') end,` +
			`case when json_extract(p.data,'$.tool')='Write' then json_extract(p.data,'$.state.input.content') end`
	}
	if harness == "kilocode" {
		// Kilo CLI's notebook_edit {path, action, kind, source}: insert and
		// replace write source into a cell; delete and create write none of
		// it (#4534).
		path += `when json_extract(p.data,'$.tool')='notebook_edit' then json_extract(p.data,'$.state.input.path') `
		nw += `,case when json_extract(p.data,'$.tool')='notebook_edit' and json_extract(p.data,'$.state.input.action') in ('insert','replace') ` +
			`then json_extract(p.data,'$.state.input.source') end`
	}
	return `'editpath',case ` + path + `end,` +
		`'old',` + old + `,` +
		`'new',coalesce(` + nw + `),` +
		// An edit the tool refused — ZCode's "File has not been read yet",
		// opencode's error state — changed nothing, and is not recorded as if
		// it had.
		`'refused',case when json_extract(p.data,'$.state.status')='error' then 1 end,`
}

// opencodeV1Command is the command a part ran. Kilo CLI's background_process
// takes one only to start or monitor a process; its other actions name a
// process by id (#4534).
func opencodeV1Command(harness string) string {
	switch harness {
	case "kilocode":
		return `case when json_extract(p.data,'$.tool')='bash' ` +
			`or (json_extract(p.data,'$.tool')='background_process' and coalesce(json_extract(p.data,'$.state.input.action'),'') in ('start','monitor')) ` +
			`then json_extract(p.data,'$.state.input.command') end`
	case "zcode":
		return `case when json_extract(p.data,'$.tool') in ('bash','Bash') then json_extract(p.data,'$.state.input.command') end`
	default:
		return `case when json_extract(p.data,'$.tool')='bash' then json_extract(p.data,'$.state.input.command') end`
	}
}

// opencodeV1Path is the file a read opened: `filePath` in opencode's read,
// `file_path` in ZCode's Read, and the notebook Kilo CLI's notebook_read and
// notebook_edit name under `path` (#4534).
func opencodeV1Path(harness string) string {
	if harness == "kilocode" {
		return `case when json_extract(p.data,'$.tool')='read' then json_extract(p.data,'$.state.input.filePath') ` +
			`when json_extract(p.data,'$.tool') in ('notebook_read','notebook_edit') then json_extract(p.data,'$.state.input.path') end`
	}
	if harness != "zcode" {
		return `case when json_extract(p.data,'$.tool')='read' then json_extract(p.data,'$.state.input.filePath') end`
	}
	return `coalesce(json_extract(p.data,'$.state.input.filePath'),case when json_extract(p.data,'$.tool')='Read' ` +
		`then json_extract(p.data,'$.state.input.file_path') end)`
}

// readOpencodeRows runs one projection and folds its rows into by, keyed by
// session id. It returns how many rows came back.
func readOpencodeRows(harness, db, q string, by map[string]*model.Session) (int, error) {
	cmd, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return 0, err
	}
	rows := 0
	seenMsg := map[string]bool{}
	for dec.More() {
		var r map[string]any
		if err := sqliteDecodeRow(dec, &r); err != nil {
			return rows, sqliteRowError(cmd, err)
		}
		rows++
		id, _ := r["id"].(string)
		if id == "" {
			continue
		}
		s := by[id]
		if s == nil {
			dir, _ := r["directory"].(string)
			kind := ""
			if harness == "opencode" && opencodeSynthetic(r["unviewed"]) {
				kind = model.KindHeadless
			}
			s = &model.Session{Harness: harness, ID: id, Project: projectName(dir), Path: dir, Kind: kind, Started: parseTimeAny(r["time_created"]), Updated: parseTimeAny(r["time_updated"])}
			by[id] = s
		}
		role := str(r["role"])
		txt := str(r["text"])
		if opencodeSynthetic(r["summary"]) {
			// The summary is the only record of the half that was compacted
			// away, so it is kept — under its own role, where an ordinary
			// question does not reach it and `--role summary` does.
			role = RoleSummary
		}
		if z, ok := r["zsum"]; ok && z != nil {
			// ZCode's compaction summary: its text part is synthetic, the
			// summary wrapped in the lines that tell the model to go on, and
			// the summary itself is the message's summary.body.
			role = RoleSummary
			if body := strings.TrimSpace(str(z)); body != "" && body != "1" {
				txt = body
			}
		} else if opencodeSynthetic(r["synthetic"]) || opencodeSynthetic(r["ignored"]) {
			continue
		}
		if mid := str(r["mid"]); mid != "" && !seenMsg[id+"\x00"+mid] {
			seenMsg[id+"\x00"+mid] = true
			if agent := str(r["agent"]); agent != "" && agent != "compaction" && !opencodeSynthetic(r["summary"]) {
				s.Agent = agent
			}
			s.SetModel(str(r["provider"]), str(r["model"]))
			s.AddTokens(int64Of(r["tok_in"]), int64Of(r["tok_out"]), int64Of(r["tok_reason"]), int64Of(r["tok_cache"]))
		}
		tool := str(r["tool"])
		if tool != "" {
			s.AddToolCall(tool, opencodeSynthetic(r["refused"]))
		}
		// A read call carries no text, only the file it opened. Recorded under
		// the files role so it can answer "which files" without competing in
		// ordinary search.
		if path := str(r["path"]); path != "" && IndexToolPaths() {
			t := partTime(r)
			s.Touch(t)
			s.Messages = append(s.Messages, model.Message{Role: RoleFiles, Text: kiloNotebookPath(harness, path, s.Path), Time: t})
			// A notebook edit names its file and writes a cell, so it goes on
			// to the edit below.
			if str(r["old"]) == "" && str(r["new"]) == "" {
				continue
			}
		}
		if opencodeToolRow(harness, s, r) {
			continue
		}
		if tool != "" || txt == "" {
			continue
		}
		txt = capParsedMessage(txt)
		// Whatever carries the stamp: the part's, then the message blob's, then
		// the message row's column — and failing all three the conversation's
		// own start, which is the fallback cursor takes for a bubble without a
		// stamp. The year zero is not a time anyone asked deja to record, and
		// it reaches `show --json` as it is.
		t := parseTimeAny(r["pt"])
		if t.IsZero() {
			t = parseTimeAny(r["mt"])
		}
		if t.IsZero() {
			t = parseTimeAny(r["mc"])
		}
		if t.IsZero() {
			t = s.Started
		}
		s.Touch(t)
		s.Messages = append(s.Messages, model.Message{Role: role, Text: txt, Time: t})
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return rows, sqliteRowError(cmd, err)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			// No stdout means two very different things: a query that matched
			// nothing, or one sqlite3 refused to run because the harness
			// changed its schema. Reporting the second as "no sessions" makes
			// a whole harness disappear from recall while doctor still calls
			// the store healthy.
			return 0, schemaChanged("opencode", err)
		}
		return rows, err
	}
	return rows, nil
}

// opencodeToolRow records a row that is a command, an edit or a patch, and
// reports whether the row was one.
func opencodeToolRow(harness string, s *model.Session, r map[string]any) bool {
	if cmd := str(r["cmd"]); cmd != "" {
		t := partTime(r)
		out := capParsedMessage(str(r["out"]))
		if r["exit"] == nil && harness == "zcode" {
			// ZCode records no exit field and writes a failed run's code
			// Claude's way, "Exit code N" as the output's first line, and
			// only for a non-zero N (#4536).
			head, rest, _ := strings.Cut(out, "\n")
			if code, ok := statusCode(head, "Exit code ", ""); ok && code != 0 {
				r["exit"] = float64(code)
				out = rest
			}
		}
		code, hasExit := anyExitCode(r["exit"])
		if hasExit && code > 0 && !opencodeSynthetic(r["refused"]) {
			s.ToolErrors++
		}
		if IndexCommands() && worthIndexing(cmd) {
			line := "$ " + cmd
			if hasExit && code >= 0 {
				line += fmt.Sprintf("  → exit %d", code)
			}
			s.Touch(t)
			s.Messages = append(s.Messages, model.Message{Role: RoleCommand, Text: line, Time: t})
		}
		// The output is a separate record under the same role Claude's tool
		// results use, so `--role tool-output` means the same thing on both.
		if out != "" && IndexToolOutput() {
			s.Touch(t)
			s.Messages = append(s.Messages, model.Message{Role: RoleToolOutput, Text: out, Time: t})
		}
		return true
	}
	// An `edit` call hands back the text it replaced and the text it wrote,
	// so both sides are recorded the way every other harness's edit is.
	if old, nw := str(r["old"]), str(r["new"]); old != "" || nw != "" {
		if opencodeSynthetic(r["refused"]) {
			return true
		}
		path := kiloNotebookPath(harness, str(r["editpath"]), s.Path)
		t := partTime(r)
		if path != "" && old != "" && IndexEdits() {
			span := capEditSpan(old)
			s.Touch(t)
			s.Messages = append(s.Messages, model.Message{Role: RoleEdit, Text: path + "\n" + span, Time: t})
		}
		if path != "" && nw != "" && IndexWrites() {
			if rec := WroteRecord(path, nw); rec != "" {
				s.Touch(t)
				s.Messages = append(s.Messages, model.Message{Role: RoleWrote, Text: rec, Time: t})
			}
		}
		return true
	}
	if patch := str(r["patch"]); patch != "" {
		t := partTime(r)
		// The tool resolves a relative header against the session's
		// directory; kept bare, "notes.txt" matched no file blame asked
		// about.
		resolve := func(rec string) string {
			p, rest, _ := strings.Cut(rec, "\n")
			return resolveToolPath(p, s.Path) + "\n" + rest
		}
		if IndexEdits() {
			for _, span := range patchSpans(patch) {
				s.Touch(t)
				s.Messages = append(s.Messages, model.Message{Role: RoleEdit, Text: resolve(span), Time: t})
			}
		}
		// apply_patch is opencode's main editing tool, and the payload it
		// already ships carries both sides of the change — so the written
		// side costs nothing more to read.
		if IndexWrites() {
			for _, rec := range addedLinesOfPatch(patch) {
				s.Touch(t)
				s.Messages = append(s.Messages, model.Message{Role: RoleWrote, Text: resolve(rec), Time: t})
			}
		}
		return true
	}
	return false
}

// kiloNotebookPath puts a Kilo CLI path relative to the session directory
// onto it: the notebook tools take one relative to the request directory, where
// opencode's own tools take absolute paths (#4534).
func kiloNotebookPath(harness, path, dir string) string {
	if harness != "kilocode" {
		return path
	}
	return resolveToolPath(path, dir)
}

// applyOpencodeSubagents tags subagent sessions and inherits parent directory
// and project metadata, fetching missing parent directories when absent from out.
func applyOpencodeSubagents(db string, out []model.Session, by map[string]*model.Session, parents map[string]string) {
	var needParents []string
	seenNeed := map[string]bool{}
	for i := range out {
		p := parents[out[i].ID]
		if p == "" {
			continue
		}
		out[i].Kind = "subagent"
		out[i].Parent = p
		if !isHomeOrEmptyProject(out[i].Project) && out[i].Path != "" {
			continue
		}
		if ps := by[p]; ps != nil {
			if out[i].Path == "" && ps.Path != "" {
				out[i].Path = ps.Path
			}
			if isHomeOrEmptyProject(out[i].Project) && !isHomeOrEmptyProject(ps.Project) {
				out[i].Project = ps.Project
			}
			continue
		}
		if !seenNeed[p] {
			seenNeed[p] = true
			needParents = append(needParents, p)
		}
	}
	if len(needParents) == 0 {
		return
	}
	pdirs := opencodeParentDirs(db, needParents)
	if len(pdirs) == 0 {
		return
	}
	for i := range out {
		dir := pdirs[out[i].Parent]
		if out[i].Parent == "" || dir == "" {
			continue
		}
		if out[i].Path == "" {
			out[i].Path = dir
		}
		if isHomeOrEmptyProject(out[i].Project) {
			if proj := projectName(dir); !isHomeOrEmptyProject(proj) {
				out[i].Project = proj
			}
		}
	}
}

func opencodeParentsWhere(db, where string) map[string]string {
	var m map[string]string
	for _, table := range opencodeSessionTables(db) {
		cmd, stopRead := sqliteReadCmd(db, `select json_object('id',id,'parent_id',parent_id) from `+
			table+` where parent_id is not null and parent_id <> ''`+where)
		b, err := cmd.Output()
		stopRead()
		if err != nil || len(b) == 0 {
			continue
		}
		rows, err := sqliteObjects[struct {
			ID     string `json:"id"`
			Parent string `json:"parent_id"`
		}](b)
		if err != nil {
			continue
		}
		if m == nil {
			m = make(map[string]string, len(rows))
		}
		for _, r := range rows {
			if r.ID != "" && r.Parent != "" && r.ID != r.Parent {
				m[r.ID] = r.Parent
			}
		}
	}
	return m
}

func opencodeParentDirs(db string, ids []string) map[string]string {
	if len(ids) == 0 {
		return nil
	}
	var out map[string]string
	inClause := " where id in (" + sqlInValues(ids) + ") and directory is not null and directory <> ''"
	for _, table := range opencodeSessionTables(db) {
		cmd, stopRead := sqliteReadCmd(db, `select json_object('id',cast(id as text),'directory',cast(directory as text)) from `+table+inClause)
		b, err := cmd.Output()
		stopRead()
		if err != nil || len(b) == 0 {
			continue
		}
		rows, err := sqliteObjects[struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
		}](b)
		if err != nil {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(rows))
		}
		for _, r := range rows {
			if r.ID != "" && r.Directory != "" {
				out[r.ID] = r.Directory
			}
		}
	}
	return out
}

// OpencodeCounts reports how many sessions and text parts the OpenCode store holds.
func OpencodeCounts() (sessions, messages int, err error) {
	if fi, e := os.Stat(OpencodeDB()); e != nil || fi.Size() == 0 {
		return 0, 0, nil
	}
	q := "select (select count(*) from session),(select count(*) from part where json_extract(data,'$.type')='text')"
	switch sc := opencodeSchemaOf(OpencodeDB()); {
	case sc.legacy:
		// Both layouts, each session once: the ids the v1 migration copied
		// are in both session tables, and their turns count where the parser
		// reads them from.
		q = "select (select count(*) from (select id from session union select id from " + sc.sessionTable + "))," +
			"(select count(*) from part p join message m on m.id=p.message_id join session s on s.id=m.session_id " +
			"where json_extract(p.data,'$.type')='text'" + opencodeNotMoved + ")" +
			"+(select count(*) from session_message where type in ('user','assistant'))"
	case sc.mixed:
		q = "select (select count(*) from session),(select count(*) from part where json_extract(data,'$.type')='text')" +
			"+(select count(*) from session_message where type in ('user','assistant'))"
	case sc.v2:
		// A 2.x turn holds its parts in its own blob, so the second figure is
		// the turns that carry words rather than the text parts under them.
		q = "select (select count(*) from " + sc.sessionTable +
			"),(select count(*) from session_message where type in ('user','assistant'))"
	}
	cmd, stopRead := sqliteReadCmd(OpencodeDB(), q)
	defer stopRead()
	b, err := cmd.Output()
	if err != nil {
		return 0, 0, err
	}
	f := strings.Split(strings.TrimSpace(string(b)), "|")
	if len(f) == 2 {
		_, _ = fmt.Sscanf(f[0], "%d", &sessions)
		_, _ = fmt.Sscanf(f[1], "%d", &messages)
	}
	return
}

// OpencodeHasSessions reports whether the OpenCode store contains at least one
// session row without scanning the part or session_message tables.
func OpencodeHasSessions() (bool, error) {
	db := OpencodeDB()
	fi, err := os.Stat(db)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Size() == 0 {
		return false, nil
	}
	tables := opencodeSessionTables(db)
	if len(tables) == 0 {
		return false, nil
	}
	parts := make([]string, 0, len(tables))
	for _, tbl := range tables {
		parts = append(parts, `select 1 from "`+strings.ReplaceAll(tbl, `"`, `""`)+`"`)
	}
	q := "select exists(" + strings.Join(parts, " union all ") + ")"
	b, err := sqliteOutput(db, q)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == "1", nil
}

// sqlEscape doubles single quotes for embedding in a SQL literal. It does not
// add the surrounding quotes — the caller does, because half the call sites
// build a LIKE pattern around the value. It was called sqlQuote, and that name
// cost two bugs in one day: both times the quotes were left off and sqlite
// rejected the query, which the parsers then reported as an empty store.
func sqlEscape(s string) string { return strings.ReplaceAll(s, "'", "''") }

// sqlLikeEscape neutralises the LIKE wildcards % and _ (and the escape
// character itself) so a search term is matched literally. The pattern must be
// built with `escape '\'`; without this an id like `a_b` matched `axb` and a
// query with a `%` degenerated into a full-table scan. The caller still runs
// the result through sqlEscape for the surrounding quotes.
func sqlLikeEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	s = strings.ReplaceAll(s, "_", `\_`)
	return s
}

func str(v any) string { s, _ := v.(string); return s }

// ParseOpencodeNewest reads only the most recent session. deja doctor asks
// one question of a store — does it parse into sessions — and answering it by
// reading a multi-gigabyte database took 6.5 seconds of an 8 second report.
func ParseOpencodeNewest(db string) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil
	}
	// The newest session that has turns. opencode writes the session row
	// before the first message, so a session opened and left empty is often
	// the newest, and reading it alone told doctor the store parsed to zero
	// (#4151). Both lookups ride opencode's own session_id indexes.
	sc := opencodeSchemaOf(db)
	v1 := "select id,time_created from session s where exists (select 1 from message m where m.session_id=s.id)"
	v2 := "select id,time_created from " + sc.sessionTable + " s where exists (select 1 from session_message x " +
		"where x.session_id=s.id and x.type in " + opencodeTurnTypes + ")"
	from := v1
	switch {
	case sc.legacy, sc.mixed:
		// Either layout: a store mid-migration can have its latest work in
		// the old tables or the new.
		from = v1 + " union all " + v2
	case sc.v2:
		from = v2
	}
	q := "select id from (" + from + ") order by time_created desc limit 1"
	probe, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	var whyNot bytes.Buffer
	probe.Stderr = &whyNot
	out, err := probe.Output()
	if err != nil {
		// This is the first thing doctor runs against the store, so it is the
		// one whose complaint a person is shown. "exit status 1" named nothing
		// (#1642).
		return nil, withStderr(err, &whyNot)
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return nil, nil
	}
	return ParseOpencodeDBWhere(db, " and s.id='"+sqlEscape(id)+"'", 0)
}

// opencodeSynthetic reads either of opencode's two "this is not the
// conversation" flags off a sqlite3 -json row — `synthetic` for text opencode
// wrote under the user role, `ignored` for a part it never sends — across the
// shapes that come back: 1, a json.Number, or a bool.
func opencodeSynthetic(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case json.Number:
		return x.String() != "0" && x.String() != ""
	case string:
		return x == "1" || x == "true"
	}
	return false
}

// opencodeTitles maps a session id to the name opencode gave it, for the names
// worth having. A store without the column stamps nothing.
func opencodeTitles(db string) map[string]string {
	return opencodeTitlesWhere(db, "")
}

func opencodeTitlesWhere(db, where string) map[string]string {
	var out map[string]string
	for _, table := range opencodeSessionTables(db) {
		cmd, stopRead := sqliteReadCmd(db, `select json_object('id',id,'title',title) from `+
			table+` where title is not null and title <> ''`+where)
		b, err := cmd.Output()
		stopRead()
		if err != nil || len(b) == 0 {
			continue
		}
		rows, err := sqliteObjects[struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}](b)
		if err != nil {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(rows))
		}
		for _, r := range rows {
			t := strings.TrimSpace(r.Title)
			if r.ID == "" || opencodeThinTitle(t) {
				continue
			}
			out[r.ID] = t
		}
	}
	return out
}

// opencodeThinTitle reports whether opencode's own name for a session says
// less than its first line would: its "New session - <timestamp>" placeholder
// (31 of 1472 on a real store), or a name of two words or fewer and short —
// "done" ×12, "ok", "Greeting" ×11 there, where the first line is the better
// name. Same shape as Continue's placeholders (#3274).
func opencodeThinTitle(t string) bool {
	if strings.HasPrefix(t, "New session - ") || t == "New session" {
		return true
	}
	return len(strings.Fields(t)) <= 2 && len([]rune(t)) <= 12
}

// sortTurnsByTime orders turns by when they were said. A turn with no stamp
// sorts with the turn read before it (the first stamped one, at the start), so
// it stays beside its neighbours instead of sinking to the top.
func sortTurnsByTime(ms []model.Message) {
	keys := make([]time.Time, len(ms))
	var last time.Time
	for i, m := range ms {
		if !m.Time.IsZero() {
			last = m.Time
		}
		keys[i] = last
	}
	for i := 0; i < len(keys) && keys[i].IsZero(); i++ {
		for _, m := range ms[i:] {
			if !m.Time.IsZero() {
				keys[i] = m.Time
				break
			}
		}
	}
	idx := make([]int, len(ms))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return keys[idx[a]].Before(keys[idx[b]]) })
	out := make([]model.Message, len(ms))
	for i, j := range idx {
		out[i] = ms[j]
	}
	copy(ms, out)
}

// partTime prefers the part's own timestamp and falls back to the message's.
func partTime(r map[string]any) time.Time {
	t := parseTimeAny(r["pt"])
	if t.IsZero() {
		t = parseTimeAny(r["mt"])
	}
	return t
}

// patchSpans turns an apply_patch payload into the same "path\nreplaced bytes"
// records a Claude Edit produces, so `deja restore` does not have to care which
// harness did the work. Only removed lines count: the added ones are on disk.
// The hunks of a renamed file go under the name after "*** Move to:", the
// file they were written to.
func patchSpans(patch string) []string {
	var out []string
	path := ""
	var removed []string
	flush := func() {
		if path != "" && len(removed) > 0 {
			span := capEditSpan(strings.Join(removed, "\n"))
			out = append(out, path+"\n"+span)
		}
		removed = nil
	}
	for line := range strings.SplitSeq(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "*** Update File:"),
			strings.HasPrefix(line, "*** Delete File:"),
			strings.HasPrefix(line, "*** Add File:"),
			strings.HasPrefix(line, "*** Move to:"):
			flush()
			path = strings.TrimSpace(line[strings.Index(line, ":")+1:])
		case strings.HasPrefix(line, "@@"), line == "*** End Patch":
			flush()
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			removed = append(removed, line[1:])
		}
	}
	flush()
	return out
}

// IndexToolOutput reports whether what a command printed is indexed. On by
// default: it is where errors live, and every feature that reasons about what
// went wrong needs it. Off is for people who want a smaller index — measured at
// 49 MB of bash output on a 1150-session store.
func IndexToolOutput() bool { return os.Getenv("DEJA_INDEX_TOOL_OUTPUT") != "0" }

func opencodeSessionModelsWhere(db, where string) map[string]model.Model {
	var out map[string]model.Model
	for _, table := range opencodeSessionTables(db) {
		cmd, stopRead := sqliteReadCmd(db, `select json_object('id',id,'model',model) from `+
			table+` where model is not null and model <> ''`+where)
		b, err := cmd.Output()
		stopRead()
		if err != nil || len(b) == 0 {
			continue
		}
		rows, err := sqliteObjects[struct {
			ID    string          `json:"id"`
			Model json.RawMessage `json:"model"`
		}](b)
		if err != nil {
			continue
		}
		if out == nil {
			out = make(map[string]model.Model, len(rows))
		}
		for _, r := range rows {
			if r.ID == "" {
				continue
			}
			var s string
			if json.Unmarshal(r.Model, &s) == nil && s != "" {
				var obj struct {
					Provider   string `json:"provider"`
					ProviderID string `json:"providerID"`
					ID         string `json:"id"`
					ModelID    string `json:"modelID"`
				}
				if strings.HasPrefix(strings.TrimSpace(s), "{") && json.Unmarshal([]byte(s), &obj) == nil {
					p, m := firstNonEmpty(obj.Provider, obj.ProviderID), firstNonEmpty(obj.ID, obj.ModelID)
					if m != "" {
						out[r.ID] = model.Model{Provider: p, ID: m}
					}
				} else {
					out[r.ID] = model.Model{ID: s}
				}
			}
		}
	}
	return out
}

// ExitStderrLine is the first line sqlite3 wrote to stderr before it exited,
// or "" when the error carries none: "database is locked" says more than
// "exit status 5".
func ExitStderrLine(err error) string {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(ee.Stderr), "\n", 2)[0])
	return line
}
