package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestIndexJSONLExtensionCase(t *testing.T) {
	for _, ext := range []string{".jsonl", ".JSONL", ".JsonL"} {
		t.Run(ext, func(t *testing.T) {
			_, _, cliRoot := isolateCursorDualStoreEnv(t)
			dir := filepath.Join(cliRoot, "projects", "app", "agent-transcripts")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "casechat"+ext)
			line := func(role, text string) string {
				return strings.NewReplacer("ROLE", role, "TEXT", text).Replace(`{"role":"ROLE","message":{"content":"TEXT"}}`) + "\n"
			}
			first := line("user", "first message")
			full := first + line("user", "second message")
			partial := full[:len(full)-8]
			later := line("user", "later message")
			rewritten := line("user", "rewritten")
			base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
			write := func(content string, step int) error {
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					return err
				}
				at := base.Add(time.Duration(step) * time.Minute)
				return os.Chtimes(p, at, at)
			}
			mustWrite := func(content string, step int) {
				t.Helper()
				if err := write(content, step); err != nil {
					t.Fatal(err)
				}
			}
			state := func() FileState {
				t.Helper()
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				return walkFileState(p, fi)
			}
			texts := func(ss []model.Session) string {
				var out []string
				for _, s := range ss {
					for _, m := range s.Messages {
						out = append(out, m.Text)
					}
				}
				return strings.Join(out, "|")
			}

			mustWrite(partial, 0)
			if walked := state(); walked.SafeSize != int64(len(first)) {
				t.Fatalf("SafeSize = %d, want %d (end of the last complete line)", walked.SafeSize, len(first))
			}

			mustWrite(full, 1)
			complete := state()
			mustWrite(full+later, 2)
			if !readAsWalked(p, complete) {
				t.Fatal("append after the walk should not invalidate the recorded state")
			}
			release := readTo(map[string]FileState{p: complete})
			ss, err := sources.ParseCursorTranscript(p)
			release()
			if err != nil {
				t.Fatal(err)
			}
			if got := texts(ss); got != "first message|second message" {
				t.Fatalf("bounded read = %q, want only the messages present at the walk", got)
			}

			mustWrite(rewritten, 3)
			calls := 0
			var retried []model.Session
			_, settled, again, err := readSettled(p, complete, func() ([]model.Session, error) {
				calls++
				if calls == 2 {
					if err := write(rewritten+later, 4); err != nil {
						return nil, err
					}
				}
				var err error
				retried, err = sources.ParseCursorTranscript(p)
				return retried, err
			})
			if err != nil {
				t.Fatalf("settled read: %v", err)
			}
			if !again || calls != 2 {
				t.Fatalf("settled read: calls=%d again=%v, want 2 reads", calls, again)
			}
			if settled.Size != int64(len(rewritten)) {
				t.Fatalf("settled size = %d, want %d", settled.Size, len(rewritten))
			}
			if got := texts(retried); got != "rewritten" {
				t.Fatalf("retried read = %q, want only the rewritten message", got)
			}

			if !appendableForRename("", p) {
				t.Fatal("renamed transcript should be treated as appendable")
			}
		})
	}

	if isJSONLPath("notes.json") || isJSONLPath("chat.jsonl.zst") || appendableForRename("", "notes.txt") {
		t.Fatal("non-JSONL path treated as a JSONL transcript")
	}
}
