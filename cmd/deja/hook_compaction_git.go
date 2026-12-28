package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/gitread"
	"github.com/vshulcz/deja-vu/internal/model"
)

const (
	// Keep identity resolution predictable in repositories that generate large
	// local artifacts. An incomplete fingerprint is explicitly marked partial,
	// so callers must validate it instead of treating it as a fresh cache hit.
	maxUntrackedFingerprintFiles     = 4096
	maxUntrackedFingerprintFileBytes = 1 << 20
	maxUntrackedFingerprintBytes     = 8 << 20
)

// boundedWorktreeDigest fingerprints tracked changes and a bounded amount of
// untracked content. It streams Git output and file bytes instead of retaining
// either in memory. A partial: prefix means the scan could not verify every
// untracked entry (because of a limit, an I/O error, a special file, or a
// concurrent change); callers must not use such a value as a fresh hit.
//
// The caller first verifies that root is a Git worktree. The shared deadline
// bounds all Git subprocesses together, including a very large tracked diff.
func boundedWorktreeDigest(ctx context.Context, root string) string {
	h := sha256.New()

	partial := false
	for _, command := range [][]string{
		{"status", "--porcelain=v1", "-z", "--untracked-files=no"},
		{"diff", "--no-ext-diff", "--binary"},
		{"diff", "--cached", "--no-ext-diff", "--binary"},
	} {
		hashWorktreeField(h, strings.Join(command, "\x00"))
		if !hashGitStream(ctx, h, root, command...) {
			partial = true
		}
	}
	if hashUntrackedStream(ctx, h, root) {
		partial = true
	}

	digest := hex.EncodeToString(h.Sum(nil))
	if partial {
		return "partial:" + digest
	}
	return digest
}

// compactionGitBudget bounds the seven git calls this function makes, together.
// It exists so a compaction cannot hang on a slow disk, with headroom for seven
// sequential spawns on loaded macOS CI runners (darwin 3.5s, linux 1.5s) and
// slower Windows process starts (4s).
//
// A cold git.exe is not cheap, and the whole budget is what one of these runs
// spent on the CI runner: the digest never finished and `symbolic-ref` returned
// nothing, so the fingerprint came back `partial:` and told the agent not to
// trust the context deja had just handed it. Same shape as the root lookup in
// #3624, same reason (#3645).
var compactionGitBudget = compactionBudgetFor(runtime.GOOS)

func compactionBudgetFor(goos string) time.Duration {
	switch goos {
	case "windows":
		return 4 * time.Second
	case "darwin":
		return 3500 * time.Millisecond
	default:
		return 1500 * time.Millisecond
	}
}

func compactionFreshness(root string) model.RepositoryFreshness {
	ctx, cancel := context.WithTimeout(context.Background(), compactionGitBudget)
	defer cancel()
	f := model.RepositoryFreshness{CheckedAt: time.Now().UTC()}
	gitValue := func(args ...string) (string, error) {
		out, err := gitread.Command(ctx, append([]string{"-C", root}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	inside, err := gitValue("rev-parse", "--is-inside-work-tree")
	if err != nil || inside != "true" {
		f.Error = "Repository freshness unavailable; validate the workspace before reusing conclusions."
		return f
	}
	f.Head, err = gitValue("rev-parse", "--verify", "HEAD")
	if err != nil {
		f.Error = "Repository HEAD unavailable; validate the workspace before reusing conclusions."
	}
	f.Branch, _ = gitValue("symbolic-ref", "--short", "-q", "HEAD")
	f.WorktreeState = boundedWorktreeDigest(ctx, root)
	if strings.HasPrefix(f.WorktreeState, "partial:") {
		f.Error = "Repository fingerprint is partial; validate files and tests before reusing conclusions."
	}
	return f
}

func hashGitStream(ctx context.Context, h io.Writer, root string, args ...string) bool {
	cmd := gitread.Command(ctx, append([]string{"-C", root}, args...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false
	}
	if err := cmd.Start(); err != nil {
		return false
	}
	defer closeAtDeadline(ctx, stdout)()
	_, copyErr := io.Copy(h, stdout)
	waitErr := cmd.Wait()
	return copyErr == nil && waitErr == nil
}

// closeAtDeadline closes stdout when ctx ends. The context kills git, but a
// child git left behind (a shim's real git, #5620) still holds the pipe, and a
// read on it waits for that child however long its walk takes: 118s over a
// worktree with 1.8M untracked files. WaitDelay does not help here, exec only
// closes the pipes it copies itself, not one handed out by StdoutPipe.
func closeAtDeadline(ctx context.Context, stdout io.Closer) (stop func() bool) {
	return context.AfterFunc(ctx, func() { _ = stdout.Close() })
}

// hashUntrackedStream returns true when the resulting fingerprint is partial.
func hashUntrackedStream(ctx context.Context, h hash.Hash, root string) bool {
	cmd := gitread.Command(ctx, "-C", root, "ls-files", "--others", "--exclude-standard", "-z")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return true
	}
	if err := cmd.Start(); err != nil {
		return true
	}
	defer closeAtDeadline(ctx, stdout)()

	partial := false
	used := int64(0)
	entries := 0
	reader := bufio.NewReader(stdout)
	for {
		name, readErr := reader.ReadString('\x00')
		if len(name) > 0 {
			if !strings.HasSuffix(name, "\x00") {
				partial = true
				break
			}
			name = strings.TrimSuffix(name, "\x00")
			entries++
			if entries > maxUntrackedFingerprintFiles {
				partial = true
				break
			}
			if !hashUntrackedFile(h, root, name, &used) {
				partial = true
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			partial = true
			break
		}
	}

	if partial {
		// Stop the producer once the bounded scan cannot produce a complete
		// result. This avoids walking or buffering an arbitrarily large list.
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil && !partial {
		partial = true
	}
	return partial
}

func hashUntrackedFile(h hash.Hash, root, name string, used *int64) bool {
	if !safeGitRelativePath(name) {
		return false
	}
	hashWorktreeField(h, "untracked")
	hashWorktreeField(h, name)
	path := filepath.Join(root, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	hashWorktreeField(h, info.Mode().String())
	if info.Mode()&os.ModeSymlink != 0 {
		target, linkErr := os.Readlink(path)
		if linkErr != nil {
			return false
		}
		hashWorktreeField(h, target)
		return true
	}
	if !info.Mode().IsRegular() {
		return false
	}
	hashWorktreeField(h, "content-size")
	hashWorktreeField(h, strconv.FormatInt(info.Size(), 10))
	if info.Size() < 0 || info.Size() > maxUntrackedFingerprintFileBytes || info.Size() > maxUntrackedFingerprintBytes-*used {
		// Include stable metadata for diagnostics and to make partial values
		// useful in logs. It is not a substitute for verified content.
		hashWorktreeField(h, "unverified-size")
		hashWorktreeField(h, strconv.FormatInt(info.Size(), 10))
		hashWorktreeField(h, strconv.FormatInt(info.ModTime().UnixNano(), 10))
		return false
	}

	f, err := os.Open(path)
	if err != nil {
		return false
	}
	opened, err := f.Stat()
	if err != nil || !sameFingerprintFile(info, opened) {
		_ = f.Close()
		return false
	}
	n, copyErr := io.CopyN(h, f, info.Size())
	*used += n
	if copyErr != nil || n != info.Size() {
		_ = f.Close()
		return false
	}
	var extra [1]byte
	extraN, readErr := f.Read(extra[:])
	*used += int64(extraN)
	after, statErr := f.Stat()
	closeErr := f.Close()
	if extraN != 0 || (readErr != nil && readErr != io.EOF) || statErr != nil || !sameFingerprintFile(info, after) || closeErr != nil || *used > maxUntrackedFingerprintBytes {
		return false
	}
	return true
}

func sameFingerprintFile(first, second os.FileInfo) bool {
	return os.SameFile(first, second) && first.Size() == second.Size() && first.ModTime().Equal(second.ModTime())
}

func safeGitRelativePath(name string) bool {
	if name == "" || filepath.IsAbs(name) || strings.Contains(name, "\\") {
		return false
	}
	for component := range strings.SplitSeq(name, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	return true
}

func hashWorktreeField(h io.Writer, value string) {
	_, _ = io.WriteString(h, value)
	_, _ = h.Write([]byte{0})
}

func reconcileCommittedInFlight(root string, data *model.CompactionContext) {
	if root == "" || data == nil || data.Freshness.Error != "" || data.Freshness.Head == "" {
		return
	}
	modTimes := make(map[string]time.Time, len(data.Modified))
	for _, m := range data.Modified {
		if !m.Provenance.At.IsZero() {
			modTimes[m.Text] = m.Provenance.At
		}
	}
	var candidates []string
	seen := map[string]bool{}
	for _, cp := range data.Checkpoint {
		if cp.Status != "in_flight" {
			continue
		}
		for _, part := range strings.Split(cp.Text, ", ") {
			p := strings.TrimSpace(part)
			if p == "" || seen[p] || !safeGitRelativePath(p) || modTimes[p].IsZero() {
				continue
			}
			seen[p] = true
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), compactionGitBudget)
	defer cancel()
	committed := map[string]bool{}
	for _, p := range candidates {
		statusOut, err := gitread.Command(ctx, "-C", root, "status", "--porcelain=v1", "--", p).Output()
		if err != nil || strings.TrimSpace(string(statusOut)) != "" {
			continue
		}
		logOut, err := gitread.Command(ctx, "-C", root, "log", "-1", "--format=%ct", "--", p).Output()
		if err != nil {
			continue
		}
		ct, err := strconv.ParseInt(strings.TrimSpace(string(logOut)), 10, 64)
		if err != nil || ct < modTimes[p].Unix() {
			continue
		}
		committed[p] = true
	}
	digest.ReconcileCheckpointCommitted(data, committed)
}
