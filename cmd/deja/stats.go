package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/embed"
	"github.com/vshulcz/deja-vu/internal/harnesscolor"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/stats"
	"github.com/vshulcz/deja-vu/internal/termwidth"
	"github.com/vshulcz/deja-vu/internal/usage"
)

const (
	statReset = "\x1b[0m"
	statDim   = "\x1b[2m"
	statBold  = "\x1b[1m"
	statGreen = "\x1b[32m"
)

type redactionReport struct {
	Total       int                       `json:"total"`
	ByHarness   map[string]map[string]int `json:"by_harness"`
	SidecarSize int64                     `json:"sidecar_size,omitempty"`
	Tombstones  int                       `json:"tombstones"`
}

const noIndexInstallHint = "to recall across sessions automatically: npx @vshulcz/deja-vu install --auto"

// statsArgs is what `deja stats` was asked.
type statsArgs struct {
	jsonOut, redaction, noIndex bool
	options                     search.Options
	sinceRaw, harnessRaw        string
}

// parseStatsArgs reads the `deja stats` arguments.
func parseStatsArgs(args []string) (statsArgs, error) {
	jsonOut := false
	redaction := false
	noIndex := false
	var options search.Options
	// What the reader typed, before checkHarness rewrites an alias: naming a
	// "deja" filter to someone who passed `--harness notes` names a flag they
	// did not pass, the same reason `last` keeps these (#2191).
	sinceRaw, harnessRaw := "", ""
	args = splitKnownValueFlags(args, "--harness", "--project", "--since", "--role")
	for i := 0; i < len(args); i++ {
		if err := retiredFlagError("stats", args[i]); err != nil {
			return statsArgs{}, err
		}
		switch args[i] {
		case "--json":
			jsonOut = true
		case "--redaction":
			redaction = true
		case "--no-index":
			noIndex = true
		case "--harness", "--project", "--since", "--role":
			if i+1 >= len(args) {
				return statsArgs{}, fmt.Errorf("stats: %s needs value", args[i])
			}
			v := args[i+1]
			i++
			if strings.TrimSpace(v) == "" {
				// Empty is how "no filter" is spelled inside deja (#1612).
				return statsArgs{}, fmt.Errorf("stats: %s needs value", args[i-1])
			}
			switch args[i-1] {
			case "--harness":
				options.Harness = v
				harnessRaw = v
			case "--project":
				options.Project = v
			case "--role":
				options.Role = v
			case "--since":
				d, err := parseDur(v)
				if err != nil {
					return statsArgs{}, err
				}
				options.Since = d
				sinceRaw = v
			}
		default:
			if strings.HasPrefix(args[i], "-") {
				return statsArgs{}, unknownFlag("stats", args[i], statsFlags)
			}
			// stats takes no positional words: a bare token is usually a
			// scope the reader meant to put in a flag (#6428).
			return statsArgs{}, fmt.Errorf("stats: unexpected argument %q — a scope goes in --harness, --project, or --since", args[i])
		}
	}
	return statsArgs{jsonOut: jsonOut, redaction: redaction, noIndex: noIndex,
		options: options, sinceRaw: sinceRaw, harnessRaw: harnessRaw}, nil
}

// checkStatsArgs refuses the flag combinations that ask for two things at once.
func checkStatsArgs(a *statsArgs) error {
	redaction := a.redaction
	options := &a.options
	if err := checkHarness(&options.Harness); err != nil {
		return fmt.Errorf("stats: %w", err)
	}
	if err := checkRole(options.Role); err != nil {
		return fmt.Errorf("stats: %w", err)
	}
	if redaction && (options.Harness != "" || options.Project != "" || options.Since > 0 || options.Role != "") {
		return errors.New("stats: --redaction takes no filters — it covers the whole store")
	}
	if a.noIndex && redaction {
		return errors.New("stats: --no-index cannot combine with --redaction")
	}
	if strings.TrimSpace(options.Project) != "" {
		if _, projects := app.ResolveProjectInput(options.Project, howCwd()); len(projects) > 0 {
			options.Projects = projects
		}
	}
	return nil
}

// ensureForCLIStats keeps `deja stats` off the rewrite path when a readable
// snapshot is already on disk. Small append-only transcript growth stays
// inline; rewrite-grade store changes are handed to the detached warmup while
// stats answers from the snapshot.
func ensureForCLIStats(dir string) error {
	if dir == "" {
		dir = index.DefaultDir()
	}
	cov, err := index.EnsureForSearchCoverage(dir, search.Options{}, os.Stderr)
	if err != nil {
		return err
	}
	if line := manualIndexLine(dir); line != "" {
		saidManualIndex.Do(func() { fmt.Fprintln(os.Stderr, line) })
	}
	if cov.Stale {
		if !index.ReadableSnapshot(dir) {
			return index.Ensure(dir, "", false, os.Stderr)
		}
		if !index.RebuildInProgress(dir) && !indexDirWritable(dir) {
			return fs.ErrPermission
		}
		requestWarmup(dir)
		fmt.Fprintln(os.Stderr, "deja: "+coverageLine(cov))
	}
	return nil
}

func runStats(dir string, args []string) error {
	a, perr := parseStatsArgs(args)
	if perr != nil {
		return perr
	}
	if err := checkStatsArgs(&a); err != nil {
		return err
	}
	a.options.Now = a.options.Clock()
	if a.noIndex {
		return runStatsNoIndex(a)
	}
	jsonOut, redaction := a.jsonOut, a.redaction
	options, sinceRaw, harnessRaw := a.options, a.sinceRaw, a.harnessRaw
	if err := ensureForCLIStats(dir); err != nil {
		// `mkdir …/idx.tmp: permission denied` names a path nobody chose and a
		// syscall nobody can act on. index and search have worded this since
		// #798; stats was the one screen still handing it back raw (#1004).
		return ensureError(dir, err)
	}
	if redaction {
		return printRedactionReport(dir, jsonOut)
	}
	var report stats.Report
	var keptKeys map[string]bool
	var cachedSpans map[string]index.SessionSpans
	var sshTip string
	filtered := options.Harness != "" || len(options.ProjectWants()) > 0 || options.Since > 0 || options.Role != ""

	usedCache := false
	if options.Role == "" {
		summaries, spanMap, sumErr := loadStatsCached(dir)
		if sumErr == nil {
			usedCache = true
			cachedSpans = spanMap
			var kept, matched []stats.SessionSummary
			report, kept, matched = buildStatsReportFromSummaries(summaries, a)
			if filtered {
				keptKeys = make(map[string]bool)
				for _, s := range matched {
					keptKeys[s.Key] = true
				}
			}
			sshTip = sshSyncTipSummaries(dir, kept)
		} else if !index.IsCorrupt(sumErr) && !errors.Is(sumErr, index.ErrStatsChanged) {
			return ensureError(dir, sumErr)
		}
	}
	if !usedCache {
		// Role travels with the query rather than being applied only afterwards:
		// the index withholds command, files and edit records from a caller that
		// did not ask for them, so `deja stats --role command` filtered a set those
		// records had already been dropped from and reported an empty store (#3592).
		ss, searchErr := index.SearchWithRecovery(dir, search.Options{
			All:            true,
			Role:           options.Role,
			Harness:        options.Harness,
			Since:          options.Since,
			Now:            options.Now,
			StubToolOutput: options.Role == "",
		}, os.Stderr)
		if searchErr != nil {
			// `mkdir …/idx.tmp: permission denied` names a path nobody chose and a
			// syscall nobody can act on. index and search have worded this since
			// #798; stats was the one screen still handing it back raw (#1004).
			return ensureError(dir, searchErr)
		}
		// stats is the one screen deja calls "wrapped for sharing", and it was
		// naming projects the trust policy keeps off every other surface — the
		// other machine's project, in an artifact meant to be shown to someone
		// (#966). Browsing your own store is the search activation, as in `last`
		// (#937).
		// Counted over what the screen would have shown: the note says a rule hides
		// *matching* sessions, and taken over the whole store `deja stats --project
		// alpha` reported the ones hidden in beta (#2816, the class #2795 and #2814
		// closed for how and friction).
		var kept, matched []model.Session
		report, kept, matched = buildStatsReport(ss, a, true)
		if filtered {
			keptKeys = make(map[string]bool)
			for _, s := range matched {
				keptKeys[s.Key()] = true
			}
		}
		sshTip = sshSyncTip(dir, kept)
	}
	if report.TotalSessions == 0 {
		// A filter emptied a store that has sessions in it. "run `deja index`"
		// is then advice for a state deja is not in — indexing changes nothing
		// and doctor reports the stores as found — which is the same backside
		// `last` grew when it learned to filter (#637, #949).
		//
		// Counted off the manifest rather than off `ss`: --role travels with the
		// query, so a role the store holds none of empties the retrieval itself
		// and the corpus size is the only thing left that knows better.
		if n, countErr := index.SessionCount(dir); countErr == nil && n > 0 {
			report.NarrowedBy = activeFilters(options, sinceRaw, harnessRaw)
			report.OlderThanWindow = olderThanWindow(dir, options.Since)
			report.NoSuchRole = emptyRoleNote(dir, options.Role)
		}
		report.HiddenBySettings = hiddenByOwnSettings()
	}
	if usedCache {
		report.Spans, report.SpanFiles = aggregateCachedSpans(cachedSpans, keptKeys)
	} else {
		keep := newMetaFilter(policy.Load(), policy.ActivationSearch).allow
		if filtered {
			keep = func(m index.SessionMeta) bool { return keptKeys[m.Key()] }
		}
		if spans, files, spanErr := index.SpanInventoryWhere(dir, keep); spanErr == nil {
			report.Spans, report.SpanFiles = spans, files
		}
	}
	report.Recall = usage.Totals(dir)
	report.RecallMachineWide = filtered
	report.WeekRecalls, report.WeekBytes, report.WeekInjected, _ = usage.Week(dir)
	if fi, e := os.Stat(embed.Path(dir)); e == nil {
		report.SidecarSize = fi.Size()
	}
	return writeStatsReport(dir, report, a, sshTip)
}

func buildStatsReport(ss []model.Session, a statsArgs, checkPreserved bool) (stats.Report, []model.Session, []model.Session) {
	kept, withheld := policyFilterSessionsSplit(policy.ActivationSearch, ss)
	ex := sources.NewExcluder()
	excluded := func(s model.Session) bool { return ex.Match(s.Project) }
	kept = slices.DeleteFunc(kept, excluded)
	withheld = slices.DeleteFunc(withheld, excluded)
	// Match the cache's key order for ties and copied questions. Replacing
	// a session moves its records to the end without changing its ordinal.
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Harness != kept[j].Harness {
			return kept[i].Harness+":" < kept[j].Harness+":"
		}
		return kept[i].ID < kept[j].ID
	})
	policyHidden := len(stats.Filter(withheld, a.options))
	if note := policyHiddenNote(policy.ActivationSearch, policyHidden); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	filteredSessions := stats.Filter(kept, a.options)
	report := stats.Build(filteredSessions, a.options.Clock())
	if checkPreserved {
		for _, s := range filteredSessions {
			if !s.IsImported() && transcriptGone(s) {
				report.PreservedSessions++
			}
		}
	}
	// The rule that emptied the report is named a line above, so "nothing
	// indexed yet — run `deja index`" is advice for a state deja is not in:
	// the same backside `last` grew when it learned to filter (#949, #983).
	report.PolicyWithheld = policyHidden
	report.EmptiedByPolicy = report.TotalSessions == 0 && policyHidden > 0
	return report, kept, filteredSessions
}

func runStatsNoIndex(a statsArgs) error {
	options := a.options
	ss := loadSessionsNoIndex(options.Harness)
	report, ss, _ := buildStatsReport(ss, a, false)
	if report.TotalSessions == 0 {
		if len(ss) > 0 {
			report.NarrowedBy = activeFilters(options, a.sinceRaw, a.harnessRaw)
		}
		report.HiddenBySettings = hiddenByOwnSettings()
	}
	return writeStatsReport("", report, a, "")
}

func loadSessionsNoIndex(harness string) []model.Session {
	harnesses := sources.StoresToRead()
	selected := make([]sources.Harness, 0, len(harnesses))
	for _, hr := range harnesses {
		if harness != "" && hr.Name != harness {
			continue
		}
		if hr.Load == nil {
			continue
		}
		selected = append(selected, hr)
	}
	results := make([][]model.Session, len(selected))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, hr := range selected {
		wg.Add(1)
		go func(idx int, load func() []model.Session) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() {
				if recover() != nil {
					results[idx] = nil
				}
				<-sem
			}()
			results[idx] = load()
		}(i, hr.Load)
	}
	wg.Wait()
	total := 0
	for _, res := range results {
		total += len(res)
	}
	out := make([]model.Session, 0, total)
	for _, res := range results {
		out = append(out, res...)
	}
	return out
}

// writeStatsReport prints the report in the form that was asked for.
func writeStatsReport(dir string, report stats.Report, a statsArgs, sshTip string) error {
	if a.jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	printStatsMode(os.Stdout, report, a.noIndex)
	if report.TotalSessions > 0 {
		if a.noIndex {
			if nothingWired() {
				fmt.Fprintln(os.Stdout, "\n  "+noIndexInstallHint)
			}
		} else if tip := cliStarTip(dir, report.Recall.Recalls+report.Recall.Injections); tip != "" {
			fmt.Fprintln(os.Stdout, tip)
		}
	}
	if sshTip != "" {
		fmt.Fprintln(os.Stdout, sshTip)
	}
	return nil
}

func printRedactionReport(dir string, jsonOut bool) error {
	report, err := index.RedactionReport(dir)
	if err != nil {
		return err
	}
	r := redactionReport{Total: report.Total, ByHarness: report.Rules, Tombstones: len(index.Tombstones())}
	if fi, e := os.Stat(embed.Path(dir)); e == nil {
		r.SidecarSize = fi.Size()
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	fmt.Fprintf(os.Stdout, "Redactions\n  Total       %d\n  Tombstones  %d\n", r.Total, r.Tombstones)
	if r.SidecarSize > 0 {
		fmt.Fprintf(os.Stdout, "  Sidecar     %s\n", humanBytes(r.SidecarSize))
	}
	harnesses := make([]string, 0, len(r.ByHarness))
	for h := range r.ByHarness {
		harnesses = append(harnesses, h)
	}
	sort.Strings(harnesses)
	for _, h := range harnesses {
		fmt.Fprintf(os.Stdout, "  %s\n", h)
		rules := make([]string, 0, len(r.ByHarness[h]))
		for rule := range r.ByHarness[h] {
			rules = append(rules, rule)
		}
		sort.Strings(rules)
		for _, rule := range rules {
			fmt.Fprintf(os.Stdout, "    %-20s %d\n", rule, r.ByHarness[h][rule])
		}
	}
	return nil
}

func printStats(w io.Writer, r stats.Report) {
	printStatsMode(w, r, false)
}

func printStatsMode(w io.Writer, r stats.Report, noIndex bool) {
	color := statColorOK(w)
	width := printableWidth(w)
	barGlyph := "#"
	if color {
		barGlyph = "█"
	}
	faint, bold, reset := "", "", ""
	if color {
		faint, bold, reset = statDim, statBold, statReset
	}
	// Section headings over an empty index read as a broken report rather
	// than an empty one. Say what is missing and stop — the title too, which
	// announced a report that then did not come.
	if r.TotalSessions == 0 {
		if r.EmptiedByPolicy {
			if noIndex {
				fmt.Fprintln(w, "deja: nothing to report — the trust policy withholds every session from this path")
				return
			}
			// The rule is named on stderr a line above; repeating "run `deja
			// index`" here sends the reader after a build that changes nothing.
			fmt.Fprintln(w, "deja: nothing to report — the trust policy withholds every indexed session from this path")
			return
		}
		if r.NarrowedBy != "" {
			fmt.Fprintf(w, "deja: no sessions match %s\n", r.NarrowedBy)
			fmt.Fprint(w, r.OlderThanWindow)
			fmt.Fprint(w, r.NoSuchRole)
			return
		}
		if r.HiddenBySettings != "" {
			if noIndex {
				fmt.Fprint(w, "deja: no agent sessions found in local stores\n"+r.HiddenBySettings)
				return
			}
			fmt.Fprint(w, "deja: nothing indexed yet\n"+r.HiddenBySettings)
			return
		}
		if noIndex {
			fmt.Fprintln(w, "deja: no agent sessions found in local stores")
			return
		}
		fmt.Fprintln(w, emptyIndexHint("nothing indexed yet"))
		return
	}
	fmt.Fprintf(w, "%sdeja stats%s\n", bold, reset)
	if noIndex {
		fmt.Fprintf(w, "%slocal agent stores, wrapped for sharing%s\n\n", faint, reset)
	} else {
		fmt.Fprintf(w, "%sindexed agent work, wrapped for sharing%s\n\n", faint, reset)
	}
	if headline := statsHeadline(r); headline != "" {
		fmt.Fprintf(w, "%s%s%s\n\n", bold, termwidth.Indent(headline, width, "", ""), reset)
	}
	fmt.Fprintf(w, "Sessions  %s%s%s\n", bold, grouped(r.TotalSessions), reset)
	fmt.Fprintf(w, "Messages  %s%s%s\n", bold, grouped(r.TotalMessages), reset)
	fmt.Fprintf(w, "Range     %s\n\n", statRange(r.DateRange.Start, r.DateRange.End))
	// `deja restore` matters entirely at one moment — an agent replaced a
	// function with something worse and the work was not committed — and
	// nobody reads a command list while panicking. So the number is stated
	// here, where someone reads calmly, and it is their own: the spans deja
	// holds are the part of a transcript every other tool discards (#577).
	if r.Spans > 0 {
		fmt.Fprintf(w, "Recover   %s%s%s span%s your agents replaced, across %s file%s\n",
			bold, grouped(r.Spans), reset, pluralS(r.Spans), grouped(r.SpanFiles), pluralS(r.SpanFiles))
		fmt.Fprintf(w, "          %sif something got clobbered:%s deja restore <file>\n\n", faint, reset)
	}
	if r.PreservedSessions > 0 {
		fmt.Fprintf(w, "Preserved %s%s%s deleted session%s still searchable in the index\n\n",
			bold, grouped(r.PreservedSessions), reset, pluralS(r.PreservedSessions))
	}
	if r.SidecarSize > 0 {
		fmt.Fprintf(w, "Semantic  sidecar %s\n\n", humanBytes(r.SidecarSize))
	}

	fmt.Fprintf(w, "%sBy harness%s\n", bold, reset)
	for _, h := range r.Harnesses {
		tag := statHarnessTag(h.Harness, color)
		pad := max(
			// visible width: [name]
			14-len(h.Harness)-2, 1)
		// The counts are padded columns, but the nouns are prose: a machine
		// with one session read "1 sessions  1 messages" eight lines above the
		// Highlights block that says "1 message" (#1598).
		fmt.Fprintf(w, "  %s%s %5s session%-2s %6s message%s\n", tag, strings.Repeat(" ", pad),
			grouped(h.Sessions), pluralS(h.Sessions), grouped(h.Messages), pluralS(h.Messages))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "%sTop projects%s\n", bold, reset)
	maxProject := 0
	for _, p := range r.TopProjects {
		if p.Sessions > maxProject {
			maxProject = p.Sessions
		}
	}
	// Name, count, bar: the count sits in its own right-aligned column, so the
	// numbers read down the list instead of floating at the end of each bar.
	wName, wCount := 0, len(grouped(maxProject))
	for _, p := range r.TopProjects {
		wName = max(wName, termwidth.Columns(stats.TrimRunes(search.SafeLine(p.Project), 18)))
	}
	for _, p := range r.TopProjects {
		name := stats.TrimRunes(search.SafeLine(p.Project), 18)
		fmt.Fprintf(w, "  %s%s  %*s  %s\n", name, strings.Repeat(" ", wName-termwidth.Columns(name)), wCount, grouped(p.Sessions),
			strings.Repeat(barGlyph, stats.ScaledBar(p.Sessions, maxProject, 18)))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "%sLast 12 months%s\n", bold, reset)
	// Twelve empty bars is what a broken index looks like, and a store whose
	// work is simply older than a year draws exactly that. The first screen
	// already answers this case with the range it does cover (#703).
	if monthlyTotal(r.Monthly) == 0 {
		if r.DateRange.Start != "" {
			fmt.Fprintf(w, "  none — this store covers %s → %s\n", statDay(r.DateRange.Start), statDay(r.DateRange.End))
		} else {
			fmt.Fprintln(w, "  none")
		}
	} else {
		for _, line := range monthChart(r.Monthly, color) {
			fmt.Fprintln(w, "  "+line)
		}
		// The chart is a window, and a store that mostly predates it reads as
		// if the visible bar were the whole shape — while Range, two lines
		// above, names months the chart never draws (#854).
		if shown, total := monthlyTotal(r.Monthly), r.TotalMessages; total > shown && shown*2 < total {
			fmt.Fprintf(w, "  %s of %s message%s are older than the chart — see the range above\n", grouped(total-shown), grouped(total), pluralS(total))
		}
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "%sHighlights%s\n", bold, reset)
	fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Longest session  %s message%s · %s · %s", grouped(r.Longest.Messages), pluralS(r.Longest.Messages), statHarnessTag(r.Longest.Harness, color), statLongestTitle(r, width))))
	fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Busiest day      %s · %s message%s", valueOrDash(statDay(r.BusiestDay.Date)), grouped(r.BusiestDay.Messages), pluralS(r.BusiestDay.Messages))))
	if !noIndex {
		printStatsRecall(w, r, width)
	}
}

func printStatsRecall(w io.Writer, r stats.Report, width int) {
	bold, reset := "", ""
	if statColorOK(w) {
		bold, reset = statBold, statReset
	}
	fmt.Fprintln(w)
	if r.RecallMachineWide {
		fmt.Fprintf(w, "%sRecall%s    whole machine — filters do not reach the recall log\n", bold, reset)
	} else {
		fmt.Fprintf(w, "%sRecall%s\n", bold, reset)
	}
	// The log keeps the last 14 days once it passes 1MB, so the count is not a
	// lifetime total — saying since when keeps it from reading like one (#763).
	//
	// The headline's "memory served N times" counts recalls and injections
	// together; this line used to count recalls alone under nearly the same
	// words, so the two read as a contradiction ("served 4 times", "Recalls
	// served 0"). It now gives the same total and says how it splits.
	served := "  Memory served    " + grouped(r.Recall.Recalls+r.Recall.Injections)
	if since := r.Recall.Since; !since.IsZero() {
		served += " since " + search.DisplayDate(since)
	}
	if r.Recall.Recalls+r.Recall.Injections > 0 {
		served += fmt.Sprintf(" · %d asked for by agents, %d injected by hooks", r.Recall.Recalls, r.Recall.Injections)
	}
	fmt.Fprintln(w, fitStatRow(width, served))
	if r.Recall.RawBytes > 0 && r.Recall.Bytes > 0 {
		ratio := r.Recall.RawBytes / int64(r.Recall.Bytes)
		if ratio >= 2 {
			fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Distilled        %s served from %s of transcripts — ~%d× less context", humanBytes(int64(r.Recall.Bytes)), humanBytes(r.Recall.RawBytes), ratio)))
		}
	}
	// When the whole log falls inside the week the line repeated Memory served.
	if r.WeekRecalls != r.Recall.Recalls || r.WeekInjected != r.Recall.Injections {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  This week        %d recall%s by your agents · %s re-used (plus %d auto-injection%s)",
			r.WeekRecalls, pluralS(r.WeekRecalls), humanBytes(int64(r.WeekBytes)), r.WeekInjected, pluralS(r.WeekInjected))))
	}
	if r.Recall.DejaVuMoments > 0 {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Déjà vu          %d prompt%s your own history already answered", r.Recall.DejaVuMoments, pluralS(r.Recall.DejaVuMoments))))
	}
	if r.Recall.ToolLines > 0 {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Tool-time hints  %d file rule%s, companion%s or fix pair%s surfaced before or after an action", r.Recall.ToolLines, pluralS(r.Recall.ToolLines), pluralS(r.Recall.ToolLines), pluralS(r.Recall.ToolLines))))
	}
	if r.Recall.FixesServed > 0 {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Error fixes      %d fix command%s served for a recurring error", r.Recall.FixesServed, pluralS(r.Recall.FixesServed))))
	}
	if c := r.Recall.Compaction; c != nil {
		if c.Measured > 0 {
			fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  After compaction %d first edit%s · median %g raw actions before edit · p75 %d",
				c.Measured, pluralS(c.Measured), c.MedianActions, c.P75Actions)))
		}
		if c.Pending > 0 || c.Unmeasured > 0 {
			fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Compact samples   %d pending · %d unmeasured", c.Pending, c.Unmeasured)))
		}
	}
	if r.AgentCredits > 0 {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Credited aloud   agents said \"déjà vu\" %d time%s (%d this week)", r.AgentCredits, pluralS(r.AgentCredits), r.WeekCredits)))
	}
	if r.UsedNotCredited > 0 {
		// The other half of the credit rate: a reply that names a recalled
		// session and does not say the line. At most — a session about deja
		// quotes ids in prose too (#3079).
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Used, not said   at most %d repl%s named a recalled session without the line (%d this week)",
			r.UsedNotCredited, map[bool]string{true: "y", false: "ies"}[r.UsedNotCredited == 1], r.WeekUsedNotCredited)))
	}
	if r.HandoffsIn > 0 {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Handoffs         %d session%s started from a handoff", r.HandoffsIn, pluralS(r.HandoffsIn))))
	}
	fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Injections       %d · %d session%s · %s", r.Recall.Injections, r.Recall.InjectedSessions, pluralS(r.Recall.InjectedSessions), humanBytes(int64(r.Recall.InjectedBytes)))))
	// A rate of zero says nothing a reader can act on; it is printed when some
	// recalls did come back empty.
	if r.Recall.EmptyResultRate > 0 {
		fmt.Fprintln(w, fitStatRow(width, fmt.Sprintf("  Empty results    %.1f%%", r.Recall.EmptyResultRate*100)))
	}
}

// fitStatRow wraps a "  Label    value" row to the screen with the rest of the
// value under the value column, so a long row does not fold mid-word under
// the label. A pipe gets the row as it was.
func fitStatRow(width int, row string) string {
	if width <= 0 || termwidth.Columns(visibleText(row)) <= width || strings.Contains(row, "\x1b") {
		return row
	}
	hang := statRowValueColumn(row)
	return termwidth.Indent(strings.TrimLeft(row[hang:], " "), width, row[:hang], strings.Repeat(" ", termwidth.Columns(row[:hang])))
}

// statRowValueColumn is where a row's value starts: after the label and the
// run of two or more spaces that pads it.
func statRowValueColumn(row string) int {
	i := 2
	for i < len(row) {
		if row[i] == ' ' && i+1 < len(row) && row[i+1] == ' ' {
			j := i
			for j < len(row) && row[j] == ' ' {
				j++
			}
			return j
		}
		i++
	}
	return 2
}

// statLongestTitle is the longest session's title, cut to what is left of the
// screen after the rest of its row.
func statLongestTitle(r stats.Report, width int) string {
	title := valueOrDash(search.SafeNoteTitle(r.Longest.Title))
	if width <= 0 {
		return title
	}
	used := termwidth.Columns(fmt.Sprintf("  Longest session  %d message%s · [%s] · ", r.Longest.Messages, pluralS(r.Longest.Messages), r.Longest.Harness))
	return cutToWidth(title, width-used)
}

// statRange gives both ends the year once they fall in different years:
// "Jul 8 2025 → Jun 29" read as a range inside one year.
func statRange(start, end string) string {
	a, b := statDay(start), statDay(end)
	if s, err := time.Parse("2006-01-02", start); err == nil {
		if e, err := time.Parse("2006-01-02", end); err == nil && s.Year() != e.Year() {
			a, b = s.Format("Jan 2 2006"), e.Format("Jan 2 2006")
		}
	}
	return valueOrDash(a) + " → " + valueOrDash(b)
}

// statDay prints a "2006-01-02" day the way the other screens do: "Mar 27"
// this year, "Nov 29 2025" otherwise. Anything else is printed as it came.
func statDay(day string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	if t.Year() == time.Now().Year() {
		return t.Format("Jan 2")
	}
	return t.Format("Jan 2 2006")
}

func statColorOK(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// statHarnessTag closes every attribute it opens. It used to re-arm bold after
// the reset, which no stats caller wants: the "By harness" counts and the whole
// "Busiest day" line below it rendered bold because that escape had no closer.
func statHarnessTag(h string, color bool) string {
	return harnesscolor.Tag(h, color)
}
