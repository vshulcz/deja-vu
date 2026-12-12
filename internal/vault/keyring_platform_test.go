package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

const platformKeyID = "0123456789abcdef"

// isolateKeyringEnv keeps the platform tests away from the contributor's real
// keyring state and DPAPI directory.
func isolateKeyringEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("DEJA_VAULT_BACKEND", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	return home
}

func TestKeyringCommandPlatformArguments(t *testing.T) {
	isolateKeyringEnv(t)
	const secret = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

	tests := []struct {
		goos, op  string
		wantBin   string
		wantArgs  []string
		wantStdin string
	}{
		{"darwin", "set", "/usr/bin/security", []string{"add-generic-password", "-U", "-s", keyringService, "-a", platformKeyID, "-w", secret}, ""},
		{"darwin", "get", "/usr/bin/security", []string{"find-generic-password", "-s", keyringService, "-a", platformKeyID, "-w"}, ""},
		{"darwin", "delete", "/usr/bin/security", []string{"delete-generic-password", "-s", keyringService, "-a", platformKeyID}, ""},
		{"linux", "set", "secret-tool", []string{"store", "--label=deja-vu vault", "service", keyringService, "account", platformKeyID}, secret},
		{"linux", "get", "secret-tool", []string{"lookup", "service", keyringService, "account", platformKeyID}, ""},
		{"linux", "delete", "secret-tool", []string{"clear", "service", keyringService, "account", platformKeyID}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.goos+"/"+tc.op, func(t *testing.T) {
			bin, args, stdin, _, err := keyringCommand(tc.goos, tc.op, platformKeyID, secret)
			if err != nil {
				t.Fatalf("keyringCommand: %v", err)
			}
			if bin != tc.wantBin {
				t.Fatalf("bin = %q, want %q", bin, tc.wantBin)
			}
			if !slices.Equal(args, tc.wantArgs) {
				t.Fatalf("args = %q, want %q", args, tc.wantArgs)
			}
			if stdin != tc.wantStdin {
				t.Fatalf("stdin = %q, want %q", stdin, tc.wantStdin)
			}
		})
	}

	t.Run("linux/bus-from-socket", func(t *testing.T) {
		// Without DBUS_SESSION_BUS_ADDRESS the command gets the address from a
		// discovered socket, or nothing at all; it never invents one.
		_, _, _, extraEnv, err := keyringCommand("linux", "get", platformKeyID, "")
		if err != nil {
			t.Fatalf("keyringCommand linux get: %v", err)
		}
		for _, kv := range extraEnv {
			if !strings.HasPrefix(kv, "DBUS_SESSION_BUS_ADDRESS=unix:path=") {
				t.Fatalf("unexpected extraEnv entry %q", kv)
			}
		}
	})

	t.Run("unsupported", func(t *testing.T) {
		for _, tc := range []struct{ goos, op string }{{"plan9", "get"}, {"freebsd", "set"}, {"darwin", "rotate"}, {"linux", ""}} {
			if _, _, _, _, err := keyringCommand(tc.goos, tc.op, platformKeyID, secret); err == nil {
				t.Errorf("keyringCommand(%s, %q) succeeded", tc.goos, tc.op)
			}
		}
	})
}

func TestWindowsDPAPIScripts(t *testing.T) {
	home := isolateKeyringEnv(t)
	secret := strings.Repeat("0f1e2d3c", 8) // a hex DEK, as Set hands it over
	wantPath := filepath.Join(home, "AppData", "Local", "deja", "vault-"+platformKeyID+".dpapi")

	bin, args, stdin, extraEnv, err := keyringCommand("windows", "set", platformKeyID, secret)
	if err != nil {
		t.Fatalf("keyringCommand windows set: %v", err)
	}
	if bin != "powershell" {
		t.Fatalf("set bin = %q, want powershell", bin)
	}
	if !slices.Equal(args[:3], []string{"-NoProfile", "-NonInteractive", "-Command"}) || len(args) != 4 {
		t.Fatalf("set args = %q", args)
	}
	if stdin != secret+"\n" {
		t.Fatalf("set stdin = %q, want the secret on its own line", stdin)
	}
	for _, a := range args {
		if strings.Contains(a, secret) {
			t.Fatalf("set argv carries the plaintext secret: %q", a)
		}
	}
	if !slices.Contains(extraEnv, "DEJA_DPAPI_PATH="+wantPath) {
		t.Fatalf("set extraEnv = %q, want DEJA_DPAPI_PATH=%s", extraEnv, wantPath)
	}
	if !strings.Contains(args[3], "[Console]::In.ReadLine()") || !strings.Contains(args[3], "ConvertFrom-SecureString") {
		t.Fatalf("set script does not read the secret from stdin and protect it: %q", args[3])
	}
	if fi, statErr := os.Stat(filepath.Dir(wantPath)); statErr != nil || !fi.IsDir() {
		t.Fatalf("set did not create the DPAPI directory %s: %v", filepath.Dir(wantPath), statErr)
	}

	bin, args, stdin, extraEnv, err = keyringCommand("windows", "get", platformKeyID, "")
	if err != nil {
		t.Fatalf("keyringCommand windows get: %v", err)
	}
	if bin != "powershell" || len(args) != 4 || stdin != "" {
		t.Fatalf("get command = %q %q stdin=%q", bin, args, stdin)
	}
	if !slices.Contains(extraEnv, "DEJA_DPAPI_PATH="+wantPath) {
		t.Fatalf("get extraEnv = %q, want DEJA_DPAPI_PATH=%s", extraEnv, wantPath)
	}
	script := args[3]
	for _, want := range []string{
		"SecureStringToBSTR",
		"PtrToStringAuto($bstr)",
		"try {",
		"finally {",
		"ZeroFreeBSTR($bstr)",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("get script lacks %q:\n%s", want, script)
		}
	}
	if strings.Index(script, "SecureStringToBSTR") > strings.Index(script, "finally") {
		t.Fatalf("BSTR is allocated outside the try block that frees it:\n%s", script)
	}
	if strings.Contains(script, "PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR") {
		t.Fatalf("get script passes the BSTR straight into PtrToStringAuto, so it can never be freed:\n%s", script)
	}

	bin, args, stdin, extraEnv, err = keyringCommand("windows", "delete", platformKeyID, "")
	if err != nil || bin != "" || args != nil || stdin != "" {
		t.Fatalf("windows delete = %q %q %q err=%v; want no command", bin, args, stdin, err)
	}
	if !slices.Contains(extraEnv, "DEJA_DPAPI_PATH="+wantPath) {
		t.Fatalf("delete extraEnv = %q", extraEnv)
	}
}

func TestDPAPIPathAndDeleteOSKeyring(t *testing.T) {
	home := isolateKeyringEnv(t)

	got, err := dpapiPath(platformKeyID)
	if err != nil {
		t.Fatalf("dpapiPath: %v", err)
	}
	want := filepath.Join(home, "AppData", "Local", "deja", "vault-"+platformKeyID+".dpapi")
	if got != want {
		t.Fatalf("dpapiPath = %q, want %q", got, want)
	}

	t.Setenv("LOCALAPPDATA", "")
	fallback, err := dpapiPath(platformKeyID)
	if err != nil {
		// os.UserConfigDir needs a platform variable this test may have blanked.
		t.Logf("dpapiPath without LOCALAPPDATA: %v", err)
	} else if filepath.Base(fallback) != "vault-"+platformKeyID+".dpapi" {
		t.Fatalf("fallback dpapiPath = %q", fallback)
	}
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))

	if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := deleteOSKeyring("windows", platformKeyID); err != nil {
		t.Fatalf("deleteOSKeyring windows: %v", err)
	}
	if _, statErr := os.Stat(want); !os.IsNotExist(statErr) {
		t.Fatalf("DPAPI file still present after delete: %v", statErr)
	}
	if err := deleteOSKeyring("windows", platformKeyID); err != nil {
		t.Fatalf("deleteOSKeyring windows second call must be idempotent: %v", err)
	}
	if err := deleteOSKeyring("windows", "not-a-key-id"); err != nil {
		t.Fatalf("deleteOSKeyring with invalid key id should be a no-op: %v", err)
	}

	orig := execKeyringFn
	t.Cleanup(func() { execKeyringFn = orig })
	var calls [][]string
	execKeyringFn = func(bin string, args []string, _ string, _ []string) ([]byte, error) {
		calls = append(calls, append([]string{bin}, args...))
		return nil, nil
	}
	for _, goos := range []string{"darwin", "linux"} {
		if err := deleteOSKeyring(goos, platformKeyID); err != nil {
			t.Fatalf("deleteOSKeyring(%s): %v", goos, err)
		}
	}
	if len(calls) != 2 || calls[0][0] != "/usr/bin/security" || calls[1][0] != "secret-tool" {
		t.Fatalf("delete commands = %q", calls)
	}
	if err := deleteOSKeyring("plan9", platformKeyID); err == nil {
		t.Fatal("deleteOSKeyring on an unsupported OS succeeded")
	}

	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	calls = nil
	if err := deleteOSKeyring("darwin", platformKeyID); err != nil || len(calls) != 0 {
		t.Fatalf("passphrase backend must skip the OS keyring: err=%v calls=%q", err, calls)
	}
}

func TestKeyringAvailableFor(t *testing.T) {
	isolateKeyringEnv(t)
	found := func(string) (string, error) { return "/bin/tool", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }

	tests := []struct {
		name     string
		goos     string
		lookPath func(string) (string, error)
		bus      string
		want     bool
	}{
		{"darwin with security", "darwin", found, "", true},
		{"darwin without security", "darwin", missing, "", false},
		{"linux without secret-tool", "linux", missing, "unix:path=/run/user/1000/bus", false},
		{"linux with tool and bus", "linux", found, "unix:path=/run/user/1000/bus", true},
		{"windows never probes", "windows", missing, "", true},
		{"unknown OS", "plan9", found, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", tc.bus)
			if got := keyringAvailableFor(tc.goos, tc.lookPath); got != tc.want {
				t.Fatalf("keyringAvailableFor(%s) = %v, want %v", tc.goos, got, tc.want)
			}
		})
	}

	t.Run("linux without bus", func(t *testing.T) {
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		if runtime.GOOS == "linux" {
			t.Skip("a real /run/user/<uid>/bus may exist on the host")
		}
		if keyringAvailableFor("linux", found) {
			t.Fatal("keyringAvailableFor(linux) returned true with no session bus")
		}
	})
}

func TestOSKeyringGetReportsCommandDiagnostics(t *testing.T) {
	isolateKeyringEnv(t)
	orig := execKeyringFn
	t.Cleanup(func() { execKeyringFn = orig })

	failure := errors.New("exit status 1")
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte("ConvertTo-SecureString : Key not valid for use in specified state.\r\n"), failure
	}

	_, err := osKeyring{}.Get(platformKeyID)
	if err == nil {
		t.Fatal("Get with a failing command succeeded")
	}
	if !errors.Is(err, failure) {
		t.Fatalf("Get error %v does not wrap the exec error", err)
	}
	for _, want := range []string{keyringBackendName(runtime.GOOS), "get", "Key not valid for use in specified state."} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Get error %q lacks %q", err.Error(), want)
		}
	}
	if strings.HasSuffix(err.Error(), "\n)") || strings.Contains(err.Error(), "\r") {
		t.Fatalf("Get error keeps trailing whitespace from the tool: %q", err.Error())
	}

	if setErr := (osKeyring{}).Set(platformKeyID, bytes.Repeat([]byte{7}, 32)); setErr == nil || !strings.Contains(setErr.Error(), "Key not valid") {
		t.Fatalf("Set error = %v, want the command diagnostic", setErr)
	}

	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return nil, failure
	}
	_, err = osKeyring{}.Get(platformKeyID)
	if err == nil || strings.Contains(err.Error(), "(") {
		t.Fatalf("Get error with silent tool = %v, want no empty parenthesis", err)
	}

	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return bytes.Repeat([]byte("x"), 2000), failure
	}
	_, err = osKeyring{}.Get(platformKeyID)
	if err == nil || len(err.Error()) > 700 || !strings.Contains(err.Error(), "...") {
		t.Fatalf("Get error with a chatty tool is not truncated: len=%d", len(err.Error()))
	}

	// Multi-byte stderr: the 512-byte cut must land on a rune boundary.
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte("a" + strings.Repeat("\u0436", 300)), failure
	}
	_, err = osKeyring{}.Get(platformKeyID)
	if err == nil {
		t.Fatal("Get with multi-byte diagnostics succeeded")
	}
	if !utf8.ValidString(err.Error()) {
		t.Fatalf("Get error truncated inside a rune: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "...") || strings.Count(err.Error(), "\u0436") != 255 {
		t.Fatalf("Get error = %q, want 255 whole runes before the ellipsis", err.Error())
	}
}

func TestDeleteOSKeyringReportsCommandDiagnostics(t *testing.T) {
	isolateKeyringEnv(t)
	orig := execKeyringFn
	t.Cleanup(func() { execKeyringFn = orig })

	failure := errors.New("exit status 44")
	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return []byte("security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.\n"), failure
	}
	for _, goos := range []string{"darwin", "linux"} {
		err := deleteOSKeyring(goos, platformKeyID)
		if err == nil {
			t.Fatalf("deleteOSKeyring(%s) with a failing command succeeded", goos)
		}
		if !errors.Is(err, failure) {
			t.Fatalf("deleteOSKeyring(%s) error %v does not wrap the exec error", goos, err)
		}
		for _, want := range []string{keyringBackendName(goos), "delete", "could not be found in the keychain."} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("deleteOSKeyring(%s) error %q lacks %q", goos, err.Error(), want)
			}
		}
		if strings.HasSuffix(err.Error(), "\n)") {
			t.Fatalf("deleteOSKeyring(%s) error keeps trailing whitespace: %q", goos, err.Error())
		}
	}

	execKeyringFn = func(_ string, _ []string, _ string, _ []string) ([]byte, error) {
		return nil, failure
	}
	err := deleteOSKeyring("linux", platformKeyID)
	if err == nil || strings.Contains(err.Error(), "(") {
		t.Fatalf("deleteOSKeyring error with silent tool = %v, want no empty parenthesis", err)
	}
}

// TestOSKeyringLiveRoundTrip talks to the real credential store. It is opt-in
// because it needs an unlocked keychain, a session bus with a secret service,
// or Windows DPAPI, and it leaves nothing behind. The switch deliberately
// has no DEJA_ prefix: testenv.Main scrubs every DEJA_* variable before the
// tests run.
func TestOSKeyringLiveRoundTrip(t *testing.T) {
	if os.Getenv("VAULT_LIVE_KEYRING_TEST") == "" {
		t.Skip("set VAULT_LIVE_KEYRING_TEST=1 to exercise the real OS keyring")
	}
	t.Setenv("DEJA_VAULT_BACKEND", "")
	if runtime.GOOS == "windows" {
		// DPAPI blobs live under LOCALAPPDATA; keep the test's one in a temp dir.
		t.Setenv("LOCALAPPDATA", t.TempDir())
	}
	if !KeyringAvailable() {
		t.Skipf("no OS keyring available on %s", runtime.GOOS)
	}

	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	keyID := hex.EncodeToString(raw[:])
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		t.Fatal(err)
	}

	kr := osKeyring{}
	if err := kr.Set(keyID, dek); err != nil {
		t.Fatalf("Set: %v", err)
	}
	t.Cleanup(func() {
		if err := kr.Delete(keyID); err != nil {
			t.Errorf("Delete: %v", err)
		}
	})
	got, err := kr.Get(keyID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got, dek) {
		t.Fatalf("Get returned %x, want %x", got, dek)
	}
	if err := kr.Delete(keyID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := kr.Get(keyID); err == nil {
		t.Fatal("Get after Delete still returns the key")
	}
}
