package team

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/gitread"
)

// Manifest represents <team-dir>/manifest.json shared inside the team Git repository.
type Manifest struct {
	V              int               `json:"v"`
	TeamID         string            `json:"team_id"`
	Name           string            `json:"name,omitempty"`
	Remote         string            `json:"remote,omitempty"`
	Mode           string            `json:"mode,omitempty"`
	ProjectAliases map[string]string `json:"project_aliases,omitempty"`
}

// ResolveAlias maps a normalized project key through Manifest.ProjectAliases when present.
func (m *Manifest) ResolveAlias(key string) string {
	if m == nil || len(m.ProjectAliases) == 0 || key == "" {
		return key
	}
	if canonical, ok := m.ProjectAliases[key]; ok && strings.TrimSpace(canonical) != "" {
		return normalizeAliasValue(canonical)
	}
	normKey := normalizeAliasValue(key)
	if normKey == "" {
		return key
	}
	keys := make([]string, 0, len(m.ProjectAliases))
	for k := range m.ProjectAliases {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		canonical := m.ProjectAliases[k]
		if strings.TrimSpace(canonical) == "" {
			continue
		}
		if normalizeAliasValue(k) == normKey {
			return normalizeAliasValue(canonical)
		}
	}
	return key
}

func normalizeAliasValue(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "root:") || strings.HasPrefix(lower, "local:") {
		return lower
	}
	if strings.Contains(s, "://") {
		return NormalizeRemoteURL(s, nil)
	}
	if colon := scpSeparator(s); colon > 0 && !looksLikeWindowsDrive(s) && !strings.HasPrefix(s, "/") {
		after := s[colon+1:]
		portPart, _, _ := strings.Cut(after, "/")
		if portPart != "" && isAllDigits(portPart) {
			return cleanRemotePath(s)
		}
		return NormalizeRemoteURL(s, nil)
	}
	return cleanRemotePath(s)
}

func isAllDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// SSHHostEntry stores resolved HostName, Port, and User from ~/.ssh/config.
type SSHHostEntry struct {
	HostName string
	Port     string
	User     string
}

// ProjectResolveOptions configures hermetic project key resolution.
type ProjectResolveOptions struct {
	SSHConfigPath string
	Manifest      *Manifest
}

// ParseSSHConfig parses an OpenSSH client config string into concrete Host aliases.
func ParseSSHConfig(data string) map[string]SSHHostEntry {
	hosts := make(map[string]SSHHostEntry)
	var currentAliases []string

	for rawLine := range strings.SplitSeq(data, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val := splitSSHDirective(line)
		if key == "" || val == "" {
			continue
		}
		switch strings.ToLower(key) {
		case "host":
			currentAliases = nil
			for pat := range strings.FieldsSeq(val) {
				if strings.HasPrefix(pat, "!") || strings.ContainsAny(pat, "*?") {
					continue
				}
				alias := strings.ToLower(pat)
				currentAliases = append(currentAliases, alias)
				if _, exists := hosts[alias]; !exists {
					hosts[alias] = SSHHostEntry{}
				}
			}
		case "match":
			currentAliases = nil
		case "hostname":
			for _, alias := range currentAliases {
				entry := hosts[alias]
				if entry.HostName == "" {
					entry.HostName = strings.Trim(val, `"'`)
					hosts[alias] = entry
				}
			}
		case "port":
			for _, alias := range currentAliases {
				entry := hosts[alias]
				if entry.Port == "" {
					entry.Port = strings.Trim(val, `"'`)
					hosts[alias] = entry
				}
			}
		case "user":
			for _, alias := range currentAliases {
				entry := hosts[alias]
				if entry.User == "" {
					entry.User = strings.Trim(val, `"'`)
					hosts[alias] = entry
				}
			}
		}
	}
	return hosts
}

// NormalizeRemoteURL converts HTTPS, SSH, SCP, and SSH-alias Git remote URLs into <host>[:port]/<owner>/<repo>.
func NormalizeRemoteURL(rawURL string, sshHosts map[string]SSHHostEntry) string {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ""
	}

	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme == "file" {
			clean := cleanRemotePath(u.Path)
			if clean == "" {
				return ""
			}
			return localProjectKey(clean)
		}
		host := strings.ToLower(u.Hostname())
		port := u.Port()
		if (scheme == "ssh" || scheme == "git+ssh") && sshHosts != nil {
			if entry, ok := sshHosts[host]; ok {
				if entry.HostName != "" {
					host = strings.ToLower(entry.HostName)
				}
				if port == "" && entry.Port != "" {
					port = entry.Port
				}
			}
		}
		if isDefaultPort(scheme, port) {
			port = ""
		}
		pathPart := cleanRemotePath(u.Path)
		return joinNormalizedHostPath(host, port, pathPart)
	}

	// SCP-style remote: [user@]host:owner/repo(.git)?
	if colon := scpSeparator(raw); colon > 0 && !looksLikeWindowsDrive(raw) && !strings.HasPrefix(raw, "/") {
		hostPart := raw[:colon]
		pathPart := raw[colon+1:]
		if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
			hostPart = hostPart[at+1:]
		}
		host := strings.ToLower(strings.Trim(hostPart, "[]"))
		port := ""
		if sshHosts != nil {
			if entry, ok := sshHosts[host]; ok {
				if entry.HostName != "" {
					host = strings.ToLower(entry.HostName)
				}
				if entry.Port != "" {
					port = entry.Port
				}
			}
		}
		if isDefaultPort("ssh", port) {
			port = ""
		}
		return joinNormalizedHostPath(host, port, cleanRemotePath(pathPart))
	}

	clean := cleanRemotePath(filepath.ToSlash(raw))
	if clean == "" {
		return ""
	}
	return localProjectKey(clean)
}

func localProjectKey(cleanSlashPath string) string {
	base := sanitizeHandle(filepath.Base(cleanSlashPath))
	if base == "" {
		base = "repo"
	}
	sum := sha256.Sum256([]byte(cleanSlashPath))
	return "local:" + base + "-" + hex.EncodeToString(sum[:2])
}

// ResolveProjectKey computes the canonical project key and repo root for repoDir using user ~/.ssh/config.
func ResolveProjectKey(ctx context.Context, repoDir string, manifest *Manifest) (string, string, error) {
	return ResolveProjectKeyWithOptions(ctx, repoDir, ProjectResolveOptions{Manifest: manifest})
}

// ResolveProjectKeyWithOptions computes canonical project_key with explicit SSHConfigPath and Manifest.
func ResolveProjectKeyWithOptions(ctx context.Context, repoDir string, opts ProjectResolveOptions) (string, string, error) {
	dir := strings.TrimSpace(repoDir)
	if dir == "" {
		dir = "."
	}
	repoRoot, err := gitStdout(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	repoRoot = filepath.Clean(repoRoot)

	sshCfg := loadSSHConfig(opts.SSHConfigPath)

	remoteURL, err := gitStdout(ctx, repoRoot, "remote", "get-url", "--", "origin")
	if err != nil || remoteURL == "" {
		if remotesOut, rErr := gitStdout(ctx, repoRoot, "remote"); rErr == nil {
			for name := range strings.FieldsSeq(remotesOut) {
				if strings.HasPrefix(name, "-") {
					continue
				}
				if candidate, uErr := gitStdout(ctx, repoRoot, "remote", "get-url", "--", name); uErr == nil && candidate != "" {
					remoteURL = candidate
					break
				}
			}
		}
	}

	var key string
	if remoteURL != "" {
		key = NormalizeRemoteURL(remoteURL, sshCfg)
	} else if rootList, rErr := gitStdout(ctx, repoRoot, "rev-list", "--max-parents=0", "HEAD"); rErr == nil && rootList != "" {
		firstLine := strings.TrimSpace(strings.Split(rootList, "\n")[0])
		if firstLine != "" {
			key = "root:" + strings.ToLower(firstLine)
		}
	}
	if key == "" {
		key = localProjectKey(cleanRemotePath(filepath.ToSlash(repoRoot)))
	}
	if opts.Manifest != nil {
		key = opts.Manifest.ResolveAlias(key)
	}
	return key, repoRoot, nil
}

// MemberID computes the stable <handle>-<6hex> member identifier for shard filenames.
func MemberID(ctx context.Context, repoDir, override string) string {
	trimmedOverride := strings.TrimSpace(override)
	if isFormattedMemberID(trimmedOverride) {
		return strings.ToLower(trimmedOverride)
	}

	dir := strings.TrimSpace(repoDir)
	if dir == "" {
		dir = "."
	}
	gitName, _ := gitStdout(ctx, dir, "config", "user.name")
	gitEmail, _ := gitStdout(ctx, dir, "config", "user.email")

	rawHandle := trimmedOverride
	if rawHandle == "" {
		rawHandle = gitName
	}
	if rawHandle == "" && gitEmail != "" {
		if at := strings.IndexByte(gitEmail, '@'); at > 0 {
			rawHandle = gitEmail[:at]
		} else {
			rawHandle = gitEmail
		}
	}
	if rawHandle == "" {
		rawHandle = os.Getenv("USER")
	}
	if rawHandle == "" {
		rawHandle = os.Getenv("USERNAME")
	}
	handle := sanitizeHandle(rawHandle)
	if handle == "" {
		handle = "member"
	}

	seed := gitEmail
	if seed == "" {
		seed = rawHandle + "@" + gitName
	}
	if seed == "@" || seed == "" {
		host, _ := os.Hostname()
		seed = handle + "@" + host
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(seed))))
	return handle + "-" + hex.EncodeToString(sum[:3])
}

// ShardRelPath returns the relative shard file path inside a team repository for memberID.
func ShardRelPath(memberID string) string {
	return "shards/" + cleanShardMemberID(memberID) + ".jsonl"
}

func cleanShardMemberID(memberID string) string {
	s := strings.ToLower(strings.TrimSpace(memberID))
	s = strings.ReplaceAll(s, "..", "")
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, `\`, "-")
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	cleaned := strings.Trim(b.String(), "-_")
	if cleaned == "" {
		return "member"
	}
	return cleaned
}

func loadSSHConfig(explicitPath string) map[string]SSHHostEntry {
	path := strings.TrimSpace(explicitPath)
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			path = filepath.Join(home, ".ssh", "config")
		}
	}
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return ParseSSHConfig(string(data))
}

func scpSeparator(raw string) int {
	start := 0
	if !strings.HasPrefix(raw, "[") {
		start = strings.IndexByte(raw, '@') + 1
	}
	if strings.HasPrefix(raw[start:], "[") {
		if end := strings.Index(raw[start:], "]:"); end >= 0 {
			return start + end + 1
		}
	}
	return strings.IndexByte(raw, ':')
}

func splitSSHDirective(line string) (string, string) {
	var quote rune
scan:
	for i, ch := range line {
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '#':
			line = line[:i]
			break scan
		}
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", ""
	}
	if eq := strings.IndexByte(fields[0], '='); eq > 0 {
		rawEq := strings.IndexByte(line, '=')
		return strings.TrimSpace(line[:rawEq]), strings.TrimSpace(line[rawEq+1:])
	}
	if len(fields) < 2 {
		return "", ""
	}
	key := fields[0]
	rest := strings.TrimSpace(line[len(key):])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	return key, rest
}

func cleanRemotePath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	p = strings.TrimSuffix(p, ".git")
	p = strings.TrimSuffix(p, "/")
	return strings.ToLower(p)
}

func joinNormalizedHostPath(host, port, pathPart string) string {
	if host == "" {
		return pathPart
	}
	hostPort := host
	if port != "" {
		hostPort = net.JoinHostPort(host, port)
		if !strings.Contains(host, ":") {
			hostPort = host + ":" + port
		}
	}
	if pathPart == "" {
		return hostPort
	}
	return hostPort + "/" + pathPart
}

func isDefaultPort(scheme, port string) bool {
	switch port {
	case "":
		return true
	case "22":
		return scheme == "ssh" || scheme == "git+ssh" || scheme == ""
	case "443":
		return scheme == "https"
	case "80":
		return scheme == "http"
	default:
		return false
	}
}

func looksLikeWindowsDrive(raw string) bool {
	return len(raw) >= 3 && unicode.IsLetter(rune(raw[0])) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/')
}

func sanitizeHandle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastHyphen := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastHyphen = false
		case !lastHyphen && b.Len() > 0:
			b.WriteByte('-')
			lastHyphen = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func isFormattedMemberID(s string) bool {
	if len(s) < 8 {
		return false
	}
	idx := strings.LastIndexByte(s, '-')
	if idx <= 0 || len(s)-idx-1 != 6 {
		return false
	}
	hexPart := s[idx+1:]
	for _, r := range hexPart {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return sanitizeHandle(s[:idx]) == strings.ToLower(s[:idx])
}

func gitStdout(ctx context.Context, dir string, args ...string) (string, error) {
	full := make([]string, 0, len(args)+2)
	full = append(full, "-C", dir)
	full = append(full, args...)
	out, err := gitread.Command(ctx, full...).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
