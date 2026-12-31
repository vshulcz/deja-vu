package index

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSplitAppendableIsolatesUnrelatedStoreDBFromGrownTranscript(t *testing.T) {
	tmp := t.TempDir()
	isolateStores(t, tmp)

	opencodeDB := filepath.Join(tmp, "opencode", "opencode.db")
	zcodeDB := filepath.Join(tmp, "zcode", "db.sqlite")
	agyRoot := filepath.Join(tmp, "antigravity")
	zcodeRoot := filepath.Join(tmp, "zcode-root")
	t.Setenv("DEJA_OPENCODE_DB", opencodeDB)
	t.Setenv("DEJA_ZCODE_DB", zcodeDB)
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", agyRoot)
	t.Setenv("DEJA_ZCODE_ROOT", zcodeRoot)

	for _, p := range []string{opencodeDB, zcodeDB} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("sqlite"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	agyPath := filepath.Join(agyRoot, "brain", "conv-split", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	agyBase := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"check split"}` + "\n"
	if err := os.WriteFile(agyPath, []byte(agyBase), 0o644); err != nil {
		t.Fatal(err)
	}
	agyOldSize := int64(len(agyBase))
	agySample := filePrefixSample(agyPath, agyOldSize)
	agyTail := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"ok"}` + "\n"
	if err := os.WriteFile(agyPath, []byte(agyBase+agyTail), 0o644); err != nil {
		t.Fatal(err)
	}

	zcodePath := filepath.Join(zcodeRoot, "-Users-alex-repo", "zc-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(zcodePath), 0o755); err != nil {
		t.Fatal(err)
	}
	zcodeBase := `{"role":"user","sessionId":"zc-1","timestamp":"2026-10-01T10:00:00Z","content":"hello"}` + "\n"
	if err := os.WriteFile(zcodePath, []byte(zcodeBase), 0o644); err != nil {
		t.Fatal(err)
	}
	zcodeOldSize := int64(len(zcodeBase))
	zcodeSample := filePrefixSample(zcodePath, zcodeOldSize)
	zcodeTail := `{"role":"assistant","sessionId":"zc-1","timestamp":"2026-10-01T10:00:01Z","content":"hi"}` + "\n"
	if err := os.WriteFile(zcodePath, []byte(zcodeBase+zcodeTail), 0o644); err != nil {
		t.Fatal(err)
	}

	old := map[string]FileState{
		agyPath: {
			Path:         agyPath,
			Size:         agyOldSize,
			SafeSize:     agyOldSize,
			PrefixSample: agySample,
		},
		zcodePath: {
			Path:         zcodePath,
			Size:         zcodeOldSize,
			SafeSize:     zcodeOldSize,
			PrefixSample: zcodeSample,
		},
	}

	// Case 1: unrelated opencode DB + grown antigravity JSONL split cleanly.
	changed1 := map[string]FileState{
		opencodeDB: {Path: opencodeDB, Size: 6},
		agyPath:    {Path: agyPath, Size: int64(len(agyBase + agyTail)), SafeSize: int64(len(agyBase + agyTail))},
	}
	wholeStoresThisPass(changed1, old)
	t.Cleanup(func() { wholeStoresThisPass(nil, nil) })
	appendable, rest := splitAppendable(changed1, old, nil)
	if _, ok := appendable[agyPath]; !ok {
		t.Fatalf("expected antigravity log in appendable, got appendable=%v rest=%v", appendable, rest)
	}
	if _, ok := rest[opencodeDB]; !ok {
		t.Fatalf("expected opencode DB in rest, got appendable=%v rest=%v", appendable, rest)
	}

	// Case 2: zcode DB keeps grown zcode JSONL in rest while unrelated antigravity stays appendable.
	changed2 := map[string]FileState{
		zcodeDB:   {Path: zcodeDB, Size: 6},
		zcodePath: {Path: zcodePath, Size: int64(len(zcodeBase + zcodeTail)), SafeSize: int64(len(zcodeBase + zcodeTail))},
		agyPath:   {Path: agyPath, Size: int64(len(agyBase + agyTail)), SafeSize: int64(len(agyBase + agyTail))},
	}
	wholeStoresThisPass(changed2, old)
	appendable, rest = splitAppendable(changed2, old, nil)
	if _, ok := appendable[agyPath]; !ok {
		t.Fatalf("expected antigravity log in appendable with zcode DB, got appendable=%v rest=%v", appendable, rest)
	}
	if _, ok := rest[zcodeDB]; !ok {
		t.Fatalf("expected zcode DB in rest, got appendable=%v rest=%v", appendable, rest)
	}
	if _, ok := rest[zcodePath]; !ok {
		t.Fatalf("expected same-harness zcode log in rest, got appendable=%v rest=%v", appendable, rest)
	}
}
