// Package wiring holds reusable, idempotent configuration patchers, file I/O
// primitives, and declarative target descriptors for wiring deja into AI
// coding harnesses.
package wiring

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

// UTF8BOM is the UTF-8 byte order mark some Windows editors and PowerShell
// write at the start of config files.
var UTF8BOM = []byte{0xEF, 0xBB, 0xBF}

// ReadOnlyConfigError is returned when a config file cannot be opened for
// writing due to permissions or a read-only attribute.
type ReadOnlyConfigError struct {
	Path string
}

// Error returns the human-readable refusal message.
func (e ReadOnlyConfigError) Error() string {
	return e.Path + " is read-only, so deja left it as it was"
}

// Is reports whether target matches fs.ErrPermission.
func (e ReadOnlyConfigError) Is(target error) bool {
	return target == fs.ErrPermission
}

// LFText normalizes CRLF line endings in b to LF for line-based patchers.
func LFText(b []byte) string {
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// MatchLineEndings converts LF newlines in next to CRLF when old uses CRLF
// consistently across every line.
func MatchLineEndings(old, next []byte) []byte {
	if len(old) == 0 || !bytes.Contains(old, []byte("\r\n")) {
		return next
	}
	if bytes.Count(old, []byte("\n")) != bytes.Count(old, []byte("\r\n")) {
		return next
	}
	var b bytes.Buffer
	b.Grow(len(next) + bytes.Count(next, []byte("\n")))
	for i := range next {
		if next[i] == '\n' && (i == 0 || next[i-1] != '\r') {
			b.WriteByte('\r')
		}
		b.WriteByte(next[i])
	}
	return b.Bytes()
}

// MatchFinalNewline preserves the absence of a trailing newline when old had
// none; newly created files keep their trailing newline.
func MatchFinalNewline(old, next []byte) []byte {
	if len(old) == 0 || bytes.HasSuffix(old, []byte("\n")) {
		return next
	}
	next = bytes.TrimSuffix(next, []byte("\n"))
	return bytes.TrimSuffix(next, []byte("\r"))
}

// MatchByteOrderMark prepends UTF8BOM to next when old began with it.
func MatchByteOrderMark(old, next []byte) []byte {
	if !bytes.HasPrefix(old, UTF8BOM) || bytes.HasPrefix(next, UTF8BOM) || len(next) == 0 {
		return next
	}
	return append(append([]byte(nil), UTF8BOM...), next...)
}

// FileStartsWithBOM reports whether path on disk begins with UTF8BOM.
func FileStartsWithBOM(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var head [3]byte
	n, _ := f.Read(head[:])
	return n == len(UTF8BOM) && bytes.Equal(head[:], UTF8BOM)
}

// DecodeJSONExact decodes one JSON document with numbers preserved as json.Number.
func DecodeJSONExact(b []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || dec.More() {
		return nil, false
	}
	return v, true
}

// StructurallyEmptyConfig reports whether b holds nothing but empty containers
// that deja's structured writers leave behind after removing deja's entry.
func StructurallyEmptyConfig(b []byte) bool {
	trimmed := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' {
			return -1
		}
		return r
	}, string(b))
	switch trimmed {
	case "", "{}", "[]", "null",
		`{"mcpServers":{}}`, `{"mcp":{}}`, `{"mcp":{"servers":{}}}`,
		`{"context_servers":{}}`, `{"servers":{}}`, "mcp_servers:",
		`{"schema_version":1}`:
		return true
	}
	return false
}

// ConfigParseError wraps err with the config file path for user-facing errors.
func ConfigParseError(path string, err error) error {
	return fmt.Errorf("%s: %w", path, err)
}

// MCPBlock returns the object stored at root[key], or nil if absent. It returns
// an error if the key exists with a non-object value.
func MCPBlock(root map[string]any, key, path string) (map[string]any, bool, error) {
	v, ok := root[key]
	if !ok || v == nil {
		return nil, false, nil
	}
	m, isObject := v.(map[string]any)
	if !isObject {
		if path == "" {
			return nil, false, fmt.Errorf("%q is not an object deja can edit — left as it was", key)
		}
		return nil, false, fmt.Errorf("%s: %q is not an object deja can edit — left as it was", path, key)
	}
	return m, true, nil
}

// IsRealDir reports whether p is a directory itself rather than a symlink.
func IsRealDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// FirstDirThatTakesAWrite returns dir if it exists, or the nearest existing
// ancestor directory.
func FirstDirThatTakesAWrite(dir string) string {
	for {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

// ConfigWritable checks whether path can be opened for writing, or created if
// it does not yet exist.
func ConfigWritable(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		return f.Close()
	}
	if errors.Is(err, fs.ErrPermission) {
		return ReadOnlyConfigError{Path: path}
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return ConfigCreatable(path)
	}
	return nil
}

// ConfigCreatable verifies that a missing config file can be created under its
// nearest existing ancestor directory without leaving directories behind.
func ConfigCreatable(path string) error {
	return ConfigCreatableFor(path, false)
}

// ConfigCreatableFor is ConfigCreatable with dryRun support: when dryRun is
// true, directory existence and type are checked without creating a probe file.
func ConfigCreatableFor(path string, dryRun bool) error {
	missing := ""
	dir := filepath.Dir(path)
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return &fs.PathError{Op: "mkdir", Path: dir, Err: syscall.ENOTDIR}
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		missing, dir = dir, parent
	}
	if dryRun {
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".deja-tmp-")
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			if missing != "" {
				return &fs.PathError{Op: "mkdir", Path: missing, Err: pe.Err}
			}
			return &fs.PathError{Op: "open", Path: path, Err: pe.Err}
		}
		return err
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Remove(name)
}

var dejaEntryKeys = map[string]bool{"name": true, "id": true, "label": true}

// WithoutDejaListNames returns v with bare "deja" string items and non-entry
// map values removed so user choices are not mistaken for deja's own wiring.
func WithoutDejaListNames(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, c := range t {
			if s, ok := c.(string); ok && !dejaEntryKeys[k] && strings.TrimSpace(s) == "deja" {
				continue
			}
			m[k] = WithoutDejaListNames(c)
		}
		return m
	case []any:
		var l []any
		for _, c := range t {
			if s, ok := c.(string); ok && strings.TrimSpace(s) == "deja" {
				continue
			}
			l = append(l, WithoutDejaListNames(c))
		}
		return l
	}
	return v
}

// ForeignEntry reports whether an MCP entry launches something other than deja.
func ForeignEntry(
	e map[string]any,
	entryRunsDeja func(map[string]any) bool,
	entryCommandName func(any) string,
	commandListRunsMCP func([]any) bool,
) bool {
	if e["url"] != nil && e["command"] == nil {
		return true
	}
	if entryCommandName(e) == "" || entryRunsDeja(e) {
		return false
	}
	words, _ := e["command"].([]any)
	args, _ := e["args"].([]any)
	return !commandListRunsMCP(append(append([]any{}, words...), args...))
}

// LinesRunDeja reports whether any line in b invokes a deja-named binary with
// one of the known deja subcommands.
func LinesRunDeja(b []byte, subcommands map[string]bool, isDejaToken func(string) bool) bool {
	for line := range strings.SplitSeq(LFText(b), "\n") {
		fields := strings.Fields(line)
		for i := 1; i < len(fields); i++ {
			sub := strings.Trim(fields[i], `"',;)`)
			if !subcommands[sub] {
				continue
			}
			if isDejaToken(fields[i-1]) {
				return true
			}
		}
	}
	return false
}

// ConfigIO performs atomic, backup-preserving config reads, writes, and
// directory pruning with injectable run-level tracking hooks.
type ConfigIO struct {
	Removing                        bool
	DryRun                          bool
	EvalSymlinks                    func(string) (string, error)
	ReadFileBytes                   func(path string) ([]byte, error)
	RemoveFile                      func(path string) error
	RecordStep                      func(action, path string)
	PreviewWrite                    func(path string, next []byte, created bool) string
	RememberRead                    func(path string, b []byte, absent bool)
	ForgetRead                      func(path string)
	ChangedSinceRead                func(path string, old []byte) error
	BeforeConfigReplace             func(path string)
	NoteRunWrite                    func(path string, next []byte)
	RememberSnapshot                func(bak string)
	SnapshotTaken                   func(path string) bool
	OwnSnapshot                     func(path string) ([]byte, bool)
	WiringCreated                   func(path string) bool
	DirWiringCreated                func(dir string) bool
	TrackCreatedFile                func(path string)
	TrackCreatedDir                 func(dir string)
	HasCreatedDir                   func(dir string) bool
	CreatedFiles                    func() []string
	YAMLWriteBreaks                 func(path string, old, next []byte) error
	SnapshotIfOnlyEmptyBlocksDiffer func(path string, old, next []byte) []byte
	DecodeJSONCExact                func(b []byte) (any, bool)
	JSONCommentText                 func(s string) string
	MentionsDeja                    func(b []byte) bool
	HoldsForeignDejaEntry           func(b []byte) bool
}

func (io *ConfigIO) configWritable(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		return f.Close()
	}
	if errors.Is(err, fs.ErrPermission) {
		return ReadOnlyConfigError{Path: path}
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return ConfigCreatableFor(path, io != nil && io.DryRun)
	}
	return nil
}

func (io *ConfigIO) removeFile(path string) error {
	if io != nil && io.RemoveFile != nil {
		return io.RemoveFile(path)
	}
	return os.Remove(path)
}

func (io *ConfigIO) evalSymlinks(p string) (string, error) {
	if io != nil && io.EvalSymlinks != nil {
		return io.EvalSymlinks(p)
	}
	return filepath.EvalSymlinks(p)
}

// ReadConfig reads path, returning nil bytes without error if the file does not
// exist, and strips any leading UTF-8 BOM.
func (io *ConfigIO) ReadConfig(path string) ([]byte, error) {
	readFn := os.ReadFile
	if io != nil && io.ReadFileBytes != nil {
		readFn = io.ReadFileBytes
	}
	b, err := readFn(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if io != nil && io.RememberRead != nil {
		io.RememberRead(path, b, err != nil)
	}
	return bytes.TrimPrefix(b, UTF8BOM), nil
}

// NoteCreatedDirs records missing ancestor directories of dir before creation.
func (io *ConfigIO) NoteCreatedDirs(dir string) {
	if io == nil || io.DryRun || io.Removing {
		return
	}
	var missing []string
	for d := dir; d != "" && d != string(filepath.Separator) && d != filepath.Dir(d); d = filepath.Dir(d) {
		if IsRealDir(d) {
			break
		}
		missing = append(missing, d)
	}
	for _, m := range slices.Backward(missing) {
		if io.HasCreatedDir == nil || !io.HasCreatedDir(m) {
			if io.TrackCreatedDir != nil {
				io.TrackCreatedDir(m)
			}
		}
	}
}

// PruneCreatedDir removes dir and any empty ancestor directories that deja
// recorded as created.
func (io *ConfigIO) PruneCreatedDir(dir string) {
	if io != nil && io.DryRun {
		return
	}
	for {
		if dir == "" || dir == string(filepath.Separator) || dir == filepath.Dir(dir) {
			return
		}
		if !IsRealDir(dir) || io == nil || io.DirWiringCreated == nil || !io.DirWiringCreated(dir) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// PruneGuidanceDirs removes empty deja-history / skills directories and any
// empty parent directories deja created for a guidance file.
func (io *ConfigIO) PruneGuidanceDirs(path string) {
	if io != nil && io.DryRun {
		return
	}
	dir := filepath.Dir(path)
	if filepath.Base(dir) != "deja-history" || !IsRealDir(dir) {
		io.PruneCreatedDir(dir)
		return
	}
	if err := os.Remove(dir); err != nil {
		return
	}
	if dir = filepath.Dir(dir); filepath.Base(dir) == "skills" && IsRealDir(dir) {
		_ = os.Remove(dir)
		dir = filepath.Dir(dir)
	}
	io.PruneCreatedDir(dir)
}

// BackupOnce writes a 0600 .bak snapshot beside path if none exists yet.
func (io *ConfigIO) BackupOnce(path string) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		return false, nil //nolint:nilerr // no file, nothing to back up
	}
	bak := path + ".bak"
	if _, err := os.Stat(bak); err == nil {
		return false, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if err := atomicfile.Write(bak, b, 0o600); err != nil {
		return true, err
	}
	if io != nil && io.RememberSnapshot != nil {
		io.RememberSnapshot(bak)
	}
	return true, nil
}

// BackupOnceUnlessCreated takes a snapshot unless path was created earlier in
// this run.
func (io *ConfigIO) BackupOnceUnlessCreated(path string) (bool, error) {
	name := filepath.Base(path)
	var created []string
	if io != nil && io.CreatedFiles != nil {
		created = io.CreatedFiles()
	}
	for _, p := range created {
		if p == path {
			return false, nil
		}
		if !strings.EqualFold(filepath.Base(p), name) {
			continue
		}
		if r, err := io.evalSymlinks(p); err == nil && r == path {
			return false, nil
		}
	}
	return io.BackupOnce(path)
}

// DropOwnBackup removes path.bak when it contains only deja's own wiring and
// no foreign deja entry.
func (io *ConfigIO) DropOwnBackup(path string) {
	bak := path + ".bak"
	b, err := os.ReadFile(bak)
	if err != nil {
		return
	}
	hasDeja := false
	if io != nil && io.MentionsDeja != nil {
		hasDeja = io.MentionsDeja(b)
	}
	hasForeign := false
	if io != nil && io.HoldsForeignDejaEntry != nil {
		hasForeign = io.HoldsForeignDejaEntry(b)
	}
	if hasDeja && !hasForeign {
		_ = os.Remove(bak)
	}
}

// SnapshotIfSameJSON returns the .bak bytes when next decodes identically to
// the snapshot and preserves the same comments.
func (io *ConfigIO) SnapshotIfSameJSON(path string, old, next []byte) []byte {
	if bytes.Equal(old, next) {
		return next
	}
	if io == nil || io.DecodeJSONCExact == nil {
		return next
	}
	want, ok := io.DecodeJSONCExact(next)
	if !ok {
		return next
	}
	snapshotTaken := io.SnapshotTaken != nil && io.SnapshotTaken(path)
	if _, strict := DecodeJSONExact(next); !strict && !snapshotTaken {
		return next
	}
	if before, ok := io.DecodeJSONCExact(old); ok && reflect.DeepEqual(before, want) {
		return next
	}
	bak := path + ".bak"
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		bak = resolved + ".bak"
	}
	b, err := os.ReadFile(bak)
	if err != nil {
		return next
	}
	b = bytes.TrimPrefix(b, UTF8BOM)
	if have, ok := io.DecodeJSONCExact(b); !ok || !reflect.DeepEqual(want, have) {
		return next
	}
	if io.JSONCommentText != nil && io.JSONCommentText(LFText(b)) != io.JSONCommentText(LFText(next)) {
		return next
	}
	return b
}

func (io *ConfigIO) prepareNextBytes(path string, old, next []byte) ([]byte, bool) {
	next = MatchLineEndings(old, next)
	next = MatchFinalNewline(old, next)
	removing := io != nil && io.Removing
	if removing {
		next = io.SnapshotIfSameJSON(path, old, next)
		if io.SnapshotIfOnlyEmptyBlocksDiffer != nil {
			next = io.SnapshotIfOnlyEmptyBlocksDiffer(path, old, next)
		}
	}
	keptEmpty := false
	wiringCreated := io != nil && io.WiringCreated != nil && io.WiringCreated(path)
	if removing && (len(next) == 0 || StructurallyEmptyConfig(next)) && !wiringCreated && io.OwnSnapshot != nil {
		if b, ok := io.OwnSnapshot(path); ok && len(bytes.TrimSpace(b)) == 0 {
			next, keptEmpty = b, true
		}
	}
	return next, keptEmpty
}

func (io *ConfigIO) resolveSymlinkTarget(path string) (string, error) {
	if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil && resolved != path {
		io.NoteCreatedDirs(filepath.Dir(resolved))
		if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
			return "", err
		}
		return resolved, nil
	}
	return path, nil
}

// WriteIfChanged atomically writes next to path when it differs from old,
// preserving line endings, trailing newline, UTF-8 BOM, symlinks, and backups.
func (io *ConfigIO) WriteIfChanged(path string, old, next []byte) (string, error) {
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
	} else if !os.IsNotExist(err) {
		return "", err
	}
	bom := FileStartsWithBOM(path)
	next, keptEmpty := io.prepareNextBytes(path, old, next)
	if bytes.Equal(old, next) {
		if io != nil && io.DryRun && io.RecordStep != nil {
			io.RecordStep("unchanged", path)
		}
		return "unchanged", nil
	}
	if io != nil && io.YAMLWriteBreaks != nil {
		if err := io.YAMLWriteBreaks(path, old, next); err != nil {
			return "", err
		}
	}
	if err := io.configWritable(path); err != nil {
		return "", err
	}
	if io != nil && io.DryRun && io.PreviewWrite != nil {
		return io.PreviewWrite(path, next, len(old) == 0), nil
	}
	removing := io != nil && io.Removing
	if removing {
		if action, done, err := io.writeIfChangedRemoval(path, old, next, keptEmpty); done {
			return action, err
		}
	}
	_, statErr := os.Stat(path)
	creating := os.IsNotExist(statErr) && !removing
	dir := filepath.Dir(path)
	io.NoteCreatedDirs(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	given := path
	resolved, err := io.resolveSymlinkTarget(path)
	if err != nil {
		return "", err
	}
	path = resolved
	took, err := io.BackupOnceUnlessCreated(path)
	if err != nil {
		return "", err
	}
	if took && path != given && io != nil && io.RememberSnapshot != nil {
		io.RememberSnapshot(given + ".bak")
	}
	tmp, terr := os.CreateTemp(filepath.Dir(path), ".deja-tmp-")
	if terr != nil {
		var pe *os.PathError
		if errors.Is(terr, fs.ErrPermission) && errors.As(terr, &pe) {
			pe.Path = path
		}
		return "", terr
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if bom {
		next = MatchByteOrderMark(UTF8BOM, next)
	}
	if _, err := tmp.Write(next); err != nil {
		_ = tmp.Close()
		return "", err
	}
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if io != nil && io.BeforeConfigReplace != nil {
		io.BeforeConfigReplace(path)
	}
	if io != nil && io.ChangedSinceRead != nil {
		if err := io.ChangedSinceRead(given, old); err != nil {
			return "", err
		}
	}
	if err := atomicfile.Publish(tmpName, path); err != nil {
		return "", err
	}
	if io != nil {
		if creating && io.TrackCreatedFile != nil {
			io.TrackCreatedFile(given)
		}
		if io.ForgetRead != nil {
			io.ForgetRead(given)
		}
		if io.NoteRunWrite != nil {
			io.NoteRunWrite(given, next)
		}
		if removing && io.SnapshotTaken != nil && (io.SnapshotTaken(path) || io.SnapshotTaken(given)) {
			io.DropOwnBackup(path)
		}
	}
	if len(old) == 0 {
		return "created", nil
	}
	return "updated", nil
}

func (io *ConfigIO) writeIfChangedRemoval(path string, old, next []byte, keptEmpty bool) (string, bool, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "unchanged", true, nil
	}
	if len(next) == 0 && !keptEmpty {
		if io != nil && io.ChangedSinceRead != nil {
			if err := io.ChangedSinceRead(path, old); err != nil {
				return "", true, err
			}
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return "", true, err
		}
		if io != nil && io.SnapshotTaken != nil && io.SnapshotTaken(path) {
			io.DropOwnBackup(path)
		}
		io.PruneCreatedDir(filepath.Dir(path))
		return "removed", true, nil
	}
	wiringCreated := io != nil && io.WiringCreated != nil && io.WiringCreated(path)
	if StructurallyEmptyConfig(next) && wiringCreated {
		if io != nil && io.ChangedSinceRead != nil {
			if err := io.ChangedSinceRead(path, old); err != nil {
				return "", true, err
			}
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return "", true, err
		}
		io.PruneCreatedDir(filepath.Dir(path))
		if io != nil && io.SnapshotTaken != nil && io.SnapshotTaken(path) {
			io.DropOwnBackup(path)
		}
		return "removed", true, nil
	}
	return "", false, nil
}
