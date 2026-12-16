package sources

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// Kilo Code (github.com/Kilo-Org/kilocode) keeps two stores, and both are
// formats deja already reads.
//
// The extension (kilocode.kilo-code, confirmed from packages/kilo-vscode/
// package.json) writes Roo's task shape under the host's globalStorage:
//
//	tasks/<taskId>/api_conversation_history.json  (transcript, Cline shape)
//	tasks/<taskId>/history_item.json              (id, ts, task, workspace)
//
// The CLI writes OpenCode's message schema to a SQLite database. Kilo vendors
// OpenCode — packages/opencode is 1,780 files inside the Kilo repository — and
// packages/kilo-vscode/src/legacy-migration reads the task directory to import
// it into that database. So the task files are the history of anyone who used
// Kilo before the migration and the database is where it went afterwards;
// both are worth reading (#3643).
//
// Everything here is the path and the name. The transcript parsing is Roo's
// (parseRooShapedTask) and the database parsing is OpenCode's
// (parseOpencodeSchemaDB).

// KiloExtensionID is the publisher and name of the VS Code extension.
const KiloExtensionID = "kilocode.kilo-code"

// KiloDefaultRoot is the extension's globalStorage directory in VS Code, for a
// report to name on a machine where Kilo Code is not installed yet.
func KiloDefaultRoot() string {
	return filepath.Join(vsCodeUserDir("Code"), "globalStorage", KiloExtensionID)
}

// KiloRoots are the globalStorage directories the extension may write to, in
// the same host order as RooRoots. DEJA_KILO_ROOTS replaces the list.
func KiloRoots() []string {
	if out, ok := envRootOverride("DEJA_KILO_ROOTS"); ok {
		normalized := make([]string, 0, len(out))
		for _, r := range out {
			normalized = append(normalized, filepath.Clean(expandTilde(r)))
		}
		return normalized
	}
	userDirs := vsCodeUserDirs(vsCodeHosts())
	bases := make([]string, 0, len(userDirs))
	for _, userDir := range userDirs {
		bases = append(bases, filepath.Join(userDir, "globalStorage", KiloExtensionID))
	}
	return existingDirs(bases)
}

// KiloTaskFiles lists the transcripts of the extension store.
func KiloTaskFiles() []string {
	var files []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range KiloRoots() {
		files = append(files, walkFiles(filepath.Join(root, "tasks"), func(p string) bool {
			return filepath.Base(p) == "api_conversation_history.json"
		})...)
	}
	return files
}

// ParseKiloTask reads one task of the extension store.
func ParseKiloTask(path string) ([]model.Session, error) {
	return parseRooShapedTask(path, "kilocode")
}

// KiloDB is the CLI's SQLite store. XDG_DATA_HOME moves it the way it moves
// OpenCode's; DEJA_KILO_DB overrides the path outright.
func KiloDB() string {
	if p := strings.TrimSpace(os.Getenv("DEJA_KILO_DB")); p != "" {
		return filepath.Clean(expandTilde(p))
	}
	base := filepath.Join(Home(), ".local", "share")
	if v := ospaths.XDGDataHome(); v != "" {
		base = v
	}
	return filepath.Join(base, "kilo", "kilo.db")
}

// ParseKiloDB reads the CLI store through OpenCode's schema.
func ParseKiloDB(db string) ([]model.Session, error) {
	return parseOpencodeSchemaDB("kilocode", db, "", 0)
}

// ParseKiloDBSince is ParseKiloDB bounded by the incremental watermark.
func ParseKiloDBSince(db string, t time.Time) ([]model.Session, error) {
	if t.IsZero() {
		return ParseKiloDB(db)
	}
	// This read returns touched sessions whole, which is why the store is in
	// rereadsWholeSessions in internal/index: appended, they doubled (#4396).
	return parseOpencodeSchemaDBSince("kilocode", db, t)
}

// ParseKiloDBDelta reads Kilo sessions touched after (t, cursor) and returns the next cursor token.
func ParseKiloDBDelta(db string, t time.Time, cursor string) ([]model.Session, string, error) {
	return parseOpencodeSchemaDBDelta("kilocode", db, t, cursor)
}

// KiloSessionFiles lists what a Kilo install has on disk: the task transcripts
// and the database when it holds anything.
func KiloSessionFiles() []string {
	out := KiloTaskFiles()
	db := KiloDB()
	if fi, err := os.Stat(db); err == nil && fi.Size() > 0 {
		out = append(out, db)
	}
	return out
}

// LoadKilo reads every Kilo Code session on this machine, tasks and database.
func LoadKilo() []model.Session {
	ss := parseFiles(KiloTaskFiles(), ParseKiloTask)
	db := KiloDB()
	dbSS, err := ParseKiloDB(db)
	return append(ss, dbRead(db, dbSS, err)...)
}

// KiloTaskPath reports whether a path is an extension task rather than a CLI
// session. The two halves of Kilo's store need telling apart outside this
// package: a task reopens from the editor's history view, a CLI session takes
// `kilo -s`.
func KiloTaskPath(p string) bool { return kiloUnderTasks(p) }

// kiloUnderTasks reports whether a path is inside one of the extension roots,
// so the registry can claim it for incremental ingest.
func kiloUnderTasks(p string) bool {
	cleanP := filepath.Clean(p)
	for _, root := range KiloRoots() {
		prefix := filepath.Join(filepath.Clean(root), "tasks") + string(filepath.Separator)
		if strings.HasPrefix(cleanP, prefix) {
			return true
		}
	}
	return false
}
