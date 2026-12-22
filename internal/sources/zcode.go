package sources

import (
	"os"
	"path/filepath"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// ZCode (Z.ai's agentic development environment) writes the same flat
// transcript Command Code does, under the same project layout:
//
//	~/.zcode/projects/<encoded-cwd>/<session>.jsonl
//
// It also keeps a SQLite store, which is read through OpenCode's schema. That
// was left unread while no sample of it was in hand (#3647); the schema is now
// attested by a third-party tool that reads the live database — zcode-stats
// 0.8.0 names `~/.zcode/cli/db/db.sqlite` and queries `session(directory,
// task_type, version, time_created, time_updated)`, `message(id, session_id,
// data)` with `json_extract(data,'$.role')`, and `part(data)` with
// `json_extract(data,'$.type')`. That is OpenCode's schema, which deja already
// parses for OpenCode itself and for Kilo's CLI, so this is one more root
// rather than a new reader (#3675). A store the 3.14.4 runtime wrote confirms
// the schema, with Claude Code's tool names in the parts (#4428).

// ZCodeConfigDir is ZCode's user directory: the project store, and under
// `cli/setting.json` everything the runtime is configured with — the server
// map and the hooks both live in that one file (#4429).
func ZCodeConfigDir() string { return filepath.Join(Home(), ".zcode") }

// ZCodeRoot is the project store root. DEJA_ZCODE_ROOT replaces it.
func ZCodeRoot() string {
	return EnvPath("DEJA_ZCODE_ROOT", filepath.Join(ZCodeConfigDir(), "projects"))
}

// ZCodeDB is the CLI's SQLite store. DEJA_ZCODE_DB overrides the path outright,
// the way DEJA_KILO_DB does for Kilo's.
func ZCodeDB() string {
	if p := os.Getenv("DEJA_ZCODE_DB"); p != "" {
		return p
	}
	return filepath.Join(ZCodeConfigDir(), "cli", "db", "db.sqlite")
}

// ParseZCodeDB reads that store through OpenCode's schema.
func ParseZCodeDB(db string) ([]model.Session, error) {
	return parseOpencodeSchemaDB("zcode", db, "", 0)
}

// ParseZCodeDBSince is ParseZCodeDB bounded by the incremental watermark.
func ParseZCodeDBSince(db string, t time.Time) ([]model.Session, error) {
	if t.IsZero() {
		return ParseZCodeDB(db)
	}
	// This read returns touched sessions whole, which is why the store is in
	// rereadsWholeSessions in internal/index: appended, they doubled (#4396).
	return parseOpencodeSchemaDBSince("zcode", db, t)
}

// ParseZCodeDBDelta reads ZCode sessions touched after (t, cursor) and returns the next cursor token.
func ParseZCodeDBDelta(db string, t time.Time, cursor string) ([]model.Session, string, error) {
	return parseOpencodeSchemaDBDelta("zcode", db, t, cursor)
}

// ZCodeSessionFiles lists the transcripts, the legacy snapshots (#4432), and
// the database when it holds anything — the same pair Kilo has, and one more.
func ZCodeSessionFiles() []string {
	out := append(ZCodeTranscriptFiles(), ZCodeLegacyFiles()...)
	if fi, err := os.Stat(ZCodeDB()); err == nil && fi.Size() > 0 {
		out = append(out, ZCodeDB())
	}
	return out
}

// ZCodeUnderRoot lets the registry claim a path for incremental ingest.
func ZCodeUnderRoot(p string) bool {
	return ingestio.UnderRoot(p, ZCodeRoot(), ".jsonl")
}

// LoadZCode reads the stores: the transcripts with the flat-role reader, the
// CLI database with OpenCode's, the way LoadKilo does for Kilo's two, and the
// snapshots an older ZCode left.
func LoadZCode() []model.Session {
	ss := parseFiles(ZCodeTranscriptFiles(), ParseZCodeFile)
	ss = append(ss, parseFiles(ZCodeLegacyFiles(), ParseZCodeLegacyFile)...)
	dbSS, err := ParseZCodeDB(ZCodeDB())
	return append(ss, dbRead(ZCodeDB(), dbSS, err)...)
}

// ZCodeTranscriptFiles is the JSONL half on its own. Callers that parse with
// the transcript reader need it: handed the database, that reader answers zero
// and a store deja reads correctly reports itself broken.
func ZCodeTranscriptFiles() []string {
	return walkFiles(ZCodeRoot(), func(p string) bool {
		return ingestio.HasExt(p, ".jsonl")
	})
}

// ParseZCodeFile reads one transcript.
func ParseZCodeFile(path string) ([]model.Session, error) {
	return ParseZCodeFileFromOffset(path, 0)
}

// ParseZCodeFileFromOffset is the incremental read.
func ParseZCodeFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseFlatRoleJSONL(path, offset, zcodeProject(path))
}

func zcodeProject(path string) string {
	dir := projectDir(ZCodeRoot(), path)
	if dir == "" || dir == ZCodeRoot() {
		return ""
	}
	return claudeProjectName(dir)
}
