package main

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// An agent's own transcript is in the index while it is still being written, so
// the best lexical match for a question asked mid-session can be the question:
// recall answered with the caller's own opening prompt and left the session
// that holds the answer off the page entirely (#3945, #3965).
//
// The prompt hook has always dropped it, because a hook payload names the
// session it came from (hook_prompt.go). The MCP tool is handed no such thing —
// the connection id is minted per process and joins to nothing — so the two
// surfaces disagreed about whose session it was.
//
// What the hooks know, they now write down: every hook that carries a session
// id stamps it here, and the MCP surfaces read the stamps back. A session
// stamped in the last few minutes is one an agent is inside right now, which is
// the one thing recall must not answer with.
//
// Kept beside the index rather than in it, the way the hook cache and the
// injection log are: this is state about the machine's running agents, not
// content, and a rebuild must not wait on it or carry it.
const (
	liveSessionsFile = ".live"
	// liveSessionWindow is how long a stamp means "still being written". A
	// session with hooks wired restamps on every prompt and every action, so
	// the window only has to outlast one turn — and it has to be short,
	// because when it is wrong it hides a prior session that could have
	// answered. Twenty minutes is one long turn.
	liveSessionWindow = 20 * time.Minute
	// liveSessionsMax bounds the file. One row per agent working on this
	// machine at once; the oldest goes when a new one arrives.
	liveSessionsMax = 12
)

func liveSessionsPath(dir string) string { return dir + liveSessionsFile }

// markSessionLive records that this session is being written right now.
//
// Best-effort throughout: it runs inside a hook the user is waiting on, so a
// read that fails, a write that fails or a disk that is full costs the caller
// nothing. The file is rewritten rather than appended to, because what is
// wanted is the newest stamp per session and not a log of every action.
// The key is the session id alone, because a hook payload names the session
// and not the harness that sent it. Ids are uuids, `ses_`-prefixed strings
// and the like, so a collision across two harnesses would cost one unrelated
// session twenty minutes of silence rather than anything worse.
func markSessionLive(dir, id string) {
	id = strings.TrimSpace(id)
	if dir == "" || id == "" || !hookseenField(id) {
		return
	}
	rows, err := readLiveSessionsErr(dir)
	if err != nil {
		return
	}
	rows[id] = time.Now().UTC()
	writeLiveSessions(dir, rows)
}

// endSessionLive drops a session's stamp. The window is a guess at whether the
// agent is still there; a harness that says the session ended knows, and
// leaving the stamp in place hid a session finished a minute ago from the next
// one's recall for the rest of the window (#4210).
func endSessionLive(dir, id string) {
	id = strings.TrimSpace(id)
	if dir == "" || id == "" {
		return
	}
	rows, err := readLiveSessionsErr(dir)
	if err != nil {
		return
	}
	if _, ok := rows[id]; !ok {
		return
	}
	delete(rows, id)
	writeLiveSessions(dir, rows)
}

// runHookSessionEnd is the SessionEnd hook of Claude Code, Codex, Cursor CLI,
// Gemini CLI, Qwen Code, Kimi Code (its Stop too), Grok and goose, and what the plugins of pi,
// omp, prime-agent, Senpi, gjc, OpenClaw, Hermes, Cline and dsh run when their
// host says a session is over. It says nothing back — none of them reads a
// reply to it — and it runs even with recall off: clearing a stamp never hands
// anyone anything. With recall on, and a project in the payload or the
// environment, it also refreshes that project's start digest. The plugins send
// a bare session id, so for them it does not yet.
func runHookSessionEnd(dir string, stdin io.Reader) {
	var input precompactHookInput
	_ = json.Unmarshal(hookengine.ReadPayload(stdin, hookStdinWait), &input)
	input.adopt()
	endSessionLive(dir, input.SessionID)
	refreshDigestAfterSession(dir, sessionEndProject(input))
	requestPeriodicEmbed(dir)
	requestDetachedTeamSync(dir)
}

// sessionEndProject is the project a SessionEnd payload is about: what it
// names, else the directory the host exported, the way hookCWD reads it for
// the session start. Never the process's own directory: a plugin host sends a
// bare session id and spawns the hook wherever it happens to be.
func sessionEndProject(input precompactHookInput) string {
	if p := hookProjectPath(input.CWD, input.WorkspaceRoots); p != "" {
		return p
	}
	if p := os.Getenv("CLAUDE_PROJECT_DIR"); p != "" {
		return p
	}
	return os.Getenv("DEVIN_PROJECT_DIR")
}

// refreshDigestAfterSession rebuilds the project's cached start digest once a
// session there is over. The cache is served whatever its age, and its only
// other refresh runs at a session start, before that session has written
// anything, so the next session read a snapshot without the one that just
// ended (#5119). Detached, like every refresh: the host is closing.
//
// A project with no cache yet too. The next start does build the digest
// itself, but from an index nothing has refreshed since this session wrote, so
// the first session in a new project reached neither the second session nor
// any later one until a third start refreshed it.
func refreshDigestAfterSession(dir, cwd string) {
	if dir == "" || strings.TrimSpace(cwd) == "" || recallIsOff() {
		return
	}
	requestHookRefresh(dir, cwd)
}

// runHookMCPCall is Copilot CLI's preMcpToolCall hook, and Kimi Code's
// PreToolUse on deja's own MCP tool: it stamps the session that is about to
// call an MCP tool, so recall reads a stamp made a moment ago rather than one
// from a sessionStart that may be past the window (#4551), or one Kimi's Stop
// already cleared (#5145). It prints nothing: Copilot reads a reply as the
// request's new _meta, and Kimi reads an empty one as allow.
func runHookMCPCall(dir string, stdin io.Reader, _ io.Writer) {
	var input precompactHookInput
	_ = json.Unmarshal(hookengine.ReadPayload(stdin, hookStdinWait), &input)
	input.adopt()
	markSessionLive(dir, input.SessionID)
}

// readLiveSessions is every stamp in the file, whatever its age.
func readLiveSessions(dir string) map[string]time.Time {
	rows, _ := readLiveSessionsErr(dir)
	return rows
}

func readLiveSessionsErr(dir string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	b, err := vault.ReadSealedFile(dir, liveSessionsPath(dir), vault.DomainSidecar)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			continue
		}
		when, err := time.Parse(time.RFC3339, parts[1])
		if err != nil {
			continue
		}
		if prev, ok := out[parts[0]]; !ok || when.After(prev) {
			out[parts[0]] = when
		}
	}
	return out, nil
}

func writeLiveSessions(dir string, rows map[string]time.Time) {
	if _, err := vault.CheckUnlocked(dir); err != nil {
		return
	}
	type row struct {
		id   string
		when time.Time
	}
	var all []row
	cutoff := time.Now().UTC().Add(-liveSessionWindow)
	for id, when := range rows {
		if when.Before(cutoff) {
			continue
		}
		all = append(all, row{id, when})
	}
	// Newest first, so the cap drops the agent that has been quiet longest.
	sort.Slice(all, func(i, j int) bool {
		if !all[i].when.Equal(all[j].when) {
			return all[i].when.After(all[j].when)
		}
		return all[i].id < all[j].id
	})
	if len(all) > liveSessionsMax {
		all = all[:liveSessionsMax]
	}
	var b strings.Builder
	for _, r := range all {
		b.WriteString(r.id)
		b.WriteByte(' ')
		b.WriteString(r.when.Format(time.RFC3339))
		b.WriteByte('\n')
	}
	if b.Len() == 0 {
		_ = os.Remove(liveSessionsPath(dir))
		return
	}
	// Atomic, like the injection log and the warmup status beside it: two hooks
	// fire at once often enough — a prompt and the action it leads to — and a
	// reader that catches a half-written file would read a truncated id as a
	// live session and hide the wrong one.
	_ = vault.WriteSealedFile(dir, liveSessionsPath(dir), vault.DomainSidecar, []byte(b.String()), 0o600)
}

// liveSessionIDs is the sessions an agent is inside right now: stamped inside
// the window, and nothing older. Empty on a machine with no hooks wired, where
// nothing stamps anything and every surface behaves as it did before.
func liveSessionIDs(dir string) map[string]bool {
	rows := readLiveSessions(dir)
	if len(rows) == 0 {
		return nil
	}
	cutoff := time.Now().UTC().Add(-liveSessionWindow)
	out := make(map[string]bool, len(rows))
	for id, when := range rows {
		if when.After(cutoff) {
			out[id] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func activeExcludeIDs(dir, sessionID string) []string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return mergeExcludeIDs(nil, liveSessionIDs(dir))
	}
	seen := map[string]bool{sid: true}
	out := []string{sid}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	if dir != "" {
		for lid := range askerLineage(dir, sid, "") {
			add(lid)
		}
		base := append([]string(nil), out...)
		addMetaLineageIDs(dir, base, add)
	}
	sort.Strings(out)
	return out
}

func addMetaLineageIDs(dir string, base []string, add func(string)) {
	metas, err := index.AllMetaShared(dir)
	if err != nil {
		return
	}
	for _, lid := range base {
		migSuffix := ""
		if len(lid) >= 8 {
			migSuffix = "_" + lid[:8]
		}
		for _, m := range metas {
			switch {
			case m.OrigID == lid:
				add(m.ID)
			case m.ID == lid && m.OrigID != "":
				add(m.OrigID)
			case migSuffix != "" && strings.Contains(m.ID, "_mig_") && strings.HasSuffix(m.ID, migSuffix):
				add(m.ID)
			}
		}
	}
}

func mergeExcludeIDs(base []string, live map[string]bool) []string {
	if len(base) == 0 && len(live) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(base)+len(live))
	out := make([]string, 0, len(base)+len(live))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range base {
		add(id)
	}
	for id := range live {
		add(id)
	}
	sort.Strings(out)
	return out
}

func sessionIDVariants(keyOrID string) (raw, suffix string) {
	raw = strings.TrimSpace(keyOrID)
	if raw == "" {
		return "", ""
	}
	if _, rest, ok := strings.Cut(raw, ":"); ok && rest != "" {
		suffix = rest
	}
	return raw, suffix
}

func sessionIDPairMatches(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if min(len(a), len(b)) < 6 {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func sessionKeyExcluded(keyOrID string, excludeIDs []string) bool {
	raw, suffix := sessionIDVariants(keyOrID)
	if raw == "" || len(excludeIDs) == 0 {
		return false
	}
	for _, ex := range excludeIDs {
		exRaw, exSuffix := sessionIDVariants(ex)
		if sessionIDPairMatches(raw, exRaw) ||
			sessionIDPairMatches(raw, exSuffix) ||
			sessionIDPairMatches(suffix, exRaw) ||
			sessionIDPairMatches(suffix, exSuffix) {
			return true
		}
	}
	return false
}

// liveLineage is the live sessions and every session that counts as one of
// them: a sub-agent a live session spawned is being written too, under an id
// no hook stamps, since its hooks fire under the parent's (#4547). A live
// session the index does not hold yet is read off its own store in full: a
// fork's first turn comes before any build has seen it, and MCP answered it
// with its source (#5129).
func liveLineage(dir string) map[string]bool {
	out, _ := liveLineageCut(dir)
	return out
}

// liveLineageCutCalls counts liveLineageCut invocations so tests verify
// single-pass resolution across recall surfaces.
var liveLineageCutCalls atomic.Int64

// liveLineageCut is liveLineage with the cut LineageCut gives each session it
// leaves on the page that a live session shares turns with (#5335).
func liveLineageCut(dir string) (map[string]bool, map[string]time.Time) {
	liveLineageCutCalls.Add(1)
	ids := liveSessionIDs(dir)
	if asker := mcpUnstampedAsker(dir); asker != "" {
		ids = maps.Clone(ids)
		if ids == nil {
			ids = map[string]bool{}
		}
		ids[asker] = true
	}
	var wholes []model.Session
	for id := range ids {
		if isSpawnedReader(id) || index.HasSession(dir, id) {
			continue
		}
		if w, ok := liveWhole(id); ok {
			wholes = append(wholes, w)
		}
	}
	return index.LineageWholeCut(dir, ids, wholes...)
}

// liveWholes keeps each unindexed live session read for this process. What a
// fork copied is fixed when it forks, and turns it adds later are newer than
// anything indexed, so the first read answers for the rest; one recall asks
// two or three times, and a fork of a long session takes a second to read.
var liveWholes = struct {
	sync.Mutex
	m map[string]model.Session
}{m: map[string]model.Session{}}

// lineageOnly is what LineageWhole reads of a session: every message's role
// and time, and the text up to the turn it opens on. A fork of a long session
// is tens of MB whole.
func lineageOnly(s model.Session) model.Session {
	out := model.Session{ID: s.ID, Harness: s.Harness, Kind: s.Kind, Parent: s.Parent, Messages: make([]model.Message, len(s.Messages))}
	opened := false
	for i, m := range s.Messages {
		out.Messages[i] = model.Message{Role: m.Role, Time: m.Time}
		if !opened {
			out.Messages[i].Text = m.Text
			opened = index.SessionOpening(model.Session{Harness: s.Harness, Messages: out.Messages[:i+1]}) != 0
		}
	}
	return out
}

func liveWhole(id string) (model.Session, bool) {
	// Keyed on the store too: the id is only unique inside one.
	key := sources.OpencodeDB() + "\x00" + id
	liveWholes.Lock()
	w, ok := liveWholes.m[key]
	liveWholes.Unlock()
	if ok {
		return w, true
	}
	w, ok = askerHead(id, "")
	if !ok {
		if w, ok = sources.ClineForkSession(id); !ok {
			return w, false
		}
	}
	w = lineageOnly(w)
	liveWholes.Lock()
	if len(liveWholes.m) >= liveSessionsMax {
		clear(liveWholes.m)
	}
	liveWholes.m[key] = w
	liveWholes.Unlock()
	return w, true
}

// askerLineage is the session a hook speaks for and every session that counts
// as it. A spawn recalls under a reader of its own, task:<parent>:<hash>, and
// its parent is the session asking through it; a host that knows the parent
// of the session asking names it in the payload (#4548). A fork's source
// counts too (#4549).
//
// asker is the session the payload names and transcript its transcript, when
// the host sends one. An asker the index does not hold yet is read off its own
// store: a fork's first prompts come before any build has seen it, and they
// were the ones answered with the fork's source.
func askerLineage(dir, asker, transcript string) map[string]bool {
	out, _ := askerLineageCut(dir, asker, transcript)
	return out
}

func askerLineageForHarness(dir, asker, transcript, harness string, ids ...string) map[string]bool {
	out, _ := askerLineageCutForHarness(dir, asker, transcript, harness, ids...)
	return out
}

// askerLineageCut is askerLineage with the cuts LineageCut gives (#5335).
func askerLineageCut(dir, asker, transcript string, ids ...string) (map[string]bool, map[string]time.Time) {
	return askerLineageCutForHarness(dir, asker, transcript, "", ids...)
}

// askerLineageCutForHarness resolves session lineage using only the named
// harness's store when harness is explicit and transcript is empty.
func askerLineageCutForHarness(dir, asker, transcript, harness string, ids ...string) (map[string]bool, map[string]time.Time) {
	set := map[string]bool{}
	for _, id := range append([]string{asker}, ids...) {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		set[id] = true
		if p := spawnParent(id); p != "" {
			set[p] = true
		}
	}
	hName := strings.ToLower(strings.TrimSpace(harness))
	var heads []model.Session
	if asker = strings.TrimSpace(asker); asker != "" && !isSpawnedReader(asker) && !index.HasSession(dir, asker) {
		if h, ok := askerHeadForHarness(asker, transcript, hName); ok {
			if h.Harness == "claude" || hName == "" || hName == "claude" {
				h = withClaudeForkMark(dir, h)
			}
			heads = append(heads, h)
		} else if hName == "" || hName == "cline" {
			if w, ok := sources.ClineForkSession(asker); ok {
				// Read whole, so the copy it holds is left out and a sibling
				// fork that went on past it is not (#5151).
				return index.LineageWholeCut(dir, set, lineageOnly(w))
			}
		}
		if len(heads) == 0 && (hName == "" || hName == "claude") {
			if src := claudeForkMark(dir, asker); src != "" {
				heads = append(heads, model.Session{Harness: "claude", ID: asker, Kind: "fork", Parent: src})
			}
		}
	}
	return index.LineageCut(dir, set, heads...)
}

type cachedAskerHead struct {
	session model.Session
	ok      bool
	at      time.Time
}

var askerHeads = struct {
	sync.Mutex
	m map[string]cachedAskerHead
}{m: map[string]cachedAskerHead{}}

func askerHeadForHarness(id, transcript, harness string) (model.Session, bool) {
	hName := strings.ToLower(strings.TrimSpace(harness))
	key := askerHeadCacheKey(id, transcript, hName)
	now := time.Now()
	askerHeads.Lock()
	if hit, ok := askerHeads.m[key]; ok && (hit.ok || now.Sub(hit.at) < 2*time.Second) {
		askerHeads.Unlock()
		return hit.session, hit.ok
	}
	askerHeads.Unlock()

	s, ok := askerHeadUncached(id, transcript, hName)

	askerHeads.Lock()
	if len(askerHeads.m) >= liveSessionsMax {
		clear(askerHeads.m)
	}
	askerHeads.m[key] = cachedAskerHead{session: s, ok: ok, at: now}
	askerHeads.Unlock()
	return s, ok
}

func askerHeadCacheKey(id, transcript, hName string) string {
	return strings.Join([]string{
		id,
		transcript,
		hName,
		os.Getenv("CODEX_HOME"),
		os.Getenv("DEJA_CODEX_ROOT"),
		os.Getenv("DEJA_COPILOT_ROOT"),
		os.Getenv("COPILOT_HOME"),
		os.Getenv("DEJA_GROK_ROOT"),
		os.Getenv("DEJA_KIRO_ROOT"),
		os.Getenv("DEJA_HERMES_HOME"),
		os.Getenv("HERMES_HOME"),
		os.Getenv("DEJA_HERMES_DB"),
		os.Getenv("DEJA_HERMES_PG_DSN"),
		sources.OpencodeDB(),
	}, "\x00")
}

// askerHead is the session read off its own store: the first records of the
// transcript the payload names, or opencode's or Hermes' database or Copilot
// CLI's session folder, which their payloads do not name a file in (#5137).
func askerHead(id, transcript string) (model.Session, bool) {
	return askerHeadForHarness(id, transcript, "")
}

func askerHeadUncached(id, transcript, hName string) (model.Session, bool) {
	if transcript != "" && sources.IsGrokTranscript(transcript) {
		return sources.GrokSessionHead(id, transcript)
	}
	if transcript != "" {
		s, err := sources.TranscriptHead(transcript, id)
		return s, err == nil
	}
	if hName != "" {
		switch hName {
		case "codex":
			return sources.CodexSessionHead(id)
		case "copilot":
			s, err := sources.CopilotSessionHead(id)
			return s, err == nil
		case "opencode":
			for _, s := range sources.LoadOpencodeSession(id) {
				if s.ID == id {
					return s, true
				}
			}
			return model.Session{}, false
		case "hermes":
			if s, ok := sources.HermesSessionHead(id); ok && s.Parent != "" {
				return s, true
			}
			return model.Session{}, false
		case "kiro":
			return sources.KiroSessionHead(id)
		case "grok":
			if s, ok := sources.GrokSessionHead(id, ""); ok && s.Parent != "" {
				return s, true
			}
			return model.Session{}, false
		default:
			return model.Session{}, false
		}
	}
	if s, err := sources.CopilotSessionHead(id); err == nil {
		return s, true
	}
	if strings.HasPrefix(id, "ses_") {
		for _, s := range sources.LoadOpencodeSession(id) {
			if s.ID == id {
				return s, true
			}
		}
	}
	// A Hermes branch names its source in the sessions table; that is all
	// lineage needs of it (#5141).
	if s, ok := sources.HermesSessionHead(id); ok && s.Parent != "" {
		return s, true
	}
	// A kiro-cli sub-agent's header names the session that spawned it; its
	// hooks name only its own.
	if s, ok := sources.KiroSessionHead(id); ok {
		return s, true
	}
	// A Grok fork or subagent names its source in summary.json, or its
	// parent's transcript names it; Grok's prompt and MCP calls name no file.
	if s, ok := sources.GrokSessionHead(id, ""); ok && s.Parent != "" {
		return s, true
	}
	return model.Session{}, false
}

// spawnParent is the session a spawn reader recalls for, or "".
func spawnParent(sid string) string {
	if !isSpawnedReader(sid) {
		return ""
	}
	rest := strings.TrimPrefix(sid, spawnReaderPrefix)
	if i := strings.LastIndex(rest, ":"); i > 0 {
		return rest[:i]
	}
	return ""
}

// withoutLiveSessions drops the sessions an agent is inside from a result.
//
// Only the MCP surfaces use it. On the CLI the reader is a person who may well
// want the session they are in — `deja last`, `deja show` and a plain search all
// answer about it on purpose — and here the reader is the agent that wrote it:
// it has that transcript in front of it already, and every byte of it on the
// page is a byte the session holding the answer did not get.
//
// Everything is dropped rather than demoted. A hit that is the caller's own
// question ranks first by wording however it is weighted, so demotion left it
// on a page of five (#3945).
func withoutLiveSessions(dir string, ss []model.Session) []model.Session {
	return withoutExcludedSessions(ss, liveLineage(dir))
}

// withoutExcludedSessions drops sessions present in live without recomputing
// live lineage when the caller already holds it.
func withoutExcludedSessions(ss []model.Session, live map[string]bool) []model.Session {
	if len(live) == 0 {
		return ss
	}
	out := ss[:0:0]
	for _, s := range ss {
		if live[s.ID] {
			continue
		}
		out = append(out, s)
	}
	// An index holding nothing else says so through the empty answer, which is
	// the honest one: the only session that matched is the one being written.
	return out
}

// withClaudeForkMark names the source SessionStart kept for a Claude Code fork
// whose transcript does not name it yet: the first records hold no forkedFrom
// until the copy is written after the first tool result (#5128).
func withClaudeForkMark(dir string, h model.Session) model.Session {
	if h.Parent != "" || model.LineageKind(h.Kind) {
		return h
	}
	if src := claudeForkMark(dir, h.ID); src != "" && src != h.ID {
		h.Kind, h.Parent = "fork", src
	}
	return h
}
