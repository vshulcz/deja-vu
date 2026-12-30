package sources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// AmpConfigDir is where Amp keeps settings.json and its system plugins. Amp
// uses the XDG path on every platform — `amp --help` names
// ~/.config/amp/settings.json on macOS too — and honours AMP_SETTINGS_FILE for
// the settings file itself.
func AmpConfigDir() string {
	base := filepath.Join(Home(), ".config")
	if p := ospaths.XDGConfigHome(); p != "" {
		base = p
	}
	return filepath.Join(base, "amp")
}

// AmpSettingsFile is the file Amp reads its settings from, including the
// amp.mcpServers block. AMP_SETTINGS_FILE moves it, and Amp itself respects
// that variable, so an install has to follow it or write to a file nothing
// reads.
func AmpSettingsFile() string {
	if p := os.Getenv("AMP_SETTINGS_FILE"); p != "" {
		return filepath.Clean(p)
	}
	return filepath.Join(AmpConfigDir(), "settings.json")
}

// AmpRoot returns Amp's thread store root, overridable by deja without
// changing Amp's own environment.
func AmpRoot() string {
	return filepath.Clean(EnvPath("DEJA_AMP_ROOT", filepath.Join(ampDataHome(), "threads")))
}

func ampDataHome() string {
	if p := ospaths.XDGDataHome(); p != "" {
		return filepath.Join(p, "amp")
	}
	return filepath.Join(Home(), ".local", "share", "amp")
}

// AmpThreadsServerSide reports a machine that runs Amp and has no thread file
// to read. Amp builds from 0.0.1774963753 (2026-03-31) on keep threads on
// ampcode.com and use the data directory only for bin, logs and pids, so the
// directory without threads is the current client, not an unused one. Reading
// them needs `amp threads export` and a login, which deja does not do (#4355).
func AmpThreadsServerSide() bool {
	if os.Getenv("DEJA_AMP_ROOT") != "" || len(AmpThreadFiles()) > 0 {
		return false
	}
	fi, err := os.Stat(ampDataHome())
	return err == nil && fi.IsDir()
}

// AmpThreadFiles lists Amp's one-thread-per-JSON files.
func AmpThreadFiles() []string {
	return walkFiles(AmpRoot(), func(p string) bool {
		return strings.EqualFold(filepath.Ext(p), ".json")
	})
}

// LoadAmp loads every readable Amp thread.
func LoadAmp() []model.Session {
	return parseFiles(AmpThreadFiles(), ParseAmpFile)
}

type ampThread struct {
	ID      string      `json:"id"`
	Title   string      `json:"title"`
	Created json.Number `json:"created"`
	Env     struct {
		Initial struct {
			Trees []struct {
				URI string `json:"uri"`
			} `json:"trees"`
		} `json:"initial"`
	} `json:"env"`
	Messages []ampMessage `json:"messages"`
}

type ampMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	// Either shape, epoch or ISO: a type the struct did not expect failed
	// the whole thread, and these times are optional.
	Meta struct {
		SentAt any `json:"sentAt"`
	} `json:"meta"`
	Usage struct {
		Timestamp any `json:"timestamp"`
	} `json:"usage"`
}

// ampDialect is Amp's tool vocabulary, read off the 0.0.1774959077 bundle: the
// shell is Bash and takes `cmd`, the file tools take `path`, edit_file replaces
// old_str with new_str and create_file writes `content` (#4356). Some models
// get shell_command {command, workdir} in place of Bash, and apply_patch
// {patchText} beside edit_file; ampPatchRecords reads the patch (#4527).
var ampDialect = toolDialect{
	pathKey: "path",
	pathTools: map[string]bool{
		"Read": true, "read_file": true, "edit_file": true, "create_file": true, "undo_edit": true,
	},
	shellTool:     "Bash",
	shellTools:    map[string]bool{"Bash": true, "shell_command": true},
	commandKey:    "cmd",
	commandKeyAlt: "command",
	editTools:     map[string]bool{"edit_file": true, "create_file": true},
	oldKey:        "old_str",
	newKey:        "new_str",
}

// ParseAmpFile parses one Amp thread. A user turn carries meta.sentAt and an
// assistant turn usage.timestamp; a turn with neither, such as one holding only
// tool results, takes the time of the turn before it, and the first one the
// thread's created time.
func ParseAmpFile(path string) ([]model.Session, error) {
	body, err := readJSONFile(path)
	if err != nil {
		return nil, err
	}
	var thread ampThread
	// readJSONFile has already dropped a leading UTF-8 BOM.
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&thread); err != nil {
		return nil, fmt.Errorf("decode Amp thread %s: %w", path, err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("decode Amp thread %s: trailing data", path)
		}
		return nil, fmt.Errorf("decode Amp thread %s: trailing data: %w", path, err)
	}
	if thread.ID == "" {
		return nil, fmt.Errorf("decode Amp thread %s: missing id", path)
	}
	created := parseTimeAny(thread.Created)
	if created.IsZero() {
		return nil, fmt.Errorf("decode Amp thread %s: invalid created timestamp", path)
	}

	project := thread.Title
	if len(thread.Env.Initial.Trees) > 0 {
		project = ampProject(thread.Env.Initial.Trees[0].URI, project)
	}
	session := model.Session{
		ID:      thread.ID,
		Harness: "amp",
		Project: projectName(project),
		Path:    path,
		Title:   thread.Title,
		Started: created,
		Updated: created,
	}
	cwd := ""
	if len(thread.Env.Initial.Trees) > 0 {
		cwd = ampProject(thread.Env.Initial.Trees[0].URI, "")
	}
	failed := ampFailedCalls(thread.Messages)
	ts := created
	exits := commandExits{}
	for _, item := range thread.Messages {
		if item.Role != "user" && item.Role != "assistant" {
			continue
		}
		if t := parseTimeAny(item.Meta.SentAt); !t.IsZero() {
			ts = t
		} else if t := parseTimeAny(item.Usage.Timestamp); !t.IsZero() {
			ts = t
		}
		if texts := ampContentTexts(item.Content); len(texts) > 0 {
			session.Touch(ts)
			session.Messages = append(session.Messages, model.Message{
				Role: item.Role,
				Text: strings.Join(texts, "\n"),
				Time: ts,
			})
		}
		from := len(session.Messages)
		for _, rec := range ampWorkRecords(item.Content, failed, ts) {
			session.Touch(ts)
			session.Messages = append(session.Messages, rec)
		}
		for _, rec := range ampPatchRecords(item.Content, failed, cwd, ts) {
			session.Touch(ts)
			session.Messages = append(session.Messages, rec)
		}
		ampJoinExits(session.Messages, from, item.Content, exits)
	}
	if len(session.Messages) == 0 {
		return nil, nil
	}
	return []model.Session{session}, nil
}

// ampWorkRecords turns one message's tool blocks into work records: the files
// a call named, the span an edit replaced and what it wrote, the command it
// ran, and what a run printed.
func ampWorkRecords(raw json.RawMessage, failed map[string]bool, ts time.Time) []model.Message {
	var blocks []any
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var out []model.Message
	if IndexToolPaths() {
		if p := toolPathsIn(blocks, ampDialect); p != "" {
			out = append(out, model.Message{Role: RoleFiles, Text: p, Time: ts})
		}
	}
	// An edit or file the run did not finish changed nothing (#4527); its
	// path and command stay, as for any call made.
	changed := make([]any, 0, len(blocks))
	for _, it := range blocks {
		if m, ok := it.(map[string]any); !ok || !failed[str(m["id"])] {
			changed = append(changed, it)
		}
	}
	if IndexWrites() {
		for _, w := range wroteRecordsIn(changed, ampDialect) {
			out = append(out, model.Message{Role: RoleWrote, Text: w, Time: ts})
		}
	}
	if IndexEdits() {
		for _, span := range editSpansIn(changed, ampDialect) {
			out = append(out, model.Message{Role: RoleEdit, Text: span, Time: ts})
		}
	}
	if IndexCommands() {
		for _, cmd := range commandsIn(blocks, ampDialect) {
			out = append(out, model.Message{Role: RoleCommand, Text: cmd, Time: ts})
		}
	}
	if IndexToolOutput() {
		for _, body := range ampToolResults(blocks) {
			out = append(out, model.Message{Role: RoleToolOutput, Text: capParsedMessage(body), Time: ts})
		}
	}
	return out
}

// ampPatchRecords reads the apply_patch calls in one message through the shared
// applyPatch: the files the patch names, relative ones under the thread's
// workspace as Amp resolves them, and the lines it removed and added. A call
// whose run ended in error, was rejected or was cancelled changed nothing
// (#4527).
func ampPatchRecords(raw json.RawMessage, failed map[string]bool, cwd string, ts time.Time) []model.Message {
	if !bytes.Contains(raw, []byte(`"apply_patch"`)) {
		return nil
	}
	var blocks []any
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var out []model.Message
	for _, it := range blocks {
		if m, ok := it.(map[string]any); ok && failed[str(m["id"])] {
			continue
		}
		for _, patch := range applyPatchInputs([]any{it}, ampDialect) {
			out = append(out, applyPatchRecords(patch, func(p string) string { return resolveToolPath(p, cwd) }, ts)...)
		}
	}
	return out
}

// ampFailedCalls is the id of every call whose run did not finish done. Amp's
// terminal states are done, error, rejected-by-user and cancelled; the result
// arrives in the message after the call.
func ampFailedCalls(msgs []ampMessage) map[string]bool {
	out := map[string]bool{}
	for _, item := range msgs {
		if !bytes.Contains(item.Content, []byte(`"tool_result"`)) {
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			ID   string `json:"toolUseID"`
			Run  struct {
				Status string `json:"status"`
			} `json:"run"`
		}
		_ = json.Unmarshal(item.Content, &blocks)
		for _, b := range blocks {
			switch b.Run.Status {
			case "error", "rejected-by-user", "cancelled":
				out[b.ID] = true
			}
		}
	}
	return out
}

// ampToolResults reads what each run printed. A tool_result holds a run, not
// content: {status, result} where a Bash result is {output, exitCode}, and a
// failed run carries an error instead.
func ampToolResults(blocks []any) []string {
	var out []string
	for _, it := range blocks {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t != "tool_result" {
			continue
		}
		run, _ := m["run"].(map[string]any)
		var body string
		switch r := run["result"].(type) {
		case string:
			body = r
		case map[string]any:
			body, _ = r["output"].(string)
		}
		if body == "" {
			switch e := run["error"].(type) {
			case string:
				body = e
			case map[string]any:
				body, _ = e["message"].(string)
			}
		}
		if body = strings.TrimSpace(body); body != "" {
			out = append(out, body)
		}
	}
	return out
}

// ampJoinExits notes the commands a message's tool calls appended from index
// from on, and stamps those its tool results report on. A finished run's
// result is {output, exitCode}, in the user message after the call; Amp
// writes -1 when the process gave it no code, which says nothing (#4530).
func ampJoinExits(msgs []model.Message, from int, raw json.RawMessage, exits commandExits) {
	if !IndexCommands() || !bytes.Contains(raw, []byte(`"tool_`)) {
		return
	}
	var blocks []any
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	exits.note(msgs, from, commandCallsIn(blocks, ampDialect))
	for _, it := range blocks {
		m, _ := it.(map[string]any)
		run, _ := m["run"].(map[string]any)
		if m["type"] != "tool_result" || run["status"] != "done" {
			continue
		}
		res, _ := run["result"].(map[string]any)
		if code, ok := piExitCode(res["exitCode"]); ok && code >= 0 {
			exits.stamp(msgs, str(m["toolUseID"]), "", code)
		}
	}
}

// ampContentTexts is the text of one turn's content: the text blocks of a
// block array, or the content itself when it is a plain JSON string.
func ampContentTexts(raw json.RawMessage) []string {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		if plain == "" {
			return nil
		}
		return []string{plain}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var texts []string
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return texts
}

// ampProject is the folder a workspace file:// URI names, read through
// fileURIPath: file:///C:/work is C:\work and a UNC share,
// file://server/share/repo, keeps its host as \\server\share\repo (both
// with forward slashes off Windows). Anything else is fallback.
func ampProject(uri, fallback string) string {
	p, ok := fileURIPath(uri)
	if !ok {
		return fallback
	}
	if strings.HasPrefix(p, "//") || (len(p) >= 2 && isDriveSegment(p[:2])) {
		return filepath.FromSlash(p)
	}
	return p
}
