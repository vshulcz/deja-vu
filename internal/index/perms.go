package index

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

// SharedGroup reports whether the index at path is configured for shared
// multi-user group access (#5759, #5772, #5807): either DEJA_SHARED_GROUP=1 is
// set in the environment, or the index directory (or its parent directory)
// carries the Unix setgid bit (os.ModeSetgid, chmod 2770).
func SharedGroup(path string) bool {
	return atomicfile.SharedGroup(path)
}

func isTransientSidecarSuffix(suf string) bool {
	return suf == ".old" ||
		strings.HasPrefix(suf, ".old.") ||
		strings.HasPrefix(suf, ".tmp") ||
		strings.HasPrefix(suf, ".part") ||
		strings.HasPrefix(suf, ".probe") ||
		strings.HasPrefix(suf, ".stage") ||
		strings.HasPrefix(suf, ".vault-unpack-") ||
		strings.Contains(suf, ".tmp-") ||
		suf == ".vault" ||
		strings.HasPrefix(suf, ".vault.") ||
		strings.HasPrefix(suf, ".vaultmig") ||
		suf == ".bak" ||
		strings.HasPrefix(suf, ".bak.") ||
		suf == ".tar" ||
		strings.HasPrefix(suf, ".tar.") ||
		strings.HasSuffix(suf, ".tar") ||
		strings.HasSuffix(suf, ".zip") ||
		strings.HasSuffix(suf, ".gz") ||
		strings.HasSuffix(suf, ".zst")
}

func isRegularOrDir(mode os.FileMode) bool {
	return mode.IsRegular() || mode.IsDir()
}

func sharedSiblingSidecars(dir string) []string {
	if dir == "" {
		return nil
	}
	clean := strings.TrimSuffix(filepath.Clean(dir), string(filepath.Separator))
	parent := filepath.Dir(clean)
	base := filepath.Base(clean)
	prefix := base + "."

	var out []string
	if entries, err := os.ReadDir(parent); err == nil {
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			suf := strings.TrimPrefix(name, base)
			if isTransientSidecarSuffix(suf) {
				continue
			}
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(parent, name)
			if fi, err := os.Lstat(p); err != nil || !isRegularOrDir(fi.Mode()) {
				continue
			}
			out = append(out, p)
		}
	}
	compactions := filepath.Join(parent, "compactions.json")
	if fi, err := os.Lstat(compactions); err == nil && isRegularOrDir(fi.Mode()) {
		out = append(out, compactions)
	}
	return out
}

func chmodSharedDir(dir string, gid int, hasGID bool) {
	if hasGID {
		_ = os.Chown(dir, -1, gid)
	}
	_ = os.Chmod(dir, 0o770|os.ModeSetgid)
}

func sharedTargetGID(path string) (int, bool) {
	if path == "" {
		return -1, false
	}
	cur := filepath.Clean(path)
	for range 4 {
		if gid, ok := setgidDirGID(cur); ok {
			return gid, true
		}
		parent := filepath.Dir(cur)
		base := filepath.Base(cur)
		for dot := strings.LastIndexByte(base, '.'); dot > 0; dot = strings.LastIndexByte(base, '.') {
			base = base[:dot]
			if gid, ok := setgidDirGID(filepath.Join(parent, base)); ok {
				return gid, true
			}
		}
		if parent == cur {
			break
		}
		cur = parent
	}
	return -1, false
}

func chmodIndexDir(dir string) {
	if SharedGroup(dir) {
		gid, hasGID := sharedTargetGID(dir)
		chmodSharedDir(dir, gid, hasGID)
		return
	}
	_ = os.Chmod(dir, 0o700)
}

func mkdirIndexAll(path string) error {
	if !SharedGroup(path) {
		return os.MkdirAll(path, 0o700)
	}
	gid, hasGID := sharedTargetGID(path)
	if err := os.MkdirAll(path, 0o770|os.ModeSetgid); err != nil {
		return err
	}
	chmodSharedDir(path, gid, hasGID)
	if parent := filepath.Dir(path); strings.HasSuffix(parent, ".tmp") || strings.HasSuffix(parent, ".part") {
		chmodSharedDir(parent, gid, hasGID)
	}
	return nil
}

func openIndexFileWrite(path string, flag int) (*os.File, error) {
	return atomicfile.OpenSharedFile(path, flag, 0o600)
}

func writeIndexFile(path string, data []byte) error {
	return atomicfile.Write(path, data, 0o600)
}

func hasSharedMode(fi os.FileInfo) bool {
	want := os.FileMode(0o060)
	if fi.IsDir() {
		want = 0o070
	}
	return fi.Mode().Perm()&want == want
}

// UnsharedFiles returns the number of files or directories in a shared index
// (including its sibling .lock and hook/usage sidecar files and directories)
// that are missing group read+write permissions (0o060 for files, 0o070 for
// directories). Returns 0 when SharedGroup(dir) is false.
func UnsharedFiles(dir string) int {
	if !SharedGroup(dir) {
		return 0
	}
	bad := 0
	seen := map[string]bool{}
	paths := append([]string{dir, filepath.Join(dir, "buckets")}, sharedSiblingSidecars(dir)...)
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		if fi, err := os.Lstat(p); err == nil && isRegularOrDir(fi.Mode()) && !hasSharedMode(fi) {
			bad++
		}
	}
	for _, sub := range []string{dir, filepath.Join(dir, "buckets")} {
		entries, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(sub, e.Name())
			if seen[p] {
				continue
			}
			seen[p] = true
			if fi, sErr := os.Lstat(p); sErr == nil && isRegularOrDir(fi.Mode()) && !hasSharedMode(fi) {
				bad++
			}
		}
	}
	return bad
}

func ensureSharedIndexPerms(dir string) {
	if !SharedGroup(dir) {
		return
	}
	gid, hasGID := sharedTargetGID(dir)
	for _, p := range sharedSiblingSidecars(dir) {
		fi, err := os.Lstat(p)
		if err != nil || !isRegularOrDir(fi.Mode()) {
			continue
		}
		if fi.IsDir() {
			chmodSharedDir(p, gid, hasGID)
		} else {
			_ = os.Chmod(p, 0o660)
		}
	}
	for _, d := range []string{dir, filepath.Join(dir, "buckets")} {
		dfi, derr := os.Lstat(d)
		if derr != nil || !dfi.IsDir() {
			continue
		}
		chmodSharedDir(d, gid, hasGID)
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(d, e.Name())
			if fi, sErr := os.Lstat(p); sErr == nil && fi.Mode().IsRegular() {
				_ = os.Chmod(p, 0o660)
			}
		}
	}
}
