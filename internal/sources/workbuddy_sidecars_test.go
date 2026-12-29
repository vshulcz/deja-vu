package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCodeBuddySidecarFilesIncludesWorkBuddySidecars(t *testing.T) {
	home := cb4Env(t)
	wb := filepath.Join(home, ".workbuddy", "projects", "proj-wb")
	if err := os.MkdirAll(wb, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "40177608-ea6a-4612-835d-61cab9708977"
	rollback := filepath.Join(wb, id+".file-rollback.ndjson")
	acp := filepath.Join(wb, id+".acp-session.json")
	acpUpper := filepath.Join(wb, id+"-2.ACP-SESSION.JSON")
	unknown := filepath.Join(wb, id+".unknown.dat")
	for _, p := range []string{rollback, acp, acpUpper, unknown} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	sidecars := CodeBuddySidecarFiles()
	for _, want := range []string{rollback, acp, acpUpper} {
		if !slices.Contains(sidecars, want) {
			t.Errorf("CodeBuddySidecarFiles() = %v, want %q included", sidecars, want)
		}
	}
	if slices.Contains(sidecars, unknown) {
		t.Errorf("CodeBuddySidecarFiles() unexpectedly classified %q as sidecar", unknown)
	}
}
