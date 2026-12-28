package index

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const indexOwnerMarker = ".deja-index"

var knownIndexEntries = []string{
	"manifest.gob",
	"records.bin",
	"sessions.bin",
	"sessions.gob",
	"buckets",
	importedFile,
	teamEntriesFile,
	teamSourcesFile,
	"deferred",
	"warmup.sentinel",
	"tombstones",
	appendPendingFile,
	tailPendingFile,
	scrubPendingFile,
	keepFreshStampFile,
	"stats-cache.gob",
	frictionSidecarFile,
	"vault.json",
}

var coreIndexArtifacts = []string{
	"manifest.gob",
	"records.bin",
	"sessions.bin",
	"sessions.gob",
	importedFile,
	appendPendingFile,
	tailPendingFile,
	scrubPendingFile,
}

func stampIndexOwner(dir string) error {
	p := filepath.Join(dir, indexOwnerMarker)
	if _, err := os.Lstat(p); err == nil {
		return nil
	}
	return writeIndexFile(p, []byte("deja-index-v1\n"))
}

// isOwnedIndexOrStagingDir reports whether dir is a deja index or staging
// directory safe to remove or restore. Symlinks are rejected. Empty directories
// count as owned so crashes immediately after mkdir do not leak empty dirs.
func isOwnedIndexOrStagingDir(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	if _, mErr := os.Lstat(filepath.Join(dir, indexOwnerMarker)); mErr == nil {
		return true
	}
	for _, name := range knownIndexEntries {
		if _, kErr := os.Lstat(filepath.Join(dir, name)); kErr == nil {
			return true
		}
	}
	entries, rErr := os.ReadDir(dir)
	return rErr == nil && len(entries) == 0
}

func removeOwnedStagingDir(p string) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() || !isOwnedIndexOrStagingDir(p) {
		return fmt.Errorf("refusing to remove unrecognized staging path %s", p)
	}
	return os.RemoveAll(p)
}

func hasExistingIndexArtifacts(dir string) bool {
	for _, name := range coreIndexArtifacts {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "buckets"))
	return err == nil && len(entries) > 0
}
