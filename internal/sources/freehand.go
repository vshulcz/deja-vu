package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

// FreeHandHome returns FreeHand's configuration/state root ($FREEHAND_HOME or ~/.freehand).
func FreeHandHome() string {
	if d := strings.TrimSpace(os.Getenv("FREEHAND_HOME")); d != "" {
		return filepath.Clean(d)
	}
	return filepath.Join(Home(), ".freehand")
}

// FreeHandRoots returns the FreeHand session and workspace store directories.
func FreeHandRoots() []string {
	if r := strings.TrimSpace(os.Getenv("DEJA_FREEHAND_ROOT")); r != "" {
		return []string{filepath.Clean(r)}
	}
	home := FreeHandHome()
	out := []string{
		filepath.Join(home, "sessions"),
		filepath.Join(home, "workspaces"),
	}
	if list := os.Getenv("DEJA_FREEHAND_ROOTS"); list != "" {
		seen := map[string]bool{
			filepath.Clean(out[0]): true,
			filepath.Clean(out[1]): true,
		}
		for _, r := range filepath.SplitList(list) {
			r = filepath.Clean(strings.TrimSpace(r))
			if r == "" || seen[r] {
				continue
			}
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

func freehandInTrash(p string) bool {
	clean := filepath.Clean(p)
	return slices.Contains(strings.Split(clean, string(filepath.Separator)), "trash")
}

func freehandWantFile(p string) bool {
	if freehandInTrash(p) {
		return false
	}
	base := filepath.Base(p)
	if base == "transcript.json" {
		return true
	}
	if base == "messages.json" {
		_, err := os.Stat(filepath.Join(filepath.Dir(p), "transcript.json"))
		return err != nil
	}
	return false
}

// FreeHandUnderRoot reports whether p is a FreeHand session transcript under a known root.
func FreeHandUnderRoot(p string) bool {
	if !freehandWantFile(p) {
		return false
	}
	cleanP := filepath.Clean(p)
	for _, r := range FreeHandRoots() {
		cleanR := filepath.Clean(r)
		if cleanR != "" && strings.HasPrefix(cleanP, cleanR+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// FreeHandSessionFiles lists every FreeHand transcript under sessions/ and workspaces/.
func FreeHandSessionFiles() []string {
	roots := FreeHandRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, walkFiles(root, freehandWantFile)...)
	}
	return out
}

// LoadFreeHand reads every FreeHand session on this machine.
func LoadFreeHand() []model.Session {
	return parseFiles(FreeHandSessionFiles(), ParseFreeHandSession)
}

type freehandSessionMeta struct {
	ID          string `json:"id"`
	CWD         string `json:"cwd"`
	Project     string `json:"project"`
	Title       string `json:"title"`
	Created     string `json:"created"`
	Interactive *bool  `json:"interactive"`
}

type freehandTranscriptItem struct {
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	Timestamp string          `json:"timestamp"`
	Created   string          `json:"created"`
	Time      string          `json:"time"`
}

// stripFreeHandContext removes leading <context>...</context> wrapper blocks
// from FreeHand user turns before snippet/lexical indexing.
func stripFreeHandContext(s string) string {
	out := strings.TrimSpace(s)
	for strings.HasPrefix(out, "<context>") {
		end := strings.Index(out, "</context>")
		if end < 0 {
			break
		}
		out = strings.TrimSpace(out[end+len("</context>"):])
	}
	return out
}

func decodeFreeHandContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
		return ""
	}
	if trimmed[0] == '[' {
		var blocks []json.RawMessage
		if err := json.Unmarshal(trimmed, &blocks); err == nil {
			parts := make([]string, 0, len(blocks))
			for _, b := range blocks {
				var text string
				if json.Unmarshal(b, &text) != nil {
					var block struct {
						Text string `json:"text"`
					}
					if json.Unmarshal(b, &block) == nil {
						text = block.Text
					}
				}
				if t := strings.TrimSpace(text); t != "" {
					parts = append(parts, t)
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func readFreeHandMeta(dir string) freehandSessionMeta {
	var meta freehandSessionMeta
	if b, err := os.ReadFile(filepath.Join(dir, "session.json")); err == nil {
		_ = json.Unmarshal(trimBOM(b), &meta)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".state", "meta.json")); err == nil {
		var state freehandSessionMeta
		if json.Unmarshal(trimBOM(b), &state) == nil {
			if meta.ID == "" {
				meta.ID = state.ID
			}
			if meta.CWD == "" {
				meta.CWD = state.CWD
			}
			if meta.Project == "" {
				meta.Project = state.Project
			}
			if meta.Title == "" {
				meta.Title = state.Title
			}
			if meta.Created == "" {
				meta.Created = state.Created
			}
		}
	}
	return meta
}

func parseFreeHandTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ParseFreeHandSession parses one FreeHand transcript.json (or messages.json fallback)
// alongside its companion session.json and .state/meta.json.
func ParseFreeHandSession(path string) ([]model.Session, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(trimBOM(raw))
	if len(trimmed) == 0 {
		return nil, nil
	}

	var items []freehandTranscriptItem
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
	case '{':
		var env struct {
			Items    []freehandTranscriptItem `json:"items"`
			Messages []freehandTranscriptItem `json:"messages"`
		}
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil, err
		}
		items = env.Items
		if len(items) == 0 {
			items = env.Messages
		}
	default:
		return nil, nil
	}

	dir := filepath.Dir(path)
	meta := readFreeHandMeta(dir)
	id := strings.TrimSpace(meta.ID)
	if id == "" {
		id = filepath.Base(dir)
	}
	if id == "" || id == "." {
		return nil, nil
	}

	started := parseFreeHandTimestamp(meta.Created)
	var earliest, updated time.Time
	var msgs []model.Message
	for _, item := range items {
		role := strings.ToLower(strings.TrimSpace(item.Role))
		if role == "" {
			continue
		}
		text := decodeFreeHandContent(item.Content)
		if role == "user" {
			text = stripFreeHandContext(text)
		} else {
			text = strings.TrimSpace(text)
		}
		if text == "" {
			continue
		}
		ts := parseFreeHandTimestamp(firstNonEmpty(item.Timestamp, item.Time, item.Created))
		if !ts.IsZero() {
			if earliest.IsZero() || ts.Before(earliest) {
				earliest = ts
			}
			if updated.IsZero() || ts.After(updated) {
				updated = ts
			}
		}
		msgs = append(msgs, model.Message{
			Role: role,
			Time: ts,
			Text: text,
		})
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	if started.IsZero() {
		started = earliest
	}

	if fi, err := os.Stat(path); err == nil {
		if started.IsZero() {
			started = fi.ModTime()
		}
		if updated.IsZero() {
			updated = fi.ModTime()
		}
	}
	if updated.IsZero() {
		updated = started
	}

	cwd := strings.TrimSpace(meta.CWD)
	project := strings.TrimSpace(meta.Project)
	if project == "" && cwd != "" {
		project = filepath.Base(filepath.Clean(cwd))
	}
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		for _, m := range msgs {
			if m.Role == "user" && m.Text != "" {
				title = m.Text
				break
			}
		}
		if title == "" {
			title = msgs[0].Text
		}
		title = utf8cut.Bytes(title, 120)
	}

	return []model.Session{{
		ID:       id,
		Harness:  "freehand",
		Path:     path,
		Project:  project,
		Started:  started,
		Updated:  updated,
		Title:    title,
		Messages: msgs,
	}}, nil
}
