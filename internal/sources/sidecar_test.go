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
			if err = os.WriteFile(meta, []byte(`{"name":"extra"}`), 0o644); err != nil {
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

func TestClineVSCodeSidecarTaskIsolation(t *testing.T) {
	root := t.TempDir()
	taskA := filepath.Join(root, "tasks", "task-a", "api_conversation_history.json")
	taskB := filepath.Join(root, "tasks", "task-b", "api_conversation_history.json")
	taskUnknown := filepath.Join(root, "tasks", "task-unknown", "api_conversation_history.json")
	history := filepath.Join(root, "state", "taskHistory.json")
	if err := os.MkdirAll(filepath.Dir(history), 0o755); err != nil {
		t.Fatal(err)
	}

	at := time.Now().Add(-time.Hour)
	writeHistory := func(body string) {
		t.Helper()
		at = at.Add(time.Second)
		if err := os.WriteFile(history, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(history, at, at); err != nil {
			t.Fatal(err)
		}
	}

	writeHistory(`[
		{"id":"task-a","ts":1767300000001,"task":"fix retry loop","cwdOnTaskInitialization":"/tmp/a"},
		{"id":"task-b","ts":1767300000002,"task":"initial task b","cwdOnTaskInitialization":"/tmp/b"}
	]`)
	sizeA1, stampA1 := clineVSCodeSidecar(taskA)
	sizeB1, stampB1 := clineVSCodeSidecar(taskB)
	if sizeA1 != 1 || stampA1 == 0 || sizeB1 != 1 || stampB1 == 0 {
		t.Fatalf("initial fingerprints = A(%d,%d) B(%d,%d), want (1, non-zero)", sizeA1, stampA1, sizeB1, stampB1)
	}

	writeHistory(`[
		{"id":"task-a","ts":1767300000001,"task":"fix retry loop","cwdOnTaskInitialization":"/tmp/a"},
		{"id":"task-b","ts":1767300000002,"task":"updated task b","cwdOnTaskInitialization":"/tmp/b"}
	]`)
	sizeA2, stampA2 := clineVSCodeSidecar(taskA)
	sizeB2, stampB2 := clineVSCodeSidecar(taskB)
	if sizeA2 != sizeA1 || stampA2 != stampA1 {
		t.Errorf("unrelated task-a fingerprint changed: got (%d, %d), want (%d, %d)", sizeA2, stampA2, sizeA1, stampA1)
	}
	if sizeB2 != 1 || stampB2 == stampB1 {
		t.Errorf("updated task-b fingerprint did not change: got (%d, %d), prev (%d, %d)", sizeB2, stampB2, sizeB1, stampB1)
	}
	if sizeU, stampU := clineVSCodeSidecar(taskUnknown); sizeU != 0 || stampU != 0 {
		t.Errorf("unknown task fingerprint = (%d, %d), want (0, 0)", sizeU, stampU)
	}
}

func TestSidecarUncleanedTranscriptPaths(t *testing.T) {
	sep := string(filepath.Separator)

	t.Run("besideSidecar", func(t *testing.T) {
		dir := t.TempDir()
		meta := filepath.Join(dir, "session.meta.json")
		if err := os.WriteFile(meta, []byte(`{"ok":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Lstat(meta)
		if err != nil {
			t.Fatal(err)
		}
		fn := besideSidecar("session.meta.json")
		for _, p := range []string{
			filepath.Join(dir, "transcript.jsonl") + sep,
			filepath.Join(dir, ".", "sub", "..", "transcript.jsonl") + sep,
		} {
			size, stamp := fn(p)
			if size != fi.Size() || stamp != fi.ModTime().UnixNano() {
				t.Errorf("besideSidecar(%q) = (%d, %d), want (%d, %d)", p, size, stamp, fi.Size(), fi.ModTime().UnixNano())
			}
		}
	})

	t.Run("clineSDKSidecar", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "session-42")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := filepath.Join(dir, "session-42.json")
		compaction := filepath.Join(dir, "session-42.compaction.json")
		if err := os.WriteFile(manifest, []byte(`{"id":"session-42"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(compaction, []byte(`{"summary":"done"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		wantSize, wantStamp := sidecarStat(manifest, compaction)
		for _, p := range []string{
			filepath.Join(dir, "transcript.jsonl") + sep,
			filepath.Join(dir, ".", "nested", "..", "transcript.jsonl") + sep,
		} {
			size, stamp := clineSDKSidecar(p)
			if size != wantSize || stamp != wantStamp {
				t.Errorf("clineSDKSidecar(%q) = (%d, %d), want (%d, %d)", p, size, stamp, wantSize, wantStamp)
			}
		}
	})

	t.Run("kimiSidecar", func(t *testing.T) {
		root := t.TempDir()
		state := filepath.Join(root, "state.json")
		if err := os.WriteFile(state, []byte(`{"status":"ok"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Lstat(state)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{
			filepath.Join(root, "a", "b", "transcript.jsonl") + sep,
			filepath.Join(root, "a", ".", "x", "..", "b", "transcript.jsonl") + sep,
		} {
			size, stamp := kimiSidecar(p)
			if size != fi.Size() || stamp != fi.ModTime().UnixNano() {
				t.Errorf("kimiSidecar(%q) = (%d, %d), want (%d, %d)", p, size, stamp, fi.Size(), fi.ModTime().UnixNano())
			}
		}
	})
}

func TestSidecarStatExactRegularFileSizeSums(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "one.json")
	f2 := filepath.Join(dir, "two.json")
	subDir := filepath.Join(dir, "nested")
	missing := filepath.Join(dir, "missing.json")

	if err := os.WriteFile(f1, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("world-12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fi1, err := os.Lstat(f1)
	if err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Lstat(f2)
	if err != nil {
		t.Fatal(err)
	}

	wantSize := fi1.Size() + fi2.Size()
	wantStamp := fi1.ModTime().UnixNano() + fi2.ModTime().UnixNano()
	gotSize, gotStamp := sidecarStat(f1, f2, subDir, missing)
	if gotSize != wantSize || gotStamp != wantStamp {
		t.Fatalf("sidecarStat(f1, f2, subDir, missing) = (%d, %d), want (%d, %d)", gotSize, gotStamp, wantSize, wantStamp)
	}
}
