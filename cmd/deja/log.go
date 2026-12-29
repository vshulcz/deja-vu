package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// runLog answers "what did deja actually feed my agents": recent usage events
// as a table, or the verbatim text of the last served digest with --last.
func runLog(dir string, args []string) error {
	return runLogTo(os.Stdout, dir, args)
}

func runLogTo(w io.Writer, dir string, args []string) error {
	n := 20
	jsonOut := false
	jsonl := false
	last := false
	seenN := false
	for _, a := range args {
		switch a {
		case "--json":
			jsonOut = true
		case "--jsonl":
			jsonl = true
		case "--last":
			last = true
		default:
			x, err := strconv.Atoi(a)
			if err != nil {
				// A word is not a flag either, and "unknown flag" sent the
				// reader looking for one they never typed. `last` says this.
				if !strings.HasPrefix(a, "-") {
					return fmt.Errorf("log: %q is not a count — use `deja log 5`", a)
				}
				return unknownFlag("log", a, logFlags)
			}
			// A number is not a flag, and saying so sends the reader looking
			// for a flag they never typed (#733).
			if x <= 0 {
				return fmt.Errorf("log: how many entries to show must be positive, got %q", a)
			}
			// A second count used to win without a word (#5074); `last`
			// refuses the same input with this shape of message.
			if seenN {
				return fmt.Errorf("log takes one count, got %d and %q", n, a)
			}
			n, seenN = x, true
		}
	}
	if jsonOut && jsonl {
		return errors.New("log: choose either --json or --jsonl, not both")
	}
	if last {
		if err := checkCLIAccess(dir, "read", ""); err != nil {
			return err
		}
		allSnaps := usage.Snapshots(dir, 0)
		snaps := visibleLogSnapshots(dir, allSnaps)
		if len(snaps) == 0 {
			if jsonl {
				return nil
			}
			// `--json` answers in JSON, including when the answer is that
			// there is nothing: this shape is one object, and null is how a
			// missing object is spelled. The sentence went out under the flag
			// too, so a script polling this got a parse error (#1975).
			if jsonOut {
				fmt.Fprintln(w, "null")
				return nil
			}
			if len(allSnaps) > 0 {
				fmt.Fprintln(w, "deja: most recent digest withheld by the trust policy")
			} else {
				fmt.Fprintln(w, "deja: no injected digests recorded yet — they appear after a hook or MCP recall fires")
			}
			return nil
		}
		s := snaps[0]
		if jsonOut || jsonl {
			enc := json.NewEncoder(w)
			if !jsonl {
				enc.SetIndent("", "  ")
			}
			return enc.Encode(s)
		}
		fmt.Fprintf(w, "# %s · %s · %d session%s · %s%s\n\n", logKindLabel(s.Kind), s.Time.Local().Format("2006-01-02 15:04"), s.Sessions, pluralS(s.Sessions), humanBytes(int64(s.Bytes)), snapshotTail(s))
		fmt.Fprintln(w, s.Digest)
		// This is the newest digest by its stamp (#2140), so a stamp from
		// ahead of the clock holds the spot until the clock catches up — and
		// the digest an agent actually received last is then not the one on
		// screen. The list above names the same fault in its own words.
		if index.StampedAhead(s.Time, time.Now()) {
			fmt.Fprintf(os.Stderr, "deja: this digest is stamped later than this machine's clock, so it leads by its stamp — a digest served since may be older by that stamp and sit below it\n")
		}
		return nil
	}
	if err := enforceClientPolicy(dir, "cli", cliClientName(), "read", ""); err != nil {
		return err
	}
	events, total := usage.EventsCounted(dir, n)
	if jsonl {
		enc := json.NewEncoder(w)
		for _, e := range events {
			if err := enc.Encode(e); err != nil {
				return err
			}
		}
		return nil
	}
	if jsonOut {
		// A nil slice encodes as null, and null is not an empty list: len()
		// raises, iteration raises, `jq '.[]'` errors. Every other
		// machine-readable output in deja keeps its shape when there is
		// nothing to report, and this is the one a script polls (#733).
		if events == nil {
			events = []usage.Event{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(events)
	}
	if len(events) == 0 {
		fmt.Fprintln(w, "deja: no usage recorded yet — events appear when agents search, recall, or receive injected context")
		return nil
	}
	// On a terminal the session id takes the short form the other screens
	// print; the full uuid pushed every line past 80 columns.
	tty := printableWidth(w) > 0
	for _, e := range events {
		mark := ""
		if e.FoundNothing() {
			mark = "  (empty result)"
		}
		sess := ""
		if e.Sessions > 0 {
			sess = fmt.Sprintf(" · %d session%s", e.Sessions, pluralS(e.Sessions))
		}
		into := ""
		switch {
		case e.Into != "" && tty:
			into = " · into: " + search.ShortID(e.Into)
		case e.Into != "":
			into = " · into: " + e.Into
		case e.Unreadable:
			// The injection happened and the session it went to was in a
			// payload deja could not decode. Saying so is the difference from
			// a host that sent nothing at all (#2161).
			into = " · into: unknown (the host sent a payload deja could not read)"
		}
		fmt.Fprintf(w, "%s  %-14s %s%s%s%s%s%s\n", e.Time.Local().Format("2006-01-02 15:04"), logKindLabel(e.Kind), humanBytes(int64(e.Bytes)), sess, into, accessTail(e), compactionFailureNote(e), mark)
	}
	if total > len(events) {
		// Nobody typed the 20 — it is the default above — and this is the
		// audit trail, where a list that stops without saying so reads as
		// everything deja served. The same sentence blame and show print
		// (#2299, #2296, #2305).
		fmt.Fprintf(w, "\nshowing %d of %d — `deja log %d` shows the rest\n", len(events), total, total)
	}
	fmt.Fprintln(w, "\nuse `deja log --last` to see the exact text of the most recent injected digest")
	// The log's stamps are deja's own, written at recall time, so one in the
	// future means the clock moved backwards since — and those events sit above
	// everything from then on, while the status bar leaves them out of its
	// counters. Two surfaces reading one file and disagreeing with nothing to
	// say why is the shape #696 rejected; `deja last` and `doctor` name it
	// already (#2105, #2107, #2122).
	if n := eventsStampedAhead(events, time.Now()); n > 0 {
		fmt.Fprintf(os.Stderr, "deja: %d event%s stamped later than this machine's clock — %s at the top of this list, and the counters leave %s out\n",
			n, pluralS(n), pluralThatThose(n), pluralThoseOnes(n))
	}
	return nil
}

// compactionFailureNote says what a compaction event stored nothing for. The
// journal has recorded the reason since the capture was written — the event
// carries `compaction_error` and no `measured` flag — and the screen printed
// the same `compaction_capture 0 B` for a stored packet and for one that never
// happened, so the one surface a person reads said a lost continuation packet
// was fine.
func compactionFailureNote(e usage.Event) string {
	if e.Kind != usage.KindCompactionCapture && e.Kind != usage.KindCompactionRecovery {
		return ""
	}
	if e.CompactionError == "" {
		return ""
	}
	detail := compactionDiagnosticTail(e)
	// These two stored the packet; only the edit count after it is not
	// measured. On TRAE CLI every /compact read "stored nothing" while the
	// packet reached the next turn.
	if e.Kind == usage.KindCompactionCapture && (e.CompactionError == "incomplete_transcript" || e.CompactionError == "no_offsets") {
		return "  (stored; edits after it not counted: " + compactionErrorWords(e.CompactionError) + detail + ")"
	}
	return "  (stored nothing: " + compactionErrorWords(e.CompactionError) + detail + ")"
}

// compactionErrorWords turns the recorded token into the sentence a reader can
// act on, and falls through to the token itself so a reason added later is
// still legible here.
func compactionErrorWords(token string) string {
	switch token {
	case "transcript_unavailable":
		return "the host named a transcript deja could not read"
	case "transcript_missing":
		return "the host named a transcript deja could not read (file does not exist)"
	case "transcript_permission_denied":
		return "the host named a transcript deja could not read (permission denied)"
	case "transcript_changing":
		return "the host named a transcript deja could not read because it changed while being read"
	case "transcript_identity_mismatch":
		return "the host named a transcript deja could not read because its session id did not match"
	case "transcript_unsupported":
		return "the host named a transcript deja could not read (unsupported format)"
	case "transcript_line_too_large":
		return "the host named a transcript deja could not read (line exceeds capture bound)"
	case "transcript_parse_error":
		return "the host named a transcript deja could not read (parse failed)"
	case "missing_transcript":
		return "the host sent no transcript or session to read"
	case "workspace_mismatch":
		return "the transcript's workspace did not match the active checkout"
	case "storage_unavailable":
		return "deja could not write the compaction packet to the store"
	case "incomplete_transcript":
		return "the transcript ended mid-turn"
	case "no_offsets":
		return "this host's store is read whole, with no byte offsets to count from"
	case "transcript_rewritten":
		return "the transcript was rewritten while deja read it"
	case "boundary_unavailable":
		return "deja could not tell where the previous packet ended"
	case "missing_identity":
		return "the host sent no session id"
	case "invalid_baseline", "invalid_action_count":
		return "the host's action count was not usable"
	}
	return token
}

func compactionDiagnosticTail(e usage.Event) string {
	var parts []string
	if e.CompactionStage != "" {
		parts = append(parts, "stage="+e.CompactionStage)
	}
	if e.CompactionOSError != "" {
		parts = append(parts, "os="+e.CompactionOSError)
	}
	if e.CompactionSameFile != nil && !*e.CompactionSameFile {
		parts = append(parts, "same_file=false")
	}
	if e.CompactionBeforeSize != 0 || e.CompactionAfterSize != 0 {
		parts = append(parts, fmt.Sprintf("size=%d->%d", e.CompactionBeforeSize, e.CompactionAfterSize))
	}
	if e.CompactionMTimeDeltaMS != 0 {
		parts = append(parts, fmt.Sprintf("mtime_delta=%dms", e.CompactionMTimeDeltaMS))
	}
	if e.CompactionReadMS > 0 || (e.CompactionError == "transcript_changing" && e.CompactionStage == "consistency_check") {
		parts = append(parts, fmt.Sprintf("read=%dms", e.CompactionReadMS))
	}
	if e.CompactionSource != "" {
		parts = append(parts, "src="+e.CompactionSource)
	}
	if len(parts) == 0 {
		return ""
	}
	return " [" + strings.Join(parts, " ") + "]"
}

// pluralThoseOnes is the pronoun for the tail of that sentence, so it never
// says "leaves it out" about several events or "them" about one.
func pluralThoseOnes(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// eventsStampedAhead counts the listed events whose stamp is after now, by the
// same rule the other surfaces count sessions with.
func eventsStampedAhead(events []usage.Event, now time.Time) int {
	n := 0
	for _, e := range events {
		if index.StampedAhead(e.Time, now) {
			n++
		}
	}
	return n
}

// snapshotTail is the part of the header that depends on what the record
// happens to carry. The record knows which agent session received the digest
// and which terms fired it — both were added to explain an injection after the
// fact (#1494) — and only --json ever said them, so the surface a person types
// answered "what was injected" and never to whom or why (#2301). Fields the
// record does not carry print nothing, the way policy already did.
func snapshotTail(s usage.Snapshot) string {
	var b strings.Builder
	if s.Policy != "" {
		b.WriteString(" · policy: " + s.Policy)
	}
	switch {
	case s.Into != "":
		b.WriteString(" · into: " + s.Into)
	case s.Unreadable:
		// The list row says this; the header has to as well, or --last is
		// back to the ambiguity #2301 added it to remove (#2161).
		b.WriteString(" · into: unknown (the host sent a payload deja could not read)")
	}
	if len(s.Terms) > 0 {
		b.WriteString(" · terms: " + strings.Join(s.Terms, ", "))
	}
	return b.String()
}

// logKindLabel is an event kind as the log screen names it. The stored names
// are internal — `hook`, `dejavu`, `tool` — and --json keeps them; the screen
// says what each one was.
func logKindLabel(kind string) string {
	switch kind {
	case usage.KindHook:
		return "session digest"
	case usage.KindDejaVu:
		return "prompt recall"
	case usage.KindTool:
		return "tool hint"
	case usage.KindContext:
		return "recall context"
	case usage.KindResource:
		return "session read"
	case usage.KindCompactionCapture:
		return "compaction"
	case usage.KindCompactionRecovery:
		return "recovered"
	case usage.KindAccess:
		return "access"
	}
	return kind
}

func accessTail(e usage.Event) string {
	if e.Kind != usage.KindAccess {
		return ""
	}
	client := e.Client
	if client == "" {
		client = "-"
	}
	surface := e.Surface
	if surface == "" {
		surface = "-"
	}
	action := e.Action
	if action == "" {
		action = "-"
	}
	decision := e.Decision
	if decision == "" {
		decision = "-"
	}
	out := fmt.Sprintf(" · %s · %s · %s · %s", surface, client, action, decision)
	if e.ProjectScope != "" {
		out += " · project: " + e.ProjectScope
	}
	if e.DenyReason != "" {
		out += " (" + e.DenyReason + ")"
	}
	return out
}

// hiddenProjectsForDir collects project names hidden by policy, ignore, or exclusion rules in dir.
func hiddenProjectsForDir(dir string, pol policy.Policy, ex sources.Excluder, metas []model.Session) map[string]bool {
	hidden := policyHiddenProjects(policy.ActivationSearch, metas)
	all, err := index.AllMeta(dir)
	if err != nil {
		return hidden
	}
	for _, m := range all {
		if !pol.Ignored(m.Path, m.Project) && policyAllowsProject(pol, policy.ActivationSearch, m.Project) && !ex.Match(m.Project) {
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
	ex := sources.NewExcluder()
	hidden := hiddenProjectsForDir(dir, pol, ex, nil)
	out := make([]usage.Snapshot, 0, len(snaps))
	for _, sn := range snaps {
		if snapshotWithheld(pol, ex, sn, hidden) {
			continue
		}
		out = append(out, sn)
	}
	return out
}

// snapshotWithheld decides whether a stored snapshot may be surfaced under the active policy and exclusions.
func snapshotWithheld(pol policy.Policy, ex sources.Excluder, sn usage.Snapshot, hidden map[string]bool) bool {
	if len(sn.Projects) > 0 {
		for _, project := range sn.Projects {
			if hidden[project] || !policyAllowsProject(pol, policy.ActivationSearch, project) || pol.Ignored("", project) || ex.Match(project) {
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
