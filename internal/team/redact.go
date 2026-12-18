package team

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/vshulcz/deja-vu/internal/redact"
)

var (
	// ErrRawPrompt is returned when an event contains raw user/assistant prompt exchanges.
	ErrRawPrompt = errors.New("raw prompt or transcript content cannot be written to team memory")
	// ErrResidualSecret is returned when a secret survives redaction or redaction leaves no useful text.
	ErrResidualSecret = errors.New("residual secret detected after redaction")
)

// ScrubOptions configures path and home-directory scrubbing for team events.
type ScrubOptions struct {
	RepoRoot string
	HomeDirs []string
}

var (
	roleLineRE        = regexp.MustCompile(`(?i)^\s*(?:>\s*|[-*]\s*|#{1,6}\s*)?(user|human|assistant|system|developer|model|claude|codex|gemini)\s*:\s*\S`)
	transcriptMarker  = []string{"<USER_REQUEST>", "</USER_REQUEST>", "<CONTEXT_SUMMARY>", `"type":"USER_INPUT"`, `"type":"PLANNER_RESPONSE"`, `"role":"user"`, `"role": "user"`, `"role":"assistant"`, `"role": "assistant"`}
	bracketMarkerRE   = regexp.MustCompile(`\[[^\[\]\n]{1,64}\]`)
	wordAlphaNumRE    = regexp.MustCompile(`[A-Za-z0-9]{2,}`)
	pemBeginSubstring = "-----BEGIN "
)

// ScrubEvent applies the triple redaction barrier before any card enters team storage or the review queue.
// It is unaffected by DEJA_NO_REDACT and rejects raw prompts or residual secrets.
func ScrubEvent(ev Event, opts ScrubOptions) (Event, error) {
	if containsRawPrompt(ev.Summary) || containsRawPrompt(ev.Body) || containsRawPrompt(ev.ProjectKey) {
		return Event{}, ErrRawPrompt
	}

	homes := normalizeHomeDirs(opts.HomeDirs)
	repoRoots := normalizeRepoRoots(opts.RepoRoot)

	out := ev
	out.ProjectKey = scrubProjectKey(out.ProjectKey, repoRoots, homes)
	out.Summary = scrubField(out.Summary, repoRoots, homes, true)
	out.Body = scrubField(out.Body, repoRoots, homes, false)
	out.TopicKey = scrubField(out.TopicKey, repoRoots, homes, true)
	out.Reason = scrubField(out.Reason, repoRoots, homes, true)

	if len(out.Files) > 0 {
		files := make([]FileRef, len(out.Files))
		for i, f := range out.Files {
			f.Path = scrubFilePath(f.Path, repoRoots, homes)
			files[i] = f
		}
		out.Files = files
	}
	if len(out.Commands) > 0 {
		cmds := make([]string, len(out.Commands))
		for i, c := range out.Commands {
			cmds[i] = scrubField(c, repoRoots, homes, true)
		}
		out.Commands = cmds
	}

	if out.Op != OpRetract && isPlaceholderOnly(out.Summary) {
		return Event{}, ErrResidualSecret
	}
	if err := auditProjectKey(out.ProjectKey, homes); err != nil {
		return Event{}, ErrResidualSecret
	}
	for _, field := range auditedFields(out) {
		if HasResidualSecret(field) {
			return Event{}, ErrResidualSecret
		}
		if containsHomeDir(field, homes) {
			return Event{}, ErrResidualSecret
		}
	}

	return out, nil
}

// HasResidualSecret checks whether s still holds an unredacted secret or private key header.
func HasResidualSecret(s string) bool {
	if s == "" {
		return false
	}
	if strings.Contains(s, pemBeginSubstring) {
		return true
	}
	return redact.ScanKinds(s, nil).Total() > 0
}

// AuditShardLines verifies that every non-empty JSONL line in a shard obeys the triple barrier before push.
func AuditShardLines(shardPath string, lines []string, homeDirs []string) error {
	homes := normalizeHomeDirs(homeDirs)
	for i, raw := range lines {
		lineNum := i + 1
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if HasResidualSecret(line) {
			return fmt.Errorf("%s:%d: secret detected in shard line", shardPath, lineNum)
		}
		if containsHomeDir(line, homes) {
			return fmt.Errorf("%s:%d: local home path detected in shard line", shardPath, lineNum)
		}

		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return fmt.Errorf("%s:%d: invalid shard JSON: %w", shardPath, lineNum, err)
		}
		if containsRawPrompt(ev.Summary) || containsRawPrompt(ev.Body) || containsRawPrompt(ev.ProjectKey) {
			return fmt.Errorf("%s:%d: %w", shardPath, lineNum, ErrRawPrompt)
		}
		if ev.Op != OpRetract && isPlaceholderOnly(ev.Summary) {
			return fmt.Errorf("%s:%d: summary contains no meaningful text after redaction", shardPath, lineNum)
		}
		if err := auditProjectKey(ev.ProjectKey, homes); err != nil {
			return fmt.Errorf("%s:%d: %w", shardPath, lineNum, err)
		}
		for _, field := range auditedFields(ev) {
			if _, counts := redact.Outbound(field); counts.Total() > 0 {
				return fmt.Errorf("%s:%d: outbound network/host/email/home leak detected (%+v)", shardPath, lineNum, counts)
			}
		}
	}
	return nil
}

// AuditShardFile reads shardPath from disk and runs AuditShardLines on its contents.
func AuditShardFile(shardPath string, homeDirs []string) error {
	data, err := os.ReadFile(shardPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return AuditShardLines(shardPath, strings.Split(string(data), "\n"), homeDirs)
}

func scrubField(s string, repoRoots, homes []string, singleLine bool) string {
	s = redact.StripEscapes(s)
	s = stripRepoPrefixes(s, repoRoots)
	s = replaceHomeDirs(s, homes)
	s, _ = redact.TextAlways(s)
	s, _ = redact.Outbound(s)
	if singleLine {
		s = strings.Join(strings.Fields(s), " ")
	}
	return strings.TrimSpace(s)
}

func scrubProjectKey(s string, repoRoots, homes []string) string {
	if s == "" {
		return ""
	}
	s = redact.StripEscapes(s)
	s = stripRepoPrefixes(s, repoRoots)
	s = replaceHomeDirs(s, homes)
	s, _ = redact.TextAlways(s)
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

func auditProjectKey(projectKey string, homes []string) error {
	if projectKey == "" {
		return nil
	}
	if HasResidualSecret(projectKey) || containsHomeDir(projectKey, homes) {
		return errors.New("sensitive data detected in project_key")
	}
	// Self-hosted corporate Git URLs legitimately live on *.internal / *.corp,
	// so audit everything in project_key except OutboundHost.
	if _, counts := redact.Outbound(projectKey); counts[redact.OutboundIP]+counts[redact.OutboundEmail]+counts[redact.OutboundHome] > 0 {
		return fmt.Errorf("outbound leak detected in project_key (%+v)", counts)
	}
	return nil
}

func scrubFilePath(p string, repoRoots, homes []string) string {
	p = redact.StripEscapes(strings.TrimSpace(p))
	pSlash := filepath.ToSlash(p)
	candidates := []string{pSlash}
	if filepath.IsAbs(p) {
		if canon := canonicalRepoPath(p); canon != "" {
			canonSlash := filepath.ToSlash(canon)
			if canonSlash != pSlash {
				candidates = append(candidates, canonSlash)
			}
		}
	}
	stripped := false
	for _, cand := range candidates {
		for _, root := range repoRoots {
			slashRoot := filepath.ToSlash(root)
			rel, err := filepathRelFold(slashRoot, cand)
			if err == nil {
				relSlash := filepath.ToSlash(rel)
				if relSlash != ".." && !strings.HasPrefix(relSlash, "../") && relSlash != "." {
					p = relSlash
					stripped = true
					break
				}
			}
		}
		if stripped {
			break
		}
	}
	if !stripped {
		p = pSlash
	}
	p = replaceHomeDirs(p, homes)
	p, _ = redact.TextAlways(p)
	p, _ = redact.Outbound(p)
	p = strings.TrimPrefix(p, "./")
	return p
}

func filepathRelFold(root, target string) (string, error) {
	return filepathRelFoldWith(root, target, runtime.GOOS == "windows")
}

func filepathRelFoldWith(root, target string, foldCase bool) (string, error) {
	if !foldCase {
		return filepath.Rel(root, target)
	}
	rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(target))
	if err != nil {
		return "", err
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "." && len(target) >= len(root) {
		// Preserve original suffix casing from target when stripping root.
		trimmed := strings.TrimLeft(target[len(root):], `/\`)
		if trimmed != "" {
			return trimmed, nil
		}
	}
	return rel, nil
}

func auditedFields(ev Event) []string {
	files := make([]string, len(ev.Files))
	for i, f := range ev.Files {
		files[i] = f.Path
	}
	return slices.Concat(
		[]string{ev.Summary, ev.Body, ev.TopicKey, ev.Reason},
		files,
		ev.Commands,
	)
}

func containsRawPrompt(s string) bool {
	if s == "" {
		return false
	}
	for _, marker := range transcriptMarker {
		if strings.Contains(s, marker) {
			return true
		}
	}
	for line := range strings.SplitSeq(s, "\n") {
		if roleLineRE.MatchString(line) {
			return true
		}
	}
	return false
}

func isPlaceholderOnly(s string) bool {
	cleaned := bracketMarkerRE.ReplaceAllString(s, " ")
	cleaned = strings.ReplaceAll(cleaned, "*", " ")
	cleaned = strings.ReplaceAll(cleaned, "REDACTED", " ")
	return !wordAlphaNumRE.MatchString(cleaned)
}

func normalizeRepoRoots(root string) []string {
	p := strings.TrimSpace(root)
	if p == "" {
		return nil
	}
	clean := filepath.Clean(p)
	roots := []string{clean}
	if abs, err := filepath.Abs(clean); err == nil {
		absClean := filepath.Clean(abs)
		if absClean != clean {
			roots = append(roots, absClean)
		}
		if resolved, err := filepath.EvalSymlinks(absClean); err == nil {
			resClean := filepath.Clean(resolved)
			if resClean != clean && resClean != absClean {
				roots = append(roots, resClean)
			}
		}
	} else if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		resClean := filepath.Clean(resolved)
		if resClean != clean {
			roots = append(roots, resClean)
		}
	}
	return roots
}

func normalizeHomeDirs(dirs []string) []string {
	seen := make(map[string]struct{}, len(dirs)+4)
	var out []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || d == "/" || d == `\` {
			return
		}
		d = strings.TrimRight(filepath.ToSlash(d), "/")
		if d == "" || d == "/" {
			return
		}
		if _, ok := seen[d]; ok {
			return
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	addWithSymlink := func(d string) {
		add(d)
		if d != "" {
			if resolved, err := filepath.EvalSymlinks(d); err == nil {
				add(resolved)
			}
		}
	}
	for _, d := range dirs {
		addWithSymlink(d)
	}
	if h, err := os.UserHomeDir(); err == nil {
		addWithSymlink(h)
	}
	return out
}

func stripRepoPrefixes(s string, roots []string) string {
	for _, r := range roots {
		s = stripRepoPrefix(s, r)
	}
	return s
}

func stripRepoPrefix(s, repoRoot string) string {
	if s == "" || repoRoot == "" {
		return s
	}
	slashRoot := strings.TrimRight(strings.ReplaceAll(filepath.ToSlash(repoRoot), `\`, "/"), "/")
	if slashRoot != "" {
		s = replacePathPrefix(s, slashRoot+"/", "")
		s = replacePathPrefix(s, slashRoot, ".")
	}
	nativeRoot := strings.TrimRight(repoRoot, `/\`)
	if nativeRoot != "" && nativeRoot != slashRoot {
		s = replacePathPrefix(s, nativeRoot+`\`, "")
		s = replacePathPrefix(s, nativeRoot+"/", "")
		s = replacePathPrefix(s, nativeRoot, ".")
	}
	return s
}

func replaceHomeDirs(s string, homes []string) string {
	if s == "" {
		return s
	}
	for _, h := range homes {
		s = replacePathPrefix(s, h+"/", "~/")
		s = replacePathPrefix(s, h+`\`, `~\`)
		s = replacePathPrefix(s, h, "~")
	}
	return s
}

func containsHomeDir(s string, homes []string) bool {
	if s == "" {
		return false
	}
	for _, h := range homes {
		if h == "" {
			continue
		}
		if containsPath(s, h+"/") || containsPath(s, h+`\`) || containsPath(s, `"`+h+`"`) {
			return true
		}
	}
	return false
}

func replacePathPrefix(s, needle, repl string) string {
	return replacePathPrefixWith(s, needle, repl, runtime.GOOS == "windows")
}

func replacePathPrefixWith(s, needle, repl string, foldCase bool) string {
	if needle == "" || s == "" {
		return s
	}
	if !foldCase {
		return strings.ReplaceAll(s, needle, repl)
	}
	lowerS := strings.ToLower(s)
	lowerNeedle := strings.ToLower(needle)
	var b strings.Builder
	start := 0
	for {
		idx := strings.Index(lowerS[start:], lowerNeedle)
		if idx < 0 {
			b.WriteString(s[start:])
			break
		}
		b.WriteString(s[start : start+idx])
		b.WriteString(repl)
		start += idx + len(needle)
	}
	return b.String()
}

func containsPath(s, needle string) bool {
	return containsPathWith(s, needle, runtime.GOOS == "windows")
}

func containsPathWith(s, needle string, foldCase bool) bool {
	if foldCase {
		return strings.Contains(strings.ToLower(s), strings.ToLower(needle))
	}
	return strings.Contains(s, needle)
}
