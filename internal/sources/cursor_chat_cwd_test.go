package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeCursorChatMeta seeds chats/<bucket>/<id>/meta.json under a fresh CLI
// root and points CursorChatCWD at it. Each case gets its own root so the
// package-level chat index never serves a previous case's scan.
func writeCursorChatMeta(t *testing.T, bucket, id string, meta []byte) string {
	t.Helper()
	cli := t.TempDir()
	t.Setenv("HOME", cli)
	t.Setenv("USERPROFILE", cli)
	t.Setenv("DEJA_CURSOR_CLI_ROOT", cli)
	dir := filepath.Join(cli, "chats", bucket, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	return cli
}

func TestCursorChatCWDVerifiedBucket(t *testing.T) {
	cwd := "/work/my project"
	writeCursorChatMeta(t, CursorChatBucket(cwd), "chat-1", []byte(`{"cwd":"/work/my project"}`))
	got, verified := CursorChatCWD(filepath.Join("transcripts", "chat-1.jsonl"))
	if got != cwd || !verified {
		t.Fatalf("CursorChatCWD = %q, %v; want %q, true", got, verified, cwd)
	}
}

func TestCursorChatCWDUnverifiedFallback(t *testing.T) {
	// A meta.json copied in from elsewhere: its cwd does not hash to the
	// bucket it sits in, so it is returned unverified, never trusted.
	writeCursorChatMeta(t, CursorChatBucket("/work/other"), "chat-2", []byte(`{"cwd":"/work/copied"}`))
	got, verified := CursorChatCWD(filepath.Join("transcripts", "chat-2.jsonl"))
	if got != "/work/copied" || verified {
		t.Fatalf("CursorChatCWD = %q, %v; want /work/copied, false", got, verified)
	}
}

func TestCursorChatCWDBOMMeta(t *testing.T) {
	cwd := "/work/bom"
	meta := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"cwd":"/work/bom"}`)...)
	writeCursorChatMeta(t, CursorChatBucket(cwd), "chat-3", meta)
	got, verified := CursorChatCWD(filepath.Join("transcripts", "chat-3.jsonl"))
	if got != cwd || !verified {
		t.Fatalf("CursorChatCWD with BOM meta = %q, %v; want %q, true", got, verified, cwd)
	}
}

func TestCursorChatCWDFileURI(t *testing.T) {
	cwd := "/work/my project"
	writeCursorChatMeta(t, CursorChatBucket(cwd), "chat-4", []byte(`{"cwd":"file:///work/my%20project"}`))
	got, verified := CursorChatCWD(filepath.Join("transcripts", "chat-4.jsonl"))
	if got != cwd || !verified {
		t.Fatalf("CursorChatCWD with file URI = %q, %v; want %q, true", got, verified, cwd)
	}
}

func TestCursorChatCWDUppercaseSuffix(t *testing.T) {
	cwd := "/work/upper"
	writeCursorChatMeta(t, CursorChatBucket(cwd), "chat-5", []byte(`{"cwd":"/work/upper"}`))
	got, verified := CursorChatCWD(filepath.Join("transcripts", "chat-5.JSONL"))
	if got != cwd || !verified {
		t.Fatalf("CursorChatCWD with .JSONL = %q, %v; want %q, true", got, verified, cwd)
	}
}

func TestCursorChatCWDRejectsTraversalIDs(t *testing.T) {
	cli := t.TempDir()
	t.Setenv("HOME", cli)
	t.Setenv("USERPROFILE", cli)
	t.Setenv("DEJA_CURSOR_CLI_ROOT", cli)
	for _, name := range []string{".jsonl", "..jsonl", "...jsonl"} {
		if got, verified := CursorChatCWD(filepath.Join("transcripts", name)); got != "" || verified {
			t.Fatalf("CursorChatCWD(%q) = %q, %v; want \"\", false", name, got, verified)
		}
	}
}

func TestCursorChatStaleMtimeInvalidation(t *testing.T) {
	cli := t.TempDir()
	chats := filepath.Join(cli, "chats")
	if err := os.MkdirAll(chats, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(chats, old, old); err != nil {
		t.Fatal(err)
	}
	cursorChatIndex.Lock()
	cursorChatIndex.root = chats
	cursorChatIndex.mtime = old
	cursorChatIndex.scanned = time.Now()
	cursorChatIndex.Unlock()
	if cursorChatStale(chats) {
		t.Fatal("index over an unchanged chats/ reported stale")
	}
	// A chat landing in a new bucket moves chats/ itself: stale at once,
	// without waiting for the freshness window to age out.
	if err := os.MkdirAll(filepath.Join(chats, "newbucket"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !cursorChatStale(chats) {
		t.Fatal("index over a changed chats/ reported fresh")
	}
}
