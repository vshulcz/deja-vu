package index

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const (
	autopilotCursorsVer = 1
	autopilotOpTimeout  = 5 * time.Second
)

const (
	autopilotStatFile uint8 = iota + 1
	autopilotStatDir
	autopilotStatOther
)

type autopilotCursorsFile struct {
	V       int                       `json:"v"`
	Cursors map[string]autopilotStamp `json:"cursors"`
}

type autopilotStamp struct {
	Updated  string `json:"updated,omitempty"`
	MsgCount int    `json:"msg_count,omitempty"`
}

type resolvedAutopilotRepo struct {
	entry   *team.Entry
	gitRoot string
}

// CaptureTeamAutopilot runs structural team knowledge extraction across all parsed harness sessions,
// binding strictly to matched repos and updating out-of-worktree session watermarks atomically.
func CaptureTeamAutopilot(dir string, sessions []model.Session) int {
	if len(sessions) == 0 || vault.IsLocked(dir) {
		return 0
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return 0
	}

	var homeDirs []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		homeDirs = append(homeDirs, home)
	}

	repoCache := make(map[string]resolvedAutopilotRepo)
	gitRootCache := make(map[string]string)
	pathStatCache := make(map[string]uint8)
	projectKeyCache := make(map[string]string)
	cursorsByTeam := make(map[string]*autopilotCursorsFile)
	dirtyTeams := make(map[string]bool)
	seenByTeam := make(map[string]map[string]bool)

	errorLineFn := func(text string) string {
		if line, _, ok := firstFrictionLine(text); ok {
			return line
		}
		return ""
	}

	appendedCount := 0
	for _, s := range sessions {
		if len(s.Messages) == 0 || s.Harness == model.NotesHarness || model.IsImportedProject(s.Project) || strings.TrimSpace(s.From) != "" {
			continue
		}
		resolved := resolveAutopilotSessionTarget(cfg, s, repoCache, gitRootCache, pathStatCache)
		if resolved.entry == nil || resolved.gitRoot == "" {
			continue
		}

		entry := resolved.entry
		cursors := loadTeamAutopilotCursors(entry.ID, cursorsByTeam)
		sKey := s.Key()
		upd := autopilotSessionUpdatedStamp(s)
		curStamp := autopilotStamp{Updated: upd, MsgCount: len(s.Messages)}
		if prev, ok := cursors.Cursors[sKey]; ok && prev == curStamp {
			continue
		}

		events := team.ExtractAutopilotEvents(s, resolved.gitRoot, errorLineFn)
		appendFailed := false
		if len(events) > 0 {
			seen := loadAutopilotSeenSet(entry, seenByTeam)
			pkCacheKey := entry.ID + "\x00" + resolved.gitRoot
			for _, ev := range events {
				ev.TeamID = entry.ID
				ev.Author = entry.MemberID
				if ev.ProjectKey == "" {
					pk, cached := projectKeyCache[pkCacheKey]
					if !cached {
						manifest, _ := team.LoadManifest(entry.LocalDir)
						if resolvedPK, _, pkErr := resolveProjectKeyTimeout(resolved.gitRoot, manifest); pkErr == nil {
							pk = resolvedPK
							projectKeyCache[pkCacheKey] = pk
						}
					}
					ev.ProjectKey = pk
				}
				dedupeKey := ev.ProjectKey + "\x00" + ev.Kind + "\x00" + strings.ToLower(strings.TrimSpace(ev.Summary))
				if seen[dedupeKey] {
					continue
				}
				res, err := appendAutopilotEventTimeout(entry, ev, team.WriteOptions{
					Scrub: team.ScrubOptions{
						RepoRoot: resolved.gitRoot,
						HomeDirs: homeDirs,
					},
				})
				if err != nil {
					appendFailed = true
					continue
				}
				seen[dedupeKey] = true
				_ = res
				appendedCount++
			}
		}

		if !appendFailed {
			cursors.Cursors[sKey] = curStamp
			dirtyTeams[entry.ID] = true
		}
	}

	for teamID := range dirtyTeams {
		_ = saveTeamAutopilotCursors(teamID, cursorsByTeam[teamID])
	}
	return appendedCount
}

func resolveTeamForAutopilotTimeout(cfg team.TeamsConfig, root string) (*team.Entry, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), autopilotOpTimeout)
	defer cancel()
	return team.ResolveTeamForAutopilot(ctx, cfg, root)
}

func resolveProjectKeyTimeout(gitRoot string, manifest *team.Manifest) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), autopilotOpTimeout)
	defer cancel()
	return team.ResolveProjectKey(ctx, gitRoot, manifest)
}

func appendAutopilotEventTimeout(entry *team.Entry, ev team.Event, opts team.WriteOptions) (team.WriteResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), autopilotOpTimeout)
	defer cancel()
	return team.AppendEvent(ctx, entry, ev, opts)
}

func autopilotSessionUpdatedStamp(s model.Session) string {
	if !s.Updated.IsZero() {
		return s.Updated.UTC().Format(time.RFC3339Nano)
	}
	for _, msg := range slices.Backward(s.Messages) {
		if !msg.Time.IsZero() {
			return msg.Time.UTC().Format(time.RFC3339Nano)
		}
	}
	return ""
}

func resolveAutopilotSessionTarget(cfg team.TeamsConfig, s model.Session, repoCache map[string]resolvedAutopilotRepo, gitRootCache map[string]string, pathStatCache map[string]uint8) resolvedAutopilotRepo {
	var dirs []string
	seenRaw := make(map[string]bool)
	seenDir := make(map[string]bool)
	addDirCandidate := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" || seenRaw[p] || !filepath.IsAbs(p) {
			return
		}
		seenRaw[p] = true
		d := filepath.Clean(p)
		st := statAutopilotPath(d, pathStatCache)
		if st == autopilotStatFile || (st == autopilotStatOther && !strings.HasSuffix(p, string(filepath.Separator)) && filepath.Ext(p) != "") {
			d = filepath.Dir(d)
		}
		if d == "" || seenDir[d] || statAutopilotPath(d, pathStatCache) != autopilotStatDir {
			return
		}
		seenDir[d] = true
		dirs = append(dirs, d)
	}

	for _, t := range s.Touched {
		addDirCandidate(t)
	}
	for _, msg := range s.Messages {
		if msg.Role != model.RoleEdit && msg.Role != model.RoleWrote && msg.Role != model.RoleFiles {
			continue
		}
		for line := range strings.SplitSeq(msg.Text, "\n") {
			for field := range strings.FieldsSeq(line) {
				if filepath.IsAbs(field) {
					addDirCandidate(field)
					break
				}
			}
		}
	}
	if filepath.IsAbs(s.Project) {
		addDirCandidate(s.Project)
	}
	if s.Path != "" {
		addDirCandidate(s.Path)
	}

	for _, cand := range dirs {
		for _, t := range cfg.Teams {
			if isSameOrSubpath(cand, t.LocalDir) {
				return resolvedAutopilotRepo{}
			}
		}
	}

	var distinctRoots []string
	seenRoot := make(map[string]bool)
	for _, cand := range dirs {
		gitRoot := lookupGitRoot(cand, cfg, gitRootCache, pathStatCache)
		if gitRoot == "" || seenRoot[gitRoot] {
			continue
		}
		seenRoot[gitRoot] = true
		distinctRoots = append(distinctRoots, gitRoot)
		if len(distinctRoots) > 1 {
			return resolvedAutopilotRepo{}
		}
	}
	if len(distinctRoots) == 1 {
		onlyRoot := distinctRoots[0]
		if cached, ok := repoCache[onlyRoot]; ok {
			return cached
		}
		entry, ok := resolveTeamForAutopilotTimeout(cfg, onlyRoot)
		if !ok {
			repoCache[onlyRoot] = resolvedAutopilotRepo{}
			return resolvedAutopilotRepo{}
		}
		res := resolvedAutopilotRepo{entry: entry, gitRoot: onlyRoot}
		repoCache[onlyRoot] = res
		return res
	}

	// Fallback to unambiguous RepoRoots basename match only when no git root was detected.
	if proj := strings.TrimSpace(s.Project); proj != "" && !strings.ContainsAny(proj, `/\`) {
		var matchedRoot string
		matches := 0
		for i := range cfg.Teams {
			for _, root := range cfg.Teams[i].RepoRoots {
				if strings.EqualFold(filepath.Base(root), proj) {
					matchedRoot = root
					matches++
					break
				}
			}
		}
		if matches == 1 {
			if cached, ok := repoCache[matchedRoot]; ok {
				return cached
			}
			entry, ok := resolveTeamForAutopilotTimeout(cfg, matchedRoot)
			if !ok {
				repoCache[matchedRoot] = resolvedAutopilotRepo{}
				return resolvedAutopilotRepo{}
			}
			res := resolvedAutopilotRepo{entry: entry, gitRoot: matchedRoot}
			repoCache[matchedRoot] = res
			return res
		}
	}
	return resolvedAutopilotRepo{}
}

func isSameOrSubpath(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	check := func(p, r string) bool {
		cp := filepath.Clean(p)
		cr := filepath.Clean(r)
		return cp == cr || strings.HasPrefix(cp, cr+string(filepath.Separator))
	}
	if check(path, root) {
		return true
	}
	rp, errP := filepath.EvalSymlinks(path)
	rr, errR := filepath.EvalSymlinks(root)
	if errP == nil && errR == nil {
		return check(rp, rr)
	}
	return false
}

func statAutopilotPath(p string, cache map[string]uint8) uint8 {
	if st, ok := cache[p]; ok {
		return st
	}
	var st uint8
	if info, err := os.Stat(p); err == nil {
		if info.IsDir() {
			st = autopilotStatDir
		} else {
			st = autopilotStatFile
		}
	} else {
		st = autopilotStatOther
	}
	cache[p] = st
	return st
}

func isInsideDotGit(dir string) bool {
	for seg := range strings.SplitSeq(filepath.ToSlash(dir), "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

func hasGitWorktreeMarker(dir string, statCache map[string]uint8) bool {
	dotGit := filepath.Join(dir, ".git")
	st := statAutopilotPath(dotGit, statCache)
	if st == autopilotStatDir {
		return statAutopilotPath(filepath.Join(dotGit, "HEAD"), statCache) == autopilotStatFile
	}
	if st != autopilotStatFile {
		return false
	}
	f, err := os.Open(dotGit)
	if err != nil {
		return false
	}
	var buf [256]byte
	n, _ := f.Read(buf[:])
	_ = f.Close()
	return strings.HasPrefix(strings.TrimSpace(string(buf[:n])), "gitdir:")
}

func lookupGitRoot(dir string, cfg team.TeamsConfig, cache map[string]string, statCache map[string]uint8) string {
	dir = filepath.Clean(dir)
	if cached, ok := cache[dir]; ok {
		return cached
	}
	if statAutopilotPath(dir, statCache) != autopilotStatDir || isInsideDotGit(dir) {
		cache[dir] = ""
		return ""
	}
	visited := make([]string, 0, 8)
	cur := dir
	for {
		if cached, ok := cache[cur]; ok {
			for _, v := range visited {
				cache[v] = cached
			}
			return cached
		}
		visited = append(visited, cur)
		if hasGitWorktreeMarker(cur, statCache) {
			root := cur
			if realRoot, err := filepath.EvalSymlinks(cur); err == nil && realRoot != "" {
				root = filepath.Clean(realRoot)
			}
			for _, t := range cfg.Teams {
				if isSameOrSubpath(cur, t.LocalDir) || isSameOrSubpath(root, t.LocalDir) {
					root = ""
					break
				}
			}
			for _, v := range visited {
				cache[v] = root
			}
			return root
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			for _, v := range visited {
				cache[v] = ""
			}
			return ""
		}
		cur = parent
	}
}

func loadTeamAutopilotCursors(teamID string, cache map[string]*autopilotCursorsFile) *autopilotCursorsFile {
	if c, ok := cache[teamID]; ok {
		return c
	}
	p := filepath.Join(team.StateDir(teamID), "autopilot_cursors.json")
	cur := &autopilotCursorsFile{V: autopilotCursorsVer, Cursors: make(map[string]autopilotStamp)}
	if data, err := os.ReadFile(p); err == nil {
		var parsed autopilotCursorsFile
		if jErr := json.Unmarshal(data, &parsed); jErr == nil && parsed.Cursors != nil {
			cur.Cursors = parsed.Cursors
		}
	}
	cache[teamID] = cur
	return cur
}

func saveTeamAutopilotCursors(teamID string, cur *autopilotCursorsFile) error {
	if cur == nil {
		return nil
	}
	p := filepath.Join(team.StateDir(teamID), "autopilot_cursors.json")
	if err := atomicfile.MkdirSharedAll(filepath.Dir(p)); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicfile.WriteSync(p, raw, 0o600)
}

func loadAutopilotSeenSet(entry *team.Entry, cache map[string]map[string]bool) map[string]bool {
	if seen, ok := cache[entry.ID]; ok {
		return seen
	}
	seen := make(map[string]bool)
	rep, err := team.ReplayDir(entry.LocalDir, team.ReplayOptions{IncludeExpired: true})
	if err == nil {
		for _, c := range rep.Cards {
			if slices.Contains(c.Confirmations, entry.MemberID) {
				key := c.ProjectKey + "\x00" + c.Kind + "\x00" + strings.ToLower(strings.TrimSpace(c.Summary))
				seen[key] = true
			}
		}
	}
	if queued, qErr := team.ListQueue(entry.ID); qErr == nil {
		for _, ev := range queued {
			key := ev.ProjectKey + "\x00" + ev.Kind + "\x00" + strings.ToLower(strings.TrimSpace(ev.Summary))
			seen[key] = true
		}
	}
	cache[entry.ID] = seen
	return seen
}

func mergeTailAndWholeForAutopilot(tails, whole []model.Session) []model.Session {
	if len(whole) == 0 {
		return tails
	}
	byKey := make(map[string]model.Session, len(whole))
	for _, s := range whole {
		byKey[s.Key()] = s
	}
	out := make([]model.Session, 0, len(tails))
	seen := make(map[string]bool, len(tails))
	for _, s := range tails {
		k := s.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		if w, ok := byKey[k]; ok {
			out = append(out, w)
		} else {
			out = append(out, s)
		}
	}
	return out
}
