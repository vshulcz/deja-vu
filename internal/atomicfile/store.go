package atomicfile

import (
	"os"
	"path/filepath"
	"strings"
)

// Store binds a root directory so writes and sidecar creation inherit its
// shared-group permission policy rather than relying on caller path guesses.
type Store struct {
	dir string
}

// NewStore returns a Store rooted at dir.
func NewStore(dir string) Store {
	return Store{dir: strings.TrimSuffix(filepath.Clean(dir), string(filepath.Separator))}
}

// Dir returns the store root directory path.
func (s Store) Dir() string {
	return s.dir
}

// Shared reports whether the store uses shared-group permissions.
func (s Store) Shared() bool {
	return SharedGroup(s.dir)
}

func (s Store) filePerm() os.FileMode {
	if s.Shared() {
		return 0o660
	}
	return 0o600
}

// Path joins elem onto the store directory.
func (s Store) Path(elem ...string) string {
	parts := make([]string, 0, len(elem)+1)
	parts = append(parts, s.dir)
	parts = append(parts, elem...)
	return filepath.Join(parts...)
}

// Sidecar returns the sibling sidecar path "<dir>.<suffix>" (accepting a
// leading dot or bare suffix name).
func (s Store) Sidecar(suffix string) string {
	if suffix == "" {
		return s.dir
	}
	if strings.HasPrefix(suffix, ".") {
		return s.dir + suffix
	}
	return s.dir + "." + suffix
}

// MkdirAll ensures the store directory (or nested path under it) exists with
// shared-group or private directory permissions matching Store.Shared.
func (s Store) MkdirAll(elem ...string) error {
	target := s.dir
	if len(elem) > 0 {
		target = s.Path(elem...)
	}
	if s.Shared() {
		if err := os.MkdirAll(target, 0o770|os.ModeSetgid); err != nil {
			return err
		}
		_ = os.Chmod(target, 0o770|os.ModeSetgid)
		return nil
	}
	return os.MkdirAll(target, 0o700)
}

// Write atomically writes rel inside the store directory using the store's
// private or shared-group file mode.
func (s Store) Write(rel string, b []byte) error {
	return Write(s.Path(rel), b, s.filePerm())
}

// WriteSync atomically and durably writes rel inside the store directory.
func (s Store) WriteSync(rel string, b []byte) error {
	return WriteSync(s.Path(rel), b, s.filePerm())
}

// WriteSidecar atomically writes a sibling sidecar of the store using the
// store's private or shared-group file mode.
func (s Store) WriteSidecar(suffix string, b []byte) error {
	return Write(s.Sidecar(suffix), b, s.filePerm())
}
