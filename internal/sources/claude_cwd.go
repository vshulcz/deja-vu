package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Claude Code names a project folder by writing every character of the
// working directory outside [A-Za-z0-9] as "-". That cannot be read back for a
// directory named in Cyrillic, CJK, with accents or spaces: "проект é" is nine
// dashes, and the walk over the folder name lands on the parent (#4175). Every
// transcript record carries the real directory as cwd, so it is read from
// there, and trusted only when it encodes to the folder it was found in.

// claudeEncodePath is the folder name Claude Code gives a working directory:
// `replace(/[^a-zA-Z0-9]/g, "-")`, which walks UTF-16 code units, so a
// character outside the BMP — an emoji — is two dashes, not one.
func claudeEncodePath(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// claudeFolderNameMax is where Claude Code cuts a folder name, adding "-" and
// a hash of the path after it.
const claudeFolderNameMax = 200

// claudeFolderIs reports whether base is the folder Claude Code names for cwd.
func claudeFolderIs(cwd, base string) bool {
	enc := claudeEncodePath(cwd)
	if len(enc) > claudeFolderNameMax {
		return strings.HasPrefix(base, enc[:claudeFolderNameMax]+"-")
	}
	return enc == base
}

// claudeCWDScanLines bounds the read: the first records of a transcript carry
// cwd, and a project name is not worth reading a long session for.
const claudeCWDScanLines = 64

// claudeFileStamp is the mtime and byte length of a transcript when
// claudeFolderCWD inspected it.
type claudeFileStamp struct {
	modNano int64
	size    int64
}

type claudeMiss struct {
	at      time.Time
	scanned map[string]claudeFileStamp
}

// claudeTranscriptCWD is the working directory a transcript records, when it
// is the one the project folder base was named for; "" otherwise.
func claudeTranscriptCWD(path, base string) string {
	cwd, _ := claudeTranscriptCWDStamp(path, base)
	return cwd
}

func claudeTranscriptCWDStamp(path, base string) (string, claudeFileStamp) {
	if base == "" {
		return "", claudeFileStamp{}
	}
	return transcriptCWDStamp(path, func(cwd string) bool { return claudeFolderIs(cwd, base) })
}

// transcriptCWD is the first cwd among the head records of a JSONL transcript
// that fits, the check being whether its folder was named for it.
func transcriptCWD(path string, fits func(cwd string) bool) string {
	cwd, _ := transcriptCWDStamp(path, fits)
	return cwd
}

func transcriptCWDStamp(path string, fits func(cwd string) bool) (string, claudeFileStamp) {
	f, err := os.Open(path)
	if err != nil {
		return "", claudeFileStamp{}
	}
	defer f.Close()
	var stamp claudeFileStamp
	if fi, serr := f.Stat(); serr == nil {
		stamp = claudeFileStamp{modNano: fi.ModTime().UnixNano(), size: fi.Size()}
	}
	// A head record past the buffer is streamed, as the parse streams it: a
	// tool output of a hundred megabytes near the top is not held (#5414).
	r := jsonlReader()
	defer func() { r.Reset(nil); jsonlReaders.Put(r) }()
	r.Reset(f)
	for range claudeCWDScanLines {
		line, _, err := readLineBytes(r)
		if bytes.Contains(line, []byte(`"cwd"`)) {
			var v struct {
				CWD string `json:"cwd"`
			}
			if json.Unmarshal(trimJSONSpace(line), &v) == nil && v.CWD != "" && fits(v.CWD) {
				return v.CWD, stamp
			}
		}
		if err != nil {
			return "", stamp
		}
	}
	return "", stamp
}

// claudeProjectNameFor is the project of the transcript at path, which is the
// project of its folder: the directory recorded in the folder's transcripts
// where one is the directory the folder was named for, the folder name decoded
// otherwise.
func claudeProjectNameFor(path string) string {
	dir := claudeProjectDir(path)
	if name, ok := claudeCachedProjectName(dir, path); ok {
		return name
	}
	// One reader per folder: a build parses a folder's transcripts on every
	// core at once, and each one that missed the cache listed the folder and
	// opened its transcripts again, 10.8 CPU-seconds of a 40k-session build
	// (#5586). The rest wait and take what the first one stored.
	v, _ := claudeCWDReading.LoadOrStore(dir, &sync.Mutex{})
	mu, _ := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if name, ok := claudeCachedProjectName(dir, path); ok {
		return name
	}
	start := time.Now()
	cwd, scanned := claudeFolderCWDScanned(dir)
	name := cwdProjectName(cwd)
	if name == "" {
		// Not cached as a name: a new transcript's first line can be a
		// snapshot with no cwd, and the decoded name kept for it would
		// outlive the cwd landing in a long-lived process such as deja mcp.
		claudeCWDMiss.Store(dir, claudeMiss{at: start, scanned: scanned})
		return claudeProjectName(dir)
	}
	claudeCWDNameCache.Store(dir, name)
	return name
}

// claudeCachedProjectName is what the caches already say about the folder.
func claudeCachedProjectName(dir, path string) (string, bool) {
	// Its own cache, keyed by the folder: the shared one is keyed by an
	// encoded name other harnesses' folders can share, and an entry decoded
	// for one of them would answer for this one. An alias file edit drops it.
	loadProjectAliases()
	if v, ok := claudeCWDNameCache.Load(dir); ok {
		name, _ := v.(string)
		return name, true
	}
	// A folder that named nothing is not read again for each older transcript
	// in it: with thousands in one folder that was a directory listing per
	// file, and `deja sources` took half a minute. A transcript written since
	// is where a cwd can have landed (#4225), so it reads the folder again.
	// File times run on a coarser clock than time.Now and some filesystems
	// keep whole seconds, so a write just after the miss can be stamped
	// before it; only a transcript older than the slack — or one already
	// present at the same size and mtime when the miss scanned the folder —
	// counts as unchanged since the miss.
	if v, ok := claudeCWDMiss.Load(dir); ok {
		miss, _ := v.(claudeMiss)
		if fi, err := os.Stat(path); err == nil {
			if fi.ModTime().Before(miss.at.Add(-claudeCWDMissSlack)) {
				return claudeProjectName(dir), true
			}
			if !fi.ModTime().After(miss.at) {
				if stamp, seen := miss.scanned[path]; seen {
					if fi.ModTime().UnixNano() == stamp.modNano && fi.Size() == stamp.size {
						return claudeProjectName(dir), true
					}
				} else if len(miss.scanned) >= claudeFolderScanFiles {
					return claudeProjectName(dir), true
				}
			}
		}
	}
	return "", false
}

const claudeCWDMissSlack = 2 * time.Second

var (
	claudeCWDNameCache sync.Map // project folder -> display name
	claudeCWDMiss      sync.Map // project folder -> when it last named nothing
	claudeCWDReading   sync.Map // project folder -> *sync.Mutex held while it is read
)

// cwdProjectName is the project named by a recorded working directory: its
// last two segments, as a decoded folder name would give them. A file:// URI
// is read as the path it names, escapes decoded (#4461), and a drive is not a
// parent: C:\proj is "proj". A WorkBuddy chat folder names the workspace root
// it sits in (ChatWorkspaceRoot). A directory the alias file covers is the
// project it names there (ProjectAliasFor).
func cwdProjectName(cwd string) string {
	if p, ok := fileURIPath(cwd); ok {
		cwd = p
	}
	if name, ok := ProjectAliasFor(cwd); ok {
		noteObservedProjectRepo(name, cwd)
		return name
	}
	name := plainCWDProjectName(cwd)
	noteObservedProjectRepo(name, cwd)
	return name
}

// plainCWDProjectName is cwdProjectName without the alias file.
func plainCWDProjectName(cwd string) string {
	if p, ok := fileURIPath(cwd); ok {
		cwd = p
	}
	segs := dropChatFolder(strings.FieldsFunc(cwd, func(r rune) bool { return r == '/' || r == '\\' }))
	switch {
	case len(segs) >= 2 && !isDriveSegment(segs[len(segs)-2]):
		return projectSegments(segs[len(segs)-2], segs[len(segs)-1])
	case len(segs) >= 1:
		return segs[len(segs)-1]
	}
	return ""
}

func isDriveSegment(s string) bool {
	return len(s) == 2 && s[1] == ':'
}

// fileURIPath is the path a file:// URI names (RFC 8089), percent-escapes
// decoded. The scheme is matched in any case and a localhost authority is
// dropped. A Windows drive loses the slash the URI puts before it, so
// file:///C:/Users/alex/repo is C:/Users/alex/repo. A UNC share keeps its
// host, //server/share/proj, which on windows is \\server\share\proj (#4462).
// A % that does not start a valid escape is kept as written rather than
// rejecting the URI. ok is false for anything that is not a file URI.
func fileURIPath(uri string) (string, bool) {
	if len(uri) < len("file:") || !strings.EqualFold(uri[:len("file:")], "file:") {
		return "", false
	}
	rest := uri[len("file:"):]
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	host := ""
	if strings.HasPrefix(rest, "//") {
		rest = rest[2:]
		i := strings.IndexByte(rest, '/')
		if i < 0 {
			i = len(rest)
		}
		host, rest = rest[:i], rest[i:]
	}
	if !strings.HasPrefix(rest, "/") && (host == "" || rest != "") {
		return "", false
	}
	host = decodeFileURIEscapes(host)
	p := decodeFileURIEscapes(rest)
	switch {
	case isDriveSegment(host):
		// The drive was written where the host goes, as in file://C:/proj.
		p = host + p
	case host != "" && !strings.EqualFold(host, "localhost"):
		return "//" + host + p, true
	case len(p) >= 3 && p[0] == '/' && isDriveSegment(p[1:3]) && (len(p) == 3 || p[3] == '/'):
		p = p[1:]
	}
	if p == "" {
		return "", false
	}
	return p, true
}

// antigravityArgPath is the path a tool argument names: a file:// URI read
// through fileURIPath, anything else with its escapes decoded (decodeURIPath).
func antigravityArgPath(arg string) string {
	if p, ok := fileURIPath(arg); ok {
		return p
	}
	return decodeURIPath(arg)
}

// decodeFileURIEscapes decodes the valid %XX escapes in s and keeps any other
// % as a literal character, so a folder named "100% done" survives.
func decodeFileURIEscapes(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHexDigit(s[i+1]) && isHexDigit(s[i+2]) {
			b.WriteByte(unhexDigit(s[i+1])<<4 | unhexDigit(s[i+2]))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhexDigit(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// claudeFolderScanFiles bounds how many transcripts are opened to name one
// folder.
const claudeFolderScanFiles = 32

// claudeFolderCWD is the directory a project folder was named for, read from
// the first of its transcripts, in name order, that records it. A folder's
// name is the folder's, not the file's: a long session whose head was written
// from somewhere else and the subagents beside it would otherwise be filed
// under two projects, and which one won would depend on which file a run read
// first.
func claudeFolderCWD(dir string) string {
	cwd, _ := claudeFolderCWDScanned(dir)
	return cwd
}

func claudeFolderCWDScanned(dir string) (string, map[string]claudeFileStamp) {
	base := filepath.Base(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	for _, e := range entries {
		if e.IsDir() {
			subs, _ := filepath.Glob(filepath.Join(dir, e.Name(), "subagents", "*.jsonl"))
			sort.Strings(subs)
			files = append(files, subs...)
		}
		if len(files) >= claudeFolderScanFiles {
			break
		}
	}
	scanned := make(map[string]claudeFileStamp, min(len(files), claudeFolderScanFiles))
	for i, f := range files {
		if i >= claudeFolderScanFiles {
			break
		}
		cwd, stamp := claudeTranscriptCWDStamp(f, base)
		if cwd != "" {
			return cwd, nil
		}
		scanned[f] = stamp
	}
	return "", scanned
}

// ClaudeSessionDir is the directory a Claude Code session ran in, for the cd
// in front of `claude --resume`: the recorded one while it still exists, the
// folder name resolved on disk otherwise.
func ClaudeSessionDir(path string) string {
	base := ClaudeProjectDirBase(path)
	if base == "" {
		return ""
	}
	for _, cwd := range []string{claudeTranscriptCWD(path, base), claudeFolderCWD(claudeProjectDir(path))} {
		if cwd == "" {
			continue
		}
		if fi, err := os.Stat(cwd); err == nil && fi.IsDir() {
			return cwd
		}
	}
	return ResolveEncodedPath(base)
}
