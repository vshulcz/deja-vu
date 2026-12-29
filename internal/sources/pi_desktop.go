package sources

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// PiDesktopRoot returns the active PI-Desktop sessions directory, independent
// of the Pi CLI. The Electron userData anchor is stable when the application
// data moves to a different drive; only roots.data names the active profile.
func PiDesktopRoot() string {
	root, _ := piDesktopRoot(false)
	return root
}

const piDesktopPreferenceLimit = 1 << 20

// Cache only the pointer resolution, never transcript contents. Refresh on
// discovery (or after a short interval for standalone path matching). Explicit
// environment overrides bypass the cache, and changing the OS anchor or home
// invalidates it immediately. A new CLI invocation always sees a fresh pointer.
var piDesktopRootCache struct {
	sync.Mutex
	pref, fallback, root string
	selected             bool
	checked              time.Time
}

func piDesktopPreferencePath(env ospaths.Env) string {
	return env.Join(env.AppConfigDir("PI-Desktop"), "storage-location.json")
}

func piDesktopRoot(refresh bool) (root string, selected bool) {
	if root := os.Getenv("DEJA_PI_DESKTOP_ROOT"); root != "" {
		return root, false
	}
	if data := os.Getenv("PI_DESKTOP_DATA_DIR"); data != "" {
		return filepath.Join(data, "sessions"), false
	}
	env := ospaths.Host()
	if env.Home == "" {
		return "", false
	}
	pref := piDesktopPreferencePath(env)
	fallback := filepath.Join(env.Home, ".pi-desktop", "sessions")
	c := &piDesktopRootCache
	c.Lock()
	defer c.Unlock()
	if refresh || c.pref != pref || c.fallback != fallback || time.Since(c.checked) >= time.Second {
		c.pref, c.fallback, c.root, c.selected, c.checked = pref, fallback, fallback, false, time.Now()
		data, err := piDesktopActiveData(pref)
		if err == nil {
			c.root, c.selected = filepath.Join(data, "sessions"), true
		} else if !os.IsNotExist(err) {
			diagFileError(pref, err)
		}
	}
	return c.root, c.selected
}

// Read the small owner-local pointer, not browser paths or migration backups.
// Never fall back merely because a valid selected drive is unavailable.
func piDesktopActiveData(pref string) (string, error) {
	fi, err := os.Lstat(pref)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > piDesktopPreferenceLimit {
		return "", errors.New("PI-Desktop storage preference is not a bounded regular file")
	}
	f, err := os.Open(pref)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, piDesktopPreferenceLimit+1))
	if err != nil {
		return "", err
	}
	var p struct {
		Version int `json:"version"`
		Roots   struct {
			Data string `json:"data"`
		} `json:"roots"`
	}
	if len(raw) > piDesktopPreferenceLimit || json.Unmarshal(trimBOM(raw), &p) != nil ||
		p.Version != 1 || !filepath.IsAbs(p.Roots.Data) || strings.ContainsRune(p.Roots.Data, 0) {
		return "", errors.New("invalid PI-Desktop storage preference")
	}
	return filepath.Clean(p.Roots.Data), nil
}

func isPiDesktopFile(p string) bool {
	return isPiDesktopFileIn(p, PiDesktopRoot())
}

func isPiDesktopFileIn(p, root string) bool {
	return ingestio.UnderRoot(p, root, ".jsonl") && filepath.Clean(filepath.Dir(p)) == filepath.Clean(root)
}

// PiDesktopSessionFiles lists top-level transcripts in the active desktop profile.
func PiDesktopSessionFiles() []string {
	root, selected := piDesktopRoot(true)
	if root == "" {
		return nil
	}
	// Only top-level live transcripts belong to this profile; do not walk
	// nested archives or check the configuration for each directory entry.
	files, err := Watch(root, func() ([]string, error) {
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		markProgress(root)
		var out []string
		for _, entry := range entries {
			p := filepath.Join(root, entry.Name())
			if isRegularWalkEntry(entry) && isPiDesktopFileIn(p, root) {
				out = append(out, p)
			}
		}
		return out, nil
	})
	if err != nil && (selected || !os.IsNotExist(err)) {
		diagWalkError(root, err)
	}
	return files
}

// LoadPiDesktop respects a caller lowering GOMAXPROCS for a large desktop store. Other
// harnesses keep the existing parseFiles worker selection.
func LoadPiDesktop() []model.Session {
	return parseFilesWithWorkers(PiDesktopSessionFiles(), ParsePiDesktopFile, runtime.GOMAXPROCS(0))
}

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
	return []model.Session{s}, err
}

func piDesktopLine(m map[string]any, cwd string) *piDesktopEvent {
	t := parseTimeAny(m["createdAt"])
	var s model.Session
	switch str(m["type"]) {
	case "compaction":
		if txt := strings.TrimSpace(str(m["summary"])); txt != "" {
			s.Messages = append(s.Messages, model.Message{Role: RoleSummary, Text: capParsedMessage(txt), Time: t})
		}
	case "message":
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
	default:
		return nil
	}
	return &piDesktopEvent{t, s.Messages, s.Model, s.Tokens, s.ToolCalls, s.ToolErrors}
}
