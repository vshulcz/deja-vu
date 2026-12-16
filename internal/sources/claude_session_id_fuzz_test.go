package sources

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	claudeBOMKey = "\ufeff" + `{"type":"user","sessionId":"s-a"}`
	claudeKeyA   = `{"type":"user","sessionId":"s-a"}`
	claudeKeyB   = `{"type":"assistant","sessionId":"s-b"}`
	claudeKeyNo  = `{"type":"user","message":{"role":"user","content":"no id"}}`
	claudeKeySum = `{"type":"summary","summary":"x","leafUuid":"u"}`
)

// claudeSessionKey reads a BOM-prefixed opening record: editors on Windows
// write the mark, and the record still names the session (#6696).
func TestClaudeSessionKeyStripsBOM(t *testing.T) {
	cases := map[string]string{
		"plain":         claudeKeyA,
		"bom":           claudeBOMKey,
		"bom then tab":  "\ufeff\t" + claudeKeyA,
		"crlf":          "\ufeff" + claudeKeyA + "\r",
		"a second mark": "\ufeff\ufeff" + claudeKeyA,
	}
	for name, line := range cases {
		key, ok := claudeSessionKey(trimJSONSpace([]byte(line)))
		if name == "a second mark" {
			// One mark is what an editor writes; a second makes the JSON invalid.
			if ok {
				t.Errorf("%s: ok %v, want the line taken as unreadable", name, ok)
			}
			continue
		}
		if key != "s-a" || !ok {
			t.Errorf("%s: key %q ok %v, want s-a true", name, key, ok)
		}
	}
}

// forwardClaudeKey is the identity the bytes before end leave the file with,
// read from its first byte: the last record naming the session wins.
func forwardClaudeKey(body []byte, end int64) (key string, found bool) {
	for line := range bytes.SplitSeq(body[:end], []byte("\n")) {
		if k, ok := claudeSessionKey(trimJSONSpace(line)); ok {
			found = true
			if k != "" {
				key = k
			}
		}
	}
	return key, found
}

// forwardClaudeSameSession is claudeSameSession read forwards, over the bytes
// rather than through the chunked backward scan. stem is the file's name
// without .jsonl, as claudeSameSession takes it: a hardcoded stem here made the
// oracle disagree with the real path for any file not named that.
func forwardClaudeSameSession(body []byte, stem string, offset int64) bool {
	if offset <= 0 {
		return true
	}
	tail, seen := "", false
	for line := range bytes.SplitSeq(body[offset:], []byte("\n")) {
		if k, ok := claudeSessionKey(trimJSONSpace(line)); ok {
			seen = true
			if k != "" {
				tail = k
			}
		}
	}
	if !seen {
		return true
	}
	head, found := forwardClaudeKey(body, offset)
	if !found {
		return true
	}
	if head == "" {
		head = stem
	}
	if tail == "" {
		tail = stem
	}
	return head == tail
}

// claudeEnds are the offsets worth reading back from: every line boundary, and
// either side of each backward chunk boundary, where a scan cuts a line.
func claudeEnds(body []byte) []int64 {
	ends := map[int64]bool{0: true, int64(len(body)): true}
	for i, c := range body {
		if c == '\n' {
			ends[int64(i)] = true
			ends[int64(i)+1] = true
		}
	}
	for pos := int64(64 << 10); pos < int64(len(body)); pos += 64 << 10 {
		for _, d := range []int64{-1, 0, 1} {
			if pos+d >= 0 && pos+d <= int64(len(body)) {
				ends[pos+d] = true
			}
		}
	}
	out := make([]int64, 0, len(ends))
	for end := range ends {
		out = append(out, end)
	}
	return out
}

// checkClaudeBackward compares the backward scan with a forward one at every
// boundary the file offers.
func checkClaudeBackward(t *testing.T, name string, body []byte) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.jsonl")
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, end := range claudeEnds(body) {
		wantKey, wantFound := forwardClaudeKey(body, end)
		if key, found := lastClaudeKeyBefore(p, end); key != wantKey || found != wantFound {
			t.Fatalf("%s at %d: lastClaudeKeyBefore = %q %v, want %q %v", name, end, key, found, wantKey, wantFound)
		}
		if got, want := claudeSameSession(p, end), forwardClaudeSameSession(body, strings.TrimSuffix(filepath.Base(p), ".jsonl"), end); got != want {
			t.Fatalf("%s at %d: claudeSameSession = %v, want %v", name, end, got, want)
		}
	}
}

// The backward scan reads back what a forward scan reads: across a BOM, a
// sidechain, a record naming nothing, a chunk that starts on a newline, and a
// line longer than the carry is allowed to hold (#6696).
func TestLastClaudeKeyBeforeMatchesForwardScan(t *testing.T) {
	long := strings.Repeat("z", jsonlBuffer+70<<10)
	cases := map[string]string{
		"empty":           "",
		"one record":      claudeKeyA,
		"one record, BOM": claudeBOMKey,
		"newline":         "\n",
		"blank lines":     "\n\n" + claudeKeyA + "\n\n" + claudeKeyB + "\n\n",
		"two ids":         claudeKeyA + "\n" + claudeKeyB + "\n",
		"id then nothing": claudeKeyA + "\n" + claudeKeyNo + "\n" + claudeKeySum + "\n",
		// A line is trimmed once, as the parser trims it: a second mark, or a
		// mark behind a space, is not a record either way (#6696).
		"two marks in the tail": claudeKeyA + "\n" + "\ufeff\ufeff" + claudeKeyB + "\n",
		"space then mark":       claudeKeyA + "\n" + " \ufeff" + claudeKeyB + "\n",
		"two marks, then an id": claudeKeyA + "\n" + "\ufeff\ufeff" + claudeKeyB + "\n" + claudeKeyA + "\n",
		"bom then new id":       claudeBOMKey + "\n" + claudeKeyB + "\n",
		"bom then no id":        claudeBOMKey + "\n" + claudeKeyNo + "\n",
		"crlf lines":            strings.ReplaceAll(claudeKeyA+"\n"+claudeKeyB+"\n", "\n", "\r\n"),
		"long line":             claudeKeyA + "\n" + `{"type":"user","sessionId":"s-c","message":{"role":"user","content":"` + long + `"}}` + "\n" + claudeKeyB + "\n",
		"newline on a chunk":    claudeKeyA + "\n" + strings.Repeat(strings.Repeat("q", 63<<10)+"\n", 3),
		"unreadable tail":       claudeKeyA + "\n" + `{"type":"user","sessionId":"s-b","message":"str"}`,
		"sidechain after key":   claudeKeyA + "\n" + `{"type":"assistant","isSidechain":true,"agentId":"ag1","sessionId":"s-a"}` + "\n",
	}
	for name, body := range cases {
		checkClaudeBackward(t, name, []byte(body))
	}
}

func FuzzLastClaudeKeyBefore(f *testing.F) {
	f.Add(claudeKeyA, true)
	f.Add(claudeKeyA+"\n"+claudeKeyB, false)
	f.Add("\n"+claudeKeyNo+"\n"+claudeKeySum, true)
	f.Add(claudeKeyB+"\n"+claudeKeyA+"\n"+claudeKeyNo, true)
	// A tail line the parser skips and one it reads as a new session.
	f.Add(claudeKeyA+"\n"+"\ufeff\ufeff"+claudeKeyB, true)
	// A prefix naming the stem's own id, then a record that names nothing.
	f.Add(`{"type":"user","sessionId":"f"}`+"\n"+claudeKeyNo, false)
	f.Fuzz(func(t *testing.T, lines string, bom bool) {
		split := strings.Split(lines, "\n")
		if len(split) > 8 {
			split = split[:8]
		}
		var b strings.Builder
		for i, line := range split {
			if bom && i == 0 {
				b.WriteString("\ufeff")
			}
			if len(line) > 70<<10 {
				line = line[:70<<10]
			}
			b.WriteString(line)
			b.WriteString("\n")
		}
		body := []byte(b.String())
		p := filepath.Join(t.TempDir(), "f.jsonl")
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
		// Every line boundary, so a tail that starts on a record the read-back
		// skips is compared too, plus the ends either side of the file.
		ends := []int64{0, 1, int64(len(body)) - 1, int64(len(body))}
		for i, c := range body {
			if c == '\n' {
				ends = append(ends, int64(i), int64(i)+1)
			}
		}
		for _, end := range ends {
			if end < 0 || end > int64(len(body)) {
				continue
			}
			wantKey, wantFound := forwardClaudeKey(body, end)
			if key, found := lastClaudeKeyBefore(p, end); key != wantKey || found != wantFound {
				t.Fatalf("end %d: lastClaudeKeyBefore = %q %v, want %q %v", end, key, found, wantKey, wantFound)
			}
			if got, want := claudeSameSession(p, end), forwardClaudeSameSession(body, strings.TrimSuffix(filepath.Base(p), ".jsonl"), end); got != want {
				t.Fatalf("end %d: claudeSameSession = %v, want %v", end, got, want)
			}
		}
	})
}

// A tail line that starts with a second BOM is unreadable to the parser, and
// must stay unreadable here: scanJSONLBytes already trimmed it once, so
// trimming again read it as a different session and claudeSameSession said
// false where every other path skips the record.
func TestClaudeSameSessionTrimsTheTailLineOnce(t *testing.T) {
	head := claudeKeyA + "\n"
	body := []byte(head + "\ufeff\ufeff" + claudeKeyB + "\n")
	p := filepath.Join(t.TempDir(), "f.jsonl")
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	offset := int64(len(head))
	if got := claudeSameSession(p, offset); !got {
		t.Errorf("claudeSameSession = false, want true: the double-BOM line is unreadable, not a session change")
	}
	if got, want := claudeSameSession(p, offset), forwardClaudeSameSession(body, "f", offset); got != want {
		t.Errorf("claudeSameSession = %v, forward scan = %v", got, want)
	}
}

// A tail record that carries no id falls back to the file's own stem on both
// paths. The oracle used to hardcode "c.jsonl", so a file named anything else
// reported a session change the real path does not see.
func TestClaudeSameSessionStemMatchesForwardScan(t *testing.T) {
	head := `{"type":"user","sessionId":"f"}` + "\n"
	body := []byte(head + claudeKeyNo + "\n")
	p := filepath.Join(t.TempDir(), "f.jsonl")
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	offset := int64(len(head))
	if got := claudeSameSession(p, offset); !got {
		t.Errorf("claudeSameSession = false, want true: the tail names no id, so both sides use the stem")
	}
	if got, want := claudeSameSession(p, offset), forwardClaudeSameSession(body, "f", offset); got != want {
		t.Errorf("claudeSameSession = %v, forward scan = %v", got, want)
	}
}
