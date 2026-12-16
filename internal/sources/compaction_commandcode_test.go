package sources

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	commandCodeTestHeader = `{"type":"session","version":3,"id":"s1","timestamp":"2026-10-07T09:00:00.000Z","cwd":"/w/proj"}`
	commandCodeTestUser   = `{"type":"message","id":"m1","timestamp":"2026-10-07T09:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"fix the parser test"}]}}`
	commandCodeTestReply  = `{"type":"message","id":"m2","timestamp":"2026-10-07T09:00:02.000Z","message":{"role":"assistant","content":[{"type":"text","text":"running go test"}]}}`
	commandCodeTestFirst  = `{"type":"compaction","id":"k1","timestamp":"2026-10-07T09:00:03.000Z","summary":"first summary","firstKeptEntryId":"m2"}`
	commandCodeTestLater  = `{"type":"message","id":"m3","timestamp":"2026-10-07T09:00:04.000Z","message":{"role":"user","content":[{"type":"text","text":"now the lexer"}]}}`
	commandCodeTestSecond = `{"type":"compaction","id":"k2","timestamp":"2026-10-07T09:00:05.000Z","summary":"second summary","firstKeptEntryId":"m3"}`
)

func writeCommandCodeCompaction(t *testing.T, prefix string, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s1.jsonl")
	if err := os.WriteFile(p, []byte(prefix+strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// commandCodeTestOffset is where line starts in the file at path.
func commandCodeTestOffset(t *testing.T, path, line string) int64 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := strings.LastIndex(string(data), line)
	if i < 0 {
		t.Fatalf("%s does not hold %s", path, line)
	}
	return int64(i)
}

// A transcript saved with a UTF-8 BOM is still the session's, and the
// compaction's offset, fingerprint and source size are the file's own bytes.
func TestCommandCodeCompactionReadsABOMTranscript(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	lines := []string{commandCodeTestHeader, commandCodeTestUser, commandCodeTestReply, commandCodeTestFirst}
	plainPath := writeCommandCodeCompaction(t, "", lines...)
	plain, ok, err := ReadCommandCodeCompactionIfNew(plainPath, "s1", nil)
	if err != nil || !ok {
		t.Fatalf("plain: ok=%v err=%v", ok, err)
	}
	for name, prefix := range map[string]string{"plain": "", "bom": "\xef\xbb\xbf"} {
		path := writeCommandCodeCompaction(t, prefix, lines...)
		tr, ok, err := ReadCommandCodeCompactionIfNew(path, "s1", nil)
		if err != nil || !ok {
			t.Fatalf("%s: ok=%v err=%v", name, ok, err)
		}
		off := commandCodeTestOffset(t, path, commandCodeTestFirst)
		if tr.SourceSize != off {
			t.Errorf("%s: SourceSize = %d, want %d", name, tr.SourceSize, off)
		}
		wantFP := hashCompactionBytes(append(fmt.Appendf(nil, "%d\x00", off), commandCodeTestFirst...))
		if tr.Fingerprint != wantFP {
			t.Errorf("%s: Fingerprint = %s, want %s", name, tr.Fingerprint, wantFP)
		}
		// The header is the same record with or without the BOM.
		if tr.HeaderFingerprint != plain.HeaderFingerprint || tr.HeaderFingerprint != hashCompactionBytes([]byte(commandCodeTestHeader)) {
			t.Errorf("%s: HeaderFingerprint = %s, want %s", name, tr.HeaderFingerprint, plain.HeaderFingerprint)
		}
		if tr.Session.ID != "s1" || tr.NativeSessionID != "s1" || tr.Harness != "commandcode" || tr.Path != path {
			t.Errorf("%s: session %q native %q harness %q path %q", name, tr.Session.ID, tr.NativeSessionID, tr.Harness, tr.Path)
		}
		if text := storeSessionText(tr); !strings.Contains(text, "fix the parser test") || !strings.Contains(text, "running go test") {
			t.Errorf("%s: the turns before the compaction are missing:\n%s", name, text)
		}

		// A compaction already seen is skipped without error.
		var asked string
		_, ok, err = ReadCommandCodeCompactionIfNew(path, "s1", func(fp string) bool { asked = fp; return fp == tr.Fingerprint })
		if err != nil || ok {
			t.Errorf("%s: seen compaction: ok=%v err=%v", name, ok, err)
		}
		if asked != tr.Fingerprint {
			t.Errorf("%s: seen asked about %s, want %s", name, asked, tr.Fingerprint)
		}
	}
}

// A session id that arrives padded is the trimmed one everywhere.
func TestCommandCodeCompactionTrimsTheSessionID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	path := writeCommandCodeCompaction(t, "", commandCodeTestHeader, commandCodeTestUser, commandCodeTestFirst)
	for _, id := range []string{"s1", " s1", "s1 ", "\t s1\n"} {
		tr, ok, err := ReadCommandCodeCompactionIfNew(path, id, nil)
		if err != nil || !ok {
			t.Fatalf("%q: ok=%v err=%v", id, ok, err)
		}
		if tr.NativeSessionID != "s1" || tr.Session.ID != "s1" {
			t.Errorf("%q: native %q session %q, want s1", id, tr.NativeSessionID, tr.Session.ID)
		}
	}
}

// Of several compactions the newest is the cut: the session holds the turns
// and summary before it and nothing after.
func TestCommandCodeCompactionTakesTheNewestCut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	path := writeCommandCodeCompaction(t, "\xef\xbb\xbf",
		commandCodeTestHeader, commandCodeTestUser, commandCodeTestFirst, commandCodeTestLater, commandCodeTestSecond, commandCodeTestReply)
	tr, ok, err := ReadCommandCodeCompactionIfNew(path, "s1", nil)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if want := commandCodeTestOffset(t, path, commandCodeTestSecond); tr.SourceSize != want {
		t.Errorf("SourceSize = %d, want the newest compaction at %d", tr.SourceSize, want)
	}
	text := storeSessionText(tr)
	for _, want := range []string{"fix the parser test", "first summary", "now the lexer"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q before the cut:\n%s", want, text)
		}
	}
	for _, not := range []string{"second summary", "running go test"} {
		if strings.Contains(text, not) {
			t.Errorf("%q from the cut or after it was captured:\n%s", not, text)
		}
	}
}

// Another session's file, a blank id, or a header that is not a session is
// not this session's transcript.
func TestCommandCodeCompactionRejectsAnotherSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	path := writeCommandCodeCompaction(t, "\xef\xbb\xbf", commandCodeTestHeader, commandCodeTestUser, commandCodeTestFirst)
	for _, id := range []string{"s2", " s2 ", "", "  \t"} {
		if _, ok, err := ReadCommandCodeCompactionIfNew(path, id, nil); ok || !errors.Is(err, ErrTranscriptIdentity) {
			t.Errorf("%q: ok=%v err=%v, want ErrTranscriptIdentity", id, ok, err)
		}
	}
	noHeader := writeCommandCodeCompaction(t, "", commandCodeTestUser, commandCodeTestFirst)
	if _, ok, err := ReadCommandCodeCompactionIfNew(noHeader, "s1", nil); ok || !errors.Is(err, ErrTranscriptIdentity) {
		t.Errorf("no header: ok=%v err=%v, want ErrTranscriptIdentity", ok, err)
	}
}

// A transcript that never compacted, or a file that is not there, captures
// nothing.
func TestCommandCodeCompactionWithoutACompaction(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	path := writeCommandCodeCompaction(t, "\xef\xbb\xbf", commandCodeTestHeader, commandCodeTestUser, commandCodeTestReply)
	if _, ok, err := ReadCommandCodeCompactionIfNew(path, "s1", nil); ok || err != nil {
		t.Errorf("no compaction: ok=%v err=%v", ok, err)
	}
	// "compaction" named only in text is not a compaction record.
	mention := `{"type":"message","id":"m4","message":{"role":"user","content":[{"type":"text","text":"\"compaction\""}]}}`
	path = writeCommandCodeCompaction(t, "", commandCodeTestHeader, mention)
	if _, ok, err := ReadCommandCodeCompactionIfNew(path, "s1", nil); ok || err != nil {
		t.Errorf("mention only: ok=%v err=%v", ok, err)
	}
	if _, ok, err := ReadCommandCodeCompactionIfNew(filepath.Join(t.TempDir(), "missing.jsonl"), "s1", nil); ok || err == nil {
		t.Errorf("missing file: ok=%v err=%v", ok, err)
	}
}
