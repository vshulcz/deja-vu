// Package orient builds evidence and recurring-command summaries from the
// local index under harness, .dejaignore, activation, and client policies.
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

const (
	howMetaUnseen  uint8 = 0
	howMetaAllowed uint8 = 1
	howMetaHidden  uint8 = 2
	howMetaIgnored uint8 = 3
)

type howBucket struct {
	hidden   map[string]bool
	ignored  map[string]bool
	byCmd    map[string]*app.HowEntry
	firstOff map[string]int64
}

func newHowBucket() howBucket {
	return howBucket{
		hidden:   map[string]bool{},
		ignored:  map[string]bool{},
		byCmd:    map[string]*app.HowEntry{},
		firstOff: map[string]int64{},
	}
}

func (b *howBucket) empty() bool {
	return len(b.byCmd) == 0 && len(b.hidden) == 0 && len(b.ignored) == 0
}

type howScanner struct {
	pol        policy.Policy
	excluded   map[string]bool
	lowTerms   []string
	opts       HowScanOptions
	metaStatus map[string]uint8
}

func newHowScanner(opts HowScanOptions) *howScanner {
	lowTerms := make([]string, len(opts.Terms))
	for i, t := range opts.Terms {
		lowTerms[i] = strings.ToLower(t)
	}
	return &howScanner{
		pol:        policy.Load(),
		excluded:   sources.ExcludedHarnesses(),
		lowTerms:   lowTerms,
		opts:       opts,
		metaStatus: map[string]uint8{},
	}
}

func (s *howScanner) allowSession(b *howBucket, meta index.SessionMeta) (string, bool) {
	k := meta.Key()
	st := s.metaStatus[k]
	if st == howMetaUnseen {
		switch {
		case !s.pol.Allows(s.opts.Activation, meta.Project) || !s.pol.AllowsClientProject(s.opts.Client, meta.Project):
			st = howMetaHidden
		case s.pol.Ignored(meta.Path, meta.Project):
			st = howMetaIgnored
		default:
			st = howMetaAllowed
		}
		s.metaStatus[k] = st
	}
	switch st {
	case howMetaHidden:
		b.hidden[k] = true
		return k, false
	case howMetaIgnored:
		b.ignored[k] = true
		return k, false
	default:
		return k, true
	}
}

func (s *howScanner) matchesTerms(low string) bool {
	for _, t := range s.lowTerms {
		if !app.CommandMentions(low, t) {
			return false
		}
	}
	return true
}

func (s *howScanner) isExcludedHarness(harness string) bool {
	return len(s.excluded) > 0 && s.excluded[strings.ToLower(strings.TrimSpace(harness))]
}

func (s *howScanner) keepScoped(meta index.SessionMeta) bool {
	if s.opts.History != nil && meta.Updated.Before(s.opts.History.Cutoff) {
		return false
	}
	if s.isExcludedHarness(meta.Harness) {
		return false
	}
	return app.ProjectMatches(meta.Project, s.opts.Projects)
}

func (s *howScanner) keepWider(meta index.SessionMeta) bool {
	if s.isExcludedHarness(meta.Harness) {
		return false
	}
	return !app.ProjectMatches(meta.Project, s.opts.Projects)
}

func (s *howScanner) recordInto(b *howBucket, meta index.SessionMeta, r index.Record, cmd, low string, code int, hasExit bool) {
	if _, ok := s.allowSession(b, meta); !ok {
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
			if s.opts.History != nil {
				s.opts.History.RecordFailure(meta, r, cmd)
			}
		}
	}
	e.Sessions[r.Key] = true
	if r.Time.After(e.Last) {
		e.Last = r.Time
	}
}

func (s *howScanner) scanRecord(b *howBucket, meta index.SessionMeta, r index.Record) {
	if s.opts.History != nil {
		r.Time = EventTime(r.Time, meta.Updated)
		if r.Time.Before(s.opts.History.Cutoff) {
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
	if !s.matchesTerms(low) {
		return
	}
	s.recordInto(b, meta, r, cmd, low, code, hasExit)
}

func (s *howScanner) recordCached(b *howBucket, meta index.SessionMeta, run index.SessionCommandRun) {
	if !s.matchesTerms(run.Low) {
		return
	}
	k, ok := s.allowSession(b, meta)
	if !ok {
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
		if s.opts.History != nil {
			failTime := run.LastFail
			if run.UndatedFail && meta.Updated.After(failTime) {
				failTime = meta.Updated
			}
			s.opts.History.RecordFailure(meta, index.Record{Key: k, Time: failTime}, run.Cmd)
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

// ScanHowEntries groups recurring commands matching opts.Terms, applying the
// same harness, .dejaignore, activation, and client policy checks as search.
// When opts.History is non-nil, failing commands passing those checks are also
// recorded on it.
func ScanHowEntries(opts HowScanOptions) ([]app.HowEntry, int, int, bool, error) {
	sc := newHowScanner(opts)
	scoped := newHowBucket()
	var err error
	usedCache := false
	if opts.History == nil || opts.History.Cutoff.IsZero() {
		usedCache, err = index.EachCachedSessionCommand(opts.Dir, sc.keepScoped, func(meta index.SessionMeta, run index.SessionCommandRun) {
			sc.recordCached(&scoped, meta, run)
		})
	}
	if !usedCache && err == nil {
		err = index.EachRecordOfRoleWhere(opts.Dir, "command", sc.keepScoped, func(meta index.SessionMeta, r index.Record) {
			sc.scanRecord(&scoped, meta, r)
		})
	}
	chosen := &scoped
	widened := false
	if err == nil && opts.Widen && len(opts.Projects) > 0 && scoped.empty() {
		wider := newHowBucket()
		if usedCache {
			usedCache, err = index.EachCachedSessionCommand(opts.Dir, sc.keepWider, func(meta index.SessionMeta, run index.SessionCommandRun) {
				sc.recordCached(&wider, meta, run)
			})
		}
		if !usedCache && err == nil {
			err = index.EachRecordOfRoleWhere(opts.Dir, "command", sc.keepWider, func(meta index.SessionMeta, r index.Record) {
				sc.scanRecord(&wider, meta, r)
			})
		}
		if err == nil && !wider.empty() {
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
