package sources

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// opencode 2.0 moved the tables deja reads. Sessions live in `session_v2`, and
// a session's turns move out of `message` and `part` into one `session_message`
// table, whose `type` column carries what the role used to be and whose `data`
// blob carries an assistant turn's parts. The migration that brings this in
// (20260804233008_loose_psylocke) renames `session` to `session_v2` only on a
// store from the 2.0 prerelease lineage; on a 1.x store it creates `session_v2`
// beside `session` (below), and drops and rebuilds `session_message` with a
// foreign key to `session_v2`; on the prerelease path the rename carries the
// existing key along. So a turn in `session_message` always has a `session_v2`
// row.
//
// Both layouts are read, because of how a store that has moved fails: every
// query finds the old tables gone and the harness errors with `no such table:
// session` (#3924), or — on a build mid-migration, where the old tables are
// still there and empty — it reports a store with no sessions at all, which
// nothing would complain about. Both halves are covered by asking where the
// turns actually are rather than which tables exist.
//
// Measured against opencode 2.0.12 (`@opencode/cli`) run in a throwaway home:
// the store has `session_v2`, `session_message`, `session_inbox` and
// `session_pending`, and no `session`, `message` or `part`.
//
// A store upgraded from 1.x keeps both (#4151). The 2.0 migration creates
// `session_v2` beside the old `session` and never drops `session`, `message` or
// `part`; the v1 migration (packages/core/src/database/v1-migration.bun.ts)
// copies each old session into `session_v2` under the same id and writes its
// turns into `session_message`, one session per transaction. Until that has
// run for a session, its turns are only in `message` and `part`. So such a
// store is read both ways, and a session with turns in `session_message` is
// read from there only: that copy is the one opencode keeps writing to.

// opencodeSchema says where a store keeps its sessions and its turns.
type opencodeSchema struct {
	v2                   bool   // the conversation is in session_message
	hasSessionPart       bool   // assistant parts table exists in schema (OpenCode 2.4+)
	sessionPartPopulated bool   // session_part holds at least one row
	sessionPartSessionID bool   // session_part carries session_id
	sessionPartStamped   bool   // session_part carries time_updated
	hasTimeViewed        bool   // session_v2 carries time_viewed (null on headless `opencode run`)
	hasLegacySession     bool   // store still has the 1.x `session` table (frozen or live)
	sessionTable         string // session_v2 on a 2.0 store, session before it
	// legacy is a 2.0 store that still holds 1.x sessions in session,
	// message and part, read beside the 2.0 ones.
	legacy bool
	// mixed is a store with no session_v2 whose turns are in both layouts
	// under one session table: Kilo's CLI writes a prompt sent through its
	// /api/session route to session_message and one from the TUI or `kilo run`
	// to message and part, and a session continued from the other side has
	// turns in both. Nothing copies one into the other, so both are read
	// whole (#4694).
	mixed bool
	// rowsStamped says message and part carry time_updated and part names its
	// session, turnsStamped that session_message carries time_updated: the
	// since clause asks those where they are there (#4207).
	rowsStamped, turnsStamped bool
	// tables lists the present OpenCode tables and their row keys for cursor capture.
	tables []sqliteTableSpec
}

// opencodeSchemaCache keeps one answer per store file, because the schema is
// asked for again by every read beside the main projection — the newest id, the
// parents, the titles, the counts — and each answer costs a sqlite3 process.
// Keyed on the file's and WAL's size and modification time, so a store that
// changes under a long-running process is asked again.
var opencodeSchemaCache sync.Map

// opencodeSchemaOf answers that question once per store file.
func opencodeSchemaOf(db string) opencodeSchema {
	key := db
	if fi, err := os.Stat(db); err == nil {
		key = fmt.Sprintf("%s|%d|%d", db, fi.Size(), fi.ModTime().UnixNano())
	}
	if wfi, err := os.Stat(db + "-wal"); err == nil {
		key += fmt.Sprintf("|%d|%d", wfi.Size(), wfi.ModTime().UnixNano())
	}
	if v, ok := opencodeSchemaCache.Load(key); ok {
		schema, _ := v.(opencodeSchema)
		return schema
	}
	got := readOpencodeSchema(db)
	opencodeSchemaCache.Store(key, got)
	return got
}

func readOpencodeSchema(db string) opencodeSchema {
	out := opencodeSchema{sessionTable: "session"}
	// The tables, and which of the turn tables carry time_updated, in one
	// process. pragma_table_info on a missing table is empty, not an error.
	b, err := sqliteOutput(db, `select group_concat(n) from (`+
		`select name n from sqlite_master where type='table' `+
		`and name in ('session','session_v2','session_message','message','part','session_part')`+
		` union all select 'message.time_updated' from pragma_table_info('message') where name='time_updated'`+
		` union all select 'part.'||name from pragma_table_info('part') where name in ('time_updated','session_id','id')`+
		` union all select 'session_message.time_updated' from pragma_table_info('session_message') where name='time_updated'`+
		` union all select 'session_part.'||name from pragma_table_info('session_part') where name in ('time_updated','session_id','id')`+
		` union all select 'session_v2.time_viewed' from pragma_table_info('session_v2') where name='time_viewed'`+
		`)`)
	if err != nil {
		return out
	}
	have := map[string]bool{}
	for name := range strings.SplitSeq(strings.TrimSpace(string(b)), ",") {
		have[name] = true
	}
	out.hasSessionPart = have["session_part"]
	out.sessionPartSessionID = have["session_part.session_id"]
	out.sessionPartStamped = have["session_part.time_updated"]
	out.hasTimeViewed = have["session_v2.time_viewed"]
	out.hasLegacySession = have["session"]
	for _, name := range []string{"session", "session_v2", "session_message", "message", "part", "session_part"} {
		if !have[name] {
			continue
		}
		keyExpr := "cast(id as text)"
		if name == "part" && !have["part.id"] {
			keyExpr = "coalesce(cast(message_id as text),'')"
		}
		if name == "session_part" {
			keyExpr = "coalesce(cast(message_id as text)||':'||cast(ordinal as text),'')"
			if have["session_part.id"] {
				keyExpr = "cast(id as text)"
			}
		}
		out.tables = append(out.tables, sqliteTableSpec{Name: name, KeyExpr: keyExpr})
	}
	out.rowsStamped = have["message.time_updated"] && have["part.time_updated"] && have["part.session_id"]
	out.turnsStamped = have["session_message.time_updated"]
	// A store can keep the old `session` table beside `session_v2` after the
	// 2.0 migration has moved its turns and dropped message and part. The
	// leftover is frozen at migration time: every session written since is a
	// `session_v2` row alone, and with the turn tables gone nothing reads the
	// old copy anyway. So sessions are read from `session_v2` unless the
	// whole 1.x layout — session, message and part — is still there to read
	// beside.
	if have["session_v2"] && (!have["session"] || !have["message"] || !have["part"]) {
		out.sessionTable = "session_v2"
	}
	if !have["session_message"] {
		return out
	}
	// A 1.18.3 store can hold only switch events here while message and part
	// still hold every turn, so check only the row types this reader projects,
	// and check whether session_part actually carries rows so empty tables do
	// not add an extra branch and correlated NOT EXISTS to every query.
	probe := `select exists(select 1 from session_message where type in ` + opencodeTurnTypes + `)`
	if have["session_part"] {
		probe += `, exists(select 1 from session_part)`
	}
	n, err := sqliteOutput(db, probe)
	if err != nil {
		return out
	}
	fields := strings.Split(strings.TrimSpace(string(n)), "|")
	out.v2 = len(fields) > 0 && fields[0] == "1"
	out.sessionPartPopulated = len(fields) > 1 && fields[1] == "1"
	if out.v2 && have["session_v2"] && have["session"] && have["message"] && have["part"] {
		out.sessionTable = "session_v2"
		out.legacy = true
	}
	out.mixed = out.v2 && !have["session_v2"] && have["session"] && have["message"] && have["part"]
	return out
}

// opencodeTurnTypes are the session_message rows the 2.x reader projects. A
// session with any of them is read from there.
const opencodeTurnTypes = `('user','assistant','compaction')`

// opencodeNotMoved keeps the 1.x reader off a session whose turns are already
// in session_message, so a session the v1 migration copied is read once.
const opencodeNotMoved = ` and not exists (select 1 from session_message x ` +
	`where x.session_id=s.id and x.type in ` + opencodeTurnTypes + `)`

// opencodeSessionTables are the tables the reads beside the projection ask:
// one, or on a store that holds both layouts the old one and then the new, so
// a session in both takes its name and parent from the copy opencode updates.
func opencodeSessionTables(db string) []string {
	sc := opencodeSchemaOf(db)
	if sc.legacy {
		return []string{"session", sc.sessionTable}
	}
	return []string{sc.sessionTable}
}

const opencodeV2EmptyToolScalars = `null as path,null as editpath,null as cmd,null as patch,null as old_s,null as new_s,null as refused,null as out_s,null as exit_c`

func opencodeV2MsgScalars() string {
	return `coalesce(json_extract(sm.data,'$.agent'),json_extract(sm.data,'$.mode')) as agent,` +
		`coalesce(json_extract(sm.data,'$.providerID'),json_extract(sm.data,'$.model.providerID'),json_extract(sm.data,'$.model.provider')) as provider,` +
		`coalesce(json_extract(sm.data,'$.modelID'),json_extract(sm.data,'$.model.modelID'),json_extract(sm.data,'$.model.id'),case when json_type(sm.data,'$.model')='text' then json_extract(sm.data,'$.model') end) as model,` +
		`coalesce(json_extract(sm.data,'$.tokens.input'),json_extract(sm.data,'$.usage.inputTokens'),json_extract(sm.data,'$.usage.input_tokens')) as tok_in,` +
		`coalesce(json_extract(sm.data,'$.tokens.output'),json_extract(sm.data,'$.usage.outputTokens'),json_extract(sm.data,'$.usage.output_tokens')) as tok_out,` +
		`coalesce(json_extract(sm.data,'$.tokens.reasoning'),json_extract(sm.data,'$.usage.reasoningTokens'),json_extract(sm.data,'$.usage.reasoning_tokens')) as tok_reason,` +
		`coalesce(json_extract(sm.data,'$.tokens.cache.read'),json_extract(sm.data,'$.tokens.cache_read'),json_extract(sm.data,'$.usage.cachedInputTokens'),json_extract(sm.data,'$.usage.cache_read_input_tokens')) as tok_cache,` +
		`json_extract(sm.data,'$.time.created') as mt`
}

// opencodeV2PartScalars projects narrow scalar fields straight out of doc using
// j.fullkey (for inline sm.data arrays) or '$' (for session_part.data rows),
// avoiding j.value re-serialization and duplicate JsonParse trees on multi-MB
// assistant blobs.
func opencodeV2PartScalars(doc string, fullkey bool, fallbackPC string) string {
	p := func(sub string) string {
		if fullkey {
			return "j.fullkey||'" + sub + "'"
		}
		return "'$" + sub + "'"
	}
	name := "json_extract(" + doc + "," + p(".name") + ")"
	// Only text blocks of bash/shell output are kept, capped at the parser's
	// 256 KiB message limit; edit/write/patch fields stay intact for restore/blame.
	outSub := "select group_concat(json_extract(" + doc + ",c.fullkey||'.text'),char(10)) " +
		"from json_each(" + doc + "," + p(".state.content") + ") c " +
		"where json_extract(" + doc + ",c.fullkey||'.type')='text'"
	return `coalesce(` + name + `,json_extract(` + doc + `,` + p(".tool") + `)) as tool,` +
		`substr(json_extract(` + doc + `,` + p(".text") + `),1,262144) as txt,` +
		`case when ` + name + ` in ('read') then coalesce(json_extract(` + doc + `,` + p(".state.input.filePath") + `),json_extract(` + doc + `,` + p(".state.input.path") + `)) end as path,` +
		`case when ` + name + ` in ('edit','write') then coalesce(json_extract(` + doc + `,` + p(".state.input.filePath") + `),json_extract(` + doc + `,` + p(".state.input.path") + `)) end as editpath,` +
		`case when ` + name + ` in ('bash','shell') then json_extract(` + doc + `,` + p(".state.input.command") + `) end as cmd,` +
		`case when ` + name + ` in ('apply_patch','patch') then json_extract(` + doc + `,` + p(".state.input.patchText") + `) end as patch,` +
		`case when ` + name + ` in ('edit','write') then json_extract(` + doc + `,` + p(".state.input.oldString") + `) end as old_s,` +
		`coalesce(case when ` + name + ` in ('edit','write') then json_extract(` + doc + `,` + p(".state.input.newString") + `) end,` +
		`case when ` + name + `='write' then json_extract(` + doc + `,` + p(".state.input.content") + `) end) as new_s,` +
		`case when json_extract(` + doc + `,` + p(".state.status") + `)='error' then 1 end as refused,` +
		`case when ` + name + ` in ('bash','shell') then substr((` + outSub + `),1,262144) end as out_s,` +
		`coalesce(json_extract(` + doc + `,` + p(".state.structured.exit") + `),json_extract(` + doc + `,` + p(".state.metadata.exit") + `)) as exit_c,` +
		`coalesce(json_extract(` + doc + `,` + p(".time.start") + `),json_extract(` + doc + `,` + p(".time.created") + `),` + fallbackPC + `) as pt`
}

// opencodeV2Parts is the shape the rest of the parser already reads: one row
// per part, with the message's own columns beside it.
//
// A user turn keeps its text at the top of `data` and has no parts at all, so
// it is wrapped as the single text part it would have been on the old schema.
// An assistant turn holds its parts under `$.content` on 2.0-2.3 stores, or as
// rows in `session_part` on 2.4+ stores. The other message types
// — `synthetic`, `system`, `idle`, `shell`, `skill`, `model-switched` and the
// rest — are opencode talking to itself, which is what `$.synthetic` marked on
// the old schema and what the parser dropped there too.
//
// only, when set, is the condition each branch puts on session_id before it
// expands a message's JSON: put on s.id outside the CTE, SQLite did not push it
// into the branches and decoded every message of the store to return one
// session: over 12 s on a 4 GB store against 17 ms for the same rows (#4951).
func opencodeV2Parts(sc opencodeSchema, only string, wantRawData bool) string {
	onlyMsg := ""
	onlyPart := ""
	if only != "" {
		onlyMsg = " and sm.session_id " + only
		if sc.sessionPartSessionID {
			onlyPart = " and sp.session_id " + only
		}
	}
	msgScalars := opencodeV2MsgScalars()
	rawInline, rawSP, rawMsg := "", "", ""
	if wantRawData {
		rawInline = `, json_extract(sm.data,j.fullkey) as data`
		rawSP = `, sp.data as data`
		rawMsg = `, sm.data as data`
	}
	spBranch := ""
	noSP := ""
	if sc.sessionPartPopulated {
		noSP = " and not exists (select 1 from session_part sp where sp.message_id=sm.id)"
		spBranch = `union all ` +
			`select sm.id as mid, sm.session_id as sid, sm.type as role, sm.time_created as mc, sp.ordinal as ord, ` +
			msgScalars + `, ` + opencodeV2PartScalars("sp.data", false, "sp.time_created") + rawSP + ` ` +
			`from session_part sp join session_message sm on sm.id=sp.message_id ` +
			`where sm.type='assistant' and json_extract(sp.data,'$.type') in ('text','tool')` + onlyPart + onlyMsg + ` `
	}
	return `with parts as (` +
		`select sm.id as mid, sm.session_id as sid, sm.type as role, sm.time_created as mc, j.key as ord, ` +
		msgScalars + `, ` + opencodeV2PartScalars("sm.data", true, "null") + rawInline + ` ` +
		`from session_message sm, json_each(sm.data,'$.content') j ` +
		`where sm.type='assistant' and json_type(sm.data,'$.content')='array' ` +
		`and json_extract(sm.data,j.fullkey||'.type') in ('text','tool')` + noSP + onlyMsg + ` ` +
		spBranch +
		`union all ` +
		`select sm.id, sm.session_id, sm.type, sm.time_created, 0, ` +
		msgScalars + `, null, substr(json_extract(sm.data,'$.text'),1,262144), ` +
		opencodeV2EmptyToolScalars + `, ` +
		`coalesce(json_extract(sm.data,'$.time.start'),json_extract(sm.data,'$.time.created'),sm.time_created)` + rawMsg + ` ` +
		`from session_message sm ` +
		`where sm.type='user' and json_extract(sm.data,'$.text') is not null` + onlyMsg + ` ` +
		`union all ` +
		// What opencode compacted away, kept the way the old schema's summary
		// message is: searchable, and not the agent talking.
		`select sm.id, sm.session_id, sm.type, sm.time_created, 0, ` +
		msgScalars + `, null, substr(json_extract(sm.data,'$.summary'),1,262144), ` +
		opencodeV2EmptyToolScalars + `, ` +
		`coalesce(json_extract(sm.data,'$.time.start'),json_extract(sm.data,'$.time.created'),sm.time_created)` + rawMsg + ` ` +
		`from session_message sm ` +
		`where sm.type='compaction' and json_extract(sm.data,'$.summary') is not null` + onlyMsg + `) `
}

// opencodeV2Query returns the 2.x reader, emitting the same row object the 1.x
// projection does so one loop reads both.
func opencodeV2Query(sessionTable, where string, limit int, only string, schema ...any) string {
	lim := ""
	if limit > 0 {
		lim = fmt.Sprintf(" limit %d", limit)
	}
	var sc opencodeSchema
	if len(schema) > 0 {
		switch v := schema[0].(type) {
		case bool:
			sc.hasSessionPart = v
			sc.sessionPartPopulated = v
			sc.sessionPartSessionID = v
		case opencodeSchema:
			sc = v
		}
	}
	join := `from ` + sessionTable + ` s join parts p on p.sid=s.id where 1=1`
	if only != "" {
		// Driving from the filtered parts CTE avoids SQLite building an
		// automatic covering index over parts when joining to session_v2.
		join = `from parts p cross join ` + sessionTable + ` s on s.id=p.sid where 1=1`
	}
	unviewedCol := ""
	if sc.hasTimeViewed && sessionTable == "session_v2" {
		legacyGuard := ""
		if sc.hasLegacySession {
			legacyGuard = " and not exists (select 1 from session ls where ls.id=s.id)"
		}
		unviewedCol = `'unviewed',case when s.time_viewed is null` + legacyGuard + ` then 1 end,`
	}
	return opencodeV2Parts(sc, only, strings.Contains(where, "p.data")) +
		`select json_object(` +
		`'id',cast(s.id as text),'directory',cast(s.directory as text),` +
		`'time_created',s.time_created,'time_updated',s.time_updated,` +
		unviewedCol +
		`'mid',cast(p.mid as text),` +
		`'role',case p.role when 'assistant' then 'assistant' else 'user' end,` +
		`'agent',p.agent,` +
		`'provider',p.provider,` +
		`'model',p.model,` +
		`'tok_in',p.tok_in,` +
		`'tok_out',p.tok_out,` +
		`'tok_reason',p.tok_reason,` +
		`'tok_cache',p.tok_cache,` +
		`'tool',p.tool,` +
		`'summary',case p.role when 'compaction' then 1 end,` +
		`'text',p.txt,` +
		`'path',p.path,` +
		`'editpath',p.editpath,` +
		`'cmd',p.cmd,` +
		`'patch',p.patch,` +
		`'old',p.old_s,` +
		`'new',p.new_s,` +
		`'refused',p.refused,` +
		`'out',p.out_s,` +
		`'exit',p.exit_c,` +
		`'pt',p.pt,` +
		`'mt',p.mt,` +
		`'mc',p.mc) ` +
		join + where + ` order by s.id,p.mc,p.ord` + lim
}

// opencodeV2SinceSet is the query of those session ids on its own.
func opencodeV2SinceSet(harness, db string, t time.Time) string {
	touched := opencodeV2Touched(db, t)
	sc := opencodeSchemaOf(db)
	if !sc.turnsStamped {
		rfc := sqlEscape(t.UTC().Format(time.RFC3339Nano))
		partAt := "coalesce(json_extract(data,j.fullkey||'.time.start'),json_extract(data,j.fullkey||'.time.created'))"
		touched = fmt.Sprintf(
			"select session_id from session_message where %s or time_created > '%s' or %s or json_extract(data,'$.time.created') > '%s' "+
				"or (json_type(data,'$.content')='array' and exists (select 1 from json_each(data,'$.content') j where %s or %s > '%s'))",
			newerThanEpoch("time_created", t), rfc,
			newerThanEpoch("json_extract(data,'$.time.created')", t), rfc,
			newerThanEpoch(partAt, t), partAt, rfc)
		if sc.sessionPartPopulated {
			spAt := "coalesce(json_extract(sp.data,'$.time.start'),json_extract(sp.data,'$.time.created'))"
			spCond := fmt.Sprintf("%s or sp.time_created > '%s' or %s or %s > '%s'",
				newerThanEpoch("sp.time_created", t), rfc, newerThanEpoch(spAt, t), spAt, rfc)
			if sc.sessionPartSessionID {
				touched += " union select sp.session_id from session_part sp where " + spCond
			} else {
				touched += " union select sm.session_id from session_part sp join session_message sm on sm.id=sp.message_id where " + spCond
			}
		}
	}
	var viewedSince time.Time
	if harness == "opencode" && sc.hasTimeViewed && sc.sessionTable == "session_v2" {
		viewedSince = t
	}
	return opencodeTouchedSet(sc.sessionTable, t, touched, viewedSince)
}

// opencodeV2Touched names the sessions with a session_message row stamped
// after t, from the row's own columns, so it stands outside the 2.x query too.
func opencodeV2Touched(db string, t time.Time) string {
	newer := newerThanEpoch("time_created", t)
	sc := opencodeSchemaOf(db)
	if sc.turnsStamped {
		newer += " or " + newerThanEpoch("time_updated", t)
	}
	cand := opencodeCandidateSessions(opencodeSessionTable(db), t)
	out := fmt.Sprintf("select session_id from session_message where session_id in (%s) and (%s)", cand, newer)
	if sc.sessionPartPopulated {
		spNewer := newerThanEpoch("sp.time_created", t)
		if sc.sessionPartStamped {
			spNewer += " or " + newerThanEpoch("sp.time_updated", t)
		}
		if sc.sessionPartSessionID {
			out += fmt.Sprintf(" union select sp.session_id from session_part sp where sp.session_id in (%s) and (%s)", cand, spNewer)
		} else {
			out += fmt.Sprintf(" union select sm.session_id from session_part sp join session_message sm on sm.id=sp.message_id where sm.session_id in (%s) and (%s)", cand, spNewer)
		}
	}
	return out
}

// opencodeSessionTable is the table sessions live in, for the reads beside the
// main projection — the newest id, the parents, the titles, the counts. On a
// store that holds both layouts it is the 2.0 one; opencodeSessionTables names
// both.
func opencodeSessionTable(db string) string { return opencodeSchemaOf(db).sessionTable }

// OpencodeStoreIsV2 reports whether the store at db keeps its turns in the 2.0
// layout. install reads it to pick the plugin shape: 2.0 loads only a default
// export, 1.x only a named one, and the wrong file is refused outright.
func OpencodeStoreIsV2(db string) bool { return opencodeSchemaOf(db).v2 }
