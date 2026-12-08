package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/harnesscolor"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/proc"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/stats"
	"github.com/vshulcz/deja-vu/internal/usage"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

// viewTranscripts caps how many recent sessions embed message previews; the
// rest stay browsable by metadata. viewPreviewBytes caps each preview so the
// page stays a single fast file even over a multi-gigabyte store.
const (
	viewTranscripts  = 200
	viewPreviewBytes = 6 << 10
	viewRecalls      = 100
	// The same bound for notes, for the same reason: a store with a thousand
	// promoted notes made the page 7.6 MB, which is not the single fast file
	// the transcript cap exists to keep (#2111).
	viewNotes = 200
)

type viewSession struct {
	ID      string `json:"id"`
	Harness string `json:"harness"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
	Preview string `json:"preview,omitempty"`
}

type viewRecall struct {
	Time     string   `json:"time"`
	Kind     string   `json:"kind"`
	Sessions int      `json:"sessions"`
	Bytes    int      `json:"bytes"`
	Policy   string   `json:"policy,omitempty"`
	Terms    []string `json:"terms,omitempty"`
	Digest   string   `json:"digest"`
}

type viewNote struct {
	Project string   `json:"project"`
	State   string   `json:"state"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Tags    []string `json:"tags,omitempty"`
	At      string   `json:"at"`
}

type viewPage struct {
	GeneratedAt   string
	TotalSessions int
	Harnesses     int
	DateStart     string
	DateEnd       string
	SessionsJSON  template.JS
	RecallsJSON   template.JS
	NotesJSON     template.JS
	// HarnessColorsJSON maps each harness on the page to its colour from the
	// shared palette, so a row reads the same colour the terminal prints.
	HarnessColorsJSON template.JS
	PreviewCount      int
	// PolicyRule names the rule that held things back, as the CLI note names
	// it — the activation and what it allows. Not the file it lives in: that
	// path sits under the reader's home directory and this page is meant to be
	// passed around (#2354).
	PolicyRule string
	// SessionsWithheld is how many sessions a trust rule kept off the page.
	SessionsWithheld int
	// NotesWithheld is how many promoted notes a trust rule kept off the page.
	NotesWithheld int
	// RecallsWithheld is how many stored digests a trust rule kept off the page.
	RecallsWithheld int
	// RecallCount is how many injections the page carries and TotalRecalls how
	// many the log holds, for the same reason the two note counts exist.
	RecallCount       int
	TotalRecalls      int
	PreservedSessions int
	// NoteCount is how many notes the page carries and TotalNotes how many
	// there are, so the page can say when those differ (#2111).
	NoteCount  int
	TotalNotes int
}

func runView(dir string, args []string) error {
	out := ""
	openBrowser := true
	args = splitKnownValueFlags(args, "--out")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--out":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("view: --out needs a path")
			}
			i++
			out = args[i]
		case "--no-open":
			openBrowser = false
		default:
			if strings.HasPrefix(args[i], "-") {
				return unknownFlag("view", args[i], viewFlags)
			}
			return fmt.Errorf("view: unexpected argument %q — use `deja view --out <path>` to set the output path", args[i])
		}
	}
	if err := index.EnsureForSearch(dir, query.Options{All: true}, false, os.Stderr); err != nil {
		return err
	}
	if dir == "" {
		dir = index.DefaultDir()
	}
	if out == "" {
		out = dir + ".view.html"
	}
	path, masked, err := writeViewHTML(dir, out)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "deja: view written to %s\n", path)
	// The page is a self-contained file whose whole purpose is to be looked at
	// and passed around, so it carries the same redaction floor the other
	// outbound paths (share, sync export, promote --to) print — but only when it
	// actually holds masked content, so local browsing stays quiet (#857).
	if masked > 0 {
		fmt.Fprintf(os.Stderr, "deja: %d secret%s masked in this page. pattern redaction is a floor — review before sharing; rotate anything that leaked.\n", masked, pluralS(masked))
	}
	if openBrowser {
		openInBrowser(path)
	}
	return nil
}

// redactMask is redact.Text without its counts, for the fields below.
func redactMask(s string) string {
	out, _ := redact.Text(s)
	return out
}

// safeLineForPage is redactMask plus the scrub every printed row gets: a page
// is read by a person too, and a bidi override reverses a line in a browser as
// surely as in a terminal (#2090). For the one-line fields — a project, a
// title — where a line break would be a second row rather than a paragraph.
func safeLineForPage(s string) string { return search.SafeLine(redactMask(s)) }

// safeTitleForPage bounds as well as scrubs. A note's title carries no bound
// into the index on purpose — the state suffix is what a one-line surface reads
// it for — so the readers clip it, and this page is one of them (#2092).
func safeTitleForPage(s string) string { return search.SafeNoteTitle(redactMask(s)) }

// safeNameForPage is for the fields a person copies rather than reads — a
// project is what `--project` is given back — so the spaces inside it are part
// of it, the way they are in a path (#2044).
func safeNameForPage(s string) string { return search.SafePath(redactMask(s)) }

// safeTextForPage is the same for a body, where the newlines are meant.
func safeTextForPage(s string) string { return search.SafeText(redactMask(s)) }

func writeViewHTML(dir, out string) (string, int, error) {
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", 0, err
	}
	metas, err := index.Recent(dir, 0)
	if err != nil {
		return "", 0, err
	}
	// The page is titles, project names and message previews — the whole of
	// what the trust policy exists to keep off the screen, and it is written to
	// a file meant to be looked at and passed around. Every other surface
	// consulted the policy and this one did not: it embedded imported sessions
	// a local-only rule had already withheld from search, the listing, stats
	// and the agent. Browsing, so the search activation governs it (#937).
	hiddenProjects := hiddenProjectsForDir(dir, policy.Load(), metas)
	metas, policyHidden := policyFilterSessionsCounted(policy.ActivationSearch, metas)
	if note := policyHiddenNote(policy.ActivationSearch, policyHidden); note != "" {
		fmt.Fprint(os.Stderr, note)
	}
	report := stats.Build(metas, time.Now())
	page := viewPage{
		GeneratedAt:   time.Now().Format("2006-01-02 15:04"),
		TotalSessions: report.TotalSessions,
		Harnesses:     len(report.Harnesses),
		// On the page too, not only on stderr: the file is what someone looks
		// at and passes on, and a page a rule emptied read as a machine with
		// no history at all — the misread #2319 closed on friction (#2321).
		SessionsWithheld: policyHidden,
		// The activation as well as the rule, the way the CLI note reads it:
		// on a machine whose activations differ, "local-only" alone reads as
		// deja's one rule rather than the browsing one (#2367).
		PolicyRule: policy.ActivationSearch + ": " + policy.Load().Describe(policy.ActivationSearch),
	}
	if len(metas) > 0 {
		page.DateEnd = metas[0].Updated.Local().Format("2006-01-02")
		page.DateStart = metas[len(metas)-1].Updated.Local().Format("2006-01-02")
	}
	sessions := make([]viewSession, 0, len(metas))
	for i, s := range metas {
		if !s.IsImported() && transcriptGone(s) {
			page.PreservedSessions++
		}
		v := viewSession{
			ID: s.ID, Harness: s.Harness, Project: s.Project,
			Title:   strings.TrimSpace(s.Title),
			Updated: s.Updated.Local().Format("2006-01-02 15:04"),
		}
		if i < viewTranscripts {
			if full, ok, findErr := index.FindByIdentity(dir, s.Harness, s.ID); findErr == nil && ok {
				v.Preview = sessionPreview(full.Messages)
				page.PreviewCount++
			}
		}
		sessions = append(sessions, v)
	}
	// Every injection there is, so the page can say what it left behind: the
	// tab used to claim it held all of them while carrying the newest hundred
	// (#2313). Reading them all costs nothing extra — Snapshots parses the
	// whole file and cuts at the end either way.
	allRecalls := usage.Snapshots(dir, 0)
	// A digest is titles, project names and message text already assembled —
	// the three things the filter above keeps off this page — and it outlives
	// the rule it was served under: content recalled while imported sessions
	// were allowed stayed on the page after a local-only rule withheld them
	// everywhere else (#2315). The record has no project field, so what is
	// recognisable is the name of a project being withheld now.
	allRecalls, page.RecallsWithheld = withoutHiddenProjects(allRecalls, hiddenProjects)
	page.TotalRecalls = len(allRecalls)
	if len(allRecalls) > viewRecalls {
		allRecalls = allRecalls[:viewRecalls]
	}
	page.RecallCount = len(allRecalls)
	recalls := make([]viewRecall, 0, len(allRecalls))
	for _, sn := range allRecalls {
		recalls = append(recalls, viewRecall{
			Time: sn.Time.Local().Format("2006-01-02 15:04"), Kind: sn.Kind,
			Sessions: sn.Sessions, Bytes: sn.Bytes, Policy: sn.Policy,
			Terms: sn.Terms, Digest: sn.Digest,
		})
	}
	loaded := sources.LoadPromotedNotes()
	// A promoted note is a session's decision in the reader's own words, and it
	// keeps the project it came from — so a note promoted from an imported
	// session stayed on this page after a local-only rule withheld that project
	// from search, the listing and the agent. Same gap as the digests above,
	// with the project known exactly rather than recognised in prose (#2317).
	loaded, page.NotesWithheld = notesAllowedOnPage(loaded, hiddenProjects)
	// A decision promoted on another machine arrives as a session carrying its
	// state, and recall and the tool hook both read it as a decision (#975).
	// The tab that holds decisions was built from this machine's notes file
	// alone, so the one place a synced decision is named as one was the one
	// place it did not appear (#2421). metas is already filtered by the same
	// rule the local notes are.
	loaded = append(loaded, importedDecisions(metas)...)
	// By date, newest first: LoadPromotedNotes returns them in the order they
	// were first written to the file, so cutting that keeps an arbitrary set
	// rather than the newest — and the page's own order was the file's.
	sort.SliceStable(loaded, func(i, j int) bool { return loaded[i].At.After(loaded[j].At) })
	page.TotalNotes = len(loaded)
	if len(loaded) > viewNotes {
		loaded = loaded[:viewNotes]
	}
	page.NoteCount = len(loaded)
	notes := make([]viewNote, 0, len(loaded))
	for _, n := range loaded {
		notes = append(notes, viewNote{
			Project: n.Project, State: n.State, Title: n.Title, Text: n.Text,
			Tags: n.Tags, At: n.At.Local().Format("2006-01-02"),
		})
	}
	// Redact here rather than trusting the index: the page is the artifact
	// someone opens and passes on, and the index it is built from may have been
	// written by an older deja or before a pattern was fixed.
	for i := range sessions {
		// The id too: it is a filename stem for most harnesses, and a
		// filename takes a control byte on every Unix filesystem.
		sessions[i].ID = safeNameForPage(sessions[i].ID)
		sessions[i].Title = safeTitleForPage(sessions[i].Title)
		sessions[i].Preview = clipForPage(safeTextForPage(sessions[i].Preview))
		sessions[i].Project = safeNameForPage(sessions[i].Project)
	}
	for i := range recalls {
		recalls[i].Digest = safeTextForPage(recalls[i].Digest)
		for j := range recalls[i].Terms {
			recalls[i].Terms[j] = safeLineForPage(recalls[i].Terms[j])
		}
	}
	for i := range notes {
		notes[i].Title = safeTitleForPage(notes[i].Title)
		// Capped like a session's preview, and for the same reason: a promoted
		// note carries whatever was promoted, and one of a megabyte outweighed
		// a hundred sessions on the page (#2100).
		notes[i].Text = clipForPage(safeTextForPage(notes[i].Text))
		// A note's project and tags are what the user typed, so they are text
		// like the rest rather than structure deja minted.
		notes[i].Project = safeNameForPage(notes[i].Project)
		for j := range notes[i].Tags {
			notes[i].Tags[j] = safeNameForPage(notes[i].Tags[j])
		}
	}
	sj, err := json.Marshal(sessions)
	if err != nil {
		return "", 0, err
	}
	rj, err := json.Marshal(recalls)
	if err != nil {
		return "", 0, err
	}
	nj, err := json.Marshal(notes)
	if err != nil {
		return "", 0, err
	}
	page.SessionsJSON = jsonForScript(sj)
	page.RecallsJSON = jsonForScript(rj)
	page.NotesJSON = jsonForScript(nj)
	names := make([]string, 0, len(sessions))
	for _, v := range sessions {
		names = append(names, v.Harness)
	}
	hc, err := json.Marshal(harnesscolor.Map(names))
	if err != nil {
		return "", 0, err
	}
	page.HarnessColorsJSON = jsonForScript(hc)
	var b strings.Builder
	if err := viewTemplate.Execute(&b, page); err != nil {
		return "", 0, fmt.Errorf("render view: %w", err)
	}
	// The page holds a masked spot for every secret taken out of it, here or at
	// ingest; counting the rendered page reports both without claiming which,
	// and counts what a reader will actually find in the file.
	masked := strings.Count(b.String(), redact.Marker)
	if err := atomicfile.Write(abs, []byte(b.String()), 0o600); err != nil {
		// A path on a disk that is gone came back as the bare syscall, which
		// says nothing about what to change (#1036).
		return "", 0, fmt.Errorf("cannot write the view to %s — %s", abs, writeFailureReason(err))
	}
	return abs, masked, nil
}

// jsonForScript makes embedded JSON safe inside a <script> block.
func jsonForScript(b []byte) template.JS {
	s := string(b)
	s = strings.ReplaceAll(s, "</", "<\\/")
	return template.JS(s) // #nosec G203 -- JSON-marshalled, script-closer escaped
}

// sessionPreview flattens the first messages of a transcript into a capped
// plain-text preview. Text comes from the index, so it is already redacted.
func sessionPreview(msgs []model.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		t := strings.TrimSpace(m.Text)
		if t == "" || digest.IsAgentArtifact(t) || strings.HasPrefix(t, "<local-command") ||
			strings.HasPrefix(t, "<command-") || strings.HasPrefix(t, "Caveat:") {
			continue
		}
		b.WriteString(m.Role)
		b.WriteString(": ")
		b.WriteString(t)
		b.WriteString("\n")
		if b.Len() >= viewPreviewBytes {
			break
		}
	}
	// Whole messages, and the trailing cut is left to clipForPage: cutting here
	// happens before the redaction below, so a secret sliced in half stops
	// matching the pattern that would have masked it and the half is printed.
	return b.String()
}

// clipForPage bounds a cell at the size a preview gets, cutting on a rune
// boundary and saying that it cut.
func clipForPage(s string) string {
	if len(s) <= viewPreviewBytes {
		return s
	}
	return utf8cut.Bytes(s, viewPreviewBytes) + "…"
}

func browserOpenCommand(goos, path string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{path}
	case "windows":
		// rundll32 passes the path directly to the URL handler without cmd.exe shell parsing.
		return "rundll32", []string{"url.dll,FileProtocolHandler", path}
	default:
		return "xdg-open", []string{path}
	}
}

func openInBrowser(path string) {
	name, args := browserOpenCommand(runtime.GOOS, path)
	cmd := proc.CommandContext(context.Background(), name, args...)
	_ = cmd.Start()
}

// withoutHiddenProjects drops the digests that name a withheld project, and
// says how many went. Substring rather than equality: the digest renders the
// project inside a line of prose, and the name is what a reader would see.
func withoutHiddenProjects(snaps []usage.Snapshot, hidden map[string]bool) ([]usage.Snapshot, int) {
	pol := policy.Load()
	kept := make([]usage.Snapshot, 0, len(snaps))
	for _, sn := range snaps {
		if snapshotWithheld(pol, sn, hidden) {
			continue
		}
		kept = append(kept, sn)
	}
	return kept, len(snaps) - len(kept)
}

// hiddenProjectsForDir collects project names hidden by policy or ignore rules in dir.
func hiddenProjectsForDir(dir string, pol policy.Policy, metas []model.Session) map[string]bool {
	hidden := policyHiddenProjects(policy.ActivationSearch, metas)
	all, err := index.AllMeta(dir)
	if err != nil {
		return hidden
	}
	for _, m := range all {
		if !pol.Ignored(m.Path, m.Project) && policyAllowsProject(pol, policy.ActivationSearch, m.Project) {
			continue
		}
		if hidden == nil {
			hidden = map[string]bool{}
		}
		if m.Project != "" {
			hidden[m.Project] = true
			if trimmed := model.BareProject(m.Project); trimmed != "" {
				hidden[trimmed] = true
			}
		}
	}
	return hidden
}

func visibleLogSnapshots(dir string, snaps []usage.Snapshot) []usage.Snapshot {
	if len(snaps) == 0 {
		return nil
	}
	pol := policy.Load()
	hidden := hiddenProjectsForDir(dir, pol, nil)
	out := make([]usage.Snapshot, 0, len(snaps))
	for _, sn := range snaps {
		if snapshotWithheld(pol, sn, hidden) {
			continue
		}
		out = append(out, sn)
	}
	return out
}

// snapshotWithheld decides whether a stored digest may go on the page. A record
// that names its own projects is answered by the policy alone, which is what
// makes it right when the sessions behind it have left the index (#2324). One
// written before that field existed can only be recognised by the names of the
// projects a rule is hiding now, and that is the older, weaker test.
func snapshotWithheld(pol policy.Policy, sn usage.Snapshot, hidden map[string]bool) bool {
	if len(sn.Projects) > 0 {
		for _, project := range sn.Projects {
			if hidden[project] || !policyAllowsProject(pol, policy.ActivationSearch, project) || pol.Ignored("", project) {
				return true
			}
		}
		return false
	}
	if !pol.AllowsClientProject(activeClientForPolicy(), "\x00") {
		return true
	}
	for project := range hidden {
		if project != "" && strings.Contains(sn.Digest, project) {
			return true
		}
	}
	return false
}

// The page and `deja forget` read an old record differently on purpose. Here a
// name anywhere in the text is enough, because the cost of a wrong match is a
// digest of your own work missing from a page you can regenerate. forget looks
// only where a digest renders a project, because there the cost is deleting a
// record that cannot come back (#2330).

// importedDecisions turns the sessions that arrived carrying a lifecycle state
// into notes the page can render beside the local ones. The session's own text
// opens with the state and the source, which the note fields carry separately,
// so the title is the state's own note and the text is what the other machine
// wrote.
func importedDecisions(metas []model.Session) []sources.PromotedNote {
	out := make([]sources.PromotedNote, 0)
	for _, m := range metas {
		if m.Lifecycle == "" || !sources.NoteStates[m.Lifecycle] {
			continue
		}
		when := m.Updated
		if t, err := time.Parse(time.RFC3339, m.LifecycleAt); err == nil {
			when = t
		}
		text := m.LifecycleNote
		if strings.TrimSpace(text) == "" {
			text = m.Title
		}
		out = append(out, sources.PromotedNote{
			Project: m.Project, State: m.Lifecycle, Title: m.Title, Text: text, At: when,
		})
	}
	return out
}

// notesAllowedOnPage drops the promoted notes whose project a rule withholds,
// and says how many went. Browsing, so the search activation governs it — the
// same activation the session list on this page is filtered by.
func notesAllowedOnPage(notes []sources.PromotedNote, hidden map[string]bool) ([]sources.PromotedNote, int) {
	p := policy.Load()
	client := activeClientForPolicy()
	kept := make([]sources.PromotedNote, 0, len(notes))
	for _, n := range notes {
		if n.Project == "" {
			if !p.AllowsClientProject(client, "\x00") {
				continue
			}
		} else if hidden[n.Project] || !policyAllowsProject(p, policy.ActivationSearch, n.Project) || p.Ignored("", n.Project) {
			continue
		}
		kept = append(kept, n)
	}
	return kept, len(notes) - len(kept)
}
