package sources

import (
	"hash/fnv"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// PiDesktopRoot is the directory containing PI-Desktop's live transcripts, not
// the unrelated Pi CLI store. For relocated data, follow the explicit root.
func PiDesktopRoot() string {
	data := EnvPath("PI_DESKTOP_DATA_DIR", filepath.Join(Home(), ".pi-desktop"))
	return EnvPath("DEJA_PI_DESKTOP_ROOT", filepath.Join(data, "sessions"))
}

func isPiDesktopFile(p string) bool {
	root := PiDesktopRoot()
	return ingestio.UnderRoot(p, root, ".jsonl") && filepath.Clean(filepath.Dir(p)) == filepath.Clean(root)
}

func PiDesktopSessionFiles() []string {
	return walkFiles(PiDesktopRoot(), isPiDesktopFile)
}

func LoadPiDesktop() []model.Session { return parseFiles(PiDesktopSessionFiles(), ParsePiDesktopFile) }

type piDesktopMeta struct {
	ID, Title, Cwd string
	Deleted        bool
}

type piDesktopCatalog struct {
	size, stamp int64
	rows        map[string]piDesktopMeta
	retryAfter  time.Time
}

var piDesktopCatalogMu sync.Mutex
var piDesktopCatalogs = map[string]piDesktopCatalog{}

// The SQLite sidecar has the project path, which is absent from the JSONL
// header. Query only these four columns, once per database/WAL change; not
// one sqlite3 subprocess per transcript.
func piDesktopMetadata(path string) piDesktopMeta {
	id := ingestio.TrimExt(filepath.Base(path), ".jsonl")
	db := filepath.Join(filepath.Dir(filepath.Dir(path)), "pi.sqlite")
	if !isRegularFile(db) {
		return piDesktopMeta{}
	}
	size, stamp := sidecarStat(db, db+"-wal")
	piDesktopCatalogMu.Lock()
	defer piDesktopCatalogMu.Unlock()
	c, found := piDesktopCatalogs[db]
	if !found || c.size != size || c.stamp != stamp || (!c.retryAfter.IsZero() && time.Now().After(c.retryAfter)) {
		if !SQLite3Available() {
			return piDesktopMeta{}
		}
		b, err := sqliteOutput(db, "SELECT json_object('ID',s.id,'Title',s.title,'Cwd',coalesce(p.path,''),'Deleted',s.deleted_at IS NOT NULL) FROM sessions s LEFT JOIN projects p ON s.project_id=p.id")
		if err != nil {
			diagFileError(db, err)
			piDesktopCatalogs[db] = piDesktopCatalog{size: size, stamp: stamp, retryAfter: time.Now().Add(5 * time.Second)}
			return piDesktopMeta{}
		}
		// SQLite booleans are numbers in JSON. Decode the flag separately.
		type row struct {
			ID, Title, Cwd string
			Deleted        int
		}
		rows, err := sqliteObjects[row](b)
		if err != nil {
			diagFileError(db, err)
			piDesktopCatalogs[db] = piDesktopCatalog{size: size, stamp: stamp, retryAfter: time.Now().Add(5 * time.Second)}
			return piDesktopMeta{}
		}
		c = piDesktopCatalog{size: size, stamp: stamp, rows: make(map[string]piDesktopMeta, len(rows))}
		for _, r := range rows {
			c.rows[r.ID] = piDesktopMeta{r.ID, r.Title, r.Cwd, r.Deleted != 0}
		}
		piDesktopCatalogs[db] = c
	}
	return c.rows[id]
}

// A shared database changes on every turn; fingerprint just this session's
// metadata so a title/project move does not re-read unrelated transcripts.
func piDesktopSidecar(path string) (int64, int64) {
	m := piDesktopMetadata(path)
	if m.ID == "" {
		return 0, 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(m.Title + "\x00" + m.Cwd))
	n := int64(1)
	if m.Deleted {
		n = 2
	}
	return n, int64(h.Sum64()) //nolint:gosec // fingerprint bits, not a numeric quantity
}

// A row keeps only what the index uses; large replay, reasoning, image and
// tool payload maps are released after the line is decoded. The duplicate
// index tracks only message ids and these compact events.
type piDesktopEvent struct {
	at         time.Time
	messages   []model.Message
	model      *model.Model
	tokens     *model.Tokens
	toolCalls  map[string]int
	toolErrors int
}

// ParsePiDesktopFile reads transcript formats 1 and 2. PI-Desktop rewrites sessions
// during deletion, regeneration, and import; this is deliberately a full
// parser for changed files rather than an append-only offset parser.
func ParsePiDesktopFile(path string) ([]model.Session, error) {
	s := model.Session{Harness: "pi-desktop", ID: ingestio.TrimExt(filepath.Base(path), ".jsonl"), Path: path, Project: "-"}
	meta := piDesktopMetadata(path)
	if meta.Deleted {
		return nil, nil
	}
	if meta.Cwd != "" {
		s.Project = projectName(meta.Cwd)
	}
	s.Title = meta.Title
	valid := false
	var rows []*piDesktopEvent
	positions := map[string]int{}
	err := scanJSONL(path, func(m map[string]any) {
		if str(m["type"]) == "session" {
			schema := int64Of(m["schema"])
			valid = (schema == 1 || schema == 2) && str(m["sessionId"]) != ""
			if valid {
				s.ID = str(m["sessionId"])
				s.Touch(parseTimeAny(m["createdAt"]))
			}
			return
		}
		if !valid {
			return
		}
		event := piDesktopLine(m, meta.Cwd)
		if event == nil {
			return
		}
		if id := str(m["id"]); id != "" {
			if prior, ok := positions[id]; ok {
				rows[prior] = nil
			}
			positions[id] = len(rows)
		}
		rows = append(rows, event)
	})
	for _, row := range rows {
		if row == nil {
			continue
		}
		s.Touch(row.at)
		s.Messages = append(s.Messages, row.messages...)
		if row.model != nil {
			s.Model = row.model
		}
		if row.tokens != nil {
			s.Tokens = s.Tokens.Add(row.tokens)
		}
		for name, n := range row.toolCalls {
			if s.ToolCalls == nil {
				s.ToolCalls = map[string]int{}
			}
			s.ToolCalls[name] += n
		}
		s.ToolErrors += row.toolErrors
	}
	if !valid || len(s.Messages) == 0 {
		return nil, err
	}
	resolveHomeOrEmptyProject(&s)
	return []model.Session{s}, err
}

func piDesktopLine(m map[string]any, cwd string) *piDesktopEvent {
	t := parseTimeAny(m["createdAt"])
	var s model.Session
	if str(m["type"]) == "compaction" {
		if txt := strings.TrimSpace(str(m["summary"])); txt != "" {
			s.Messages = append(s.Messages, model.Message{Role: RoleSummary, Text: capParsedMessage(txt), Time: t})
		}
	} else if str(m["type"]) == "message" {
		role := str(m["role"])
		meta, _ := m["meta"].(map[string]any)
		if SubagentsOff() && str(meta["parentToolCallId"]) != "" {
			return nil
		}
		blocks, _ := m["blocks"].([]any)
		switch role {
		case "user", "assistant":
			var text strings.Builder
			for _, b := range blocks {
				block, _ := b.(map[string]any)
				if str(block["type"]) != "text" {
					continue
				}
				if txt := str(block["text"]); txt != "" {
					if text.Len() > 0 {
						text.WriteByte('\n')
					}
					text.WriteString(txt)
				}
			}
			if txt := strings.TrimSpace(text.String()); txt != "" {
				s.Messages = append(s.Messages, model.Message{Role: role, Text: capParsedMessage(txt), Time: t})
			}
			if role == "assistant" {
				s.SetModel(str(meta["providerId"]), str(meta["modelId"]))
				usage, _ := meta["usage"].(map[string]any)
				applyUsageMap(&s, usage)
			}
		case "tool":
			reader := newPiReader(&s, false)
			reader.cwd = cwd
			for _, b := range blocks {
				block, _ := b.(map[string]any)
				if str(block["type"]) != "tool_call" {
					continue
				}
				name, id := str(m["toolName"]), str(block["callId"])
				if name == "" {
					name = str(block["name"])
				}
				name = strings.ToLower(name)
				args, _ := block["args"].(map[string]any)
				if args == nil {
					args, _ = block["arguments"].(map[string]any)
				}
				status := str(block["status"])
				failed := status == "error" || status == "denied" || m["isError"] == true
				result := block["result"]
				completed := status != "running" && (result != nil || status != "")
				reader.call(id, name, args, completed && !failed, t)
				resultMap, _ := result.(map[string]any)
				details, _ := resultMap["details"].(map[string]any)
				txt := textFromContent(result)
				if txt == "" {
					txt = str(resultMap["text"])
				}
				if txt == "" {
					txt = textFromContent(resultMap["content"])
				}
				if txt != "" && IndexToolOutput() {
					reader.add(RoleToolOutput, capParsedMessage(txt), t)
				}
				if completed {
					reader.toolResult(map[string]any{"toolCallId": id, "toolName": name, "isError": failed, "content": txt, "details": details}, t)
				}
			}
			reader.finish()
		default:
			return nil
		}
	} else {
		return nil
	}
	return &piDesktopEvent{t, s.Messages, s.Model, s.Tokens, s.ToolCalls, s.ToolErrors}
}
