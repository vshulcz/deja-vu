// Package sources reads each AI coding tool's session stores into model.Session values.
package sources

import (
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// Harness is one AI tool deja ingests. Everything the index needs to discover,
// load, match and parse a tool's sessions lives in a single registry entry, so
// adding a harness is one entry here instead of edits scattered across the index
// dispatch (load, path-match, full-parse, incremental-parse). Signatures use
// primitives only (no index types) to keep sources a dependency-free leaf.
type Harness struct {
	Name  string                 // coarse name: claude, codex, cursor, ...
	Load  func() []model.Session // full cold load of every session
	Files func() []string        // current on-disk files to consider for indexing
	Kinds []FileKind             // one or more on-disk file shapes to match+parse
	// switched marks a Load the read switches wrap.
	switched bool
}

// FileKind is one on-disk file shape belonging to a harness. A harness can have
// several (codex has rollout logs and a history file; cursor has an IDE sqlite
// db and CLI transcripts), each matched and parsed differently.
type FileKind struct {
	// Name is the fine-grained kind reported for a path (e.g. "codex-history").
	Name  string
	Match func(path string) bool
	// Parse does a full parse. sinceNano>0 asks db-backed kinds to return only
	// sessions newer than that instant; file kinds ignore it.
	Parse func(path string, sinceNano int64) ([]model.Session, error)
	// ParseFrom resumes an incremental parse: offset for append-only text logs,
	// sinceNano for db-backed kinds. nil means the kind is not incremental.
	ParseFrom func(path string, offset, sinceNano int64) ([]model.Session, error)
	// ParseDBDelta resumes an incremental parse of a db-backed kind using its
	// time watermark and persisted cursor, returning updated sessions and the
	// next cursor token to persist on success.
	ParseDBDelta func(path string, sinceNano int64, cursor string) ([]model.Session, string, error)
	// CaptureDBCursor snapshots a db-backed store's cursor after a full build so
	// the next incremental pass starts from a rowid anchor rather than rescanning.
	CaptureDBCursor func(path string) string
	// Resumes reports whether the bytes from offset can be read on their own
	// and added to what is stored. nil means always. A kind whose new lines can
	// rewrite a record already stored says no, and the file is read whole.
	Resumes func(path string, offset int64) bool
	// Sidecar fingerprints the files beside a transcript that the reader takes
	// the session's title, workspace or clock from. The agent writes them
	// without touching the transcript, late or on a rename, so the fingerprint
	// is part of the file state and a change re-reads the session (#4319,
	// #4446). nil when the transcript holds it all.
	Sidecar func(path string) (size, stamp int64)
	// dbBacked marks SQLite-backed FileKinds for unified WAL/SHM watermarking.
	dbBacked bool
	// switched marks a Parse and ParseFrom the read switches wrap.
	switched bool
}

// IsDBBacked reports whether k reads a SQLite database store.
func (k FileKind) IsDBBacked() bool { return k.dbBacked }

func sinceTime(nano int64) time.Time { return time.Unix(0, nano) }

// fullParse/offsetParse adapt parsers that take no time cursor to the FileKind
// signatures without a wrapper at every call site.
func fullParse(f func(string) ([]model.Session, error)) func(string, int64) ([]model.Session, error) {
	return func(p string, _ int64) ([]model.Session, error) { return f(p) }
}

func offsetParse(f func(string, int64) ([]model.Session, error)) func(string, int64, int64) ([]model.Session, error) {
	return func(p string, off, _ int64) ([]model.Session, error) { return f(p, off) }
}

// dbParse/dbParseFrom handle the db-backed kinds — opencode, cursor, goose,
// grok, hermes and zed — which filter by time rather than byte offset.
// dbParse reads a database store whole or from its watermark. A read that
// fails records the store as unread, as the full build's loaders do: a pass
// that skipped a store whose query failed exited 0 (#5517).
func dbParse(full func(string) ([]model.Session, error), since func(string, time.Time) ([]model.Session, error)) func(string, int64) ([]model.Session, error) {
	return func(p string, nano int64) ([]model.Session, error) {
		var ss []model.Session
		var err error
		if nano > 0 {
			ss, err = since(p, sinceTime(nano))
		} else {
			ss, err = full(p)
		}
		return dbRead(p, ss, err), err
	}
}

func dbParseFrom(full func(string) ([]model.Session, error), since func(string, time.Time) ([]model.Session, error)) func(string, int64, int64) ([]model.Session, error) {
	parse := dbParse(full, since)
	return func(p string, _ int64, nano int64) ([]model.Session, error) { return parse(p, nano) }
}

func dbParseDelta(delta func(string, time.Time, string) ([]model.Session, string, error)) func(string, int64, string) ([]model.Session, string, error) {
	return func(p string, nano int64, cursor string) ([]model.Session, string, error) {
		var since time.Time
		if nano > 0 {
			since = sinceTime(nano)
		}
		ss, next, err := delta(p, since, cursor)
		return dbRead(p, ss, err), next, err
	}
}

// resumesUnlessAnswering is the Resumes of a format that files a tool call and
// its result as two lines joined by an id. A tail that answers a call made
// before it cannot be read on its own: the call is stored already, without the
// exit status or the refusal its result carries, and only a read that holds
// both marks it (#4443). hint is a substring every call and result line holds,
// so the rest of the tail is not decoded; answers gives the ids of the calls a
// line makes and the id of the call it answers, when the answer changes what
// the call recorded.
func resumesUnlessAnswering(hint string, answers func(m map[string]any) (calls []string, answered string)) func(string, int64) bool {
	return func(path string, offset int64) bool {
		if offset <= 0 {
			return true
		}
		made := map[string]bool{}
		ok := true
		_ = scanJSONLHinted(path, offset, []byte(hint), func(m map[string]any) {
			if !ok {
				return
			}
			calls, answered := answers(m)
			for _, id := range calls {
				made[id] = true
			}
			if answered != "" && !made[answered] {
				ok = false
			}
		})
		return ok
	}
}

func hasBase(p, base string) bool { return filepath.Base(p) == base }

// underRoot is the plain claim a single-root harness makes: this path is inside
// my store and has my extension.
func underRoot(p, root, ext string) bool {
	return ingestio.UnderRoot(p, root, ext)
}

// Registry returns the harnesses deja reads, in load order. Flattening the
// kinds preserves the original path-match precedence (matches are on disjoint
// roots/basenames, so order only needs to stay deterministic).
//
// DEJA_STORES narrows it; without that variable this is every harness deja
// knows, which is what it has always been.
func Registry() []Harness {
	all := allHarnesses()
	want, ok := storesSelection()
	if !ok {
		return all
	}
	out := make([]Harness, 0, len(want))
	for _, h := range all {
		if want[h.Name] {
			out = append(out, h)
		}
	}
	return out
}

// StoresToRead is Registry less the stores the reader excluded with a
// `harness:` line or DEJA_EXCLUDE_HARNESSES. Every pass that walks or opens a
// store starts here, so the exclusion holds on the incremental pass and the
// freshness check as it does on a rebuild (#5394).
func StoresToRead() []Harness {
	reg := Registry()
	skip := ExcludedHarnesses()
	if len(skip) == 0 {
		return reg
	}
	out := make([]Harness, 0, len(reg))
	for _, h := range reg {
		if !HarnessExcludedIn(skip, h.Name) {
			out = append(out, h)
		}
	}
	return out
}

// StoreRead reports whether a store is one StoresToRead keeps, for callers
// with their own list of stores.
func StoreRead(name string) bool { return !StoreSilenced(name) && !HarnessExcluded(name) }

// OutsideStoresRead reports a transcript path that belongs to a store this run
// does not read. The index keeps such a row as it was, and a freshness check
// that counted it as a change re-ran the pass on every search.
func OutsideStoresRead(p string) bool {
	for _, h := range allHarnesses() {
		for _, k := range h.Kinds {
			if k.Match != nil && k.Match(p) {
				return !StoreRead(h.Name)
			}
		}
	}
	return false
}

func allHarnesses() []Harness { return withSubagentSwitch(harnessTable()) }

func harnessTable() []Harness { //nolint:funlen // one entry per supported harness
	underClaude := claudeRootMatcher()
	return []Harness{
		{
			Name: "claude", Load: LoadClaude, Files: ClaudeFiles,
			Kinds: []FileKind{
				{
					// First: a prompt log moved under the transcript root is
					// still the prompt log.
					Name:      "claude-history",
					Match:     IsClaudeHistory,
					Parse:     fullParse(ParseClaudeHistory),
					ParseFrom: offsetParse(ParseClaudeHistoryFromOffset),
				},
				{
					Name:      "claude-mem",
					dbBacked:  true,
					Match:     IsClaudeMemDB,
					Parse:     dbParse(ParseClaudeMemDB, ParseClaudeMemDBSince),
					ParseFrom: dbParseFrom(ParseClaudeMemDB, ParseClaudeMemDBSince),
				},
				{
					Name:  "claude-memory",
					Match: func(p string) bool { return isClaudeAutoMemoryFile(p, underClaude) },
					Parse: fullParse(ParseClaudeAutoMemoryFile),
				},
				{
					Name:      "claude",
					Match:     func(p string) bool { return ingestio.HasExt(p, ".jsonl") && underClaude(p) },
					Parse:     fullParse(ParseClaudeFile),
					ParseFrom: offsetParse(ParseClaudeFileFromOffset),
					Resumes:   claudeResumes,
				},
			},
		},
		{
			Name: "codearts", Load: LoadCodeArts, Files: CodeArtsFiles,
			Kinds: []FileKind{{
				Name:      "codearts",
				Match:     IsCodeArtsHistory,
				Parse:     fullParse(ParseCodeArtsFile),
				ParseFrom: offsetParse(parseCodeArtsFileFromOffset),
				Resumes:   codeartsResumes,
			}},
		},
		{
			// Doubao Desktop keeps its conversations in a Chromium IndexedDB
			// LevelDB directory, one store per profile. A change to any of
			// the directory's files re-reads the store whole: records are
			// rewritten and superseded in place, so there is no append-only
			// tail to resume from.
			Name: "doubao", Load: LoadDoubao, Files: DoubaoFiles,
			Kinds: []FileKind{{
				Name:      "doubao",
				Match:     IsDoubaoLevelDbFile,
				Parse:     fullParse(ParseDoubaoFile),
				ParseFrom: dbParseFrom(ParseDoubaoFile, ParseDoubaoFileSince),
			}},
		},
		{
			Name: "codex", Load: LoadCodex, Files: CodexFiles,
			Kinds: []FileKind{
				{
					Name:      "codex-history",
					Match:     func(p string) bool { return hasBase(p, "history.jsonl") && underCodexRoot(p, CodexRoot()) },
					Parse:     fullParse(ParseCodexHistory),
					ParseFrom: offsetParse(ParseCodexHistoryFromOffset),
				},
				{
					Name: "codex",
					Match: func(p string) bool {
						return codexRolloutWanted(p) && underAnyCodexRoot(p) && underAnyCodexSessionsRoot(p)
					},
					Parse:     fullParse(ParseCodexRollout),
					ParseFrom: offsetParse(ParseCodexRolloutFromOffset),
					Resumes:   codexResumes,
				},
			},
		},
		{
			// TRAE CLI 2.0, a codex-rs fork writing Codex rollouts under
			// ~/.trae/cli. Its own entry rather than another Codex root: the
			// sessions resume with traex, and its user-turn rule differs.
			Name: "trae", Load: LoadTrae, Files: TraeFiles,
			Kinds: []FileKind{
				{
					Name:      "trae-history",
					Match:     func(p string) bool { return hasBase(p, "history.jsonl") && underCodexRoot(p, TraeRoot()) },
					Parse:     fullParse(ParseTraeHistory),
					ParseFrom: offsetParse(ParseTraeHistoryFromOffset),
				},
				{
					Name:      "trae",
					Match:     func(p string) bool { return codexRolloutWanted(p) && underTraeSessions(p) },
					Parse:     fullParse(ParseTraeRollout),
					ParseFrom: offsetParse(ParseTraeRolloutFromOffset),
					Resumes:   traeResumes,
				},
			},
		},
		{
			Name: "opencode", Load: LoadOpencode,
			Files: func() []string {
				return append([]string{OpencodeDB()}, OpencodeDiffFiles()...)
			},
			Kinds: []FileKind{
				{
					Name:            "opencode",
					dbBacked:        true,
					Match:           func(p string) bool { return p == OpencodeDB() },
					Parse:           dbParse(parseOpencodeStore, parseOpencodeStoreSince),
					ParseFrom:       dbParseFrom(parseOpencodeStore, parseOpencodeStoreSince),
					ParseDBDelta:    dbParseDelta(parseOpencodeStoreDelta),
					CaptureDBCursor: CaptureOpencodeDBCursor,
				},
				{
					// The per-session diff store beside the database: for most
					// sessions it is the only record of what they changed
					// (#3791). Keyed on the same session ids: a changed diff is
					// read as its session, whole, the way a full build holds it.
					Name: "opencode-diff",
					Match: func(p string) bool {
						return ingestio.UnderRoot(p, OpencodeDiffDir(), ".json")
					},
					Parse: fullParse(ParseOpencodeDiffSession),
				},
			},
		},
		{
			// MiniMax Code keeps one directory per session, sharded by the day
			// it started, and writes the transcript beside a manifest.
			Name: "mcode", Load: LoadMcode, Files: McodeSessionFiles,
			Kinds: []FileKind{{
				Name:      "mcode",
				Match:     mcodeIsTranscript,
				Parse:     fullParse(ParseMcodeFile),
				ParseFrom: offsetParse(ParseMcodeFileFromOffset),
			}},
		},
		{
			Name: "aider", Load: LoadAider, Files: AiderFiles,
			Kinds: []FileKind{{
				Name:  "aider",
				Match: func(p string) bool { return hasBase(p, ".aider.chat.history.md") },
				Parse: fullParse(ParseAiderFile),
			}},
		},
		{
			Name: "amp", Load: LoadAmp, Files: AmpThreadFiles,
			Kinds: []FileKind{{
				Name: "amp",
				Match: func(p string) bool {
					return ingestio.UnderRoot(p, AmpRoot(), ".json")
				},
				Parse: fullParse(ParseAmpFile),
			}},
		},
		{
			Name: "gemini", Load: LoadGemini, Files: GeminiChatFiles,
			Kinds: []FileKind{{
				Name: "gemini",
				Match: func(p string) bool {
					return UnderGeminiRoot(p) && ingestio.HasExt(p, ".json", ".jsonl")
				},
				Parse: fullParse(ParseGeminiFile),
			}},
		},
		{
			Name: "cursor", Load: LoadCursor,
			Files: func() []string { return append(append([]string{}, CursorDBs()...), CursorTranscripts()...) },
			Kinds: []FileKind{
				{
					Name:            "cursor-db",
					dbBacked:        true,
					Match:           func(p string) bool { return hasBase(p, "state.vscdb") && ingestio.UnderRoot(p, CursorUserRoot()) },
					Parse:           dbParse(ParseCursorDB, ParseCursorDBSince),
					ParseFrom:       dbParseFrom(ParseCursorDB, ParseCursorDBSince),
					ParseDBDelta:    dbParseDelta(ParseCursorDBDelta),
					CaptureDBCursor: CaptureCursorDBCursor,
				},
				{
					Name: "cursor",
					Match: func(p string) bool {
						return ingestio.UnderRoot(p, filepath.Join(CursorCLIRoot(), "projects"), ".jsonl")
					},
					Parse:     fullParse(ParseCursorTranscript),
					ParseFrom: offsetParse(ParseCursorTranscriptFromOffset),
					Resumes:   cursorTranscriptResumes,
				},
			},
		},
		{
			Name: "antigravity", Load: LoadAntigravity, Files: AntigravityTranscripts,
			Kinds: []FileKind{{
				Name: "antigravity",
				Match: func(p string) bool {
					if !hasBase(p, "transcript.jsonl") {
						return false
					}
					for _, root := range AntigravityRoots() {
						if ingestio.UnderRoot(p, root) {
							return true
						}
					}
					return false
				},
				Parse:     fullParse(ParseAntigravityFile),
				ParseFrom: offsetParse(ParseAntigravityFileFromOffset),
				Resumes:   antigravityResumes,
			}},
		},
		{
			Name: "grok",
			Load: func() []model.Session { return append(LoadGrok(), LoadGrokDB()...) },
			Files: func() []string {
				files := GrokSessionFiles()
				if db := GrokDB(); fileExists(db) {
					files = append(files, db)
				}
				return files
			},
			Kinds: []FileKind{{
				Name: "grok",
				Match: func(p string) bool {
					return hasBase(p, "updates.jsonl") && ingestio.UnderRoot(p, filepath.Join(GrokRoot(), "sessions"))
				},
				Parse:     fullParse(ParseGrokFile),
				ParseFrom: offsetParse(ParseGrokFileFromOffset),
				Resumes:   GrokResumes,
				Sidecar:   besideSidecar("summary.json"),
			}, {
				// The maintained CLI writes no session files at all: one
				// SQLite store beside the config, like opencode's.
				Name:      "grok",
				dbBacked:  true,
				Match:     func(p string) bool { return p == GrokDB() },
				Parse:     dbParse(func(p string) ([]model.Session, error) { return ParseGrokDBSince(p, time.Time{}) }, ParseGrokDBSince),
				ParseFrom: dbParseFrom(func(p string) ([]model.Session, error) { return ParseGrokDBSince(p, time.Time{}) }, ParseGrokDBSince),
			}},
		},
		{
			Name: "hermes", Load: LoadHermes, Files: HermesSessionFiles,
			Kinds: []FileKind{{
				Name:     "hermes",
				dbBacked: true,
				// Current Hermes uses ~/.hermes/state.db; older builds shard
				// stores under ~/.hermes/profiles/<name>/state.db.
				Match: func(p string) bool {
					return p == filepath.Join(HermesHome(), "state.db") ||
						(filepath.Base(p) == "state.db" && ingestio.UnderRoot(p, HermesProfilesRoot()))
				},
				Parse:           dbParse(ParseHermesDB, ParseHermesDBSince),
				ParseFrom:       dbParseFrom(ParseHermesDB, ParseHermesDBSince),
				ParseDBDelta:    dbParseDelta(ParseHermesDBDelta),
				CaptureDBCursor: CaptureHermesDBCursor,
			}, {
				// The Postgres store is a DSN, not a file; the index matches its
				// token and re-reads by timestamp watermark like the other
				// db-backed kinds.
				Name:      "hermes-pg",
				Match:     IsHermesPGStore,
				Parse:     hermesPGRead,
				ParseFrom: func(p string, _, nano int64) ([]model.Session, error) { return hermesPGRead(p, nano) },
			}},
		},
		{
			Name: "goose", Load: LoadGoose, Files: GooseSessionFiles,
			Kinds: []FileKind{{
				Name: "goose-jsonl",
				Match: func(p string) bool {
					if !ingestio.HasExt(p, ".jsonl") {
						return false
					}
					for _, dir := range GooseSessionsDirs() {
						if ingestio.UnderRoot(p, dir) {
							return true
						}
					}
					return false
				},
				Parse:     fullParse(ParseGooseFile),
				ParseFrom: offsetParse(ParseGooseFileFromOffset),
				Resumes:   gooseExitResumes,
			}, {
				Name:     "goose-db",
				dbBacked: true,
				Match: func(p string) bool {
					return slices.Contains(GooseDBs(), p)
				},
				Parse:           dbParse(ParseGooseDB, ParseGooseDBSince),
				ParseFrom:       dbParseFrom(ParseGooseDB, ParseGooseDBSince),
				ParseDBDelta:    dbParseDelta(ParseGooseDBDelta),
				CaptureDBCursor: CaptureGooseDBCursor,
			}},
		},
		{
			Name: "qwen", Load: LoadQwen, Files: QwenSessionFiles,
			Kinds: []FileKind{{
				Name: "qwen",
				Match: func(p string) bool {
					return ingestio.UnderRoot(p, filepath.Join(QwenRoot(), "projects"), ".jsonl")
				},
				Parse:     fullParse(ParseQwenFile),
				ParseFrom: offsetParse(ParseQwenFileFromOffset),
				Resumes:   qwenExitResumes,
			}},
		},
		{
			Name: "gigacode", Load: LoadGigaCode, Files: GigaCodeSessionFiles,
			Kinds: []FileKind{{
				Name: "gigacode",
				Match: func(p string) bool {
					return ingestio.HasExt(p, ".jsonl") && gigaCodeUnderProjects(p)
				},
				Parse:     fullParse(ParseGigaCodeFile),
				ParseFrom: offsetParse(ParseGigaCodeFileFromOffset),
				Resumes:   qwenExitResumes,
			}},
		},
		{
			// Qoder CLI (Alibaba's AI IDE/CLI) writes Claude Code-shaped
			// transcripts under ~/.qoder/projects; the Claude decoder reads
			// them and only the harness attribution differs.
			Name: "qoder", Load: LoadQoder, Files: QoderSessionFiles,
			Kinds: []FileKind{{
				Name: "qoder",
				Match: func(p string) bool {
					return ingestio.HasExt(p, ".jsonl") && QoderUnderRoot(p)
				},
				Parse:     fullParse(ParseQoderFile),
				ParseFrom: offsetParse(ParseQoderFileFromOffset),
				Resumes:   claudeResumes,
			}},
		},
		{
			Name: "kimi", Load: LoadKimi, Files: KimiSessionFiles,
			Kinds: []FileKind{{
				Name: "kimi",
				Match: func(p string) bool {
					return hasBase(p, "wire.jsonl") && ingestio.UnderRoot(p, filepath.Join(KimiRoot(), "sessions"))
				},
				Parse:     fullParse(ParseKimiFile),
				ParseFrom: offsetParse(ParseKimiFileFromOffset),
				Resumes:   kimiTailResumes,
				Sidecar:   kimiSidecar,
			}},
		},
		{
			Name: "cline", Load: LoadCline, Files: ClineSessionFiles,
			Kinds: []FileKind{{
				Name: "cline-sdk",
				Match: func(p string) bool {
					return ingestio.UnderRoot(p, ClineSessionsDir(), ".messages.json")
				},
				Parse:   fullParse(ParseClineFile),
				Sidecar: clineSDKSidecar,
			}, {
				Name: "cline-vscode",
				Match: func(p string) bool {
					if !hasBase(p, "api_conversation_history.json") {
						return false
					}
					// Roo writes the same filename in the same layout. Without
					// the root check this kind claims every Roo task, and Roo
					// history is filed under cline.
					for _, root := range ClineLegacyRoots() {
						if ingestio.UnderRoot(p, root) {
							return true
						}
					}
					return false
				},
				Parse:   fullParse(ParseClineFile),
				Sidecar: clineVSCodeSidecar,
			}},
		},
		{
			// Cherry Studio runs Claude Code sessions from a desktop app and
			// writes them in Claude's own format, with a snapshot per stream
			// chunk that the reader collapses (#3644). Its pi and dsh agents
			// keep stock pi and dsh logs beside them (#4342); this entry sits
			// before deepseek's, whose kind matches a log by name alone.
			Name: "cherrystudio", Load: LoadCherryStudio, Files: CherryStudioSessionFiles,
			Kinds: []FileKind{
				{
					Name: "cherrystudio",
					Match: func(p string) bool {
						return ingestio.HasExt(p, ".jsonl") && CherryStudioUnderRoot(p)
					},
					Parse:     fullParse(ParseCherryStudioFile),
					ParseFrom: offsetParse(ParseCherryStudioFileFromOffset),
					Resumes:   CherryStudioResumes,
				},
				{
					Name:      "cherrystudio-pi",
					Match:     cherryStudioPiFile,
					Parse:     fullParse(ParseCherryStudioFile),
					ParseFrom: offsetParse(ParseCherryStudioPiFileFromOffset),
					Resumes:   piResumes,
				},
				{
					Name:  "cherrystudio-dsh",
					Match: cherryStudioDshFile,
					Parse: fullParse(ParseCherryStudioDshFile),
				},
			},
		},
		{
			// Senpi and Kimchi are pi descendants and kept its envelope, so
			// both entries are a root and a name (#3647).
			Name: "senpi", Load: LoadSenpi, Files: SenpiSessionFiles,
			Kinds: []FileKind{{
				Name:      "senpi",
				Match:     func(p string) bool { return underRoot(p, SenpiRoot(), ".jsonl") },
				Parse:     fullParse(ParseSenpiFile),
				ParseFrom: offsetParse(ParseSenpiFileFromOffset),
				Resumes:   piResumes,
			}},
		},
		{
			Name: "gjc", Load: LoadGjc, Files: GjcSessionFiles,
			Kinds: []FileKind{{
				Name:      "gjc",
				Match:     GjcUnderRoot,
				Parse:     fullParse(ParseGjcFile),
				ParseFrom: offsetParse(ParseGjcFileFromOffset),
				Resumes:   piResumes,
			}},
		},
		{
			Name: "kimchi", Load: LoadKimchi, Files: KimchiSessionFiles,
			Kinds: []FileKind{{
				Name:      "kimchi",
				Match:     KimchiUnderRoot,
				Parse:     fullParse(ParseKimchiFile),
				ParseFrom: offsetParse(ParseKimchiFileFromOffset),
				Resumes:   piResumes,
			}},
		},
		{
			// Claw Code writes JSONL transcripts and legacy JSON session
			// snapshots under CLAW_CONFIG_HOME or ~/.claw/sessions.
			Name: "clawcode", Load: LoadClawCode, Files: ClawCodeSessionFiles,
			Kinds: []FileKind{{
				Name:      "clawcode",
				Match:     ClawCodeUnderRoot,
				Parse:     fullParse(ParseClawCodeFile),
				ParseFrom: offsetParse(ParseClawCodeFileFromOffset),
				Resumes:   clawCodeResumes,
			}},
		},
		{
			// Command Code and ZCode both write a flat role/content transcript
			// under a Claude-shaped project directory (#3647).
			Name: "commandcode", Load: LoadCommandCode, Files: CommandCodeSessionFiles,
			Kinds: []FileKind{{
				Name:      "commandcode",
				Match:     CommandCodeUnderRoot,
				Parse:     fullParse(ParseCommandCodeFile),
				ParseFrom: offsetParse(ParseCommandCodeFileFromOffset),
				Resumes:   commandCodeExitResumes,
			}},
		},
		{
			Name: "zcode", Load: LoadZCode, Files: ZCodeSessionFiles,
			Kinds: []FileKind{{
				Name:      "zcode",
				Match:     ZCodeUnderRoot,
				Parse:     fullParse(ParseZCodeFile),
				ParseFrom: offsetParse(ParseZCodeFileFromOffset),
				Resumes:   flatRoleExitResumes,
			}, {
				// The CLI's database, in OpenCode's schema — the same pair Kilo
				// has (#3675).
				Name:            "zcode-db",
				dbBacked:        true,
				Match:           func(p string) bool { return p == ZCodeDB() },
				Parse:           dbParse(ParseZCodeDB, ParseZCodeDBSince),
				ParseFrom:       dbParseFrom(ParseZCodeDB, ParseZCodeDBSince),
				ParseDBDelta:    dbParseDelta(ParseZCodeDBDelta),
				CaptureDBCursor: CaptureOpencodeDBCursor,
			}, {
				// The snapshots an older ZCode kept, one JSON file a
				// conversation, read whole (#4432).
				Name:    "zcode-legacy",
				Match:   ZCodeLegacyUnderRoot,
				Parse:   fullParse(ParseZCodeLegacyFile),
				Sidecar: zcodeLegacySidecar,
			}},
		},
		{
			// Kiro writes one format from its CLI and another from the IDE,
			// both under ~/.kiro/sessions (#3103), and a headless kiro-cli run
			// goes into its database instead (#4300).
			Name: "kiro", Load: LoadKiro, Files: KiroSessionFiles,
			Kinds: []FileKind{{
				Name:      "kiro-cli",
				Match:     KiroUnderCLI,
				Parse:     fullParse(ParseKiroCLIFile),
				ParseFrom: offsetParse(ParseKiroCLIFileFromOffset),
				Resumes:   KiroCLIResumes,
			}, {
				Name:      "kiro-ide",
				Match:     KiroUnderIDE,
				Parse:     fullParse(ParseKiroIDEFile),
				ParseFrom: offsetParse(ParseKiroIDEFileFromOffset),
			}, {
				// `kiro-cli chat --no-interactive` writes only here (#4300).
				Name:      "kiro-db",
				dbBacked:  true,
				Match:     func(p string) bool { return p == KiroDB() },
				Parse:     dbParse(ParseKiroDB, ParseKiroDBSince),
				ParseFrom: dbParseFrom(ParseKiroDB, ParseKiroDBSince),
			}},
		},
		{
			// Kilo Code keeps the extension's task files and the CLI's
			// OpenCode-schema database; both parsers are already here, so this
			// entry is paths and a name (#3643).
			Name: "kilocode", Load: LoadKilo, Files: KiloSessionFiles,
			Kinds: []FileKind{{
				Name: "kilocode-task",
				Match: func(p string) bool {
					return hasBase(p, "api_conversation_history.json") && kiloUnderTasks(p)
				},
				Parse:   fullParse(ParseKiloTask),
				Sidecar: besideSidecar("history_item.json"),
			}, {
				Name:            "kilocode-db",
				dbBacked:        true,
				Match:           func(p string) bool { return p == KiloDB() },
				Parse:           dbParse(ParseKiloDB, ParseKiloDBSince),
				ParseFrom:       dbParseFrom(ParseKiloDB, ParseKiloDBSince),
				ParseDBDelta:    dbParseDelta(ParseKiloDBDelta),
				CaptureDBCursor: CaptureOpencodeDBCursor,
			}},
		},
		{
			Name: "roo", Load: LoadRoo, Files: RooTaskFiles,
			Kinds: []FileKind{{
				Name: "roo",
				Match: func(p string) bool {
					if !hasBase(p, "api_conversation_history.json") {
						return false
					}
					for _, root := range RooRoots() {
						if ingestio.UnderRoot(p, root) {
							return true
						}
					}
					return false
				},
				Parse:   fullParse(ParseRooTask),
				Sidecar: besideSidecar("history_item.json"),
			}},
		},
		{
			Name: "crush", Load: LoadCrush, Files: CrushDBs,
			Kinds: []FileKind{{
				Name:     "crush",
				dbBacked: true,
				Match: func(p string) bool {
					if !hasBase(p, "crush.db") {
						return false
					}
					return slices.Contains(CrushDBs(), p)
				},
				Parse:     dbParse(ParseCrushDB, ParseCrushDBSince),
				ParseFrom: dbParseFrom(ParseCrushDB, ParseCrushDBSince),
			}},
		},
		{
			Name: "continue", Load: LoadContinue, Files: ContinueSessionFiles,
			Kinds: []FileKind{{
				Name: "continue",
				Match: func(p string) bool {
					return continueSessionFile(p) && ingestio.UnderRoot(p, filepath.Join(ContinueRoot(), "sessions"))
				},
				Parse: fullParse(ParseContinueFile),
			}},
		},
		{
			Name: "pi", Load: LoadPi, Files: PiSessionFiles,
			Kinds: []FileKind{{
				Name:      "pi",
				Match:     func(p string) bool { return ingestio.UnderRoot(p, PiRoot(), ".jsonl") },
				Parse:     fullParse(ParsePiFile),
				ParseFrom: offsetParse(ParsePiFileFromOffset),
				Resumes:   piResumes,
			}},
		},
		{
			Name: "pi-desktop", Load: LoadPiDesktop, Files: PiDesktopSessionFiles,
			Kinds: []FileKind{{
				Name: "pi-desktop", Match: isPiDesktopFile,
				Parse: fullParse(ParsePiDesktopFile), Sidecar: piDesktopSidecar,
			}},
		},
		{
			Name: "prime", Load: LoadPrime, Files: PrimeSessionFiles,
			Kinds: []FileKind{{
				Name:      "prime",
				Match:     isPrimeFile,
				Parse:     fullParse(ParsePrimeFile),
				ParseFrom: offsetParse(ParsePrimeFileFromOffset),
				Resumes:   piResumes,
			}},
		},
		{
			Name: "omp", Load: LoadOmp, Files: OmpSessionFiles,
			Kinds: []FileKind{{
				Name:      "omp",
				Match:     func(p string) bool { return ingestio.HasExt(p, ".jsonl") && underOmpRoot(p) },
				Parse:     fullParse(ParseOmpFile),
				ParseFrom: offsetParse(ParseOmpFileFromOffset),
				Resumes:   piResumes,
			}},
		},
		{
			Name: "openclaw", Load: LoadOpenClaw, Files: OpenClawStoreFiles,
			Kinds: []FileKind{{
				Name:      "openclaw",
				Match:     func(p string) bool { return openclawTranscript(OpenClawRoot(), p) },
				Parse:     fullParse(ParseOpenClawFile),
				ParseFrom: offsetParse(ParseOpenClawFileFromOffset),
				Resumes:   piResumes,
			}, {
				// The per-agent SQLite store the 2026.8 flip made canonical;
				// the JSONL kind above is what older installs and archives hold.
				Name:     "openclaw-db",
				dbBacked: true,
				Match: func(p string) bool {
					return hasBase(p, "openclaw-agent.sqlite") && ingestio.UnderRoot(p, OpenClawRoot())
				},
				Parse:           dbParse(ParseOpenClawDB, ParseOpenClawDBSince),
				ParseFrom:       dbParseFrom(ParseOpenClawDB, ParseOpenClawDBSince),
				ParseDBDelta:    dbParseDelta(ParseOpenClawDBDelta),
				CaptureDBCursor: CaptureOpenClawDBCursor,
			}},
		},
		{
			Name: "copilot", Load: LoadCopilot, Files: CopilotSessionFiles,
			Kinds: []FileKind{{
				Name:      "copilot",
				Match:     func(p string) bool { return hasBase(p, "events.jsonl") && ingestio.UnderRoot(p, CopilotRoot()) },
				Parse:     fullParse(ParseCopilotFile),
				ParseFrom: offsetParse(ParseCopilotFileFromOffset),
				Resumes:   copilotResumes,
			}},
		},
		{
			Name: "copilot-chat", Load: LoadCopilotChat, Files: CopilotChatSessionFiles,
			Kinds: []FileKind{{
				Name:  "copilot-chat",
				Match: copilotChatMatch,
				Parse: fullParse(ParseCopilotChatFile),
			}},
		},
		{
			// CodeWhale, the Rust TUI that shipped as deepseek-tui until
			// v0.8.41. A different store from the DeepSeek Harness below: one
			// pretty-printed JSON file per session, no zstd.
			Name: "codewhale", Load: LoadCodeWhale, Files: CodeWhaleSessionFiles,
			Kinds: []FileKind{{
				Name:  "codewhale",
				Match: isCodeWhaleSession,
				Parse: fullParse(ParseCodeWhaleFile),
			}},
		},
		{
			// CodeBuddy Code and WorkBuddy: Claude Code's project tree, OpenAI
			// Responses-style items inside. Read whole: a title record can
			// arrive after the turns it names. The IDE before 5.x kept its
			// own store, one directory per conversation, read as the same
			// harness: the 5.x IDE converts those conversations into this
			// one's transcripts under the same ids.
			Name: "codebuddy", Load: LoadCodeBuddyAll, Files: CodeBuddyAllFiles,
			Kinds: []FileKind{{
				Name: "codebuddy",
				Match: func(p string) bool {
					return isCodeBuddySession(p) || CodeBuddySubagentFile(p)
				},
				Parse: fullParse(ParseCodeBuddyFile),
			}, {
				// A conversation's index.json, with its messages beside it in
				// files the IDE rewrites in place, read whole.
				Name:    "codebuddy-ide4",
				Match:   IsCodeBuddyIDE4Session,
				Parse:   fullParse(ParseCodeBuddyIDE4File),
				Sidecar: codeBuddyIDE4Sidecar,
			}},
		},
		{
			// Reasonix writes flat role/content lines, but its clock and
			// workspace sit in sidecars beside the transcript, and a compaction
			// rewrites the file, so it is read whole rather than from an offset.
			// 1.x's events.frames is zstd-framed and replayed whole too: an
			// upsert or a history replace rewrites what came before.
			Name: "reasonix", Load: LoadReasonix, Files: ReasonixSessionFiles,
			Kinds: []FileKind{{
				Name:    "reasonix",
				Match:   IsReasonixSession,
				Parse:   fullParse(ParseReasonixFile),
				Sidecar: reasonixSidecar,
			}},
		},
		{
			// Muse Code: one event-sourced log per session directory. The title
			// can arrive late (session.name.changed), so the log is read whole.
			Name: "muse", Load: LoadMuse, Files: MuseSessionFiles,
			Kinds: []FileKind{{
				Name:  "muse",
				Match: isMuseSession,
				Parse: fullParse(ParseMuseFile),
			}},
		},
		{
			// DeepSeek Harness writes one log per session, zstd-framed by
			// default, so a machine without the zstd CLI sees the files and
			// reads nothing out of them (SkipReason says so).
			Name: "deepseek", Load: LoadDeepSeek, Files: DeepSeekSessionFiles,
			Kinds: []FileKind{{
				Name:  "deepseek",
				Match: isDeepSeekLog,
				Parse: fullParse(ParseDeepSeekFile),
			}},
		},
		{
			// Zed's agent writes no session files: one SQLite store under its
			// data dir, whose thread bodies are zstd frames rather than JSON.
			Name: "zed", Load: LoadZed, Files: func() []string { return []string{ZedDB()} },
			Kinds: []FileKind{{
				Name:      "zed",
				dbBacked:  true,
				Match:     func(p string) bool { return p == ZedDB() },
				Parse:     dbParse(ParseZedDB, ParseZedDBSince),
				ParseFrom: dbParseFrom(ParseZedDB, ParseZedDBSince),
			}},
		},
		{
			// Devin CLI keeps one SQLite store for every local session: the
			// conversation is the chain sessions.main_chain_id heads, walked
			// back over parent_node_id and deduped by message_id, because the
			// agent rebuilds its context chain each time the system prefix
			// changes and the table keeps every copy. Subagent runs share the
			// same table as chains the main one cannot reach.
			Name: "devin", Load: LoadDevin, Files: DevinFiles,
			Kinds: []FileKind{{
				Name:      "devin",
				dbBacked:  true,
				Match:     devinDBMatch,
				Parse:     dbParse(ParseDevinDB, ParseDevinDBSince),
				ParseFrom: dbParseFrom(ParseDevinDB, ParseDevinDBSince),
			}},
		},
		{
			// Junie, the CLI and the agent AI Assistant runs: a directory per
			// session with an events.jsonl the CLI appends to. A block is
			// updated in place by later lines, so it is read whole.
			Name: "junie", Load: LoadJunie, Files: JunieSessionFiles,
			Kinds: []FileKind{{
				Name:    "junie",
				Match:   isJunieSession,
				Parse:   fullParse(ParseJunieFile),
				Sidecar: besideSidecar("state.json"),
			}},
		},
		{
			// JetBrains AI Assistant: chats in each project's workspace file
			// under the IDE's config directory, an agent chat's work in
			// aia-task-history beside it.
			Name: "jetbrains", Load: LoadJetBrains, Files: JetBrainsSessionFiles,
			Kinds: []FileKind{{
				Name:    "jetbrains",
				Match:   isJetBrainsWorkspace,
				Parse:   fullParse(ParseJetBrainsFile),
				Sidecar: jetBrainsSidecar,
			}},
		},
		{
			// Windsurf / Devin Desktop: one AES-GCM sealed protobuf per
			// Cascade conversation, rewritten whole as it grows.
			Name: "windsurf", Load: LoadWindsurf, Files: WindsurfSessionFiles,
			Kinds: []FileKind{{
				Name:  "windsurf",
				Match: isWindsurfTrajectory,
				Parse: fullParse(ParseWindsurfFile),
			}},
		},
		{
			// MiMo-Code: Xiaomi's OpenCode-derived CLI agent, keeping its
			// sessions in mimocode.db under OpenCode's schema.
			Name: "mimo", Load: LoadMimo, Files: MimoSessionFiles,
			Kinds: []FileKind{{
				Name:            "mimo",
				dbBacked:        true,
				Match:           func(p string) bool { return p == MimoDB() },
				Parse:           dbParse(ParseMimoDB, ParseMimoDBSince),
				ParseFrom:       dbParseFrom(ParseMimoDB, ParseMimoDBSince),
				ParseDBDelta:    dbParseDelta(ParseMimoDBDelta),
				CaptureDBCursor: CaptureOpencodeDBCursor,
			}},
		},
		{
			// TeleAgent (星辰超级智能体): China Telecom TeleAI's desktop client,
			// one OpenCode-schema SQLite store per account under
			// ~/.local/share/TeleAgent/users/<account>/teleagent.db.
			Name: "teleagent", Load: LoadTeleAgent, Files: TeleAgentSessionFiles,
			Kinds: []FileKind{{
				Name:     "teleagent",
				dbBacked: true,
				Match: func(p string) bool {
					return filepath.Base(p) == "teleagent.db" &&
						ingestio.UnderRoot(filepath.Dir(p), TeleAgentUsersDir())
				},
				Parse:           dbParse(ParseTeleagentDB, ParseTeleagentDBSince),
				ParseFrom:       dbParseFrom(ParseTeleagentDB, ParseTeleagentDBSince),
				ParseDBDelta:    dbParseDelta(ParseTeleagentDBDelta),
				CaptureDBCursor: CaptureOpencodeDBCursor,
			}},
		},
		{
			// Omnigent: conversations and subagent runs in ~/.omnigent/chat.db.
			Name: "omnigent", Load: LoadOmnigent, Files: OmnigentFiles,
			Kinds: []FileKind{{
				Name:      "omnigent",
				dbBacked:  true,
				Match:     func(p string) bool { return p == OmnigentDB() },
				Parse:     dbParse(ParseOmnigentDB, ParseOmnigentDBSince),
				ParseFrom: dbParseFrom(ParseOmnigentDB, ParseOmnigentDBSince),
			}},
		},
		{
			// Orca: unified agent session journal in agent-session-domain.db
			// (or legacy agent-session-journal.db).
			Name: "orca", Load: LoadOrca, Files: OrcaFiles,
			Kinds: []FileKind{{
				Name:      "orca",
				dbBacked:  true,
				Match:     orcaDBMatch,
				Parse:     dbParse(ParseOrcaDB, ParseOrcaDBSince),
				ParseFrom: dbParseFrom(ParseOrcaDB, ParseOrcaDBSince),
			}},
		},
		{
			// Zenflow (Zencoder): desktop orchestrator keeping chats and
			// streamed JsonPatch normalized logs in db.sqlite.
			Name: "zenflow", Load: LoadZenflow, Files: ZenflowFiles,
			Kinds: []FileKind{{
				Name:      "zenflow",
				dbBacked:  true,
				Match:     func(p string) bool { return p == ZenflowDB() },
				Parse:     dbParse(ParseZenflowDB, ParseZenflowDBSince),
				ParseFrom: dbParseFrom(ParseZenflowDB, ParseZenflowDBSince),
			}},
		},
		{
			// Pi Roam (earendil-works/pi, apps/roam): one store.sqlite per
			// session under a Pi's workers directory.
			Name: "pi-roam", Load: LoadPiRoam, Files: PiRoamDBs,
			Kinds: []FileKind{{
				Name:      "pi-roam",
				dbBacked:  true,
				Match:     piRoamMatch,
				Parse:     dbParse(ParsePiRoamDB, ParsePiRoamDBSince),
				ParseFrom: dbParseFrom(ParsePiRoamDB, ParsePiRoamDBSince),
			}},
		},
		{
			// Ante (AntigmaLabs/ante): per-session directory holding events.jsonl,
			// meta.json and an optional dialog.json snapshot.
			Name: "ante", Load: LoadAnte, Files: AnteSessionFiles,
			Kinds: []FileKind{{
				Name:      "ante",
				Match:     AnteUnderRoot,
				Parse:     fullParse(ParseAnteFile),
				ParseFrom: offsetParse(ParseAnteFileFromOffset),
				Resumes:   anteResumes,
				Sidecar:   besideSidecar("meta.json"),
			}},
		},
		{
			// microsoft/FreeHand: sessions/<id>/ and workspaces/<id>/ holding
			// session.json, transcript.json (object or array), and .state/meta.json.
			Name: "freehand", Load: LoadFreeHand, Files: FreeHandSessionFiles,
			Kinds: []FileKind{{
				Name:    "freehand",
				Match:   FreeHandUnderRoot,
				Parse:   fullParse(ParseFreeHandSession),
				Sidecar: besideSidecar("session.json"),
			}},
		},
		{
			// deja's own notes, and the entries committed in the .deja/ of
			// the repositories deja has been run in. A repo file is read
			// whole: a merge or a deleted line rewrites it.
			Name:  "deja",
			Load:  LoadNotes,
			Files: NotesFiles,
			Kinds: []FileKind{{
				Name:      "deja",
				Match:     IsNotesFile,
				Parse:     fullParse(ParseNotesFile),
				ParseFrom: offsetParse(ParseNotesFileFromOffset),
				Resumes:   notesResumes,
			}},
		},
	}
}

// HarnessNames lists every coarse harness name deja knows, in registry order.
// It is the set `--harness` accepts — independent of what is installed, so a
// known-but-empty harness stays valid and only a typo is rejected.
func HarnessNames() []string {
	reg := allHarnesses()
	out := make([]string, 0, len(reg))
	for _, h := range reg {
		out = append(out, h.Name)
	}
	return out
}

// IsKnownHarness reports whether name is a harness deja can read.
func IsKnownHarness(name string) bool {
	for _, h := range allHarnesses() {
		if h.Name == name {
			return true
		}
	}
	return false
}

// HarnessForKind names the store a fine-grained kind belongs to: "cline-sdk"
// and "cline-vscode" are both cline. A caller holding a kind and speaking to a
// person wants this one — the index run narrates per store, and looking a kind
// up under the harness's own name found nothing (#2229).
//
// The names are fixed, so the answer is a table built once: building the
// registry per call to read it was 1.7 GB of a 12k-session cold build, where
// every session's narration asks (#5586).
func HarnessForKind(kind string) string { return kindStores()[kind] }

var kindStores = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for _, h := range allHarnesses() {
		if _, ok := out[h.Name]; !ok {
			out[h.Name] = h.Name
		}
		for _, k := range h.Kinds {
			if _, ok := out[k.Name]; !ok {
				out[k.Name] = h.Name
			}
		}
	}
	return out
})

// KindForPath returns the fine-grained kind whose Match accepts p, or "".
func KindForPath(p string) string {
	for _, h := range Registry() {
		for _, k := range h.Kinds {
			if k.Match(p) {
				return k.Name
			}
		}
	}
	return ""
}

// KindsWithOffsetParsers names every kind that can resume a parse where the
// last pass stopped. The index gates its append path on this rather than on a
// list of harness names it has to remember to grow (#2870).
func KindsWithOffsetParsers() []string {
	var out []string
	for _, h := range Registry() {
		for _, k := range h.Kinds {
			if k.ParseFrom != nil {
				out = append(out, k.Name)
			}
		}
	}
	return out
}

// KindForPathKind returns the full FileKind whose Match accepts p, for
// callers that need to parse, not just classify.
func KindForPathKind(p string) (FileKind, bool) {
	for _, h := range Registry() {
		for _, k := range h.Kinds {
			if k.Match(p) {
				return k, true
			}
		}
	}
	return FileKind{}, false
}

// KindForPathAll returns the matching FileKind and harness name across all
// registered harnesses, ignoring DEJA_STORES narrowing.
func KindForPathAll(p string) (FileKind, string, bool) {
	for _, h := range allHarnesses() {
		for _, k := range h.Kinds {
			if k.Match(p) {
				return k, h.Name, true
			}
		}
	}
	return FileKind{}, "", false
}
