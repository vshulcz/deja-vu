package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClineVSCodeSidecarStripsUTF8BOM(t *testing.T) {
	root := t.TempDir()
	transcript := filepath.Join(root, "tasks", "1767300000000", "api_conversation_history.json")
	history := filepath.Join(root, "state", "taskHistory.json")
	if err := os.MkdirAll(filepath.Dir(history), 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	write := func(body []byte) (int64, int64) {
		t.Helper()
		at = at.Add(time.Second)
		if err := os.WriteFile(history, body, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(history, at, at); err != nil {
			t.Fatal(err)
		}
		return clineVSCodeSidecar(transcript)
	}

	raw := `[{"id":"1767300000000","ts":1767300000000,"task":"fix the retry loop","cwdOnTaskInitialization":"/tmp/proj"}]`
	bomSize, bomStamp := write(append([]byte("\xef\xbb\xbf"), raw...))
	if bomSize != 1 || bomStamp == 0 {
		t.Fatalf("BOM-prefixed taskHistory.json = (%d, %d), want (1, non-zero)", bomSize, bomStamp)
	}

	plainSize, plainStamp := write([]byte(raw))
	if plainSize != bomSize || plainStamp != bomStamp {
		t.Errorf("BOM vs plain fingerprint mismatch: got (%d, %d), want (%d, %d)", bomSize, bomStamp, plainSize, plainStamp)
	}

	updated := `[{"id":"1767300000000","ts":1767300000000,"task":"cap the retry at three","cwdOnTaskInitialization":"/tmp/proj"}]`
	if _, nextStamp := write(append([]byte("\xef\xbb\xbf"), updated...)); nextStamp == bomStamp {
		t.Error("updating task entry in BOM-prefixed taskHistory.json did not change fingerprint")
	}
}

func TestReasonixSidecarMatchesJSONLCaseInsensitively(t *testing.T) {
	for _, ext := range []string{".jsonl", ".JSONL", ".Jsonl"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			transcript := filepath.Join(dir, "session"+ext)
			metaJSON := filepath.Join(dir, "session.meta.json")
			if err := os.WriteFile(metaJSON, []byte(`{"summary":"case-insensitive"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Lstat(metaJSON)
			if err != nil {
				t.Fatal(err)
			}
			size, stamp := reasonixSidecar(transcript)
			if size != fi.Size() || stamp != fi.ModTime().UnixNano() {
				t.Fatalf("reasonixSidecar(%q) = (%d, %d), want (%d, %d)", transcript, size, stamp, fi.Size(), fi.ModTime().UnixNano())
			}

			meta := transcript + ".meta"
			if err := os.WriteFile(meta, []byte(`{"name":"extra"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			fiMeta, err := os.Lstat(meta)
			if err != nil {
				t.Fatal(err)
			}
			sizeBoth, stampBoth := reasonixSidecar(transcript)
			wantSize := fi.Size() + fiMeta.Size()
			wantStamp := fi.ModTime().UnixNano() + fiMeta.ModTime().UnixNano()
			if sizeBoth != wantSize || stampBoth != wantStamp {
				t.Fatalf("reasonixSidecar(%q) with both sidecars = (%d, %d), want (%d, %d)", transcript, sizeBoth, stampBoth, wantSize, wantStamp)
			}
		})
	}
}
