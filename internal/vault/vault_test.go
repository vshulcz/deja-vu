package vault

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

type memKeyring struct {
	name    string
	keys    map[string][]byte
	failSet bool
}

func (m *memKeyring) Name() string { return m.name }
func (m *memKeyring) Set(id string, dek []byte) error {
	if m.failSet {
		return errors.New("keyring unavailable")
	}
	m.keys[id] = append([]byte(nil), dek...)
	return nil
}
func (m *memKeyring) Get(id string) ([]byte, error) {
	v, ok := m.keys[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return append([]byte(nil), v...), nil
}
func (m *memKeyring) Delete(id string) error {
	delete(m.keys, id)
	return nil
}

func withTestVaultEnv(t *testing.T) (dir string, kr *memKeyring) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("AppData", filepath.Join(tmp, "appdata"))
	t.Setenv("DEJA_VAULT_BACKEND", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("DEJA_PROMPT_CACHE_FILE", "")
	t.Setenv(EnvVaultFile, filepath.Join(tmp, "config", "deja", "vault.json"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "data", "deja", "notes.jsonl"))
	t.Setenv(EnvVaultKey, "")
	t.Setenv(EnvVaultPassphrase, "")

	oldIter := KDFIterations
	KDFIterations = 1000
	t.Cleanup(func() { KDFIterations = oldIter })

	oldKR := activeKeyring
	kr = &memKeyring{name: "test-keyring", keys: map[string][]byte{}}
	activeKeyring = kr
	t.Cleanup(func() { activeKeyring = oldKR })

	return filepath.Join(tmp, "cache", "index.db"), kr
}

func TestVaultInitLockUnlockNoPlaintextOnDisk(t *testing.T) {
	indexDir, kr := withTestVaultEnv(t)
	if err := os.MkdirAll(filepath.Join(indexDir, "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	canary := "TOP_SECRET_CANARY_TOKEN_987654"
	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte("header "+canary), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexDir+".dejavu", []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(NotesPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	notesSeed := "\n" + `{"ts":"2026-11-17T00:00:00Z","project":"billing","text":"` + canary + `"}` + "\n" + NoteLinePrefix + "ZmFrZQ==\n"
	if err := os.WriteFile(NotesPath(), []byte(notesSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	snapsSeed := "\nnot-json\n" + `{"t":"2026-11-17T00:00:00Z","kind":"hook","bytes":10,"terms":["` + canary + `"],"digest":"` + canary + `"}` + "\n"
	if err := os.WriteFile(indexDir+".injections.jsonl", []byte(snapsSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(indexDir+".old.1", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir+".old.1", "stale.bin"), []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, initErr := Init(indexDir, "short", 0); initErr == nil {
		t.Fatal("Init accepted passphrase shorter than 8 chars")
	}
	backend, initErr := Init(indexDir, "correct-horse-passphrase", 0)
	if initErr != nil {
		t.Fatalf("Init: %v", initErr)
	}
	if backend != "test-keyring" {
		t.Fatalf("backend = %q, want test-keyring", backend)
	}
	if _, secondErr := Init(indexDir, "correct-horse-passphrase", 0); !errors.Is(secondErr, ErrAlreadyInitialized) {
		t.Fatalf("second Init = %v, want ErrAlreadyInitialized", secondErr)
	}

	// Notes and snapshots must already be sealed on disk right after Init.
	notesRaw, notesErr := os.ReadFile(NotesPath())
	if notesErr != nil || strings.Contains(string(notesRaw), canary) || !strings.HasPrefix(string(notesRaw), NoteLinePrefix) {
		t.Fatalf("notes not encrypted after Init: %q (%v)", notesRaw, notesErr)
	}
	snapsRaw, snapsErr := os.ReadFile(indexDir + ".injections.jsonl")
	if snapsErr != nil || strings.Contains(string(snapsRaw), canary) {
		t.Fatalf("snapshots leaked canary after Init: %q (%v)", snapsRaw, snapsErr)
	}

	dek, dekErr := CheckUnlocked(indexDir)
	if dekErr != nil || len(dek) != 32 {
		t.Fatalf("CheckUnlocked after Init = (%d, %v)", len(dek), dekErr)
	}
	firstNoteLine, _, _ := strings.Cut(string(notesRaw), "\n")
	plainNote, plainErr := OpenNoteLine(dek, firstNoteLine)
	if plainErr != nil || !strings.Contains(string(plainNote), canary) {
		t.Fatalf("OpenNoteLine failed: %q (%v)", plainNote, plainErr)
	}

	// Lock seals indexDir + sidecars into .vault, wipes plaintext files, evicts keyring.
	if lockErr := Lock(indexDir, ""); lockErr != nil {
		t.Fatalf("Lock: %v", lockErr)
	}
	if !IsLocked(indexDir) {
		t.Fatal("expected IsLocked true after Lock")
	}
	if _, chkErr := CheckUnlocked(indexDir); !errors.Is(chkErr, ErrLocked) {
		t.Fatalf("CheckUnlocked when locked = %v, want ErrLocked", chkErr)
	}
	if len(kr.keys) != 0 {
		t.Fatalf("keyring not evicted on Lock: %v", kr.keys)
	}
	if _, statErr := os.Stat(indexDir); !os.IsNotExist(statErr) {
		t.Fatalf("plaintext indexDir still exists after Lock")
	}
	if _, statErr := os.Stat(ArchivePath(indexDir)); statErr != nil {
		t.Fatalf("vault archive missing after Lock: %v", statErr)
	}
	walkBase := filepath.Dir(filepath.Dir(indexDir))
	walkRoot, openRootErr := os.OpenRoot(walkBase)
	if openRootErr != nil {
		t.Fatal(openRootErr)
	}
	rootWalkErr := filepath.WalkDir(walkBase, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		relPath, relErr := filepath.Rel(walkBase, path)
		if relErr != nil {
			return relErr
		}
		b, _ := walkRoot.ReadFile(relPath)
		if strings.Contains(string(b), canary) {
			t.Errorf("canary plaintext found on disk at %s while locked", path)
		}
		return nil
	})
	_ = walkRoot.Close()
	if rootWalkErr != nil {
		t.Fatal(rootWalkErr)
	}

	if wrongErr := Unlock(indexDir, "wrong-passphrase"); wrongErr == nil {
		t.Fatal("Unlock succeeded with wrong passphrase")
	}
	if unlockErr := Unlock(indexDir, "correct-horse-passphrase"); unlockErr != nil {
		t.Fatalf("Unlock: %v", unlockErr)
	}
	if IsLocked(indexDir) {
		t.Fatal("expected IsLocked false after Unlock")
	}
	restored, restErr := os.ReadFile(filepath.Join(indexDir, "records.bin"))
	if restErr != nil || string(restored) != "header "+canary {
		t.Fatalf("restored records.bin = %q, err = %v", restored, restErr)
	}
	sidecarRaw, sideErr := os.ReadFile(indexDir + ".dejavu")
	if sideErr != nil || !IsSealedBytes(sidecarRaw) || strings.Contains(string(sidecarRaw), canary) {
		t.Fatalf("restored sidecar leaked plaintext: %q, err = %v", sidecarRaw, sideErr)
	}
	sidecar, sideReadErr := ReadSealedFile(indexDir, indexDir+".dejavu", DomainSidecar)
	if sideReadErr != nil || string(sidecar) != canary {
		t.Fatalf("ReadSealedFile sidecar = %q, err = %v", sidecar, sideReadErr)
	}
}

func TestVaultAutoLockAndEnvKeyPaths(t *testing.T) {
	indexDir, kr := withTestVaultEnv(t)
	if err := os.MkdirAll(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Init(indexDir, "another-passphrase", 1*time.Second); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Simulate keyring miss -> ErrKeyUnavailable, then recover via DEJA_VAULT_KEY and DEJA_VAULT_PASSPHRASE.
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	rawDEK := kr.keys[cfg.KeyID]
	delete(kr.keys, cfg.KeyID)
	if _, err := CheckUnlocked(indexDir); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("missing keyring key = %v, want ErrKeyUnavailable", err)
	}
	t.Setenv(EnvVaultKey, "not-hex")
	if _, err := CheckUnlocked(indexDir); err == nil {
		t.Fatal("expected error for malformed DEJA_VAULT_KEY")
	}
	t.Setenv(EnvVaultKey, hex.EncodeToString(rawDEK))
	if got, err := CheckUnlocked(indexDir); err != nil || len(got) != 32 {
		t.Fatalf("CheckUnlocked via DEJA_VAULT_KEY = (%d, %v)", len(got), err)
	}
	t.Setenv(EnvVaultKey, "")
	t.Setenv(EnvVaultPassphrase, "another-passphrase")
	if got, err := CheckUnlocked(indexDir); err != nil || len(got) != 32 {
		t.Fatalf("CheckUnlocked via DEJA_VAULT_PASSPHRASE = (%d, %v)", len(got), err)
	}
	t.Setenv(EnvVaultPassphrase, "")

	// Reinstall key in keyring and age UnlockedAt past AutoLockSeconds.
	kr.keys[cfg.KeyID] = rawDEK
	cfg.UnlockedAt = time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339Nano)
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckUnlocked(indexDir); !errors.Is(err, ErrLocked) {
		t.Fatalf("idle timeout = %v, want ErrLocked", err)
	}
}

func TestVaultAutoLockRefusesToLockWithoutSealableKey(t *testing.T) {
	indexDir, kr := withTestVaultEnv(t)
	if err := os.MkdirAll(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	canary := "AUTOLOCK_PLAINTEXT_CANARY_5511"
	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(indexDir, "auto-lock-passphrase", 1*time.Second); err != nil {
		t.Fatalf("Init: %v", err)
	}
	cfg, loadErr := LoadConfig()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	// Keyringless host: no keyring entry and no env DEK/passphrase.
	delete(kr.keys, cfg.KeyID)
	t.Setenv(EnvVaultKey, "")
	t.Setenv(EnvVaultPassphrase, "")
	cfg.UnlockedAt = time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339Nano)
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	// The idle timeout cannot seal, so it must fail loudly instead of reporting
	// a locked vault with plaintext still on disk.
	_, lockErr := CheckUnlocked(indexDir)
	if lockErr == nil || errors.Is(lockErr, ErrLocked) {
		t.Fatalf("auto-lock without key = %v, want a sealing error, not ErrLocked", lockErr)
	}
	if !errors.Is(lockErr, ErrKeyUnavailable) {
		t.Fatalf("auto-lock without key = %v, want ErrKeyUnavailable", lockErr)
	}
	if IsLocked(indexDir) {
		t.Fatal("IsLocked reported locked although no seal happened")
	}
	after, afterErr := LoadConfig()
	if afterErr != nil {
		t.Fatal(afterErr)
	}
	if after.Locked {
		t.Fatal("config Locked set although SealTree never ran")
	}
	if b, err := os.ReadFile(filepath.Join(indexDir, "records.bin")); err != nil || string(b) != canary {
		t.Fatalf("plaintext index changed on refused auto-lock: %q (%v)", b, err)
	}

	// With a resolvable key the same idle timeout seals and reports ErrLocked.
	t.Setenv(EnvVaultPassphrase, "auto-lock-passphrase")
	if _, err := CheckUnlocked(indexDir); !errors.Is(err, ErrLocked) {
		t.Fatalf("auto-lock with passphrase = %v, want ErrLocked", err)
	}
	if _, statErr := os.Stat(indexDir); !os.IsNotExist(statErr) {
		t.Fatalf("plaintext indexDir still exists after sealed auto-lock")
	}
	if _, statErr := os.Stat(ArchivePath(indexDir)); statErr != nil {
		t.Fatalf("sealed archive missing after auto-lock: %v", statErr)
	}
}

func TestVaultFailClosedAndArchiveTamper(t *testing.T) {
	indexDir, _ := withTestVaultEnv(t)
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	// Corrupt vault.json must fail closed instead of silently running plaintext.
	if err := os.WriteFile(ConfigPath(), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckUnlocked(indexDir); err == nil {
		t.Fatal("corrupt vault.json did not fail closed")
	}
	_ = os.Remove(ConfigPath())

	if err := os.MkdirAll(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), make([]byte, archiveChunkSize+128), 0o600); err != nil {
		t.Fatal(err)
	}
	embedBatchSidecar := indexDir + ".embed-batch"
	if err := os.WriteFile(embedBatchSidecar, []byte(`{"batch_id":"b1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dek := make([]byte, 32)
	_, _ = rand.Read(dek)
	if err := SealTree(indexDir, dek); err != nil {
		t.Fatalf("SealTree multi-chunk: %v", err)
	}
	if _, statErr := os.Stat(embedBatchSidecar); !os.IsNotExist(statErr) {
		t.Fatalf("SealTree left embed-batch sidecar on disk: %v", statErr)
	}
	arch := ArchivePath(indexDir)
	orig, readErr := os.ReadFile(arch)
	if readErr != nil {
		t.Fatal(readErr)
	}
	// Truncating final chunk must fail authentication.
	if err := os.WriteFile(arch, orig[:len(orig)-10], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenTree(indexDir, dek); err == nil {
		t.Fatal("truncated vault archive opened without error")
	}
	// Bit-flipping ciphertext must fail authentication.
	tampered := append([]byte(nil), orig...)
	tampered[len(tampered)/2] ^= 0xff
	if err := os.WriteFile(arch, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenTree(indexDir, dek); err == nil {
		t.Fatal("tampered vault archive opened without error")
	}
	// Restore and verify multi-chunk OpenTree succeeds cleanly.
	if err := os.WriteFile(arch, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenTree(indexDir, dek); err != nil {
		t.Fatalf("OpenTree valid multi-chunk: %v", err)
	}
	if gotEB, ebErr := os.ReadFile(embedBatchSidecar); ebErr != nil || string(gotEB) != `{"batch_id":"b1"}` {
		t.Fatalf("OpenTree embed-batch = (%q, %v)", gotEB, ebErr)
	}
	snapEnc, snapErr := SealSnapshot(dek, "hello world")
	if snapErr != nil {
		t.Fatal(snapErr)
	}
	if got, openErr := OpenSnapshot(dek, snapEnc); openErr != nil || got != "hello world" {
		t.Fatalf("OpenSnapshot = (%q, %v)", got, openErr)
	}
}

func TestVaultRealPBKDF2Smoke(t *testing.T) {
	indexDir, _ := withTestVaultEnv(t)
	// Restore production 600,000 PBKDF2 iterations on one init/unlock cycle.
	KDFIterations = 600_000
	if err := os.MkdirAll(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(indexDir, "prod-kdf-passphrase", 0); err != nil {
		t.Fatalf("Init with production KDF: %v", err)
	}
	if err := Lock(indexDir, ""); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if err := Unlock(indexDir, "prod-kdf-passphrase"); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
}

func TestVaultOSKeyringCommandsAndEdgeCases(t *testing.T) {
	indexDir, _ := withTestVaultEnv(t)

	// Restore execKeyringFn with a recording stub to cover OS switch arms without invoking OS GUI prompts.
	oldExec := execKeyringFn
	oldKR := activeKeyring
	t.Cleanup(func() {
		execKeyringFn = oldExec
		activeKeyring = oldKR
	})

	store := map[string]string{}
	execKeyringFn = func(bin string, args []string, stdin string, extraEnv []string) ([]byte, error) {
		switch bin {
		case "/usr/bin/security":
			if len(args) > 0 && args[0] == "add-generic-password" {
				store[args[5]] = args[7]
				return nil, nil
			}
			if len(args) > 0 && args[0] == "find-generic-password" {
				if v, ok := store[args[4]]; ok {
					return []byte(v + "\n"), nil
				}
				return nil, errors.New("not found")
			}
			delete(store, args[4])
			return nil, nil
		case "secret-tool":
			if len(args) > 0 && args[0] == "store" {
				store[args[5]] = strings.TrimSpace(stdin)
				return nil, nil
			}
			if len(args) > 0 && args[0] == "lookup" {
				if v, ok := store[args[4]]; ok {
					return []byte(v + "\n"), nil
				}
				return nil, errors.New("not found")
			}
			delete(store, args[4])
			return nil, nil
		case "powershell":
			var dpapiFile string
			for _, kv := range extraEnv {
				if v, ok := strings.CutPrefix(kv, "DEJA_DPAPI_PATH="); ok {
					dpapiFile = v
				}
			}
			if dpapiFile == "" {
				return nil, errors.New("missing DEJA_DPAPI_PATH")
			}
			if stdin != "" {
				if werr := os.WriteFile(dpapiFile, []byte(strings.TrimSpace(stdin)), 0o600); werr != nil {
					return nil, werr
				}
				return nil, nil
			}
			b, rerr := os.ReadFile(dpapiFile)
			if rerr != nil {
				return nil, rerr
			}
			return append(b, '\n'), nil
		default:
			return nil, nil
		}
	}

	okRing := osKeyring{}
	if okRing.Name() == "" {
		t.Fatal("empty osKeyring.Name()")
	}
	dek := make([]byte, 32)
	_, _ = rand.Read(dek)
	keyID := keyIDFor(dek)
	if setErr := okRing.Set("bad", dek); setErr == nil {
		t.Fatal("expected invalid keyID error on Set")
	}
	if _, getErr := okRing.Get("bad"); getErr == nil {
		t.Fatal("expected invalid keyID error on Get")
	}
	if setErr := okRing.Set(keyID, dek); setErr != nil {
		t.Fatalf("osKeyring.Set: %v", setErr)
	}
	got, getErr := okRing.Get(keyID)
	if getErr != nil || hex.EncodeToString(got) != hex.EncodeToString(dek) {
		t.Fatalf("osKeyring.Get = (%x, %v)", got, getErr)
	}
	if delErr := okRing.Delete(keyID); delErr != nil {
		t.Fatalf("osKeyring.Delete: %v", delErr)
	}
	if _, getAfterErr := okRing.Get(keyID); getAfterErr == nil {
		t.Fatal("expected error after Delete")
	}

	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, op := range []string{"set", "get", "delete"} {
			if _, _, _, _, cmdErr := keyringCommand(goos, op, keyID, hex.EncodeToString(dek)); cmdErr != nil {
				t.Fatalf("keyringCommand(%s, %s): %v", goos, op, cmdErr)
			}
		}
	}
	if _, _, _, _, planErr := keyringCommand("plan9", "get", keyID, ""); planErr == nil {
		t.Fatal("expected error on unsupported OS keyring")
	}

	// Headless fallback: Set fails during Init, yet Init succeeds with passphrase backend and
	// Lock with empty dir or passphrase fallback behaves cleanly.
	activeKeyring = &memKeyring{name: "test-kr", keys: map[string][]byte{}, failSet: true}
	backend, headlessErr := Init(indexDir, "headless-passphrase", 0)
	if headlessErr != nil || backend != "passphrase" {
		t.Fatalf("headless Init = (%q, %v)", backend, headlessErr)
	}
	if err := os.MkdirAll(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Keyring missing and empty passphrase cannot seal plaintext store.
	if err := Lock(indexDir, ""); err == nil {
		t.Fatal("Lock without key or passphrase sealed plaintext store")
	}
	if err := Lock(indexDir, "headless-passphrase"); err != nil {
		t.Fatalf("headless Lock: %v", err)
	}
	if err := Unlock(indexDir, ""); err == nil {
		t.Fatal("Unlock with empty passphrase succeeded")
	}
	t.Setenv(EnvVaultPassphrase, "headless-passphrase")
	if err := Unlock(indexDir, ""); err != nil {
		t.Fatalf("Unlock via EnvVaultPassphrase: %v", err)
	}
	t.Setenv(EnvVaultPassphrase, "")

	// Path derivation (overrides, XDG, and invalid relative HOME).
	t.Setenv(EnvVaultFile, "")
	if !strings.HasSuffix(ConfigPath(), filepath.Join("deja", "vault.json")) {
		t.Fatalf("ConfigPath = %q", ConfigPath())
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if !strings.HasSuffix(ConfigPath(), filepath.Join("deja", "vault.json")) {
		t.Fatalf("ConfigPath default = %q", ConfigPath())
	}
	t.Setenv("DEJA_NOTES_FILE", "")
	if !strings.HasSuffix(NotesPath(), filepath.Join("deja", "notes.jsonl")) {
		t.Fatalf("NotesPath XDG = %q", NotesPath())
	}
	t.Setenv("XDG_DATA_HOME", "")
	if !strings.HasSuffix(NotesPath(), filepath.Join("deja", "notes.jsonl")) {
		t.Fatalf("NotesPath default = %q", NotesPath())
	}

	// Archive / chunk / tar / keyring error paths.
	if err := SealTree(filepath.Join(t.TempDir(), "absent"), dek); err != nil {
		t.Fatalf("SealTree on absent dir = %v", err)
	}
	if err := OpenTree(indexDir, dek); err == nil {
		t.Fatal("OpenTree on missing archive succeeded")
	}
	if _, err := OpenLine(dek, notesDomain, "not-prefixed"); err == nil {
		t.Fatal("OpenLine on unprefixed string succeeded")
	}
	if _, err := OpenLine(dek, notesDomain, NoteLinePrefix+"!badb64!"); err == nil {
		t.Fatal("OpenLine on bad base64 succeeded")
	}
	if _, err := OpenSnapshot(dek, NoteLinePrefix+"!badb64!"); err == nil {
		t.Fatal("OpenSnapshot on bad base64 succeeded")
	}
	if err := okRing.Delete("bad"); err != nil {
		t.Fatalf("Delete invalid keyID = %v", err)
	}
	if runtime.GOOS == "windows" {
		winPath, perr := dpapiPath(keyID)
		if perr != nil {
			t.Fatal(perr)
		}
		if mkErr := os.MkdirAll(filepath.Join(winPath, "sub"), 0o700); mkErr != nil {
			t.Fatal(mkErr)
		}
		if delErr := okRing.Delete(keyID); delErr == nil {
			t.Fatal("expected osKeyring.Delete error")
		}
		_ = os.RemoveAll(winPath)
	} else {
		execKeyringFn = func(string, []string, string, []string) ([]byte, error) {
			return nil, errors.New("delete failed")
		}
		if delErr := okRing.Delete(keyID); delErr == nil {
			t.Fatal("expected osKeyring.Delete error")
		}
	}
	execKeyringFn = oldExec
	if _, execErr := defaultExecKeyring("nonexistent-deja-keyring-bin", []string{"--check"}, "stdin-line\n", []string{"DEJA_TEST=1"}); execErr == nil {
		t.Fatal("expected error from missing keyring binary")
	}
	execKeyringFn = func(string, []string, string, []string) ([]byte, error) {
		return []byte("not-hex"), errors.New("boom")
	}
	if setErr := okRing.Set(keyID, dek); setErr == nil {
		t.Fatal("expected osKeyring.Set error")
	}
	execKeyringFn = func(string, []string, string, []string) ([]byte, error) {
		return []byte("not-hex"), nil
	}
	if _, getErr2 := okRing.Get(keyID); getErr2 == nil {
		t.Fatal("expected osKeyring.Get decode error")
	}
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	if setErr := okRing.Set(keyID, dek); setErr == nil {
		t.Fatal("expected Set error when passphrase backend forced")
	}
	if _, getErr3 := okRing.Get(keyID); getErr3 == nil {
		t.Fatal("expected Get error when passphrase backend forced")
	}
	if delErr := okRing.Delete(keyID); delErr != nil {
		t.Fatalf("expected nil Delete when passphrase backend forced: %v", delErr)
	}
	t.Setenv("DEJA_VAULT_BACKEND", "")

	// chunkReader & OpenTree corruption checks.
	if _, chunkErr := newChunkReader(bytes.NewReader([]byte("BAD112345678")), dek); chunkErr == nil {
		t.Fatal("expected magic error")
	}
	var rawBuf bytes.Buffer
	cw, cwErr := newChunkWriter(&rawBuf, dek)
	if cwErr != nil {
		t.Fatal(cwErr)
	}
	var badTar bytes.Buffer
	tw := tar.NewWriter(&badTar)
	if hdrErr := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "../escape", Size: 1}); hdrErr != nil {
		t.Fatal(hdrErr)
	}
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	_, _ = cw.Write(badTar.Bytes())
	_ = cw.Close()
	archPath := ArchivePath(indexDir)
	if writeErr := os.WriteFile(archPath, rawBuf.Bytes(), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if openErr := OpenTree(indexDir, dek); openErr == nil {
		t.Fatal("expected unsafe path error in OpenTree")
	}
	var badChunk bytes.Buffer
	badChunk.Write(rawBuf.Bytes()[:12])
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], 0)
	hdr[4] = 0
	badChunk.Write(hdr[:])
	crBad, badErr := newChunkReader(&badChunk, dek)
	if badErr != nil {
		t.Fatal(badErr)
	}
	if _, readBadErr := crBad.Read(make([]byte, 8)); readBadErr == nil {
		t.Fatal("expected chunk length error")
	}
	// Trailing bytes past final frame must fail VerifyEOF.
	trailing := append(append([]byte(nil), rawBuf.Bytes()...), byte(0xff))
	crTrail, trailErr := newChunkReader(bytes.NewReader(trailing), dek)
	if trailErr != nil {
		t.Fatal(trailErr)
	}
	twDrop := make([]byte, 4096)
	for {
		_, rerr := crTrail.Read(twDrop)
		if rerr != nil {
			break
		}
	}
	if err := crTrail.VerifyEOF(); err == nil {
		t.Fatal("expected trailing bytes error")
	}

	// Config / KDF / AEAD error paths.
	if got, err := deriveKEK("pass-word-1", []byte("salt"), 0); err != nil || len(got) != 32 {
		t.Fatalf("deriveKEK(0) = (%d, %v)", len(got), err)
	}
	if _, err := unwrapDEK(Config{Salt: "!!!", WrappedDEK: "AA==", KeyID: keyID}, "pass"); err == nil {
		t.Fatal("expected salt decode error")
	}
	if _, err := unwrapDEK(Config{Salt: "AA==", WrappedDEK: "!!!", KeyID: keyID}, "pass"); err == nil {
		t.Fatal("expected wrapped DEK decode error")
	}
	if _, err := openAEAD(dek, nil, []byte("short")); err == nil {
		t.Fatal("short ciphertext opened")
	}

	incFile := filepath.Join(t.TempDir(), "vault.json")
	t.Setenv(EnvVaultFile, incFile)
	if err := os.WriteFile(incFile, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(); err == nil {
		t.Fatal("incomplete vault.json did not fail")
	}
	t.Setenv(EnvVaultFile, filepath.Join(t.TempDir(), "missing.json"))
	if Enabled() || IsLocked(indexDir) {
		t.Fatal("missing config should report Enabled=false, IsLocked=false")
	}
	if _, err := LoadConfig(); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("LoadConfig on missing = %v", err)
	}
	if err := Lock(indexDir, ""); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("Lock uninitialized = %v", err)
	}
	if err := Unlock(indexDir, "x"); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("Unlock uninitialized = %v", err)
	}
	t.Setenv(EnvVaultFile, "")
	t.Setenv("AppData", "")
	t.Setenv("HOME", "")
	_ = homeDir()
	t.Setenv("HOME", "relative-home-not-abs")
	if got := ConfigPath(); got != "" {
		t.Fatalf("ConfigPath with relative HOME = %q", got)
	}
	if _, err := LoadConfig(); err == nil {
		t.Fatal("expected LoadConfig error with empty ConfigPath")
	}
	if err := saveConfig(Config{}); err == nil {
		t.Fatal("expected saveConfig error with empty ConfigPath")
	}

	// Additional archive / idle / AEAD / keyring branches for >=85% coverage.
	tmpRoot := t.TempDir()
	idxBlocked := filepath.Join(tmpRoot, "idx")
	if err := os.MkdirAll(idxBlocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(idxBlocked, "a.bin"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Make sealPendingPath(idxBlocked) a directory so WritePending fails after Stage and aborts the staged temp.
	pendingBlock := sealPendingPath(idxBlocked)
	if err := os.MkdirAll(pendingBlock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SealTree(idxBlocked, dek); err == nil {
		t.Fatal("expected SealTree error when .wiping pending marker is a directory")
	}
	_ = os.RemoveAll(pendingBlock)
	// Make ArchivePath(idxBlocked) a directory so os.Rename fails inside SealTree.
	if err := os.MkdirAll(ArchivePath(idxBlocked), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SealTree(idxBlocked, dek); err == nil {
		t.Fatal("expected SealTree Rename error when archive target is directory")
	}
	_ = os.RemoveAll(ArchivePath(idxBlocked))

	if runtime.GOOS != "windows" {
		_ = os.Symlink(filepath.Join(tmpRoot, "nonexistent"), filepath.Join(idxBlocked, "sym"))
	}
	if err := SealTree(idxBlocked, dek); err != nil {
		t.Fatalf("SealTree with symlink skipped: %v", err)
	}
	if _, err := sealAEAD([]byte("bad"), nil, []byte("x")); err == nil {
		t.Fatal("expected sealAEAD key length error")
	}
	if _, err := openAEAD([]byte("bad"), nil, make([]byte, 32)); err == nil {
		t.Fatal("expected openAEAD key length error")
	}
	if !idleExpired("", Config{AutoLockSeconds: 10}) {
		t.Fatal("expected empty UnlockedAt to report expired")
	}
	idxUsage := filepath.Join(tmpRoot, "u", "index.db")
	_ = os.MkdirAll(filepath.Dir(idxUsage), 0o700)
	_ = os.WriteFile(idxUsage+".usage.jsonl", []byte("{}\n"), 0o600)
	if idleExpired(idxUsage, Config{AutoLockSeconds: 60, UnlockedAt: time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano)}) {
		t.Fatal("expected recent .usage.jsonl modtime to refresh idle timer")
	}
	// Unsupported tar entry type & invalid chunk frame flag.
	var symTar bytes.Buffer
	stw := tar.NewWriter(&symTar)
	_ = stw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "s", Linkname: "target"})
	_ = stw.Close()
	var symEnc bytes.Buffer
	scw, _ := newChunkWriter(&symEnc, dek)
	_, _ = scw.Write(symTar.Bytes())
	_ = scw.Close()
	if werr := os.WriteFile(ArchivePath(idxBlocked), symEnc.Bytes(), 0o600); werr == nil {
		if openErr := OpenTree(idxBlocked, dek); openErr == nil {
			t.Fatal("expected OpenTree unsupported tar entry error")
		}
	}
	var badFlag bytes.Buffer
	badFlag.Write(rawBuf.Bytes()[:12])
	var fhdr [5]byte
	binary.BigEndian.PutUint32(fhdr[:4], 16)
	fhdr[4] = 9
	badFlag.Write(fhdr[:])
	badFlag.Write(make([]byte, 16))
	crFlag, _ := newChunkReader(&badFlag, dek)
	if _, err := crFlag.Read(make([]byte, 8)); err == nil {
		t.Fatal("expected corrupt frame flag error")
	}
	// Truncated tar header inside valid sealed chunk hits tr.Next() error inside OpenTree.
	var truncTarEnc bytes.Buffer
	tcw, _ := newChunkWriter(&truncTarEnc, dek)
	_, _ = tcw.Write([]byte("not-a-512-byte-tar-header"))
	_ = tcw.Close()
	if err := os.WriteFile(ArchivePath(idxBlocked), truncTarEnc.Bytes(), 0o600); err == nil {
		if err := OpenTree(idxBlocked, dek); err == nil {
			t.Fatal("expected OpenTree corrupt tar error")
		}
	}
	// Unreadable file inside store triggers SealTree writeTreeToTar error cleanup.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		unreadable := filepath.Join(idxBlocked, "unreadable.bin")
		_ = os.MkdirAll(idxBlocked, 0o700)
		_ = os.WriteFile(unreadable, []byte("secret"), 0o000)
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
		if err := SealTree(idxBlocked, dek); err == nil {
			t.Fatal("expected SealTree error on unreadable file")
		}
		_ = os.Chmod(unreadable, 0o600)
	}

	// Verify idempotent chunkWriter.Close, failing writer, Init cleanup when saveConfig/notes/snapshots fail.
	_ = cw.Close()
	if _, err := newChunkWriter(errFailWriter{}, dek); err == nil {
		t.Fatal("expected newChunkWriter header write failure")
	}
	var noFinal bytes.Buffer
	cfw, _ := newChunkWriter(&noFinal, dek)
	_, _ = cfw.Write([]byte("half"))
	_ = cfw.flushChunk(false)
	crNoFinal, _ := newChunkReader(&noFinal, dek)
	if err := crNoFinal.VerifyEOF(); err == nil {
		t.Fatal("expected VerifyEOF error when final frame missing")
	}

	t.Setenv("HOME", tmpRoot)
	t.Setenv("USERPROFILE", tmpRoot)
	t.Setenv("AppData", filepath.Join(tmpRoot, "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpRoot, "cfg"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmpRoot, "dat"))
	// Make vault config parent a regular file so saveConfig fails inside Init and cleans keyring.
	regFile := filepath.Join(tmpRoot, "not-a-dir")
	_ = os.WriteFile(regFile, []byte("x"), 0o600)
	t.Setenv(EnvVaultFile, filepath.Join(regFile, "vault.json"))
	activeKeyring = &memKeyring{name: "test-kr", keys: map[string][]byte{}}
	if _, err := Init(idxBlocked, "pass-word-123", 0); err == nil {
		t.Fatal("expected Init failure on uncreatable config dir")
	}
	// Make NotesPath a directory so encryptExistingNotes fails inside Init.
	notesDir := filepath.Join(tmpRoot, "notes-dir")
	_ = os.MkdirAll(notesDir, 0o700)
	t.Setenv(EnvVaultFile, filepath.Join(tmpRoot, "v-notes-err.json"))
	t.Setenv("DEJA_NOTES_FILE", notesDir)
	if _, err := Init(idxBlocked, "pass-word-123", 0); err == nil {
		t.Fatal("expected Init failure when NotesPath is directory")
	}
	// Make snapshots sidecar a directory so encryptExistingSnapshots fails inside Init.
	t.Setenv(EnvVaultFile, filepath.Join(tmpRoot, "v-snaps-err.json"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmpRoot, "notes-ok.jsonl"))
	idxSnapDir := filepath.Join(tmpRoot, "snap-idx")
	_ = os.MkdirAll(idxSnapDir+".injections.jsonl", 0o700)
	if _, err := Init(idxSnapDir, "pass-word-123", 0); err == nil {
		t.Fatal("expected Init failure when snapshots file is directory")
	}
}

type errFailWriter struct{}

func (errFailWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestVaultAutoLockViaEmptyIndexDirSealsDefaultStore(t *testing.T) {
	_, kr := withTestVaultEnv(t)
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// DefaultIndexDir precedence: HOME fallback -> XDG_CACHE_HOME -> DEJA_INDEX_DIR -> relative HOME.
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("XDG_CACHE_HOME", "")
	if got, want := DefaultIndexDir(), filepath.Join(home, ".cache", "deja", "index.db"); got != want {
		t.Fatalf("DefaultIndexDir HOME fallback = %q, want %q", got, want)
	}
	xdgCache := filepath.Join(tmp, "xdg-cache")
	t.Setenv("XDG_CACHE_HOME", xdgCache)
	if got, want := DefaultIndexDir(), filepath.Join(xdgCache, "deja", "index.db"); got != want {
		t.Fatalf("DefaultIndexDir XDG_CACHE_HOME = %q, want %q", got, want)
	}
	defaultIdx := filepath.Join(tmp, "default-index.db")
	t.Setenv("DEJA_INDEX_DIR", defaultIdx)
	if got := DefaultIndexDir(); got != defaultIdx {
		t.Fatalf("DefaultIndexDir DEJA_INDEX_DIR = %q, want %q", got, defaultIdx)
	}
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "relative-home")
	if got := DefaultIndexDir(); got != "" {
		t.Fatalf("DefaultIndexDir relative HOME = %q, want empty", got)
	}
	t.Setenv("HOME", home)
	t.Setenv("DEJA_INDEX_DIR", defaultIdx)

	if err := os.MkdirAll(defaultIdx, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultIdx, "sessions.bin"), []byte("plaintext-index"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init("", "default-dir-pass", 5*time.Second); err != nil {
		t.Fatalf("Init empty indexDir: %v", err)
	}

	// Expire idle timeout with no sealable key in keyring or env: CheckUnlocked("") and IsLocked("") must refuse.
	cfg, loadErr := LoadConfig()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	cfg.UnlockedAt = time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339Nano)
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	kr.keys = map[string][]byte{}
	t.Setenv(EnvVaultPassphrase, "")
	t.Setenv(EnvVaultKey, "")

	if IsLocked("") {
		t.Fatal("IsLocked(\"\") reported true even though default plaintext store could not be sealed")
	}
	if _, err := CheckUnlocked(""); err == nil {
		t.Fatal("CheckUnlocked(\"\") expected auto-lock refusal when no key is available")
	}
	if _, err := os.Stat(filepath.Join(defaultIdx, "sessions.bin")); err != nil {
		t.Fatalf("plaintext default store missing after auto-lock refusal: %v", err)
	}

	// Provide passphrase so CheckUnlocked("") seals the default index directory instead of skipping SealTree.
	t.Setenv(EnvVaultPassphrase, "default-dir-pass")
	if _, err := CheckUnlocked(""); !errors.Is(err, ErrLocked) {
		t.Fatalf("CheckUnlocked(\"\") after expiry with passphrase = %v, want ErrLocked", err)
	}
	if !IsLocked("") {
		t.Fatal("IsLocked(\"\") = false after CheckUnlocked(\"\") sealed default store")
	}
	if _, err := os.Stat(ArchivePath(defaultIdx)); err != nil {
		t.Fatalf("expected sealed archive at ArchivePath(defaultIdx): %v", err)
	}
	if _, err := os.Stat(defaultIdx); !os.IsNotExist(err) {
		t.Fatalf("expected plaintext defaultIdx removed, stat=%v", err)
	}

	// Unlock("", "") uses env passphrase fallback and restores defaultIdx.
	if err := Unlock("", ""); err != nil {
		t.Fatalf("Unlock empty indexDir: %v", err)
	}
	gotBytes, readErr := os.ReadFile(filepath.Join(defaultIdx, "sessions.bin"))
	if readErr != nil || string(gotBytes) != "plaintext-index" {
		t.Fatalf("restored sessions.bin = (%q, %v)", gotBytes, readErr)
	}

	// Lock("", "default-dir-pass") seals again cleanly.
	t.Setenv(EnvVaultPassphrase, "")
	kr.keys = map[string][]byte{}
	if err := Lock("", "bad-pass"); err == nil {
		t.Fatal("Lock(\"\") with bad passphrase succeeded")
	}
	if err := Lock("", ""); err == nil {
		t.Fatal("Lock(\"\") without passphrase/key succeeded")
	}
	if err := Lock("", "default-dir-pass"); err != nil {
		t.Fatalf("Lock(\"\") with passphrase failed: %v", err)
	}
	if _, err := os.Stat(ArchivePath(defaultIdx)); err != nil {
		t.Fatalf("expected sealed archive after Lock(\"\"): %v", err)
	}
}

func TestVaultBranchErrorsAndLimits(t *testing.T) {
	idx, _ := withTestVaultEnv(t)
	if err := os.MkdirAll(filepath.Dir(idx), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := Init(idx, "short", 0); err == nil {
		t.Fatal("expected short passphrase error")
	}
	if _, err := Init(idx, "valid-passphrase-1", 0); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if _, err := Init(idx, "valid-passphrase-1", 0); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("duplicate Init = %v, want ErrAlreadyInitialized", err)
	}

	// Invalid DEJA_VAULT_KEY and OpenLine error branches.
	t.Setenv(EnvVaultKey, "not-hex")
	if _, err := CheckUnlocked(idx); err == nil {
		t.Fatal("expected CheckUnlocked error for malformed DEJA_VAULT_KEY")
	}
	t.Setenv(EnvVaultKey, strings.Repeat("aa", 32))
	if _, err := CheckUnlocked(idx); err == nil {
		t.Fatal("expected CheckUnlocked error for mismatched DEJA_VAULT_KEY")
	}
	t.Setenv(EnvVaultKey, "")

	dek, unlockErr := CheckUnlocked(idx)
	if unlockErr != nil {
		t.Fatalf("CheckUnlocked: %v", unlockErr)
	}
	if _, err := OpenLine(dek, "notes", "plain-not-prefixed"); err == nil {
		t.Fatal("expected OpenLine prefix error")
	}
	if _, err := OpenLine(dek, "notes", NoteLinePrefix+"!not-b64!"); err == nil {
		t.Fatal("expected OpenLine base64 error")
	}
	if _, err := OpenLine(dek, "notes", NoteLinePrefix+toB64([]byte("short"))); err == nil {
		t.Fatal("expected OpenLine short ciphertext error")
	}

	// Unlock error paths: missing passphrase and wrong passphrase.
	t.Setenv(EnvVaultPassphrase, "")
	if err := Unlock(idx, ""); err == nil {
		t.Fatal("expected Unlock empty passphrase error")
	}
	if err := Unlock(idx, "wrong-passphrase"); err == nil {
		t.Fatal("expected Unlock wrong passphrase error")
	}

	// Malformed salt/wrapped DEK in unwrapDEK.
	if _, err := unwrapDEK(Config{Salt: "!", WrappedDEK: "!!", KeyID: "0000000000000000"}, "x"); err == nil {
		t.Fatal("expected unwrapDEK bad salt error")
	}
	if _, err := unwrapDEK(Config{Salt: toB64([]byte("12345678")), WrappedDEK: "!", KeyID: "0000000000000000"}, "x"); err == nil {
		t.Fatal("expected unwrapDEK bad wrapped DEK error")
	}

	// OpenTree validation errors: traversal "..", non-local abs path, oversized entry.
	for _, tc := range []struct {
		name string
		size int64
	}{
		{name: "../escape", size: 0},
		{name: "/abs/path", size: 0},
		{name: "huge.bin", size: 512<<20 + 1},
	} {
		var tarBuf bytes.Buffer
		tw := tar.NewWriter(&tarBuf)
		_ = tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     tc.name,
			Size:     tc.size,
			Mode:     0o600,
		})
		var enc bytes.Buffer
		cw, _ := newChunkWriter(&enc, dek)
		_, _ = cw.Write(tarBuf.Bytes())
		_ = cw.Close()
		badIdx := filepath.Join(filepath.Dir(idx), "bad-"+strings.ReplaceAll(tc.name, "/", "_"))
		if err := os.WriteFile(ArchivePath(badIdx), enc.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := OpenTree(badIdx, dek); err == nil {
			t.Fatalf("expected OpenTree failure for entry %q (size=%d)", tc.name, tc.size)
		}
	}

	// Check osKeyring and keyringCommand across darwin, linux, windows, and unknown OS.
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	var realKR osKeyring
	if err := realKR.Set("0123456789abcdef", dek); err == nil {
		t.Fatal("expected passphrase backend forced error from Set")
	}
	if _, err := realKR.Get("0123456789abcdef"); err == nil {
		t.Fatal("expected passphrase backend forced error from Get")
	}
	if err := realKR.Delete("0123456789abcdef"); err != nil {
		t.Fatalf("passphrase backend Delete: %v", err)
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, op := range []string{"set", "get", "delete"} {
			if _, _, _, _, err := keyringCommand(goos, op, "0123456789abcdef", hex.EncodeToString(dek)); err != nil {
				t.Fatalf("keyringCommand(%s, %s): %v", goos, op, err)
			}
		}
	}
	if _, _, _, _, err := keyringCommand("plan9", "get", "0123456789abcdef", ""); err == nil {
		t.Fatal("expected unsupported OS error from keyringCommand")
	}

	// Cover NotesPath fallback branches (empty DEJA_NOTES_FILE with/without XDG_DATA_HOME).
	t.Setenv("DEJA_NOTES_FILE", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(filepath.Dir(idx), "xdg-data"))
	if p := NotesPath(); !strings.Contains(p, "xdg-data") {
		t.Fatalf("NotesPath with XDG_DATA_HOME = %q", p)
	}
	t.Setenv("XDG_DATA_HOME", "")
	if p := NotesPath(); p == "" {
		t.Fatal("NotesPath fallback empty")
	}
	t.Setenv(EnvVaultFile, "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(filepath.Dir(idx), "xdg-cfg"))
	if p := ConfigPath(); !strings.Contains(p, "xdg-cfg") {
		t.Fatalf("ConfigPath with XDG_CONFIG_HOME = %q", p)
	}

	// Cover osKeyring Set/Get/Delete with mocked execKeyringFn (invalid keyID, bad hex, happy path).
	t.Setenv("DEJA_VAULT_BACKEND", "")
	savedExec := execKeyringFn
	t.Cleanup(func() { execKeyringFn = savedExec })
	if err := realKR.Set("bad-id", dek); err == nil {
		t.Fatal("expected invalid key id from Set")
	}
	if _, err := realKR.Get("bad-id"); err == nil {
		t.Fatal("expected invalid key id from Get")
	}
	if err := realKR.Delete("bad-id"); err != nil {
		t.Fatalf("Delete bad-id: %v", err)
	}
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return nil, errors.New("boom")
	}
	_ = realKR.Name()
	if err := realKR.Set("0123456789abcdef", dek); err == nil {
		t.Fatal("expected execKeyringFn error on Set")
	}
	if _, err := realKR.Get("0123456789abcdef"); err == nil {
		t.Fatal("expected execKeyringFn error on Get")
	}
	if runtime.GOOS != "windows" {
		if err := realKR.Delete("0123456789abcdef"); err == nil {
			t.Fatal("expected execKeyringFn error on Delete")
		}
	}
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte("not-hex\n"), nil
	}
	if _, err := realKR.Get("0123456789abcdef"); err == nil {
		t.Fatal("expected corrupt hex error from Get")
	}
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte(hex.EncodeToString(dek) + "\n"), nil
	}
	gotKR, krGetErr := realKR.Get("0123456789abcdef")
	if krGetErr != nil || !bytes.Equal(gotKR, dek) {
		t.Fatalf("mocked Get = (%x, %v)", gotKR, krGetErr)
	}
	if err := realKR.Set("0123456789abcdef", dek); err != nil {
		t.Fatalf("mocked Set: %v", err)
	}
	if _, err := dpapiPath("0123456789abcdef"); err != nil {
		t.Fatalf("dpapiPath with LOCALAPPDATA: %v", err)
	}
	t.Setenv("LOCALAPPDATA", "")
	_, _ = dpapiPath("0123456789abcdef")

	// Cover newChunkReader magic/short header, VerifyEOF trailing data, SealLine error, SealTree no-op.
	if _, err := newChunkReader(bytes.NewReader([]byte("tiny")), dek); err == nil {
		t.Fatal("expected short header error")
	}
	if _, err := newChunkReader(bytes.NewReader([]byte("BAD!01234567")), dek); err == nil {
		t.Fatal("expected magic error")
	}
	var trailing bytes.Buffer
	tcw2, _ := newChunkWriter(&trailing, dek)
	_, _ = tcw2.Write([]byte("extra"))
	_ = tcw2.Close()
	trailing.WriteString("X")
	crTrail, _ := newChunkReader(&trailing, dek)
	if err := crTrail.VerifyEOF(); err == nil {
		t.Fatal("expected VerifyEOF unexpected trailing data error")
	}
	var emptyWithExtra bytes.Buffer
	tcw3, _ := newChunkWriter(&emptyWithExtra, dek)
	_ = tcw3.Close()
	emptyWithExtra.WriteString("X")
	crExtra, _ := newChunkReader(&emptyWithExtra, dek)
	if err := crExtra.VerifyEOF(); err == nil {
		t.Fatal("expected VerifyEOF trailing bytes error")
	}
	if err := SealTree(filepath.Join(filepath.Dir(idx), "nonexistent-dir"), dek); err != nil {
		t.Fatalf("SealTree on missing store: %v", err)
	}

	// Cover multi-chunk (>1MiB) SealTree/OpenTree, nested dir, sidecar-only hasPlaintextStore,
	// parked .old.* file wipe, VerifyEOF non-final data chunk, Unlock keyring failSet & corrupt archive,
	// and encryptExistingNotes/Snapshots blank/sealed/invalid lines.
	sideOnly := filepath.Join(filepath.Dir(idx), "sidecar-only")
	if err := os.WriteFile(sideOnly+".dejavu", []byte("dejavu-cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !hasPlaintextStore(sideOnly) {
		t.Fatal("hasPlaintextStore should detect sibling sidecar without base dir")
	}
	if err := os.WriteFile(sideOnly+".old.1", []byte("parked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SealTree(sideOnly, dek); err != nil {
		t.Fatalf("SealTree sidecar-only: %v", err)
	}
	if err := OpenTree(sideOnly, dek); err != nil {
		t.Fatalf("OpenTree sidecar-only: %v", err)
	}
	if got, err := os.ReadFile(sideOnly + ".dejavu"); err != nil || string(got) != "dejavu-cache" {
		t.Fatalf("restored sidecar = (%q, %v)", got, err)
	}

	bigIdx := filepath.Join(filepath.Dir(idx), "big-index")
	if err := os.MkdirAll(filepath.Join(bigIdx, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	bigPayload := bytes.Repeat([]byte("A"), archiveChunkSize+4096)
	if err := os.WriteFile(filepath.Join(bigIdx, "nested", "chunked.bin"), bigPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SealTree(bigIdx, dek); err != nil {
		t.Fatalf("SealTree multi-chunk: %v", err)
	}
	if err := OpenTree(bigIdx, dek); err != nil {
		t.Fatalf("OpenTree multi-chunk: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(bigIdx, "nested", "chunked.bin")); err != nil || !bytes.Equal(got, bigPayload) {
		t.Fatalf("multi-chunk roundtrip mismatch (len=%d err=%v)", len(got), err)
	}

	var nonFinal bytes.Buffer
	nfCW, _ := newChunkWriter(&nonFinal, dek)
	_, _ = nfCW.Write([]byte("early-frame"))
	_ = nfCW.flushChunk(false)
	_ = nfCW.Close()
	crNF, _ := newChunkReader(&nonFinal, dek)
	if err := crNF.VerifyEOF(); err == nil {
		t.Fatal("expected VerifyEOF error when non-final chunk holds data")
	}

	// Unlock keyring failure branch + corrupt archive failure branch.
	idx2, kr2 := withTestVaultEnv(t)
	if _, err := Init(idx2, "unlock-branch-pass", 0); err != nil {
		t.Fatalf("Init idx2: %v", err)
	}
	kr2.failSet = true
	if err := Unlock(idx2, "unlock-branch-pass"); err != nil {
		t.Fatalf("Unlock with failSet fallback: %v", err)
	}
	cfg2, cfg2Err := LoadConfig()
	if cfg2Err != nil || cfg2.KeyBackend != "passphrase" {
		t.Fatalf("cfg2 after failSet Unlock = (%+v, %v), want KeyBackend=passphrase", cfg2, cfg2Err)
	}
	if err := os.MkdirAll(filepath.Dir(idx2), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ArchivePath(idx2), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Unlock(idx2, "unlock-branch-pass"); err == nil {
		t.Fatal("expected Unlock failure on corrupt archive")
	}

	// encryptExistingNotes / encryptExistingSnapshots blank, sealed, and malformed JSON lines.
	dek2, dek2Err := unwrapDEK(cfg2, "unlock-branch-pass")
	if dek2Err != nil {
		t.Fatal(dek2Err)
	}
	sealedLine, sealErr := SealNoteLine(dek2, []byte(`{"id":"1"}`))
	if sealErr != nil {
		t.Fatal(sealErr)
	}
	if err := os.MkdirAll(filepath.Dir(NotesPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(NotesPath(), []byte("\n"+sealedLine+"\n"+`{"id":"2"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := encryptExistingNotes(dek2); err != nil {
		t.Fatalf("encryptExistingNotes: %v", err)
	}
	snapPath := strings.TrimSuffix(idx2, string(filepath.Separator)) + ".injections.jsonl"
	if err := os.WriteFile(snapPath, []byte("\n{bad-json\n"+`{"digest":"plain"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := encryptExistingSnapshots(idx2, dek2); err != nil {
		t.Fatalf("encryptExistingSnapshots: %v", err)
	}
	_ = encryptExistingSnapshots("", dek2)

	if err := os.MkdirAll(idx2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(idx2, "late.txt"), []byte("late"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := sealAEAD([]byte("short"), nil, []byte("x")); err == nil {
		t.Fatal("expected sealAEAD error with invalid key length")
	}
	if _, err := openAEAD([]byte("short"), nil, make([]byte, 32)); err == nil {
		t.Fatal("expected openAEAD error with invalid key length")
	}
	if err := SealTree(idx2, []byte("short")); err == nil {
		t.Fatal("expected SealTree Stage error with invalid key length")
	}
	restorePublish := atomicfile.SetPublishHookForTest(func(oldpath, newpath string, realRename func(string, string) error) error {
		if newpath == ArchivePath(idx2) {
			return errors.New("publish refused")
		}
		return realRename(oldpath, newpath)
	})
	if err := SealTree(idx2, dek2); err == nil {
		restorePublish()
		t.Fatal("expected SealTree Publish error when archive rename is refused")
	}
	restorePublish()
	blockFile := filepath.Join(filepath.Dir(idx2), "blocker")
	if err := os.WriteFile(blockFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SealTree(filepath.Join(blockFile, "idx"), dek2); err == nil {
		t.Fatal("expected SealTree MkdirAll error under regular file")
	}
	if _, err := OpenLine(dek2, "d", NoteLinePrefix+"aGk="); err == nil {
		t.Fatal("expected OpenLine truncated ciphertext error")
	}
	if _, err := OpenLine(dek2, "d", NoteLinePrefix+"!!!"); err == nil {
		t.Fatal("expected OpenLine invalid base64 error")
	}
	t.Setenv(EnvVaultPassphrase, "")
	if err := Unlock(idx2, ""); err == nil {
		t.Fatal("expected Unlock error with empty passphrase")
	}
	if err := Unlock(idx2, "wrong-passphrase"); err == nil {
		t.Fatal("expected Unlock error with wrong passphrase")
	}
	if err := Lock(idx2, "unlock-branch-pass"); err != nil {
		t.Fatalf("Lock idx2: %v", err)
	}
	if err := os.MkdirAll(idx2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(idx2, "late.txt"), []byte("late"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Lock(idx2, "wrong-passphrase"); err == nil {
		t.Fatal("expected Lock error with wrong passphrase")
	}
	if err := Lock(idx2, ""); err == nil {
		t.Fatal("expected Lock error without passphrase when plaintext remains locked")
	}
	if err := Lock(idx2, "unlock-branch-pass"); err != nil {
		t.Fatalf("Lock via passphrase fallback: %v", err)
	}

	// Cover keyring Delete/Get/Set branches with stubbed execKeyringFn, chunk writer/reader error paths, and NotesPath.
	branchExec := execKeyringFn
	t.Cleanup(func() { execKeyringFn = branchExec })
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte("not-hex"), nil
	}
	t.Setenv("DEJA_VAULT_BACKEND", "")
	if _, err := (osKeyring{}).Get("0123456789abcdef"); err == nil {
		t.Fatal("expected corrupt hex error from osKeyring.Get")
	}
	if err := (osKeyring{}).Delete("0123456789abcdef"); err != nil {
		t.Fatalf("osKeyring.Delete with stubbed exec: %v", err)
	}
	if err := (osKeyring{}).Delete("bad-id"); err != nil {
		t.Fatalf("osKeyring.Delete invalid id: %v", err)
	}
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	if err := (osKeyring{}).Delete("0123456789abcdef"); err != nil {
		t.Fatalf("osKeyring.Delete passphrase backend: %v", err)
	}
	if _, _, _, _, err := keyringCommand("windows", "delete", "0123456789abcdef", ""); err != nil {
		t.Fatalf("keyringCommand windows delete: %v", err)
	}
	if _, _, _, _, err := keyringCommand("freebsd", "get", "0123456789abcdef", ""); err == nil {
		t.Fatal("expected unsupported platform error")
	}
	t.Setenv("DEJA_NOTES_FILE", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(filepath.Dir(idx2), "xdata"))
	if got := NotesPath(); !strings.Contains(got, "xdata") {
		t.Fatalf("NotesPath with XDG_DATA_HOME = %q", got)
	}
	if _, err := newChunkWriter(failingWriter{}, dek2); err == nil {
		t.Fatal("expected newChunkWriter error on failing writer")
	}
	if _, err := newChunkWriter(&failAfterWriter{left: 1}, dek2); err == nil {
		t.Fatal("expected newChunkWriter error on streamID write failure")
	}
	if cwFail, err := newChunkWriter(&failAfterWriter{left: 2}, dek2); err != nil {
		t.Fatalf("newChunkWriter failAfter(2): %v", err)
	} else if _, err := cwFail.Write(bytes.Repeat([]byte("a"), archiveChunkSize)); err == nil {
		t.Fatal("expected chunkWriter.Write flush error")
	}
	dirCfg := filepath.Join(filepath.Dir(idx2), "dir-as-cfg")
	if err := os.MkdirAll(dirCfg, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvVaultFile, dirCfg)
	if _, err := LoadConfig(); err == nil {
		t.Fatal("expected LoadConfig read error on directory path")
	}
	if _, err := newChunkReader(bytes.NewReader([]byte("SHORT")), dek2); err == nil {
		t.Fatal("expected newChunkReader short header error")
	}
	if _, err := newChunkReader(bytes.NewReader([]byte("BADMAGIC01234567")), dek2); err == nil {
		t.Fatal("expected newChunkReader bad magic error")
	}
	if err := OpenTree(filepath.Join(filepath.Dir(idx2), "no-such-index"), dek2); err == nil {
		t.Fatal("expected OpenTree error on missing archive")
	}

	cfgBadKeyID := cfg2
	cfgBadKeyID.KeyID = "0000000000000000"
	if _, err := unwrapDEK(cfgBadKeyID, "unlock-branch-pass"); err == nil {
		t.Fatal("expected unwrapDEK mismatch error")
	}

	// Corrupt vault.json config error branches across Lock/Unlock/IsLocked/CheckUnlocked.
	badCfgPath := filepath.Join(filepath.Dir(idx2), "bad-vault.json")
	if err := os.WriteFile(badCfgPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvVaultFile, badCfgPath)
	if !Enabled() {
		t.Fatal("expected Enabled()=true when corrupt vault file exists")
	}
	if !IsLocked(idx2) {
		t.Fatal("expected IsLocked()=true on corrupt vault config")
	}
	if _, err := CheckUnlocked(idx2); err == nil {
		t.Fatal("expected CheckUnlocked error on corrupt config")
	}
	if err := Lock(idx2, "unlock-branch-pass"); err == nil {
		t.Fatal("expected Lock error on corrupt config")
	}
	if err := Unlock(idx2, "unlock-branch-pass"); err == nil {
		t.Fatal("expected Unlock error on corrupt config")
	}

	// saveConfig error rollback branch in Init.
	t.Setenv(EnvVaultFile, filepath.Join(blockFile, "vault.json"))
	if _, err := Init(idx2, "unlock-branch-pass", 0); err == nil {
		t.Fatal("expected Init error when vault config parent is a file")
	}

	// Non-absolute home/XDG fallback branches.
	t.Setenv(EnvVaultFile, "")
	t.Setenv("DEJA_INDEX_DIR", "")
	t.Setenv("AppData", "relative-dir")
	t.Setenv("XDG_CONFIG_HOME", "relative-dir")
	t.Setenv("XDG_CACHE_HOME", "relative-dir")
	t.Setenv("HOME", "relative-home")
	if got := ConfigPath(); got != "" {
		t.Fatalf("ConfigPath with relative HOME = %q, want empty", got)
	}
	if got := DefaultIndexDir(); got != "" {
		t.Fatalf("DefaultIndexDir with relative HOME = %q, want empty", got)
	}
	if Enabled() {
		t.Fatal("expected Enabled()=false when ConfigPath is empty")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write boom")
}

type failAfterWriter struct{ left int }

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.left <= 0 {
		return 0, errors.New("write boom after N")
	}
	w.left--
	return len(p), nil
}

func TestLockSealsAndWipesPromptCacheAndUnlockRestores(t *testing.T) {
	indexDir, _ := withTestVaultEnv(t)
	if err := os.MkdirAll(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte("idx"), 0o600); err != nil {
		t.Fatal(err)
	}
	const pass = "correct-horse-passphrase"
	if _, err := Init(indexDir, pass, 0); err != nil {
		t.Fatalf("Init: %v", err)
	}

	pcDir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "deja-vu")
	if err := os.MkdirAll(filepath.Join(pcDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	opencodeFile := filepath.Join(pcDir, "opencode.json")
	nestedFile := filepath.Join(pcDir, "nested", "pi.json")
	const wantOpencode = `{"sessions":{"s1":{"digest":"SECRET_PROMPT_CANARY"}}}`
	const wantNested = `{"sessions":{"s2":{"digest":"NESTED_PROMPT_CANARY"}}}`
	if err := os.WriteFile(opencodeFile, []byte(wantOpencode), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte(wantNested), 0o600); err != nil {
		t.Fatal(err)
	}
	skipLink := filepath.Join(pcDir, "skip-link.json")
	_ = os.Symlink(opencodeFile, skipLink)

	// An out-of-cache SealTree must not wipe or touch XDG_CACHE_HOME/deja-vu.
	outsideRoot := t.TempDir()
	outsideIdx := filepath.Join(outsideRoot, "isolated", "index.db")
	if err := os.MkdirAll(outsideIdx, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideIdx, "records.bin"), []byte("out"), 0o600); err != nil {
		t.Fatal(err)
	}
	dek, err := CheckUnlocked(indexDir)
	if err != nil {
		t.Fatalf("CheckUnlocked: %v", err)
	}
	if err := SealTree(outsideIdx, dek); err != nil {
		t.Fatalf("SealTree(outside): %v", err)
	}
	if got, readErr := os.ReadFile(opencodeFile); readErr != nil || string(got) != wantOpencode {
		t.Fatalf("out-of-cache SealTree disturbed %s: got=%q err=%v", opencodeFile, got, readErr)
	}

	// Locking the active vault seals and wipes XDG_CACHE_HOME/deja-vu.
	if err := Lock(indexDir, ""); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if _, err := os.Stat(pcDir); !os.IsNotExist(err) {
		t.Fatalf("prompt cache dir %s still exists while locked (err=%v)", pcDir, err)
	}

	// Simulate an agent running while locked and writing poisoned empty digests.
	if err := os.MkdirAll(pcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	poisonFile := filepath.Join(pcDir, "poison.json")
	if err := os.WriteFile(poisonFile, []byte(`{"sessions":{"locked":{"digest":""}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opencodeFile, []byte(`{"sessions":{"s1":{"digest":""}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Unlock(indexDir, pass); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if _, err := os.Stat(poisonFile); !os.IsNotExist(err) {
		t.Fatalf("locked-era %s survived Unlock (err=%v)", poisonFile, err)
	}
	if got, err := os.ReadFile(opencodeFile); err != nil || string(got) != wantOpencode {
		t.Fatalf("restored %s = %q (%v), want %q", opencodeFile, got, err, wantOpencode)
	}
	if got, err := os.ReadFile(nestedFile); err != nil || string(got) != wantNested {
		t.Fatalf("restored %s = %q (%v), want %q", nestedFile, got, err, wantNested)
	}
	if _, err := os.Lstat(skipLink); !os.IsNotExist(err) {
		t.Fatalf("symlink %s was restored across Lock/Unlock (err=%v)", skipLink, err)
	}

	// DEJA_PROMPT_CACHE_FILE override outside cache root also round-trips through Lock/Unlock.
	overrideFile := filepath.Join(t.TempDir(), "custom-prompt-cache.json")
	t.Setenv("DEJA_PROMPT_CACHE_FILE", overrideFile)
	const wantOverride = `{"sessions":{"custom":{"digest":"OVERRIDE_CANARY"}}}`
	if err := os.WriteFile(overrideFile, []byte(wantOverride), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Lock(indexDir, ""); err != nil {
		t.Fatalf("Lock with override: %v", err)
	}
	if _, err := os.Stat(overrideFile); !os.IsNotExist(err) {
		t.Fatalf("override prompt cache %s still exists while locked (err=%v)", overrideFile, err)
	}
	if err := os.WriteFile(overrideFile, []byte(`{"sessions":{"locked":{"digest":""}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Unlock(indexDir, pass); err != nil {
		t.Fatalf("Unlock with override: %v", err)
	}
	if got, err := os.ReadFile(overrideFile); err != nil || string(got) != wantOverride {
		t.Fatalf("restored override %s = %q (%v), want %q", overrideFile, got, err, wantOverride)
	}
}

func TestPromptCacheHelpersAndPlaintextDetection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	wantRoot := filepath.Join(home, ".cache")
	if runtime.GOOS == "windows" {
		wantRoot = filepath.Join(home, "AppData", "Local")
	}
	if got := promptCacheRoot(); got != wantRoot {
		t.Fatalf("promptCacheRoot() = %q, want %q", got, wantRoot)
	}

	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("DEJA_PROMPT_CACHE_FILE", "")
	missingIdx := filepath.Join(cacheHome, "deja-vu-idx", "index.db")
	if hasPlaintextStore(missingIdx) {
		t.Fatalf("hasPlaintextStore(%q) = true with empty dirs, want false", missingIdx)
	}

	pcDir := filepath.Join(cacheHome, "deja-vu")
	if err := os.MkdirAll(pcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pcDir, "opencode.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !hasPlaintextStore(missingIdx) {
		t.Fatalf("hasPlaintextStore(%q) = false with prompt-cache file present, want true", missingIdx)
	}

	if err := os.RemoveAll(pcDir); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(t.TempDir(), "single-cache.json")
	t.Setenv("DEJA_PROMPT_CACHE_FILE", override)
	if err := os.WriteFile(override, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	absentIdx := filepath.Join(t.TempDir(), "absent", "index.db")
	if !hasPlaintextStore(absentIdx) {
		t.Fatalf("hasPlaintextStore(%q) = false with DEJA_PROMPT_CACHE_FILE present, want true", absentIdx)
	}
}

func TestLockRetryAfterInterruptedCleanupPreservesArchive(t *testing.T) {
	indexDir, _ := withTestVaultEnv(t)
	ClearCache()
	t.Cleanup(ClearCache)

	if mkErr := os.MkdirAll(indexDir, 0o700); mkErr != nil {
		t.Fatal(mkErr)
	}
	const wantRecords = "complete-records-payload"
	const wantManifest = `{"sentinel":"complete-index"}`
	const wantInjections = "{\"ts\":1}\n"
	if wErr := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte(wantRecords), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if wErr := os.WriteFile(filepath.Join(indexDir, "manifest.json"), []byte(wantManifest), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if wErr := os.WriteFile(indexDir+".injections.jsonl", []byte(wantInjections), 0o600); wErr != nil {
		t.Fatal(wErr)
	}

	const pass = "interrupt-cleanup-pass"
	if _, initErr := Init(indexDir, pass, 0); initErr != nil {
		t.Fatalf("Init: %v", initErr)
	}
	dek, dekErr := CheckUnlocked(indexDir)
	if dekErr != nil {
		t.Fatalf("CheckUnlocked: %v", dekErr)
	}
	defer clear(dek)

	origWipe := wipePlaintextStoreFn
	t.Cleanup(func() { wipePlaintextStoreFn = origWipe })
	wipePlaintextStoreFn = func(base string) {
		// Simulate interruption mid-cleanup: the index dir is gone, sidecar remains.
		wipeTree(base)
	}
	_ = SealTree(indexDir, dek)
	wipePlaintextStoreFn = origWipe

	if lockErr := Lock(indexDir, pass); lockErr != nil {
		t.Fatalf("retry Lock: %v", lockErr)
	}
	if hasPlaintextStore(indexDir) {
		t.Fatal("plaintext store still present after retry Lock")
	}
	if unlockErr := Unlock(indexDir, pass); unlockErr != nil {
		t.Fatalf("Unlock after retry Lock: %v", unlockErr)
	}

	if got, readErr := os.ReadFile(filepath.Join(indexDir, "records.bin")); readErr != nil || string(got) != wantRecords {
		t.Fatalf("records.bin = %q (%v), want %q", got, readErr, wantRecords)
	}
	if got, readErr := os.ReadFile(filepath.Join(indexDir, "manifest.json")); readErr != nil || string(got) != wantManifest {
		t.Fatalf("manifest.json = %q (%v), want %q", got, readErr, wantManifest)
	}
	if got, readErr := os.ReadFile(indexDir + ".injections.jsonl"); readErr != nil || string(got) != wantInjections {
		t.Fatalf("sidecar = %q (%v), want %q", got, readErr, wantInjections)
	}
	if _, pStatErr := os.Stat(sealPendingPath(indexDir)); !os.IsNotExist(pStatErr) {
		t.Fatalf("pending wipe marker left behind after Unlock: %v", pStatErr)
	}

	// Corrupt archive combined with a leftover .wiping marker must fail closed
	// rather than silently overwriting the damaged archive with partial plaintext.
	archPath := ArchivePath(indexDir)
	corruptData := []byte("corrupt")
	if wErr := os.WriteFile(archPath, corruptData, 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if wErr := os.WriteFile(sealPendingPath(indexDir), []byte("1\n"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if lockErr := Lock(indexDir, pass); lockErr == nil {
		t.Fatal("expected error when archive is corrupt during interrupted cleanup")
	}
	if got, readErr := os.ReadFile(archPath); readErr != nil || !bytes.Equal(got, corruptData) {
		t.Fatalf("archive overwritten on corrupt interrupted cleanup: %q (%v)", got, readErr)
	}

	// Without .wiping, a stale corrupt archive is replaced by Lock and unlocks intact.
	_ = os.Remove(sealPendingPath(indexDir))
	if lockErr := Lock(indexDir, pass); lockErr != nil {
		t.Fatalf("Lock replacing corrupt archive without .wiping: %v", lockErr)
	}
	if unlockErr := Unlock(indexDir, pass); unlockErr != nil {
		t.Fatalf("Unlock after replacing corrupt archive: %v", unlockErr)
	}
	if got, readErr := os.ReadFile(filepath.Join(indexDir, "records.bin")); readErr != nil || string(got) != wantRecords {
		t.Fatalf("records.bin = %q (%v), want %q", got, readErr, wantRecords)
	}
}

func TestLoadConfigAndEncryptExistingStripUTF8BOM(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	vaultPath := filepath.Join(home, "vault.json")
	t.Setenv(EnvVaultFile, vaultPath)
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv(EnvVaultKey, "")
	invalidateConfigCache()
	t.Cleanup(invalidateConfigCache)

	bom := []byte{0xEF, 0xBB, 0xBF}
	cfgJSON := `{"version":1,"kdf":"pbkdf2-sha256","salt":"c2FsdA==","iterations":600000,"wrapped_dek":"d3JhcA==","key_id":"kid-bom","key_backend":"passphrase","locked":false}` + "\n"
	if wErr := os.WriteFile(vaultPath, append(append([]byte(nil), bom...), cfgJSON...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}

	cfg, loadErr := LoadConfig()
	if loadErr != nil {
		t.Fatalf("LoadConfig with UTF-8 BOM: %v", loadErr)
	}
	if cfg.KeyID != "kid-bom" || cfg.WrappedDEK != "d3JhcA==" || cfg.Salt != "c2FsdA==" {
		t.Fatalf("LoadConfig = %+v", cfg)
	}

	dek := make([]byte, 32)
	for i := range dek {
		dek[i] = byte(i + 1)
	}

	// encryptExistingNotes must not double-encrypt a BOM-prefixed sealed line
	// and must strip the BOM before sealing a plaintext first line.
	notesPath := filepath.Join(home, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notesPath)
	sealed, sealErr := SealNoteLine(dek, []byte(`{"text":"already sealed"}`))
	if sealErr != nil {
		t.Fatal(sealErr)
	}
	if wErr := os.WriteFile(notesPath, append(append([]byte(nil), bom...), sealed+"\n"...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if encErr := encryptExistingNotes(dek); encErr != nil {
		t.Fatalf("encryptExistingNotes on sealed BOM file: %v", encErr)
	}
	gotSealed, readErr := os.ReadFile(notesPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	gotSealed = bytes.TrimSpace(gotSealed)
	if string(gotSealed) != sealed {
		t.Fatalf("already-sealed first line kept BOM or changed: got %q, want %q", gotSealed, sealed)
	}
	if openedBOM, openBOMErr := OpenNoteLine(dek, "\ufeff"+sealed); openBOMErr != nil || string(openedBOM) != `{"text":"already sealed"}` {
		t.Fatalf("OpenNoteLine with leading BOM = %q (%v)", openedBOM, openBOMErr)
	}

	plainLine := `{"text":"plain note"}`
	if wErr := os.WriteFile(notesPath, append(append([]byte(nil), bom...), plainLine+"\n"...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if encErr := encryptExistingNotes(dek); encErr != nil {
		t.Fatalf("encryptExistingNotes on plaintext BOM file: %v", encErr)
	}
	encNotes, readPlainErr := os.ReadFile(notesPath)
	if readPlainErr != nil {
		t.Fatal(readPlainErr)
	}
	opened, openErr := OpenNoteLine(dek, strings.TrimSpace(string(encNotes)))
	if openErr != nil {
		t.Fatalf("OpenNoteLine: %v", openErr)
	}
	if string(opened) != plainLine {
		t.Fatalf("opened note = %q, want %q", opened, plainLine)
	}

	// encryptExistingSnapshots must preserve and seal a BOM-prefixed first line.
	indexDir := filepath.Join(home, "idx")
	snapPath := indexDir + ".injections.jsonl"
	snapLine := `{"session":"s1","digest":"secret summary","terms":["a"]}` + "\n"
	if wErr := os.WriteFile(snapPath, append(append([]byte(nil), bom...), snapLine...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if encErr := encryptExistingSnapshots(indexDir, dek); encErr != nil {
		t.Fatalf("encryptExistingSnapshots with UTF-8 BOM: %v", encErr)
	}
	snapBytes, readSnapErr := os.ReadFile(snapPath)
	if readSnapErr != nil {
		t.Fatal(readSnapErr)
	}
	var rec map[string]any
	if unmErr := json.Unmarshal(bytes.TrimSpace(snapBytes), &rec); unmErr != nil {
		t.Fatalf("snapshot line dropped or invalid JSON (%q): %v", snapBytes, unmErr)
	}
	digestStr, _ := rec["digest"].(string)
	if !strings.HasPrefix(digestStr, NoteLinePrefix) {
		t.Fatalf("digest = %q, want %s prefix", digestStr, NoteLinePrefix)
	}
	plainDigest, openSnapErr := OpenSnapshot(dek, digestStr)
	if openSnapErr != nil || plainDigest != "secret summary" {
		t.Fatalf("OpenSnapshot = %q (%v), want secret summary", plainDigest, openSnapErr)
	}

	// encryptExistingSidecars must strip leading UTF-8 BOM on .hookseen without double-encrypting.
	hookseenPath := indexDir + ".hookseen"
	sealedHook, sealHookErr := SealLine(dek, DomainSidecar, []byte("seen-1"))
	if sealHookErr != nil {
		t.Fatal(sealHookErr)
	}
	if wErr := os.WriteFile(hookseenPath, append(append([]byte(nil), bom...), sealedHook+"\n"...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if encErr := encryptExistingSidecars(indexDir, dek); encErr != nil {
		t.Fatalf("encryptExistingSidecars on sealed BOM .hookseen: %v", encErr)
	}
	gotHook, readHookErr := os.ReadFile(hookseenPath)
	if readHookErr != nil {
		t.Fatal(readHookErr)
	}
	if string(bytes.TrimSpace(gotHook)) != sealedHook {
		t.Fatalf(".hookseen kept BOM or re-encrypted: got %q, want %q", gotHook, sealedHook)
	}
	if plainHook, openHookErr := OpenLine(dek, DomainSidecar, "\ufeff"+sealedHook); openHookErr != nil || string(plainHook) != "seen-1" {
		t.Fatalf("OpenLine sidecar with leading BOM = %q (%v)", plainHook, openHookErr)
	}
	sidecarCfg := `{"version":1,"kdf":"pbkdf2-sha256","salt":"c2FsdA==","iterations":600000,"wrapped_dek":"d3JhcA==","key_id":"` + keyIDFor(dek) + `","key_backend":"passphrase","locked":false}` + "\n"
	if wErr := os.WriteFile(vaultPath, append(append([]byte(nil), bom...), sidecarCfg...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	invalidateConfigCache()
	t.Setenv(EnvVaultKey, hex.EncodeToString(dek))
	if plainSidecar, wasEnc, openSidecarErr := OpenSidecarLine(indexDir, DomainSidecar, "\ufeff"+sealedHook); openSidecarErr != nil || !wasEnc || string(plainSidecar) != "seen-1" {
		t.Fatalf("OpenSidecarLine with leading BOM = %q, enc=%v (%v)", plainSidecar, wasEnc, openSidecarErr)
	}
	if wErr := os.WriteFile(hookseenPath, append(append([]byte(nil), bom...), "plain-hook\n"...), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if encErr := encryptExistingSidecars(indexDir, dek); encErr != nil {
		t.Fatalf("encryptExistingSidecars on plaintext BOM .hookseen: %v", encErr)
	}
	encHook, readEncHookErr := os.ReadFile(hookseenPath)
	if readEncHookErr != nil {
		t.Fatal(readEncHookErr)
	}
	if plainHook, openHookErr := OpenLine(dek, DomainSidecar, strings.TrimSpace(string(encHook))); openHookErr != nil || string(plainHook) != "plain-hook" {
		t.Fatalf("opened .hookseen = %q (%v), want plain-hook", plainHook, openHookErr)
	}
}
