package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// Pi Roam (apps/roam in github.com/earendil-works/pi) keeps one SQLite store
// per session, in WAL mode:
//
//	macOS:   ~/Library/Application Support/Pi/pis/<name>/workers/<session>/store.sqlite
//	Linux:   ${XDG_DATA_HOME:-~/.local/share}/pi/pis/<name>/workers/<session>/store.sqlite
//	Windows: %LOCALAPPDATA%\Pi\pis\<name>\workers\<session>\store.sqlite
//
// `DEJA_PI_ROAM_ROOT` moves the pis directory, or names one Pi's own folder
// when Pi Roam was started with --dir. The neighbouring server/store.sqlite
// holds logins and keys beside the session titles, so it is never opened.
//
// A store holds the main conversation (id 1) and one more per sub-agent or
// fork. An entry's `model` messages have the shape of pi's JSONL messages, so
// piReader reads them; what differs is who a user message is from.

const (
	piRoamDBName = "store.sqlite"
	// piRoamVersion is the version Pi Roam stamps on the rows and records read
	// here. It raises it when a shape changes.
	piRoamVersion = 1
	piRoamMain    = 1
)

// PiRoamRoot returns the directory holding this user's Pis.
func PiRoamRoot() string {
	return EnvPath("DEJA_PI_ROAM_ROOT", piRoamDataDir(runtime.GOOS))
}

func piRoamDataDir(goos string) string {
	app := "Pi"
	if goos != "darwin" && goos != "windows" {
		app = "pi"
	}
	env := ospaths.Env{GOOS: goos, Home: Home(), Getenv: os.Getenv}
	return env.Join(env.AppDataDir(app), "pis")
}

// PiRoamDBs lists the session stores of every Pi under the root.
func PiRoamDBs() []string {
	root := PiRoamRoot()
	dbs := piRoamWorkerDBs(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return dbs
	}
	for _, e := range entries {
		if e.IsDir() {
			dbs = append(dbs, piRoamWorkerDBs(filepath.Join(root, e.Name()))...)
		}
	}
	return dbs
}

func piRoamWorkerDBs(pi string) []string {
	workers := filepath.Join(pi, "workers")
	entries, err := os.ReadDir(workers)
	if err != nil {
		return nil
	}
	var dbs []string
	for _, e := range entries {
		db := filepath.Join(workers, e.Name(), piRoamDBName)
		if !e.IsDir() || !piRoamMatch(db) {
			continue
		}
		if fi, err := os.Lstat(db); err == nil && fi.Mode().IsRegular() {
			dbs = append(dbs, db)
		}
	}
	return dbs
}

// piRoamMatch accepts <pi>/workers/<session>/store.sqlite. Not a server's
// store: a Pi may itself be named "workers", and its server/store.sqlite then
// sits where a session's would. Nor the <name>.pre-reset-<time> that
// `pi-roam migrate` leaves beside a Pi, an old copy of the same sessions.
func piRoamMatch(p string) bool {
	session := filepath.Dir(p)
	workers := filepath.Dir(session)
	pi := filepath.Dir(workers)
	return hasBase(p, piRoamDBName) && ingestio.UnderRoot(p, PiRoamRoot()) &&
		filepath.Base(workers) == "workers" && !strings.EqualFold(filepath.Base(session), "server") &&
		(pi == filepath.Clean(PiRoamRoot()) || piRoamNameRE.MatchString(filepath.Base(pi)))
}

// piRoamNameRE is what Pi Roam takes as a Pi's name (isPiName in src/files.ts).
var piRoamNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// LoadPiRoam reads every Pi Roam session on this machine.
func LoadPiRoam() []model.Session {
	var ss []model.Session //nolint:prealloc // each store adds an unknown number of sessions
	for _, db := range PiRoamDBs() {
		got, err := ParsePiRoamDB(db)
		ss = append(ss, dbRead(db, got, err)...)
	}
	return ss
}

// ParsePiRoamDBSince reads the store whole: it holds one session, and its rows
// carry no clock to select by.
func ParsePiRoamDBSince(db string, _ time.Time) ([]model.Session, error) {
	return ParsePiRoamDB(db)
}

type piRoamRow struct {
	Conversation int64  `json:"conversation"`
	Owner        int64  `json:"owner"`
	Parent       int64  `json:"parent"`
	ParentAt     int64  `json:"parentAt"`
	Entry        int64  `json:"entry"`
	Version      int64  `json:"version"`
	Record       string `json:"record"`
}

type piRoamEntry struct {
	Kind string `json:"kind"`
	Data struct {
		Harness string `json:"harness"`
		Author  struct {
			Kind string `json:"kind"`
		} `json:"author"`
		Mentions []struct {
			Blocks int `json:"blocks"`
		} `json:"mentions"`
		Chat json.RawMessage `json:"chat"`
	} `json:"data"`
	Model []map[string]any `json:"model"`
}

// ParsePiRoamDB reads the conversations of one session store.
func ParsePiRoamDB(db string) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return nil, nil // a missing or empty store holds no sessions
	}
	// Pi Roam makes a table with its first write, so a session nobody has
	// typed into yet has none.
	made, err := sqliteOutput(db, `select count(*) from sqlite_master where type='table' and name='pi.harness.durable:entries'`)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(made)) == "0" {
		return nil, nil
	}
	cmd, stopRead := sqliteReadCmd(db, `select json_object('conversation',c.id,'owner',c.owner_conversation_id,`+
		`'parent',coalesce(json_extract(c.record,'$.parent.conversationId'),0),`+
		`'parentAt',coalesce(json_extract(c.record,'$.parent.at'),0),'entry',e.id,`+
		`'version',max(c."$v",c."record$v",e."$v",e."record$v"),'record',e.record)`+
		` from "pi.harness.durable:entries" e`+
		` join "pi.harness.durable:conversations" c on c.id = e.conversation_id`+
		` order by c.id, e.id`)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}
	var out []model.Session
	var r *piRoamReader
	var conversation int64
	folders := map[int64][]piRoamFolder{}
	flush := func() {
		if r == nil {
			return
		}
		r.finish()
		folders[conversation] = r.folders
		if len(r.s.Messages) > 0 {
			resolveHomeOrEmptyProject(r.s)
			out = append(out, *r.s)
		}
	}
	rows := 0
	for dec.More() {
		var row piRoamRow
		if err := sqliteDecodeRow(dec, &row); err != nil {
			return nil, sqliteRowError(cmd, err)
		}
		rows++
		if row.Version != piRoamVersion {
			return nil, fmt.Errorf("pi-roam: record version %d is not one deja reads (%d)", row.Version, piRoamVersion)
		}
		if r == nil || row.Conversation != conversation {
			flush()
			conversation = row.Conversation
			r = newPiRoamReader(db, row)
			// A fork's prompt names only what changed since the entry of its
			// parent it starts after.
			for _, f := range folders[row.Parent] {
				if f.entry <= row.ParentAt {
					r.setFolder(f)
				}
			}
		}
		var e piRoamEntry
		// A plugin's own data may have any shape: only its fields are lost.
		var shape *json.UnmarshalTypeError
		if err := json.Unmarshal([]byte(row.Record), &e); err != nil && !errors.As(err, &shape) {
			continue
		}
		r.entry(row.Entry, e)
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return nil, sqliteRowError(cmd, err)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			return nil, schemaChanged("pi-roam", err)
		}
		return nil, err
	}
	flush()
	return out, nil
}

type piRoamReader struct {
	*piReader
	folders []piRoamFolder
}

// piRoamFolder is the folder in force from an entry on, "" for none.
type piRoamFolder struct {
	entry int64
	path  string
}

func newPiRoamReader(db string, row piRoamRow) *piRoamReader {
	store := filepath.Base(filepath.Dir(db))
	s := &model.Session{Harness: "pi-roam", ID: piRoamSessionID(store, row.Conversation), Project: "-", Path: db}
	switch {
	case row.Owner != 0 && row.Parent != 0:
		s.Kind, s.Parent = model.KindSubagentFork, piRoamSessionID(store, row.Owner)
	case row.Owner != 0:
		s.Kind, s.Parent = model.KindSubagent, piRoamSessionID(store, row.Owner)
	case row.Parent != 0:
		s.Kind, s.Parent = model.KindFork, piRoamSessionID(store, row.Parent)
	}
	return &piRoamReader{piReader: newPiReader(s, false)}
}

func piRoamSessionID(store string, conversation int64) string {
	if conversation == piRoamMain {
		return store
	}
	return store + "-" + strconv.FormatInt(conversation, 10)
}

// piRoamStoreName is the store a session id made by piRoamSessionID lives in.
func piRoamStoreName(id string) string {
	return piRoamConversationRE.ReplaceAllString(id, "$1")
}

// The conversation number follows a UUID, whose own last group is 12 long.
var piRoamConversationRE = regexp.MustCompile(`^([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})-[0-9]+$`)

// setFolder moves the session. Its calls resolve against the folder in force
// when they ran, and the project is the last one named: where the work went on,
// and where the session is now. Losing the machine names no other project.
func (r *piRoamReader) setFolder(f piRoamFolder) {
	r.folders = append(r.folders, f)
	r.cwd = f.path
	if name := cwdProjectName(f.path); name != "" {
		r.s.Project = name
	}
}

// piRoamFolderRE is the prompt section Pi Roam writes for the machine a
// conversation works on, the one place the store names the folder. It is prompt
// text and no part of the format, so it is matched whole: any other wording
// names no folder.
var piRoamFolderRE = regexp.MustCompile(`^<machine>\nTools run on .+, in ((?:/|[A-Za-z]:[\\/]|\\\\).*)\.\n</machine>$`)

func piRoamFolderIn(section string) string {
	m := piRoamFolderRE.FindStringSubmatch(section)
	// The machine's name is the person's: with a second ", in " there is no
	// telling where it ends.
	if m == nil || strings.Count(section, ", in ") != 1 {
		return ""
	}
	return m[1]
}

func (r *piRoamReader) entry(id int64, e piRoamEntry) {
	for _, msg := range e.Model {
		switch role, _ := msg["role"].(string); role {
		case "system":
			sections, _ := msg["sections"].(map[string]any)
			if machine, ok := sections["machine"]; ok && e.Kind == "pi.system" {
				r.setFolder(piRoamFolder{id, piRoamFolderIn(str(machine))})
			}
		case "user":
			r.input(e, msg)
		case "assistant":
			// The provider is the id of a Pi Roam thing, not a name.
			if compactionUUIDRE.MatchString(str(msg["provider"])) {
				delete(msg, "provider")
			}
			r.message(msg)
		case "toolResult":
			r.message(msg)
			r.scriptCalls(msg)
		}
	}
}

func (r *piRoamReader) message(msg map[string]any) {
	r.line(map[string]any{"type": "message", "timestamp": msg["timestamp"], "message": msg})
}

// input files a user message under who wrote it. Only a person's words and a
// sub-agent's task are the user's; a sub-agent's report, another agent's
// message and a plugin's news reach the model in the same role.
func (r *piRoamReader) input(e piRoamEntry, msg map[string]any) {
	if e.Kind == "pi.compaction" || e.Kind == "pi.reset" {
		text := textFromContent(msg["content"])
		if _, rest, ok := strings.Cut(text, "<summary>\n"); ok && e.Kind == "pi.compaction" {
			text = strings.TrimSuffix(rest, "\n</summary>")
		}
		r.line(map[string]any{"type": "compaction", "timestamp": msg["timestamp"], "summary": text})
		return
	}
	placed := e.Kind == "pi.harness.input"
	if parts, ok := msg["content"].([]any); ok && (placed || e.Data.Harness == "drawn") {
		msg["content"] = piRoamSaid(e, parts)
	}
	author := e.Data.Author.Kind
	if e.Kind == "pi.user" || (placed && (author == "person" || (author == "conversation" && r.s.IsSpawned()))) {
		r.message(msg)
		return
	}
	if text := textFromContent(msg["content"]); text != "" {
		t := parseTimeAny(msg["timestamp"])
		r.s.Touch(t)
		r.add(RoleToolOutput, text, t)
	}
}

// piRoamSaid is what the sender wrote: the parts after the <sender> tag and the
// digest of the people's chat, and before what the mentions expanded to. By
// position, as Pi Roam's saidParts does it (plugins/harness/contract.ts).
func piRoamSaid(e piRoamEntry, parts []any) []any {
	from, to := 1, len(parts)
	if chat := bytes.TrimSpace(e.Data.Chat); len(chat) > 0 && !bytes.Equal(chat, []byte("null")) {
		from = 2
	}
	for _, m := range e.Data.Mentions {
		if m.Blocks > 0 {
			to -= m.Blocks
		}
	}
	if from > to {
		return nil
	}
	return parts[from:to]
}

// scriptCalls records the calls a codemode script made. The result lists them
// with their arguments as JSON cut at 200 characters, so a longer call leaves
// its name and, for a file tool, the path Pi Roam keeps whole beside it.
func (r *piRoamReader) scriptCalls(msg map[string]any) {
	details, _ := msg["details"].(map[string]any)
	calls, _ := details["calls"].([]any)
	t := parseTimeAny(msg["timestamp"])
	for _, c := range calls {
		call, _ := c.(map[string]any)
		applied := call["status"] == "ok"
		var args map[string]any
		if json.Unmarshal([]byte(str(call["args"])), &args) != nil {
			args, applied = nil, false
			if subject, _ := call["subject"].(map[string]any); str(subject["path"]) != "" {
				args = map[string]any{"path": subject["path"]}
			}
		}
		// No id: the script's result is already in, so nothing waits for one.
		r.call("", str(call["name"]), args, applied, t)
	}
}
