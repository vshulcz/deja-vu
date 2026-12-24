package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/proc"
)

// Hermes can keep its session store in PostgreSQL instead of SQLite
// (sessiondb.provider: postgresql). When it does, ~/.hermes/state.db stops
// receiving writes and the whole harness goes dark — deja only globs state.db
// files. DEJA_HERMES_PG_DSN opts the Postgres store in: the same four columns
// (session_id, role, content, timestamp) with the same meaning live in the
// `messages` table, so the same query runs over a DSN (#1018).

// HermesPGDSN is the opt-in Postgres connection string, empty when unset.
func HermesPGDSN() string { return os.Getenv("DEJA_HERMES_PG_DSN") }

// hermesPGWhere is the row filter shared with the SQLite path: prose turns from
// the two roles, tool-call rows (null content) skipped.
const hermesPGWhere = `role in ('user','assistant') and content is not null and content <> ''`

const (
	maxHermesPGBytes    = 128 << 20
	maxHermesPGErrBytes = 64 << 10
)

var hermesPGTimeout = 60 * time.Second

// HermesPGRunner runs one SQL statement against a DSN and returns stdout. It is
// a package var so a test can stand in for psql without a live cluster; the
// default shells out exactly like the SQLite path shells out to sqlite3.
var HermesPGRunner = func(dsn, sql string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hermesPGTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, "psql", dsn, "-tAXq", "-v", "ON_ERROR_STOP=1", "-c", sql)
	o := limitedBuffer{limit: maxHermesPGBytes}
	e := limitedBuffer{limit: maxHermesPGErrBytes, truncate: true}
	cmd.Stdout = &o
	cmd.Stderr = &e
	err := cmd.Run()
	if o.exceeded {
		return nil, fmt.Errorf("psql: output exceeds %d bytes: %w", maxHermesPGBytes, errOutputLimit)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("psql: timed out after %s: %w", hermesPGTimeout, ctx.Err())
	}
	if err != nil {
		if msg := strings.TrimSpace(e.buf.String()); msg != "" {
			return nil, fmt.Errorf("psql: %s", msg)
		}
		return nil, err
	}
	return o.buf.Bytes(), nil
}

// HermesPGStorePath is the stable token that stands in for the Postgres store
// wherever the index expects a file path. The DSN can carry a password, so it
// is hashed rather than stored: the manifest and every diagnostic see
// `hermes-pg:<12 hex>`, never the credentials.
func HermesPGStorePath(dsn string) string {
	sum := sha256.Sum256([]byte(dsn))
	return "hermes-pg:" + hex.EncodeToString(sum[:6])
}

// IsHermesPGStore reports whether a path is the Postgres store token.
func IsHermesPGStore(p string) bool { return strings.HasPrefix(p, "hermes-pg:") }

// hermesPGColumnsOf is the information_schema.columns filter for the table an
// unqualified name reads: another schema may hold one of the same name.
func hermesPGColumnsOf(table string) string {
	return `table_name = '` + table + `' and table_schema = (select n.nspname from pg_class c ` +
		`join pg_namespace n on n.oid = c.relnamespace where c.oid = to_regclass('` + table + `'))`
}

// hermesPGEpoch is messages.timestamp as epoch seconds: the column itself, or
// its epoch when it is a timestamp type, which no number compares with. A
// failed lookup reads as a number, what Hermes writes.
func hermesPGEpoch(dsn string) string {
	out, err := HermesPGRunner(dsn, `select data_type from information_schema.columns where `+
		hermesPGColumnsOf("messages")+` and column_name = 'timestamp'`)
	if err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "timestamp") {
		return "extract(epoch from timestamp)"
	}
	return "timestamp"
}

// HermesPGFingerprint returns (rows, newest-timestamp-nanos) for the Postgres
// store, the two numbers the index diffs to decide the store changed. A DSN has
// no mtime; max(timestamp) is the mtime and count(*) is the size.
func HermesPGFingerprint(dsn string) (rows int64, newestNano int64, err error) {
	// Two columns split on psql's -A separator '|', not on whitespace: Hermes'
	// timestamp is epoch seconds like its SQLite store, but casting to text
	// would tear apart any value that carried a space.
	out, err := HermesPGRunner(dsn,
		`select count(*), coalesce(max(`+hermesPGEpoch(dsn)+`)::text, '0') from messages where `+hermesPGWhere)
	if err != nil {
		return 0, 0, err
	}
	fields := strings.SplitN(strings.TrimSpace(string(out)), "|", 2)
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("hermes pg: unexpected fingerprint %q", strings.TrimSpace(string(out)))
	}
	rows, err = strconv.ParseInt(strings.TrimSpace(fields[0]), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("hermes pg: row count %q: %w", fields[0], err)
	}
	ts := strings.TrimSpace(fields[1])
	newest := hermesTime(pgNumber(ts))
	if ts != "0" && newest.IsZero() {
		// An unreadable max(timestamp) would index with a broken watermark and
		// then silently miss every later row. Fail so doctor names it instead.
		return 0, 0, fmt.Errorf("hermes pg: cannot read max(timestamp) %q; deja expects epoch seconds like the sqlite store", ts)
	}
	return rows, newest.UnixNano(), nil
}

// pgNumber turns psql's plain-text number into something hermesTime reads. A
// timestamptz column comes back as an ISO string, which hermesTime also takes.
func pgNumber(s string) any {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return s
}

// ParseHermesPG reads the Postgres store, optionally only rows newer than
// sinceNano (0 for a full read). The query mirrors the SQLite path and comes
// back as one JSON array, decoded by the shared row reader.
func ParseHermesPG(dsn string, sinceNano int64) ([]model.Session, error) {
	where := hermesPGWhere
	if sinceNano > 0 {
		// By session, and from a second earlier, for the reasons
		// ParseHermesDBSince gives.
		since := time.Unix(0, sinceNano)
		where += fmt.Sprintf(
			" and session_id in (select session_id from messages where %s > %d.%06d - 1)",
			hermesPGEpoch(dsn), since.Unix(), since.Nanosecond()/1000)
	}
	sql := `select row_to_json(m) from (` +
		`select session_id,role,content,timestamp from messages where ` + where +
		` order by session_id,id) m`
	out, err := HermesPGRunner(dsn, sql)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if trimmed[0] == '[' {
		if _, err = dec.Token(); err != nil {
			return nil, fmt.Errorf("hermes pg: %w", err)
		}
	} else if trimmed[0] != '{' {
		return nil, errors.New("hermes pg: expected a json array or object stream")
	}
	out2, err := decodeHermesArray(dec, "hermes", HermesPGStorePath(dsn))
	if err != nil {
		return nil, err
	}
	applyHermesMeta(out2, hermesPGSessionMeta(dsn))
	return out2, nil
}

// hermesPGSessionMeta is hermesSessionMeta for the Postgres store: the same
// sessions table, read with the columns it has. Best effort, as there.
func hermesPGSessionMeta(dsn string) map[string]hermesMeta {
	out, err := HermesPGRunner(dsn, `select coalesce(json_agg(column_name),'[]') from information_schema.columns where `+hermesPGColumnsOf("sessions"))
	if err != nil {
		return nil
	}
	var names []string
	if json.Unmarshal([]byte(strings.TrimSpace(string(out))), &names) != nil {
		return nil
	}
	cols := map[string]bool{}
	for _, n := range names {
		cols[n] = true
	}
	if !cols["id"] {
		return nil
	}
	fields := "id::text as id"
	var fieldsSb159 strings.Builder
	for col, key := range map[string]string{
		"cwd": "cwd", "source": "source", "parent_session_id": "parent",
		"model": "model", "billing_provider": "provider", "provider": "provider_fallback",
	} {
		if cols[col] {
			fmt.Fprintf(&fieldsSb159, ", %s::text as %s", col, key)
		}
	}
	for _, col := range []string{"input_tokens", "output_tokens", "reasoning_tokens", "cache_read_tokens"} {
		if cols[col] {
			fmt.Fprintf(&fieldsSb159, ", %s", col)
		}
	}
	fields += fieldsSb159.String()
	if cols["model_config"] {
		// The /branch and delegate_task marks the SQLite read takes (#5294).
		// Taken as text and read here: a row that is not JSON would fail a
		// cast in the query and lose every session's cwd with it, which
		// json_valid guards against on SQLite.
		fields += ", model_config::text as model_config"
	}
	out, err = HermesPGRunner(dsn, `select coalesce(json_agg(s),'[]') from (select `+fields+` from sessions) s`)
	if err != nil {
		return nil
	}
	var rows []struct {
		ID               string `json:"id"`
		ModelConfig      string `json:"model_config"`
		ProviderFallback string `json:"provider_fallback"`
		hermesMeta
	}
	if json.Unmarshal([]byte(strings.TrimSpace(string(out))), &rows) != nil {
		return nil
	}
	meta := make(map[string]hermesMeta, len(rows))
	for _, r := range rows {
		if r.ID != "" {
			branched, delegated := hermesModelConfigMarks(r.ModelConfig)
			cfgModel, cfgProvider := hermesModelConfigModel(r.ModelConfig)
			modelID := strings.TrimSpace(r.Model)
			if modelID == "" {
				modelID = cfgModel
			}
			prov := strings.TrimSpace(r.Provider)
			if prov == "" {
				prov = strings.TrimSpace(r.ProviderFallback)
			}
			if prov == "" {
				prov = cfgProvider
			}
			meta[r.ID] = hermesMeta{
				Cwd:          strings.TrimSpace(r.Cwd),
				Source:       strings.TrimSpace(r.Source),
				Parent:       strings.TrimSpace(r.Parent),
				Branched:     branched,
				Delegated:    delegated,
				Provider:     prov,
				Model:        modelID,
				TokensIn:     r.TokensIn,
				TokensOut:    r.TokensOut,
				TokensReason: r.TokensReason,
				TokensCache:  r.TokensCache,
			}
		}
	}
	return meta
}

// hermesModelConfigMarks reads _branched_from and _delegate_from off a
// session's model_config, "" for any absent mark.
func hermesModelConfigMarks(config string) (branched, delegated string) {
	var m map[string]any
	if json.Unmarshal([]byte(config), &m) != nil {
		return "", ""
	}
	mark := func(key string) string {
		v, _ := m[key].(string)
		return strings.TrimSpace(v)
	}
	return mark("_branched_from"), mark("_delegate_from")
}

// hermesModelConfigModel reads optional model and provider fallbacks off a
// session's model_config.
func hermesModelConfigModel(config string) (modelID, provider string) {
	var m map[string]any
	if json.Unmarshal([]byte(config), &m) != nil {
		return "", ""
	}
	strField := func(key string) string {
		v, _ := m[key].(string)
		return strings.TrimSpace(v)
	}
	return strField("model"), strField("provider")
}

// hermesPGRead is the index's read of the Postgres store, recorded as unread
// under its token when it fails.
func hermesPGRead(token string, sinceNano int64) ([]model.Session, error) {
	ss, err := ParseHermesPG(HermesPGDSN(), sinceNano)
	return storeRead(token, ss, err), err
}
