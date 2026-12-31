package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/proc"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// `deja delete <id>` erases a session everywhere: its agent's files, and
// then deja's own copy, the way `deja forget --session` drops it. forget alone
// is the other half: out of deja, still in the agent. There is no undo, so the
// person confirms, and what counts as one session on disk is decided
// narrowly, because a wrong answer erases someone's data: every path removed
// carries the session's id in its own name, a database or a shared history
// file is never touched (only a database named by the session alone), and a directory goes only when every other indexed
// session inside it is one of its own (Claude's subagents, Kimi's agents).

// deletable are the agents whose session files were checked to be what the
// agent itself lists sessions from, so removing them takes the session out of
// the agent. VS Code extensions keep their
// chat index in VS Code's own state, Aider keeps a project's whole history in
// one file, Amp's threads live on its servers.
var deletable = map[string]bool{
	"claude": true, "codex": true, "gemini": true, "qwen": true, "gigacode": true, "qoder": true, "copilot": true,
	"cline": true, "cursor": true, "kimi": true, "grok": true, "deepseek": true,
	"pi": true, "senpi": true, "openclaw": true, "antigravity": true, "ante": true,
}

var (
	errNotDeletable  = errors.New("not checked")
	errNotFileBacked = errors.New("not a file of its own")
	errInEditor      = errors.New("in the editor's storage")
	errSubagent      = errors.New("a subagent of another session")
)

// deletableRefusal says why a session stays, and what to do instead. It opens
// with the agent: the CLI prints the program's own name before the message, so
// starting with it read `deja: deja can't delete Continue sessions yet` (#5654).
func deletableRefusal(harness string) error {
	if harness == "deja" {
		return errors.New("this is a deja note, not an agent's session; `deja forget --session <id>` removes it")
	}
	return fmt.Errorf("%s sessions can't be deleted yet: deja has not checked how %s lists them", agentName(harness), agentName(harness))
}

// deleteTakes names the agents delete erases a session from — the sessions in
// files of their own, then the ones whose own command takes the id — for the
// help page to list. Written from the two maps, so an agent added to either is
// named in help without a second edit, and the page stops describing which
// agents qualify instead of saying them (#5654).
func deleteTakes() []string {
	names := make([]string, 0, len(deletable)+len(cliStores))
	for h := range deletable {
		names = append(names, agentName(h))
	}
	for h := range cliStores {
		names = append(names, agentName(h))
	}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return names
}

// recentlyWritten is how fresh a file has to be for deja to take it as a
// session still running: hooks stamp the sessions they see, and the agents
// without hooks are caught by the clock.
const recentlyWritten = 5 * time.Minute

// namesSession says the base name of p carries the session's id, or the
// eight-character prefix Gemini files a chat under.
func namesSession(p, id string) bool {
	b := filepath.Base(p)
	if strings.Contains(b, id) {
		return true
	}
	return len(id) >= 8 && strings.Contains(b, id[:8])
}

// ownStore is a store named by the session alone, Antigravity's
// conversations/<id>.db with its -wal and -shm, or <id>.pb.
func ownStore(p, id string) bool {
	return strings.HasPrefix(filepath.Base(p), id+".db")
}

// sharedStore is a file that holds many sessions however few are indexed.
func sharedStore(p string) bool {
	low := strings.ToLower(filepath.Base(p))
	for _, ext := range []string{".db", ".sqlite", ".sqlite3", ".vscdb", ".db-wal", ".db-shm"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return low == "history.jsonl"
}

// deletableFiles is what one session is on disk. others is every indexed
// session; an empty list is refused, since the check against it is the
// guard that keeps another session from going along.
func deletableFiles(s model.Session, others []model.Session) ([]string, error) {
	if !deletable[s.Harness] {
		return nil, errNotDeletable
	}
	if s.Path == "" {
		return nil, errNotDeletable
	}
	if strings.Contains(filepath.ToSlash(s.Path), "/globalStorage/") {
		return nil, errInEditor
	}
	if len(s.ID) < 8 || filepath.Base(s.ID) != s.ID || strings.ContainsAny(s.ID, `/\*?[`) {
		return nil, fmt.Errorf("session id %q is too short to tell its files apart", s.ID)
	}
	if len(others) == 0 {
		return nil, errors.New("deja could not read its index, and deletes nothing it cannot check against it")
	}
	fi, err := os.Lstat(s.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !fi.Mode().IsRegular() || sharedStore(s.Path) {
		return nil, errNotFileBacked
	}
	files := make([]string, 0, 2)
	switch root := sessionDir(s); {
	case root != "":
		files = append(files, root)
	case namesSession(s.Path, s.ID):
		files = append(files, s.Path)
		// Claude Code keeps subagent runs and large tool results in <id>/.
		if side := strings.TrimSuffix(s.Path, filepath.Ext(s.Path)); filepath.Base(side) == s.ID {
			if fi, err := os.Lstat(side); err == nil && fi.IsDir() {
				files = append(files, side)
			}
		}
	default:
		if s.Parent != "" {
			return nil, errSubagent
		}
		return nil, errNotFileBacked
	}
	files = append(files, companions(s)...)
	for _, f := range files {
		if !namesSession(f, s.ID) || (sharedStore(f) && !ownStore(f, s.ID)) {
			return nil, fmt.Errorf("%s does not belong to session %s alone, so deja does not delete it", f, digest.Short(s.ID))
		}
		for _, o := range others {
			if o.Path == s.Path && o.ID == s.ID && o.Harness == s.Harness {
				continue
			}
			if o.Path == f {
				return nil, fmt.Errorf("%s also holds another session, so deja does not delete it", f)
			}
			// Inside a directory named by this session, another session is
			// one of its own: a subagent, a spawned agent.
			if strings.HasPrefix(o.Path, f+string(filepath.Separator)) && !childOf(o, s) {
				return nil, fmt.Errorf("%s also holds session %s, so deja does not delete it", f, digest.Short(o.ID))
			}
		}
	}
	return existing(files), nil
}

// refuseFresh takes a file written in the last minutes for a session still
// running.
func refuseFresh(s model.Session, files []string) error {
	for _, f := range files {
		if fresh(f, time.Now()) {
			return fmt.Errorf("session %s was written in the last %d minutes; if it is still running, end it first", digest.Short(s.ID), int(recentlyWritten.Minutes()))
		}
	}
	return nil
}

// childOf says o was spawned by s, by the session's own record or by living
// under a directory named by s's id.
func childOf(o, s model.Session) bool {
	if o.Parent == s.ID {
		return true
	}
	for d := filepath.Dir(o.Path); d != filepath.Dir(d); d = filepath.Dir(d) {
		if dirOfSession(filepath.Base(d), s.ID) {
			return true
		}
	}
	return false
}

// dirOfSession says a directory is named for the session alone: the id, or
// dsh's session-<id>. A name that only contains the id is not enough: Claude
// files a session run in /work/<id> under the project directory -work-<id>,
// next to every other session of that project.
func dirOfSession(base, id string) bool {
	return base == id || base == "session-"+id || base == "session_"+id
}

func fresh(p string, now time.Time) bool {
	recent := false
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || recent {
			return nil //nolint:nilerr // unreadable entries are skipped
		}
		if info, err := d.Info(); err == nil && now.Sub(info.ModTime()) < recentlyWritten {
			recent = true
		}
		return nil
	})
	return recent
}

// sessionDir is the highest directory above the transcript named for the
// session alone, or "", stopping at the home directory.
func sessionDir(s model.Session) string {
	home, _ := os.UserHomeDir()
	found := ""
	for d := filepath.Dir(s.Path); d != filepath.Dir(d) && d != home; d = filepath.Dir(d) {
		if dirOfSession(filepath.Base(d), s.ID) {
			found = d
		}
	}
	return found
}

// companions are the other places an agent keeps the same session, each
// named by the session's id. Removing only the transcript deja reads would
// leave the agent listing it: Cursor's CLI keeps the conversation in
// chats/<hash>/<id>/store.db and the transcript is a copy, Antigravity keeps
// it in conversations/<id>.db beside brain/<id>, and Codex compresses a
// week-old rollout or archives it.
//
// The id is interpolated into paths and glob patterns, so one that could
// escape the session's own directory or widen a glob names no companions.
func companions(s model.Session) []string {
	if !safeCompanionID(s.ID) {
		return nil
	}
	var out []string
	switch s.Harness {
	case "codex":
		for _, root := range sources.CodexRoots() {
			for _, pattern := range []string{
				"sessions/*/*/*/rollout-*" + s.ID + ".jsonl*",
				"archived_sessions/rollout-*" + s.ID + ".jsonl*",
			} {
				for _, p := range globUnder(root, pattern) {
					if p != s.Path {
						out = append(out, p)
					}
				}
			}
		}
	case "qwen", "gigacode":
		// Sub-agent logs sit beside chats/, in subagents/<id>/.
		if chats := filepath.Dir(s.Path); filepath.Base(chats) == "chats" {
			out = []string{filepath.Join(filepath.Dir(chats), "subagents", s.ID)}
		}
	case "cursor":
		out = globUnder(sources.CursorCLIRoot(), "chats/*/"+s.ID)
	case "antigravity":
		if root := sessionDir(s); filepath.Base(filepath.Dir(root)) == "brain" {
			// The conversation database is the session's own, named by its id.
			ag := filepath.Dir(filepath.Dir(root))
			base := filepath.Join(ag, "conversations", s.ID)
			out = []string{base + ".db", base + ".db-shm", base + ".db-wal", base + ".pb",
				filepath.Join(ag, "annotations", s.ID+".pbtxt"), filepath.Join(ag, "implicit", s.ID+".pb")}
		}
	}
	return out
}

// safeCompanionID reports whether id can name companion files: not empty,
// no glob metacharacters, no path separators and no parent references, as
// codexRolloutExists requires.
func safeCompanionID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `*?[]\/`) && !strings.Contains(id, "..")
}

// globUnder matches pattern (slash-separated, relative) below root and
// returns absolute paths. Matching against the relative pattern keeps a
// root containing [ or ] from being read as a glob and failing silently.
func globUnder(root, pattern string) []string {
	rel, err := fs.Glob(os.DirFS(root), pattern)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(rel))
	for _, r := range rel {
		out = append(out, filepath.Join(root, filepath.FromSlash(r)))
	}
	return out
}

func existing(paths []string) []string {
	var out []string
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// eraseSession removes a session from its agent. It does not touch deja's
// index; the caller forgets the session there once this succeeds.
func eraseSession(dir string, s model.Session, others []model.Session) ([]string, error) {
	if liveSessionIDs(dir)[s.ID] {
		return nil, fmt.Errorf("session %s is running right now; end it first", digest.Short(s.ID))
	}
	if c, ok := cliStores[s.Harness]; ok {
		if _, err := exec.LookPath(c.bin); err != nil {
			return nil, fmt.Errorf("deleting a %s session goes through its own command, and %s is not on PATH", agentName(s.Harness), c.bin)
		}
		if err := c.run("session", "delete", s.ID); err != nil {
			return nil, err
		}
		return []string{c.bin + " session " + s.ID}, nil
	}
	files, err := sessionFiles(s, others)
	if err != nil {
		return nil, err
	}
	if err := refuseFresh(s, files); err != nil {
		return nil, err
	}
	// The first path is the transcript or its session directory. Remove it
	// last so a failed companion removal leaves the transcript for a retry.
	for i, f := range slices.Concat(files[1:], files[:1]) {
		if err := os.RemoveAll(f); err != nil {
			if i > 0 {
				err = fmt.Errorf("%w (some files may already be gone)", err)
			}
			return nil, fmt.Errorf("could not remove %s: %w", f, err)
		}
	}
	return files, nil
}

// sessionFiles is deletableFiles with its refusals said for a person.
func sessionFiles(s model.Session, others []model.Session) ([]string, error) {
	files, err := deletableFiles(s, others)
	switch {
	case errors.Is(err, errNotDeletable):
		return nil, deletableRefusal(s.Harness)
	case errors.Is(err, errSubagent):
		return nil, fmt.Errorf("this is a subagent run inside session %s; it goes when that session is deleted", digest.Short(s.Parent))
	case errors.Is(err, errInEditor):
		return nil, fmt.Errorf("%s keeps this session in the editor's own storage, so deja does not delete it", agentName(s.Harness))
	case errors.Is(err, errNotFileBacked):
		return nil, fmt.Errorf("%s keeps this session in a file it shares with others, so deja does not delete it", agentName(s.Harness))
	case err != nil:
		return nil, err
	case len(files) == 0:
		return nil, fmt.Errorf("session %s is already gone from %s; `deja forget --session %s` drops deja's copy", digest.Short(s.ID), agentName(s.Harness), digest.Short(s.ID))
	}
	return files, nil
}

// cliStore is an agent whose sessions live in its own database and that has a
// command to delete one: opencode. goose's remove needs its server running,
// and Hermes and Zed are left to their own tools.
type cliStore struct{ bin string }

var cliStores = map[string]cliStore{"opencode": {"opencode"}, "mimo": {"mimo"}}

var cliStoreTimeout = 30 * time.Second

func (c cliStore) run(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), cliStoreTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, c.bin, args...)
	var stderr strings.Builder
	cmd.Stdout = io.Discard
	cmd.Stderr = &stderr
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s %s: %w %s", c.bin, strings.Join(args, " "), ctx.Err(), strings.TrimSpace(stderr.String()))
		}
		return fmt.Errorf("%s %s: %w %s", c.bin, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

var deleteFlags = []string{"--dry-run", "--yes", "--session", "--sessions-from", "--defer-rebuild", "--json"}

type deleteTarget struct {
	sel   string
	s     model.Session
	files []string
}

func runDelete(dir string, args []string, w io.Writer) error {
	return runDeleteIn(dir, args, os.Stdin, w)
}

type deleteArgs struct {
	dry          bool
	yes          bool
	deferRebuild bool
	jsonOut      bool
	prefixes     []string
}

func parseDeleteArgsIn(dir string, args []string, in io.Reader) (deleteArgs, error) {
	var o deleteArgs
	sessionsFromSeen := false
	args = splitKnownValueFlags(args, "--session", "--sessions-from")
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--dry-run":
			o.dry = true
		case "--yes":
			o.yes = true
		case "--defer-rebuild":
			o.deferRebuild = true
		case "--json":
			o.jsonOut = true
		case "--session":
			if i+1 >= len(args) {
				return o, errors.New("delete: --session needs a value")
			}
			i++
			sel, serr := parseSessionSelector(args[i])
			if serr != nil {
				return o, idPrefixNeeded(dir, "delete needs a session id prefix", "delete needs a session id prefix (see `deja last`)")
			}
			o.prefixes = append(o.prefixes, sel.Clean)
		case "--sessions-from":
			if sessionsFromSeen {
				return o, errors.New("delete: --sessions-from specified twice")
			}
			sessionsFromSeen = true
			// A blank value must be refused like `deja forget` refuses its own, not passed to
			// os.Open as a path (#6397)
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return o, errors.New("delete: --sessions-from needs a value")
			}
			i++
			sels, err := readSelectorsFrom("delete", args[i], in)
			if err != nil {
				return o, err
			}
			o.prefixes = append(o.prefixes, sels...)
		default:
			if strings.HasPrefix(a, "-") {
				return o, unknownFlag("delete", a, deleteFlags)
			}
			sel, serr := parseSessionSelector(a)
			if serr != nil {
				return o, idPrefixNeeded(dir, "delete needs a session id prefix", "delete needs a session id prefix (see `deja last`)")
			}
			o.prefixes = append(o.prefixes, sel.Clean)
		}
	}
	return o, nil
}

func runDeleteIn(dir string, args []string, in io.Reader, w io.Writer) error {
	o, perr := parseDeleteArgsIn(dir, args, in)
	if perr != nil {
		return perr
	}
	dry, yes, deferRebuild, jsonOut := o.dry, o.yes, o.deferRebuild, o.jsonOut
	prefixes := o.prefixes
	if len(prefixes) == 0 {
		return idPrefixNeeded(dir, "delete needs a session id prefix", "delete needs a session id prefix (see `deja last`)")
	}
	if err := ensureForCLIRead(dir); err != nil {
		return err
	}
	all, _, err := index.RecentMatchingCounted(dir, 0, search.Options{})
	if err != nil {
		return err
	}
	var targets []deleteTarget
	var notFound []forgetJSONEntry
	seenKeys := map[string]bool{}
	for _, prefix := range prefixes {
		if n := index.PrefixMatches(dir, prefix); n > 1 {
			return fmt.Errorf("%d sessions match %q — delete erases one; use a longer prefix (`deja last` prints ids whole)", n, prefix)
		}
		s, ok, err := index.FindByPrefix(dir, prefix)
		if err != nil {
			return err
		}
		if !ok {
			if jsonOut {
				notFound = append(notFound, forgetJSONEntry{ID: prefix, Status: "not_found"})
				continue
			}
			return noSessionMatches(dir, prefix)
		}
		if !sessionIDStartsWith(s, prefix) {
			return fmt.Errorf("%q is not the start of a session id; delete takes the id as `deja last` prints it", prefix)
		}
		if seenKeys[s.Key()] {
			continue
		}
		seenKeys[s.Key()] = true
		var files []string
		if c, ok := cliStores[s.Harness]; ok {
			files = []string{"(through " + c.bin + " session delete)"}
		} else if files, err = sessionFiles(s, all); err != nil {
			return err
		}
		targets = append(targets, deleteTarget{sel: prefix, s: s, files: files})
	}
	if len(targets) == 0 {
		if jsonOut {
			return writeDeleteJSON(w, dry, deferRebuild, nil, notFound)
		}
		return noSessionMatches(dir, prefixes[0])
	}
	if !jsonOut {
		for _, t := range targets {
			fmt.Fprintf(w, "%s session %s: %s\n", agentName(t.s.Harness), digest.Short(t.s.ID), t.s.Title)
			for _, f := range t.files {
				fmt.Fprintf(w, "  %s\n", f)
			}
		}
	}
	if dry {
		if jsonOut {
			return writeDeleteJSON(w, true, deferRebuild, targets, notFound)
		}
		fmt.Fprintln(w, "dry run: nothing removed; without --dry-run these go, and deja's copy with them")
		return nil
	}
	live := liveSessionIDs(dir)
	for _, t := range targets {
		if live[t.s.ID] {
			return fmt.Errorf("session %s is running right now; end it first", digest.Short(t.s.ID))
		}
		if err := refuseFresh(t.s, t.files); err != nil {
			return err
		}
	}
	if !yes {
		if !isTerminalReader(in) {
			return errors.New("delete cannot be undone; run it at a terminal to confirm, or add --yes")
		}
		if len(targets) == 1 {
			fmt.Fprint(w, "erase it from "+agentName(targets[0].s.Harness)+" and from deja? this cannot be undone [y/N] ")
		} else {
			fmt.Fprintf(w, "erase %d sessions from their agents and from deja? this cannot be undone [y/N] ", len(targets))
		}
		var ans string
		_, _ = fmt.Fscanln(in, &ans)
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			fmt.Fprintln(w, "kept")
			return nil
		}
	}
	erasedKeys := make([]string, 0, len(targets))
	for _, t := range targets {
		if _, err := eraseSession(dir, t.s, all); err != nil {
			if len(erasedKeys) > 0 {
				_ = forgetErasedMany(dir, erasedKeys, deferRebuild)
			}
			return err
		}
		erasedKeys = append(erasedKeys, t.s.Key())
	}
	if err := forgetErasedMany(dir, erasedKeys, deferRebuild); err != nil {
		if len(targets) == 1 {
			return fmt.Errorf("removed from %s, but deja still holds a copy: %w — `deja forget --session %s` drops it", agentName(targets[0].s.Harness), err, digest.Short(targets[0].s.ID))
		}
		return fmt.Errorf("removed from agents, but deja still holds copies: %w — `deja forget` drops them", err)
	}
	if jsonOut {
		return writeDeleteJSON(w, false, deferRebuild, targets, notFound)
	}
	for _, t := range targets {
		fmt.Fprintf(w, "erased %s from %s and from deja\n", digest.Short(t.s.ID), agentName(t.s.Harness))
	}
	if deferRebuild {
		fmt.Fprintln(w, "rebuild deferred — index records remain on disk until the next rebuild; excluded from search and recall")
	}
	return nil
}

type deleteJSONPayload struct {
	SchemaVersion int               `json:"schema_version"`
	Sessions      int               `json:"sessions"`
	Tombstones    int               `json:"tombstones"`
	Deferred      bool              `json:"deferred,omitempty"`
	DryRun        bool              `json:"dry_run,omitempty"`
	Results       []forgetJSONEntry `json:"results,omitempty"`
}

func writeDeleteJSON(w io.Writer, dry, deferRebuild bool, targets []deleteTarget, notFound []forgetJSONEntry) error {
	status := "erased"
	if dry {
		status = "dry_run"
	} else if deferRebuild {
		status = "tombstoned"
	}
	entries := make([]forgetJSONEntry, 0, len(targets)+len(notFound))
	for _, t := range targets {
		entries = append(entries, forgetJSONEntry{ID: t.sel, Key: t.s.Key(), Status: status})
	}
	entries = append(entries, notFound...)
	tombstones := len(targets)
	if dry {
		tombstones = 0
	}
	payload := deleteJSONPayload{
		SchemaVersion: jsonout.Version,
		Sessions:      len(targets),
		Tombstones:    tombstones,
		Deferred:      deferRebuild && !dry && len(targets) > 0,
		DryRun:        dry,
		Results:       entries,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

func sessionIDStartsWith(s model.Session, p string) bool {
	if idStartsWith(s.ID, p) {
		return true
	}
	if h, id, ok := strings.Cut(p, ":"); ok && id != "" && strings.EqualFold(s.Harness, h) {
		return idStartsWith(s.ID, id)
	}
	return false
}

func idStartsWith(id, p string) bool {
	if head, tail, ok := strings.Cut(p, "…"); ok {
		return strings.HasPrefix(id, head) && strings.HasSuffix(id, tail)
	}
	return strings.HasPrefix(id, p)
}

func forgetErasedMany(dir string, ids []string, deferRebuild bool) error {
	args := make([]string, 0, 2*len(ids)+1)
	for _, id := range ids {
		args = append(args, "--session", id)
	}
	if deferRebuild {
		args = append(args, "--defer-rebuild")
	}
	return runForgetIn(dir, args, nil, io.Discard)
}

func isTerminalReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
