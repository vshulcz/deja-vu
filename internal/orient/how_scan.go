package orient

import (
	"fmt"
	"strings"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// HowCommandMax caps the length of a command displayed in `how`.
const HowCommandMax = 200

// HowScanOptions configures ScanHowEntries. Client is supplied explicitly by
// the caller so internal/orient does not depend on process-level MCP state.
type HowScanOptions struct {
	Dir        string
	Terms      []string
	Projects   []string
	Widen      bool
	Activation string
	Client     string
	History    *History
}

// ScanHowEntries groups recurring commands matching opts.Terms, applying the
// same harness, .dejaignore, activation, and client policy checks as search.
// When opts.History is non-nil, failing commands passing those checks are also
// recorded on it.
func ScanHowEntries(opts HowScanOptions) ([]app.HowEntry, int, int, bool, error) {
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	lowTerms := make([]string, len(opts.Terms))
	for i, t := range opts.Terms {
		lowTerms[i] = strings.ToLower(t)
	}
	type bucket struct {
		hidden   map[string]bool
		ignored  map[string]bool
		byCmd    map[string]*app.HowEntry
		firstOff map[string]int64
	}
	scoped := bucket{
		hidden:   map[string]bool{},
		ignored:  map[string]bool{},
		byCmd:    map[string]*app.HowEntry{},
		firstOff: map[string]int64{},
	}
	const (
		metaUnseen  uint8 = 0
		metaAllowed uint8 = 1
		metaHidden  uint8 = 2
		metaIgnored uint8 = 3
	)
	metaStatus := map[string]uint8{}
	sessionStatus := func(meta index.SessionMeta) (string, uint8) {
		k := meta.Key()
		if st := metaStatus[k]; st != metaUnseen {
			return k, st
		}
		if !pol.Allows(opts.Activation, meta.Project) || !pol.AllowsClientProject(opts.Client, meta.Project) {
			metaStatus[k] = metaHidden
			return k, metaHidden
		}
		if pol.Ignored(meta.Path, meta.Project) {
			metaStatus[k] = metaIgnored
			return k, metaIgnored
		}
		metaStatus[k] = metaAllowed
		return k, metaAllowed
	}
	matchesTerms := func(low string) bool {
		for _, t := range lowTerms {
			if !app.CommandMentions(low, t) {
				return false
			}
		}
		return true
	}
	recordInto := func(b *bucket, meta index.SessionMeta, r index.Record, cmd, low string, code int, hasExit bool) {
		switch k, st := sessionStatus(meta); st {
		case metaHidden:
			b.hidden[k] = true
			return
		case metaIgnored:
			b.ignored[k] = true
			return
		}
		e := b.byCmd[low]
		if e == nil {
			e = &app.HowEntry{Command: cmd, Sessions: map[string]bool{}}
			b.byCmd[low] = e
		}
		e.Runs++
		if hasExit {
			e.Outcomes++
			if code != 0 {
				if e.Failures > 0 && code != e.ExitCode {
					e.MixedExit = true
				}
				e.ExitCode = code
				e.Failures++
				if opts.History != nil {
					opts.History.RecordFailure(meta, r, cmd)
				}
			}
		}
		e.Sessions[r.Key] = true
		if r.Time.After(e.Last) {
			e.Last = r.Time
		}
	}
	scanCommand := func(b *bucket) func(index.SessionMeta, index.Record) {
		return func(meta index.SessionMeta, r index.Record) {
			if opts.History != nil {
				r.Time = EventTime(r.Time, meta.Updated)
				if r.Time.Before(opts.History.Cutoff) {
					return
				}
			}
			rawBody, code, hasExit := index.CommandExitOutcome(strings.TrimRight(r.Text, " \t\r\n"))
			line := strings.TrimSpace(app.FirstCommandLine(rawBody))
			cmd := index.CanonicalRecurringCommand(line)
			if cmd == "" || (len(cmd) > HowCommandMax && len(app.HowScreenCommand(cmd)) > HowCommandMax) {
				return
			}
			low := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(cmd, "$ ")))
			if !matchesTerms(low) {
				return
			}
			recordInto(b, meta, r, cmd, low, code, hasExit)
		}
	}
	scopedKeep := func(meta index.SessionMeta) bool {
		if opts.History != nil && meta.Updated.Before(opts.History.Cutoff) {
			return false
		}
		if len(excluded) > 0 && excluded[strings.ToLower(strings.TrimSpace(meta.Harness))] {
			return false
		}
		return app.ProjectMatches(meta.Project, opts.Projects)
	}
	recordCached := func(b *bucket) func(index.SessionMeta, index.SessionCommandRun) {
		return func(meta index.SessionMeta, run index.SessionCommandRun) {
			if !matchesTerms(run.Low) {
				return
			}
			k, st := sessionStatus(meta)
			switch st {
			case metaHidden:
				b.hidden[k] = true
				return
			case metaIgnored:
				b.ignored[k] = true
				return
			}
			e := b.byCmd[run.Low]
			if e == nil {
				e = &app.HowEntry{Command: run.Cmd, Sessions: map[string]bool{}}
				b.byCmd[run.Low] = e
				b.firstOff[run.Low] = run.First
			} else if run.First < b.firstOff[run.Low] {
				e.Command = run.Cmd
				b.firstOff[run.Low] = run.First
			}
			e.Runs += run.Runs
			e.Outcomes += run.Outcomes
			if run.Failures > 0 {
				if run.MixedExit || (e.Failures > 0 && run.ExitCode != e.ExitCode) {
					e.MixedExit = true
				}
				e.ExitCode = run.ExitCode
				e.Failures += run.Failures
				if opts.History != nil {
					failTime := run.LastFail
					if run.UndatedFail && meta.Updated.After(failTime) {
						failTime = meta.Updated
					}
					opts.History.RecordFailure(meta, index.Record{Key: k, Time: failTime}, run.Cmd)
				}
			}
			e.Sessions[k] = true
			lastTime := run.Last
			if run.Undated && meta.Updated.After(lastTime) {
				lastTime = meta.Updated
			}
			if lastTime.After(e.Last) {
				e.Last = lastTime
			}
		}
	}
	var err error
	usedCache := false
	if opts.History == nil || opts.History.Cutoff.IsZero() {
		usedCache, err = index.EachCachedSessionCommand(opts.Dir, scopedKeep, recordCached(&scoped))
	}
	if !usedCache && err == nil {
		err = index.EachRecordOfRoleWhere(opts.Dir, "command", scopedKeep, scanCommand(&scoped))
	}
	chosen := &scoped
	widened := false
	if err == nil && opts.Widen && len(opts.Projects) > 0 && len(scoped.byCmd) == 0 && len(scoped.hidden) == 0 && len(scoped.ignored) == 0 {
		wider := bucket{
			hidden:   map[string]bool{},
			ignored:  map[string]bool{},
			byCmd:    map[string]*app.HowEntry{},
			firstOff: map[string]int64{},
		}
		widerKeep := func(meta index.SessionMeta) bool {
			if len(excluded) > 0 && excluded[strings.ToLower(strings.TrimSpace(meta.Harness))] {
				return false
			}
			return !app.ProjectMatches(meta.Project, opts.Projects)
		}
		if usedCache {
			usedCache, err = index.EachCachedSessionCommand(opts.Dir, widerKeep, recordCached(&wider))
		}
		if !usedCache && err == nil {
			err = index.EachRecordOfRoleWhere(opts.Dir, "command", widerKeep, scanCommand(&wider))
		}
		if err == nil && (len(wider.byCmd) > 0 || len(wider.hidden) > 0 || len(wider.ignored) > 0) {
			chosen = &wider
			widened = true
		}
	}
	if err != nil {
		return nil, len(scoped.hidden), len(scoped.ignored), false, fmt.Errorf("read: %w", err)
	}
	out := make([]app.HowEntry, 0, len(chosen.byCmd))
	for _, e := range chosen.byCmd {
		out = append(out, *e)
	}
	app.SortHowEntries(out, opts.Terms)
	return out, len(chosen.hidden), len(chosen.ignored), widened, nil
}
