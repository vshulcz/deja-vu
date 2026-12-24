package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// OpenClaw (github.com/openclaw/openclaw) runs pi-lineage agents; each agent
// keeps pi-format JSONL transcripts under the state dir:
//
//	${OPENCLAW_STATE_DIR:-~/.openclaw}/agents/<agentId>/sessions/<sessionId>.jsonl
//
// sessions.json in the same directory is store metadata and compaction
// checkpoints (<id>.checkpoint.<uuid>.jsonl) are context snapshots; both are
// skipped. What a reset or a delete leaves behind is not: OpenClaw renames the
// transcript to <id>.jsonl.reset.<ts> or <id>.jsonl.deleted.<ts>, and since the
// SQLite flip an explicit delete writes <id>.jsonl.deleted.<ts>.zst — which is
// exactly the history someone asks deja for after losing it (#2997).
// Verified against openclaw src/config/sessions/{paths,artifacts}.ts.

// OpenClawStateDir is the OpenClaw state root.
func OpenClawStateDir() string {
	return EnvPath("OPENCLAW_STATE_DIR", filepath.Join(Home(), ".openclaw"))
}

// OpenClawRoot returns the agents root, overridable via DEJA_OPENCLAW_ROOT.
func OpenClawRoot() string {
	return EnvPath("DEJA_OPENCLAW_ROOT", filepath.Join(OpenClawStateDir(), "agents"))
}

var openclawCheckpointRE = regexp.MustCompile(`(?i)\.checkpoint\.[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.jsonl$`)

// openclawArchiveRE matches what a reset or a delete renames a transcript to.
// The timestamp is whatever OpenClaw stamped it with: 2026.7 writes
// toISOString() with ":" turned to "-" (ARCHIVE_TIMESTAMP_RE in
// src/config/sessions/artifacts.ts), and the digit form is kept for builds
// that wrote one (#4482). The .zst is the compressed form an explicit delete
// writes since the SQLite flip.
var openclawArchiveRE = regexp.MustCompile(`(?i)\.jsonl\.(reset|deleted)\.([0-9]+|[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2}(\.[0-9]{3})?Z)(\.zst)?$`)

// openclawTranscript reports whether p is a live transcript directly inside
// an agent's sessions dir (agents/<id>/sessions/<file>.jsonl).
func openclawTranscript(root, p string) bool {
	archived := openclawArchiveRE.MatchString(p)
	if !ingestio.HasExt(p, ".jsonl") && !archived {
		return false
	}
	if openclawCheckpointRE.MatchString(p) || ingestio.HasExt(openclawArchiveLive(p), ".trajectory.jsonl") {
		// <id>.trajectory.jsonl is OpenClaw's runtime artifact for a run,
		// not a conversation: read as one it was a second session (#4477).
		// A delete archives it with the transcript, so the name is checked
		// before the .deleted.<ts> suffix.
		return false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 3 || parts[1] != "sessions" {
		return false
	}
	// A reset writes the archive and starts a new transcript under the old
	// name; taking both would index the same conversation twice. The live file
	// is the one the agent is still writing to, so the archive stands down.
	if archived {
		if _, err := os.Stat(openclawArchiveLive(p)); err == nil {
			return false
		}
	}
	return true
}

// openclawArchiveLive is the transcript an archive was renamed from. The
// .jsonl separator is matched ignoring case but kept as written, so an archive
// of s1.JSONL names s1.JSONL back.
func openclawArchiveLive(p string) string {
	i := strings.Index(strings.ToLower(p), ".jsonl.")
	if i < 0 {
		return p
	}
	return p[:i+len(".jsonl")]
}

// OpenClawSessionFiles lists live transcript files for all agents.
func OpenClawSessionFiles() []string {
	root := OpenClawRoot()
	return walkFiles(root, func(p string) bool { return openclawTranscript(root, p) })
}

// OpenClawSidecarFiles lists the json and jsonl files an OpenClaw store keeps
// beside its transcripts that the reader declines on purpose: the per-session
// trajectory-path.json, the sessions.json list and the checkpoint snapshots.
// doctor counted them as transcripts it could not read, once per session
// (#3317). An archive of a reset needs no entry: its name ends in the
// timestamp or .zst, so the walk never reaches it.
func OpenClawSidecarFiles() []string {
	root := OpenClawRoot()
	return walkFiles(root, func(p string) bool {
		if openclawTranscript(root, p) {
			return false
		}
		switch {
		case strings.HasSuffix(p, ".trajectory-path.json"), strings.HasSuffix(p, ".trajectory.jsonl"):
			return true
		case filepath.Base(p) == ".usage-cost-cache.json":
			// The usage cost cache (#4477).
			return true
		case filepath.Base(p) == "sessions.json":
			return true
		case openclawCheckpointRE.MatchString(p):
			return true
		case filepath.Base(p) == "models.json":
			// The agent's model catalogue, in `agents/<name>/agent/`. Counted
			// as an unread transcript it put "1 not recognised here" on a
			// store deja reads whole (#3676).
			return true
		}
		return false
	})
}

// LoadOpenClaw loads all OpenClaw sessions.
func LoadOpenClaw() []model.Session {
	ss := parseFiles(OpenClawSessionFiles(), ParseOpenClawFile)
	for _, db := range OpenClawAgentDBs() {
		got, err := ParseOpenClawDB(db)
		ss = append(ss, dbRead(db, got, err)...)
	}
	return ss
}

// ParseOpenClawFile parses a single OpenClaw transcript.
func ParseOpenClawFile(path string) ([]model.Session, error) {
	return ParseOpenClawFileFromOffset(path, 0)
}

// ParseOpenClawFileFromOffset parses an OpenClaw transcript from a byte offset.
func ParseOpenClawFileFromOffset(path string, offset int64) ([]model.Session, error) {
	var ss []model.Session
	var err error
	if openclawArchiveRE.MatchString(path) {
		ss, err = parseOpenClawArchive(path)
	} else {
		ss, err = parsePiShaped(path, offset, "openclaw", openclawProject(path), true)
	}
	if len(ss) > 0 {
		applyOpenClawSpawns(ss, openclawStoreSpawns(filepath.Dir(path)))
	}
	return ss, err
}

// parseOpenClawArchive reads what a reset or a delete left behind. The file
// never grows, so it is read whole rather than from an offset, and the session
// keeps the id it had before the rename — that is the id the store, the key
// mapping and anyone looking for it still use.
func parseOpenClawArchive(path string) ([]model.Session, error) {
	var ss []model.Session
	var err error
	if ingestio.HasExt(path, ".zst") {
		plain, derr := zstdDecoded(path, "openclaw")
		if derr != nil {
			return nil, derr
		}
		ss, err = parsePiShapedScan(path, "openclaw", openclawProject(path), true, func(fn func(map[string]any)) error {
			return scanJSONLReader(path, bytes.NewReader(plain), fn)
		})
	} else {
		ss, err = parsePiShaped(path, 0, "openclaw", openclawProject(path), true)
	}
	for i := range ss {
		ss[i].Path = path
		ss[i].ID = ingestio.TrimExt(filepath.Base(openclawArchiveLive(path)), ".jsonl")
	}
	return ss, err
}

var errNoZstd = errors.New("zstd CLI not found")

// zstdDecoded decompresses a .zst transcript into memory. deja carries no Go
// dependencies, so the frames go through the same `zstd` CLI the Zed and
// DeepSeek stores already need; harness names the store in the error, so a
// failure says which reader hit it. Codex compresses its own rollouts (#3640).
//
// In memory rather than in a temporary file: the plaintext is the transcript
// before redaction, and a copy in $TMPDIR outlived any pass that was killed
// while parsing it (#5052). The archive is read whole either way.
func zstdDecoded(path, harness string) ([]byte, error) {
	// Check before reading: until zstd is installed nothing changes between
	// passes. Keep the file out of the manifest so the first pass with zstd
	// reads it (#5061).
	if !ZstdAvailable() {
		diagNoZstd(path)
		return nil, fmt.Errorf("%s: %s: %w", harness, filepath.Base(path), errNoZstd)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return zstdDecodeFile(path, harness, raw)
}

// openclawProject attributes a session to its agent id; the header cwd, when
// the session ran with one, overrides inside parsePiShaped.
func openclawProject(path string) string {
	if agent := filepath.Base(filepath.Dir(filepath.Dir(path))); agent != "" && agent != "." && agent != string(filepath.Separator) {
		return "openclaw-" + agent
	}
	return "openclaw"
}

// OpenClawSessionKey returns the key for the current session at path, or ""
// when that session is no longer current. SQLite stores keep the id-to-key
// mapping in the database; legacy transcripts keep it in sessions.json.
func OpenClawSessionKey(path, id string) (string, error) {
	if filepath.Base(path) == "openclaw-agent.sqlite" {
		return openclawDBSessionKey(path, id)
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "sessions.json"))
	if err != nil {
		return "", nil //nolint:nilerr // no session index means no key
	}
	var store map[string]struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(b, &store); err != nil {
		return "", nil //nolint:nilerr // no session index means no key
	}
	for key, rec := range store {
		if rec.SessionID == id {
			return key, nil
		}
	}
	return "", nil
}
