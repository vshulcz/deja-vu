package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// projectForEcho is how a project name is written back to whoever named it.
// The value is theirs and reaches a terminal or a model unchanged otherwise:
// an escape byte recoloured the confirmation and a carriage return rewound it,
// and a 5000-character name printed whole. The listing surfaces have bounded
// both since #1090; this is the same bound on the line that says a note was
// stored (#1792).
func projectForEcho(project string) string {
	out := neutralizeFrameMarkers(safeForStatusline(project, mcpResourceNameMax))
	// A name of nothing but control bytes bounds down to nothing, and
	// "remembered under " names no project at all. The note is stored either
	// way, so the line says what happened instead of trailing off.
	if out == "" && strings.TrimSpace(project) != "" {
		return "a name with no printable characters"
	}
	return out
}

// noteIndexNarration is where remember and promote send the index's progress
// lines. Over an index that exists, the only update is the note just written,
// and "deja: updated 1 file (1 new message)" above "remembered under …" read as
// a second thing that happened. A first build still narrates: it takes long
// enough that silence reads as a hang.
func noteIndexNarration(dir string) io.Writer {
	if index.HasManifest(dir) {
		return io.Discard
	}
	return os.Stderr
}

type rememberCmdOpts struct {
	text     string
	project  string
	scopeRaw string
	kind     string
	topic    string
	body     string
	teamID   string
	tags     []string
}

func nextRememberFlagVal(args []string, idx *int, flag string) (string, error) {
	if *idx+1 >= len(args) || strings.TrimSpace(args[*idx+1]) == "" {
		return "", fmt.Errorf("remember: %s needs value", flag)
	}
	*idx++
	return args[*idx], nil
}

func applyRememberFlag(args []string, idx *int, opts *rememberCmdOpts) (handled bool, err error) {
	switch args[*idx] {
	case "--project":
		v, flagErr := nextRememberFlagVal(args, idx, "--project")
		if flagErr != nil {
			return true, flagErr
		}
		opts.project = v
		return true, nil
	case "--tag":
		v, flagErr := nextRememberFlagVal(args, idx, "--tag")
		if flagErr != nil {
			return true, flagErr
		}
		opts.tags = append(opts.tags, v)
		return true, nil
	case "--scope":
		v, flagErr := nextRememberFlagVal(args, idx, "--scope")
		if flagErr != nil {
			return true, flagErr
		}
		opts.scopeRaw = v
		return true, nil
	case "--kind":
		v, flagErr := nextRememberFlagVal(args, idx, "--kind")
		if flagErr != nil {
			return true, flagErr
		}
		opts.kind = v
		return true, nil
	case "--topic":
		v, flagErr := nextRememberFlagVal(args, idx, "--topic")
		if flagErr != nil {
			return true, flagErr
		}
		opts.topic = v
		return true, nil
	case "--body":
		v, flagErr := nextRememberFlagVal(args, idx, "--body")
		if flagErr != nil {
			return true, flagErr
		}
		if v == "-" {
			raw, readErr := io.ReadAll(os.Stdin)
			if readErr != nil {
				return true, readErr
			}
			v = string(raw)
		}
		opts.body = v
		return true, nil
	case "--team":
		v, flagErr := nextRememberFlagVal(args, idx, "--team")
		if flagErr != nil {
			return true, flagErr
		}
		opts.teamID = v
		return true, nil
	case framedFlag:
		return true, nil
	}
	return false, nil
}

func parseRememberArgs(args []string) (rememberCmdOpts, error) {
	var opts rememberCmdOpts
	afterDashDash := false
	args = splitKnownValueFlags(args, "--project", "--tag", "--scope", "--kind", "--topic", "--body", "--team")
	i := 0
	for i < len(args) {
		if !afterDashDash {
			if err := retiredFlagError("remember", args[i]); err != nil {
				return opts, err
			}
			handled, err := applyRememberFlag(args, &i, &opts)
			if err != nil {
				return opts, err
			}
			if handled {
				i++
				continue
			}
			// `--` says the rest are positional words however they start, the
			// spelling search, fix and how already take. A decision whose own
			// words begin with a dash was otherwise refused as a flag.
			if args[i] == "--" {
				if i+1 >= len(args) {
					return opts, errors.New("remember: text required — deja remember \"the note\"")
				}
				afterDashDash = true
				i++
				continue
			}
			if strings.HasPrefix(args[i], "-") {
				return opts, unknownFlag("remember", args[i], rememberFlags)
			}
		}
		if opts.text != "" {
			return opts, errors.New("remember: expected one text argument — quote the note: deja remember \"the whole note\"")
		}
		if strings.TrimSpace(args[i]) == "" {
			return opts, errors.New("remember: text required — deja remember \"the note\"")
		}
		opts.text = args[i]
		i++
	}
	if strings.TrimSpace(opts.text) == "" {
		return opts, errors.New("remember: text required — deja remember \"the note\"")
	}
	return opts, nil
}

func runRemember(dir string, args []string) error {
	opts, parseErr := parseRememberArgs(args)
	if parseErr != nil {
		return parseErr
	}
	text, project, scopeRaw, kind, topic, body, teamID, tags := opts.text, opts.project, opts.scopeRaw, opts.kind, opts.topic, opts.body, opts.teamID, opts.tags
	cwd := howCwd()
	resolvedScope, err := resolveRememberScope(cwd, scopeRaw, teamID)
	if err != nil {
		return err
	}
	if resolvedScope == "team" {
		if len(tags) > 0 {
			return errors.New("remember: --tag cannot be used with --scope team; use --kind or --topic")
		}
		accessProject := strings.TrimSpace(project)
		if accessProject == "" && cwd != "" {
			accessProject = sources.ClaudeProjectName(cwd)
		}
		if err := checkCLIAccess(dir, "write", accessProject); err != nil {
			return err
		}
		res, entry, err := rememberTeamCard(dir, cwd, text, project, kind, topic, body, teamID)
		if err != nil {
			return err
		}
		if res.Queued {
			fmt.Fprintf(os.Stdout, "deja: queued team %s card team:%s for approval (%s)\n", res.Event.Kind, res.Event.ID, entry.ID)
			return nil
		}
		fmt.Fprintf(os.Stdout, "deja: remembered team %s card team:%s (%s)\n", res.Event.Kind, res.Event.ID, entry.ID)
		return nil
	}
	if strings.TrimSpace(kind) != "" || strings.TrimSpace(topic) != "" || strings.TrimSpace(body) != "" || strings.TrimSpace(teamID) != "" {
		return errors.New("remember: --kind, --topic, --body, and --team require --scope team")
	}
	if strings.TrimSpace(project) == "" {
		if cwd == "" {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			cwd = wd
		}
		project = sources.ClaudeProjectName(cwd)
	}
	now := time.Now()
	if err := checkCLIAccess(dir, "write", project); err != nil {
		return err
	}
	if err := sources.AppendNoteTagged(project, text, tags, now); err != nil {
		if errors.Is(err, sources.ErrNoteExists) {
			fmt.Fprintf(os.Stderr, "deja: already remembered under %s\n", projectForEcho(project))
			return nil
		}
		return notesWriteError(err)
	}
	later := ""
	if index.Manual() {
		// Indexing the note is an index pass, which the switch leaves to
		// `deja index` (#5385).
		later = " — searchable after the next `deja index`"
	} else if err := index.EnsureForSearch(dir, search.Options{All: true}, false, noteIndexNarration(dir)); err != nil {
		return err
	}
	// A day-note the reader forgot keeps its tombstone until unforget, so a
	// later `remember` on the same day and project writes into a note that
	// stays hidden — the silent success promote used to report on the same
	// path. Name the restore command rather than lose the line quietly.
	dayNote := "deja-" + now.Local().Format("2006-01-02") + "-" + strings.TrimSpace(project)
	if index.Tombstoned("deja:" + dayNote) {
		fmt.Fprint(os.Stderr, tombstoneHint(dayNote))
	}
	suffix := ""
	if norm := sources.NormalizeTags(tags); len(norm) > 0 {
		// Cleaned at the source now, but the echo is the line a user checks
		// what was filed against, and it is one line: bound it the way the
		// project name beside it is bounded (#1810).
		suffix = " " + safeForStatusline("#"+strings.Join(norm, " #"), mcpResourceNameMax)
	}
	fmt.Fprintf(os.Stdout, "deja: remembered under %s%s%s\n", projectForEcho(project), suffix, later)
	return nil
}

func notesWriteError(err error) error {
	if err == nil {
		return nil
	}
	if dir := filepath.Dir(sources.NotesFile()); !dirExists(dir) {
		return fmt.Errorf("cannot write %s — %s is not there; the disk it lives on may have been unmounted", sources.NotesFile(), dir)
	}
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("cannot write %s — check that file and its directory's permissions, or set DEJA_NOTES_FILE somewhere writable", sources.NotesFile())
	}
	if reason := writeFailureReason(err); reason != err.Error() {
		return fmt.Errorf("cannot write %s — %s", sources.NotesFile(), reason)
	}
	return err
}

func trimRunes(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	return trimRunes(s, 80)
}

func exportFailureReason(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "its directory does not exist"
	case strings.Contains(err.Error(), "is a directory"):
		return "that path is a directory"
	}
	return writeFailureReason(err)
}

// dirExists reports whether p is there as a directory. A path whose directory
// is gone is not a permission problem, whatever errno the platform picks.
func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// writeFailureReason words why a write did not happen, in the same vocabulary
// everywhere.
func writeFailureReason(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "its directory does not exist"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, syscall.ENOSPC):
		return "no space left on that disk"
	case errors.Is(err, syscall.EIO), errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.ENODEV):
		return "that disk is not reachable"
	}
	return err.Error()
}

// promotedNoteSources maps every promoted note's id to the session it came
// from, in one pass over the note log.
func promotedNoteSources() map[string]string {
	out := map[string]string{}
	for _, n := range sources.LoadPromotedNotes() {
		if n.Session == "" {
			continue
		}
		out[model.PromotedNoteID(n.Session)] = n.Session
		out[model.RepoPromotedNoteID(n.Session)] = n.Session
	}
	return out
}
