package sources

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestPersonalNotesEncryptTransparentlyWithVault(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "sources-vault-pass")
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	t.Setenv("DEJA_REPO_DIR", filepath.Join(tmp, "no-repo"))
	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = oldIter })

	idxDir := filepath.Join(tmp, "index.db")
	if _, err := vault.Init(idxDir, "sources-vault-pass", 0); err != nil {
		t.Fatalf("vault.Init: %v", err)
	}

	now := time.Now().UTC()
	if err := AppendNoteTagged("alpha", "canary personal secret note", []string{"sec"}, now); err != nil {
		t.Fatalf("AppendNoteTagged: %v", err)
	}
	if err := AppendNoteTagged("alpha", "canary personal secret note", []string{"sec"}, now); !errors.Is(err, ErrNoteExists) {
		t.Fatalf("duplicate AppendNoteTagged = %v, want ErrNoteExists", err)
	}

	raw, readErr := os.ReadFile(NotesFile())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(raw), "canary") || strings.Contains(string(raw), "alpha") {
		t.Fatalf("plaintext canary leaked in encrypted notes.jsonl: %s", raw)
	}

	// Inject a corrupt encrypted line alongside valid sealed lines; ParseNotesFile must still recover valid notes.
	if writeErr := os.WriteFile(NotesFile(), append(raw, []byte(vault.NoteLinePrefix+"!badb64!\n")...), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	DiagBeginPass()
	ss, parseErr := ParseNotesFile(NotesFile())
	if parseErr != nil {
		t.Fatalf("ParseNotesFile: %v", parseErr)
	}
	if len(ss) != 1 {
		t.Fatalf("parsed %d sessions, want 1: %+v", len(ss), ss)
	}
	if got := DiagMalformedCounts()[NotesFile()]; got != 1 {
		t.Fatalf("DiagMalformedCounts()[NotesFile()] = %d, want 1 for corrupt sealed line with unlocked vault", got)
	}
	if got := LoadNotes(); len(got) != 1 {
		t.Fatalf("LoadNotes = %d sessions, want 1", len(got))
	}

	// A UTF-8 BOM before a sealed first line must still decrypt without dropping the note.
	bomRaw := append([]byte{0xEF, 0xBB, 0xBF}, raw...)
	if writeErr := os.WriteFile(NotesFile(), bomRaw, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	DiagBeginPass()
	bomSS, bomErr := ParseNotesFile(NotesFile())
	if bomErr != nil {
		t.Fatalf("ParseNotesFile with BOM: %v", bomErr)
	}
	if len(bomSS) != 1 || DiagMalformedCounts()[NotesFile()] != 0 {
		t.Fatalf("BOM ParseNotesFile = %d sessions, malformed=%d; want 1, 0", len(bomSS), DiagMalformedCounts()[NotesFile()])
	}

	// Lock vault: personal notes read/write must fail closed.
	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	if err := vault.Lock(idxDir, "sources-vault-pass"); err != nil {
		t.Fatalf("vault.Lock: %v", err)
	}
	if err := AppendNoteTagged("alpha", "blocked", nil, now); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("locked AppendNoteTagged = %v, want ErrLocked", err)
	}
	if _, err := ParseNotesFile(NotesFile()); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("locked ParseNotesFile = %v, want ErrLocked", err)
	}
}

func TestPersonalNotesSkipsSealedLinesWithoutMalformedDiagWhenVaultDisabled(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	t.Setenv("DEJA_REPO_DIR", filepath.Join(tmp, "no-repo"))

	if err := AppendNoteTagged("alpha", "plain visible note", nil, time.Now().UTC()); err != nil {
		t.Fatalf("AppendNoteTagged: %v", err)
	}
	plainRaw, err := os.ReadFile(NotesFile())
	if err != nil {
		t.Fatal(err)
	}
	withSealed := vault.NoteLinePrefix + "dGVzdA==\n" + "  " + vault.NoteLinePrefix + "dGVzdDI=\n" + string(plainRaw)
	if writeErr := os.WriteFile(NotesFile(), []byte(withSealed), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}

	DiagBeginPass()
	ss, parseErr := ParseNotesFile(NotesFile())
	if parseErr != nil {
		t.Fatalf("ParseNotesFile: %v", parseErr)
	}
	if len(ss) != 1 {
		t.Fatalf("parsed %d sessions, want 1: %+v", len(ss), ss)
	}
	if got := DiagMalformedCounts()[NotesFile()]; got != 0 {
		t.Fatalf("DiagMalformedCounts()[NotesFile()] = %d, want 0 when vault disabled", got)
	}

	if writeErr := os.WriteFile(NotesFile(), []byte(withSealed+"not-json\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	DiagBeginPass()
	if _, parseErr = ParseNotesFile(NotesFile()); parseErr != nil {
		t.Fatalf("ParseNotesFile with malformed plain line: %v", parseErr)
	}
	if got := DiagMalformedCounts()[NotesFile()]; got != 1 {
		t.Fatalf("DiagMalformedCounts()[NotesFile()] = %d, want 1 for genuine malformed line", got)
	}
}

func TestNotesLockSerializesConcurrentAppendAndEncrypt(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	t.Setenv("DEJA_REPO_DIR", filepath.Join(tmp, "no-repo"))

	notesPath := NotesFile()
	if err := AppendNoteTagged("proj", "seed note", nil, time.Now().UTC()); err != nil {
		t.Fatalf("seed AppendNoteTagged: %v", err)
	}

	const appenders = 12
	errCh := make(chan error, appenders+1)
	var wg sync.WaitGroup
	wg.Add(appenders + 1)
	for i := range appenders {
		go func(n int) {
			defer wg.Done()
			errCh <- AppendNoteTagged("proj", fmt.Sprintf("concurrent note %d", n), nil, time.Now().UTC())
		}(i)
	}
	go func() {
		defer wg.Done()
		unlock, lockErr := vault.LockNotesFile(notesPath)
		if lockErr != nil {
			errCh <- lockErr
			return
		}
		defer unlock()
		b, readErr := os.ReadFile(notesPath)
		if readErr != nil {
			errCh <- readErr
			return
		}
		time.Sleep(15 * time.Millisecond)
		errCh <- os.WriteFile(notesPath, b, 0o600)
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent notes operation failed: %v", err)
		}
	}

	DiagBeginPass()
	ss, parseErr := ParseNotesFile(notesPath)
	if parseErr != nil {
		t.Fatalf("ParseNotesFile: %v", parseErr)
	}
	if got := DiagMalformedCounts()[notesPath]; got != 0 {
		t.Fatalf("malformed count = %d, want 0", got)
	}
	gotMsgs := 0
	for _, s := range ss {
		gotMsgs += len(s.Messages)
	}
	if gotMsgs != appenders+1 {
		t.Fatalf("parsed %d notes, want %d", gotMsgs, appenders+1)
	}
}
