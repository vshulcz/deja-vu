package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

type doctorSourceRow struct {
	Name             string `json:"name"`
	Location         string `json:"location"`
	Excluded         string `json:"excluded,omitempty"`
	Sessions         int    `json:"sessions"`
	Messages         int    `json:"messages"`
	SizeBytes        int64  `json:"size_bytes"`
	Size             string `json:"size"`
	Redacted         int    `json:"redacted"`
	NeverRead        int    `json:"never_read,omitempty"`
	ExcludedPatterns int    `json:"excluded_patterns,omitempty"`
	ExcludedSessions int    `json:"excluded_sessions,omitempty"`
	Note             string `json:"note,omitempty"`
	active           bool
	tsvLine          string
}

type doctorSourcesReport struct {
	SchemaVersion int               `json:"schema_version"`
	Sources       []doctorSourceRow `json:"sources"`
}

// presentFiles is one path if it exists, nothing otherwise: a store deja names
// but does not have should weigh nothing rather than the directory around it.
func presentFiles(paths ...string) []string {
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			out = append(out, p)
		}
	}
	return out
}

func cursorReadFiles() []string {
	return append(sources.CursorTranscripts(), sources.CursorDBs()...)
}

// grokReadFiles returns both Grok session files and the SQLite store.
func grokReadFiles() []string {
	files := sources.GrokSessionFiles()
	if db := sources.GrokDB(); db != "" {
		files = append(files, db)
	}
	return files
}

// filesSize sums distinct existing file sizes without double counting shared discovery paths.
func filesSize(paths []string) int64 {
	seen := map[string]bool{}
	var total int64
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			total += fi.Size()
		}
	}
	return total
}

// commonDir finds the deepest common parent directory containing every path.
func commonDir(paths []string) string {
	dir := ""
	for _, p := range paths {
		if p == "" {
			continue
		}
		d := filepath.Dir(p)
		if dir == "" {
			dir = d
			continue
		}
		for dir != d && !strings.HasPrefix(d+string(filepath.Separator), dir+string(filepath.Separator)) {
			parent := filepath.Dir(dir)
			if parent == dir {
				return dir
			}
			dir = parent
		}
	}
	return dir
}

// projectExcludePatterns counts non-harness project exclude rules.
func projectExcludePatterns() int {
	n := 0
	for _, pattern := range sources.ExclusionPatterns() {
		if !strings.HasPrefix(pattern, "harness:") {
			n++
		}
	}
	return n
}

func harnessExclusionSource(name string) string {
	for excluded := range strings.SplitSeq(os.Getenv("DEJA_EXCLUDE_HARNESSES"), ",") {
		if strings.EqualFold(strings.TrimSpace(excluded), name) {
			return "DEJA_EXCLUDE_HARNESSES"
		}
	}
	return sources.ExcludePath()
}

func harnessExclusionReason(name string) string {
	setting := harnessExclusionSource(name)
	if setting == "DEJA_EXCLUDE_HARNESSES" {
		return "excluded — " + setting
	}
	return fmt.Sprintf("excluded — `harness:%s` is in %s", name, setting)
}

func rootsOrDefault(roots []string, def string) string {
	if len(roots) == 0 {
		return def
	}
	return strings.Join(roots, string(os.PathListSeparator))
}

func runDoctorSources(dir string, all, jsonOut bool, w io.Writer) error {
	rows := collectDoctorSources(dir)
	selected := make([]doctorSourceRow, 0, len(rows))
	for _, r := range rows {
		if all || r.active {
			selected = append(selected, r)
		}
	}
	if jsonOut {
		if selected == nil {
			selected = []doctorSourceRow{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doctorSourcesReport{
			SchemaVersion: jsonout.Version,
			Sources:       selected,
		})
	}
	if !all && len(selected) == 0 {
		fmt.Fprintf(w, "no active sessions across %d stores (pass `--all` to list all stores)\n", len(rows))
		return nil
	}
	for _, r := range selected {
		_, _ = io.WriteString(w, r.tsvLine)
	}
	return nil
}

func collectDoctorSources(dir string) []doctorSourceRow {
	redactions := map[string]int{}
	if red, err := index.Redactions(dir); err == nil {
		redactions = red.Files
	}
	neverRead := index.HarnessUnreadCounts(dir)
	unreadNote := func(name string) (int, string) {
		if u := neverRead[name]; u > 0 {
			return u, "\t(" + doctorCount(u, "transcript") + " unread — `deja index`)"
		}
		return 0, ""
	}
	antigravityRoots := sources.AntigravityRoots()
	antigravityLocation := doctorAntigravityLocation()
	items := []struct {
		name, location string
		roots          []string
		files          func() []string
		load           func() []model.Session
	}{
		{"claude", strings.Join(sources.ClaudeRoots(), string(os.PathListSeparator)), sources.ClaudeRoots(), sources.ClaudeFiles, sources.LoadClaude},
		{"codex", strings.Join(sources.CodexRoots(), string(os.PathListSeparator)), sources.CodexRoots(), sources.CodexFiles, sources.LoadCodex},
		{"trae", sources.TraeRoot(), []string{sources.TraeRoot()}, sources.TraeFiles, sources.LoadTrae},
		{"freehand", sources.FreeHandHome(), sources.FreeHandRoots(), sources.FreeHandSessionFiles, sources.LoadFreeHand},
		{"gemini", sources.GeminiRoot(), []string{filepath.Join(sources.GeminiRoot(), "tmp")}, sources.GeminiChatFiles, sources.LoadGemini},
		{"cursor", strings.Join([]string{sources.CursorUserRoot(), sources.CursorCLIRoot()}, string(os.PathListSeparator)), []string{sources.CursorUserRoot(), sources.CursorCLIRoot()}, cursorReadFiles, sources.LoadCursor},
		{"antigravity", antigravityLocation, antigravityRoots, sources.AntigravityTranscripts, sources.LoadAntigravity},
		{"grok", sources.GrokRoot(), []string{sources.GrokRoot()}, grokReadFiles, func() []model.Session {
			return append(sources.LoadGrok(), sources.LoadGrokDB()...)
		}},
		{"qwen", filepath.Join(sources.QwenRoot(), "projects"), []string{filepath.Join(sources.QwenRoot(), "projects")}, sources.QwenSessionFiles, sources.LoadQwen},
		{"gigacode", filepath.Join(sources.GigaCodeRoot(), "projects"), []string{filepath.Join(sources.GigaCodeRoot(), "projects")}, sources.GigaCodeSessionFiles, sources.LoadGigaCode},
		{"qoder", filepath.Join(sources.QoderRoot(), "projects"), []string{filepath.Join(sources.QoderRoot(), "projects")}, sources.QoderSessionFiles, sources.LoadQoder},
		{"codebuddy", strings.Join(append(sources.CodeBuddyRoots(), sources.CodeBuddyIDE4Roots()...), string(os.PathListSeparator)),
			append(sources.CodeBuddyRoots(), sources.CodeBuddyIDE4Roots()...), sources.CodeBuddyAllFiles, sources.LoadCodeBuddyAll},
		{"codearts", sources.CodeArtsRoot(), []string{sources.CodeArtsRoot()}, sources.CodeArtsFiles, sources.LoadCodeArts},
		{"doubao", sources.DoubaoRoot(), []string{sources.DoubaoRoot()}, sources.DoubaoFiles, sources.LoadDoubao},
		{"kimi", filepath.Join(sources.KimiRoot(), "sessions"), []string{filepath.Join(sources.KimiRoot(), "sessions")}, sources.KimiSessionFiles, sources.LoadKimi},
		{"goose", filepath.Join(sources.GooseRoot(), "sessions"), sources.GooseSessionsDirs(), sources.GooseSessionFiles, sources.LoadGoose},
		{"hermes", sources.HermesProfilesRoot(), []string{sources.HermesProfilesRoot()}, sources.HermesSessionFiles, sources.LoadHermes},
		{"copilot", sources.CopilotRoot(), []string{sources.CopilotRoot()}, sources.CopilotSessionFiles, sources.LoadCopilot},
		{"copilot-chat", rootsOrDefault(sources.CopilotChatRoots(), sources.CopilotChatDefaultRoot()), sources.CopilotChatRoots(), sources.CopilotChatSessionFiles, sources.LoadCopilotChat},
		{"cline", sources.ClineSessionsDir(), append([]string{sources.ClineSessionsDir()}, sources.ClineLegacyRoots()...), sources.ClineSessionFiles, sources.LoadCline},
		{"roo", rootsOrDefault(sources.RooRoots(), sources.RooDefaultRoot()), sources.RooRoots(), sources.RooTaskFiles, sources.LoadRoo},
		{"kilocode", rootsOrDefault(sources.KiloRoots(), sources.KiloDefaultRoot()), sources.KiloRoots(), sources.KiloSessionFiles, sources.LoadKilo},
		{"cherrystudio", rootsOrDefault(sources.CherryStudioAllRoots(), sources.CherryStudioDefaultRoot()), sources.CherryStudioAllRoots(), sources.CherryStudioSessionFiles, sources.LoadCherryStudio},
		{"kiro", sources.KiroRoot(), []string{sources.KiroRoot()}, sources.KiroSessionFiles, sources.LoadKiro},
		{"senpi", sources.SenpiRoot(), []string{sources.SenpiRoot()}, sources.SenpiSessionFiles, sources.LoadSenpi},
		{"kimchi", sources.KimchiRoot(), []string{sources.KimchiRoot()}, sources.KimchiSessionFiles, sources.LoadKimchi},
		{"commandcode", sources.CommandCodeRoot(), []string{sources.CommandCodeRoot()}, sources.CommandCodeSessionFiles, sources.LoadCommandCode},
		{"clawcode", sources.ClawCodeRoot(), sources.ClawCodeRoots(), sources.ClawCodeSessionFiles, sources.LoadClawCode},
		{"ante", sources.AnteRoot(), sources.AnteRoots(), sources.AnteSessionFiles, sources.LoadAnte},
		{"zcode", sources.ZCodeRoot(), []string{sources.ZCodeRoot()}, sources.ZCodeSessionFiles, sources.LoadZCode},
		{"gjc", sources.GjcRoot(), []string{sources.GjcRoot()}, sources.GjcSessionFiles, sources.LoadGjc},
		{"continue", filepath.Join(sources.ContinueRoot(), "sessions"), []string{filepath.Join(sources.ContinueRoot(), "sessions")}, sources.ContinueSessionFiles, sources.LoadContinue},
		{"pi", sources.PiRoot(), []string{sources.PiRoot()}, sources.PiSessionFiles, sources.LoadPi},
		{"omp", sources.OmpRoot(), []string{sources.OmpRoot()}, sources.OmpSessionFiles, sources.LoadOmp},
		{"prime", sources.PrimeRoot(), sources.PrimeRoots(), sources.PrimeSessionFiles, sources.LoadPrime},
		{"amp", sources.AmpRoot(), []string{sources.AmpRoot()}, sources.AmpThreadFiles, sources.LoadAmp},
		{"openclaw", sources.OpenClawRoot(), []string{sources.OpenClawRoot()}, sources.OpenClawStoreFiles, sources.LoadOpenClaw},
		{"codewhale", sources.CodeWhaleRoot(), sources.CodeWhaleRoots(), sources.CodeWhaleSessionFiles, sources.LoadCodeWhale},
		{"junie", sources.JunieRoot(), []string{sources.JunieRoot()}, sources.JunieSessionFiles, sources.LoadJunie},
		{"jetbrains", sources.JetBrainsRoot(), []string{sources.JetBrainsRoot()}, sources.JetBrainsSessionFiles, sources.LoadJetBrains},
		{"windsurf", sources.WindsurfRoot(), []string{sources.WindsurfRoot()}, sources.WindsurfSessionFiles, sources.LoadWindsurf},
		{"reasonix", sources.ReasonixRoot(), sources.ReasonixRoots(), sources.ReasonixSessionFiles, sources.LoadReasonix},
		{"muse", sources.MuseRoot(), sources.MuseRoots(), sources.MuseSessionFiles, sources.LoadMuse},
		{"mcode", sources.McodeRoot(), []string{sources.McodeRoot()}, sources.McodeSessionFiles, sources.LoadMcode},
		{"deepseek", sources.DeepSeekRoot(), []string{sources.DeepSeekRoot()}, sources.DeepSeekSessionFiles, sources.LoadDeepSeek},
		{"zed", sources.ZedDB(), []string{sources.ZedDB()}, func() []string { return presentFiles(sources.ZedDB()) }, sources.LoadZed},
		{"devin", filepath.Dir(sources.DevinSessionsDB()), []string{filepath.Dir(sources.DevinSessionsDB())}, sources.DevinFiles, sources.LoadDevin},
		{"mimo", sources.MimoDB(), []string{sources.MimoDB()}, func() []string { return presentFiles(sources.MimoDB()) }, sources.LoadMimo},
		{"teleagent", sources.TeleAgentDataDir(), sources.TeleAgentDBs(), sources.TeleAgentSessionFiles, sources.LoadTeleAgent},
		{"omnigent", sources.OmnigentDB(), []string{sources.OmnigentDB()}, func() []string { return presentFiles(sources.OmnigentDB()) }, sources.LoadOmnigent},
		{"orca", sources.OrcaDB(), sources.OrcaDBPaths(), sources.OrcaFiles, sources.LoadOrca},
		{"zenflow", sources.ZenflowDB(), []string{sources.ZenflowDB()}, func() []string { return presentFiles(sources.ZenflowDB()) }, sources.LoadZenflow},
		{"pi-desktop", sources.PiDesktopRoot(), []string{sources.PiDesktopRoot()}, sources.PiDesktopSessionFiles, sources.LoadPiDesktop},
		{"pi-roam", sources.PiRoamRoot(), []string{sources.PiRoamRoot()}, sources.PiRoamDBs, sources.LoadPiRoam},
		{"crush", sources.CrushDataHome(), sources.CrushDBs(), sources.CrushDBs, sources.LoadCrush},
		{"deja", sources.NotesFile(), []string{sources.NotesFile()}, func() []string { return presentFiles(sources.NotesFile()) }, sources.LoadNotes},
	}

	skipStore := sources.ExcludedHarnesses()
	rows := make([]doctorSourceRow, len(items))
	present := make([]bool, len(items))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, it := range items {
		if sources.StoreSilenced(it.name) {
			continue
		}
		present[i] = true
		if sources.HarnessExcludedIn(skipStore, it.name) {
			reason := harnessExclusionReason(it.name)
			rows[i] = doctorSourceRow{
				Name:     it.name,
				Location: it.location,
				Excluded: reason,
				active:   true,
				tsvLine:  fmt.Sprintf("%s\t%s\t%s\n", it.name, it.location, reason),
			}
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			redacted := 0
			for _, root := range it.roots {
				redacted += redactionsUnder(redactions, root)
			}
			allFiles := it.files()
			read := presentFiles(allFiles...)
			size := filesSize(read)
			location := it.location
			// Keep doctorAntigravityLocation's summary; commonDir collapses ~/.gemini and Orca roots to $HOME.
			if where := commonDir(read); where != "" && it.name != "antigravity" {
				location = where
			}
			var raw []model.Session
			if len(allFiles) > 0 {
				raw = it.load()
			}
			ss := sources.FilterSessions(raw)
			excluded := len(raw) - len(ss)
			sessCount := sources.CountSessions(ss)
			msg := sources.CountMessages(ss)
			problemNote := ""
			if denied, whole := firstDeniedDir(it.roots); denied != "" {
				problemNote = "\t(cannot be read — permission denied on " + denied + ")"
			} else if !whole {
				problemNote = "\t(permissions not fully checked — too many directories to walk)"
			}
			if it.name == "cursor" && len(sources.CursorDBs()) > 0 && !sources.SQLite3Available() {
				problemNote = "\t(" + sources.SQLite3Problem() + " — Cursor IDE sessions unavailable)"
			}
			if it.name == "zed" {
				if reason := sources.SkipReason("zed"); reason != "" {
					problemNote = "\t(" + reason + " — Zed threads unavailable)"
				}
			}
			if it.name == "windsurf" {
				if reason := sources.SkipReason("windsurf"); reason != "" {
					problemNote = "\t(" + reason + " — those conversations unavailable)"
				}
			}
			exclPats := projectExcludePatterns()
			note := problemNote
			if exclPats > 0 {
				note += fmt.Sprintf("\texcluded-patterns=%d", exclPats)
			}
			if excluded > 0 {
				note += fmt.Sprintf("\texcluded-sessions=%d", excluded)
			}
			unreadCount, uNote := unreadNote(it.name)
			note += uNote
			szStr := humanBytes(size)
			rows[i] = doctorSourceRow{
				Name:             it.name,
				Location:         location,
				Sessions:         sessCount,
				Messages:         msg,
				SizeBytes:        size,
				Size:             szStr,
				Redacted:         redacted,
				NeverRead:        unreadCount,
				ExcludedPatterns: exclPats,
				ExcludedSessions: excluded,
				Note:             strings.TrimSpace(strings.ReplaceAll(note, "\t", " ")),
				active:           sessCount > 0 || msg > 0 || unreadCount > 0 || redacted > 0 || excluded > 0 || problemNote != "",
				tsvLine:          fmt.Sprintf("%s\t%s\tsessions=%d messages=%d size=%s redacted=%d%s\n", it.name, location, sessCount, msg, szStr, redacted, note),
			}
		})
	}
	wg.Wait()

	var out []doctorSourceRow
	for i, r := range rows {
		if present[i] {
			out = append(out, r)
		}
	}

	if row, ok := collectAiderSource(redactions, skipStore, unreadNote); ok {
		out = append(out, row)
	}
	if row, ok := collectOpencodeSource(redactions, skipStore, unreadNote); ok {
		out = append(out, row)
	}

	return out
}

func collectAiderSource(redactions map[string]int, skipStore map[string]bool, unreadNote func(string) (int, string)) (doctorSourceRow, bool) {
	if sources.StoreSilenced("aider") {
		return doctorSourceRow{}, false
	}
	aiderLocationForSkip := filepath.Join(sources.Home(), ".aider.chat.history.md")
	if sources.HarnessExcludedIn(skipStore, "aider") {
		reason := harnessExclusionReason("aider")
		return doctorSourceRow{
			Name:     "aider",
			Location: aiderLocationForSkip,
			Excluded: reason,
			active:   true,
			tsvLine:  fmt.Sprintf("aider\t%s\t%s\n", aiderLocationForSkip, reason),
		}, true
	}
	aiderFiles := sources.AiderFiles()
	var aiderSize int64
	aiderRedactions := 0
	for _, p := range aiderFiles {
		if fi, err := os.Stat(p); err == nil {
			aiderSize += fi.Size()
		}
		aiderRedactions += redactions[p]
	}
	rawAiderSessions := sources.LoadAider()
	aiderSessions := sources.FilterSessions(rawAiderSessions)
	aiderMessages := 0
	for _, s := range aiderSessions {
		aiderMessages += sources.CountMessages([]model.Session{s})
	}
	aiderLocation := aiderLocationForSkip
	if roots := os.Getenv("DEJA_AIDER_ROOTS"); roots != "" {
		aiderLocation += string(os.PathListSeparator) + roots
	}
	exclPats := projectExcludePatterns()
	excluded := len(rawAiderSessions) - len(aiderSessions)
	note := ""
	if exclPats > 0 {
		note = fmt.Sprintf("\texcluded-patterns=%d", exclPats)
	}
	if excluded > 0 {
		note += fmt.Sprintf("\texcluded-sessions=%d", excluded)
	}
	unreadCount, uNote := unreadNote("aider")
	note += uNote
	if len(rawAiderSessions) == 0 {
		note += "\tnote=" + aiderNoHistoryHint
	}
	sessCount := sources.CountSessions(aiderSessions)
	szStr := humanBytes(aiderSize)
	return doctorSourceRow{
		Name:             "aider",
		Location:         aiderLocation,
		Sessions:         sessCount,
		Messages:         aiderMessages,
		SizeBytes:        aiderSize,
		Size:             szStr,
		Redacted:         aiderRedactions,
		NeverRead:        unreadCount,
		ExcludedPatterns: exclPats,
		ExcludedSessions: excluded,
		Note:             strings.TrimSpace(strings.ReplaceAll(note, "\t", " ")),
		active:           sessCount > 0 || aiderMessages > 0 || unreadCount > 0 || aiderRedactions > 0 || excluded > 0,
		tsvLine:          fmt.Sprintf("aider\t%s\tsessions=%d messages=%d size=%s redacted=%d%s\n", aiderLocation, sessCount, aiderMessages, szStr, aiderRedactions, note),
	}, true
}

func collectOpencodeSource(redactions map[string]int, skipStore map[string]bool, unreadNote func(string) (int, string)) (doctorSourceRow, bool) {
	if sources.StoreSilenced("opencode") {
		return doctorSourceRow{}, false
	}
	if sources.HarnessExcludedIn(skipStore, "opencode") {
		reason := harnessExclusionReason("opencode")
		return doctorSourceRow{
			Name:     "opencode",
			Location: sources.OpencodeDB(),
			Excluded: reason,
			active:   true,
			tsvLine:  fmt.Sprintf("opencode\t%s\t%s\n", sources.OpencodeDB(), reason),
		}, true
	}
	var size int64
	if fi, err := os.Stat(sources.OpencodeDB()); err == nil {
		size = fi.Size()
	}
	s, m, countErr := sources.OpencodeCounts()
	opencodeExcluded := 0
	if len(sources.ExclusionPatterns()) > 0 {
		raw := sources.LoadOpencode()
		kept := sources.FilterSessions(raw)
		opencodeExcluded = len(raw) - len(kept)
		dropped := 0
		for _, x := range raw {
			if sources.ExcludedProject(x.Project) {
				dropped += len(x.Messages)
			}
		}
		s, m = max(0, s-opencodeExcluded), max(0, m-dropped)
	}
	exclPats := projectExcludePatterns()
	problemNote := ""
	if size > 0 && !sources.SQLite3Available() {
		problemNote = "\t(" + sources.SQLite3Problem() + " — opencode sessions unavailable)"
	}
	note := problemNote
	if exclPats > 0 {
		note += fmt.Sprintf("\texcluded-patterns=%d", exclPats)
	}
	if opencodeExcluded > 0 {
		note += fmt.Sprintf("\texcluded-sessions=%d", opencodeExcluded)
	}
	if countErr != nil && sources.SQLite3Available() {
		reason := "sqlite3: " + countErr.Error()
		if line := sources.ExitStderrLine(countErr); line != "" {
			reason = "sqlite3: " + line
		}
		if f, err := os.Open(sources.OpencodeDB()); err != nil {
			reason = err.Error()
		} else {
			_ = f.Close()
		}
		problemNote = "\t(cannot be read — " + reason + ")"
		note = problemNote + note
	}
	unreadCount, uNote := unreadNote("opencode")
	note += uNote
	szStr := humanBytes(size)
	return doctorSourceRow{
		Name:             "opencode",
		Location:         sources.OpencodeDB(),
		Sessions:         s,
		Messages:         m,
		SizeBytes:        size,
		Size:             szStr,
		Redacted:         redactions[sources.OpencodeDB()],
		NeverRead:        unreadCount,
		ExcludedPatterns: exclPats,
		ExcludedSessions: opencodeExcluded,
		Note:             strings.TrimSpace(strings.ReplaceAll(note, "\t", " ")),
		active:           s > 0 || m > 0 || unreadCount > 0 || redactions[sources.OpencodeDB()] > 0 || opencodeExcluded > 0 || problemNote != "",
		tsvLine:          fmt.Sprintf("opencode\t%s\tsessions=%d messages=%d size=%s redacted=%d%s\n", sources.OpencodeDB(), s, m, szStr, redactions[sources.OpencodeDB()], note),
	}, true
}

func redactionsUnder(files map[string]int, root string) int {
	total := 0
	for p, n := range files {
		if p == root || strings.HasPrefix(p, root+string(os.PathSeparator)) {
			total += n
		}
	}
	return total
}

func pathSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type()&os.ModeSymlink == 0 && !d.IsDir() {
			if fi, e := d.Info(); e == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}
