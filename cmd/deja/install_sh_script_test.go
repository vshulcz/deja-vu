package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

type mockReleaseServer struct {
	server         *httptest.Server
	latestCalls    atomic.Int32
	apiLatestCalls atomic.Int32
}

type mockReleaseConfig struct {
	latestTag       string
	disableRedirect bool
	tags            map[string][]byte // tag -> tarball bytes
	corruptChecksum map[string]bool   // tag -> serve wrong sha256
}

func startMockReleaseServer(t *testing.T, cfg mockReleaseConfig) *mockReleaseServer {
	t.Helper()

	archiveOS, archiveArch := hostArchiveTarget(t)
	m := &mockReleaseServer{}

	mux := http.NewServeMux()
	mux.HandleFunc("/vshulcz/deja-vu/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		m.latestCalls.Add(1)
		if cfg.disableRedirect || cfg.latestTag == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.Redirect(w, r, "/vshulcz/deja-vu/releases/tag/"+cfg.latestTag, http.StatusFound)
	})
	mux.HandleFunc("/vshulcz/deja-vu/releases/tag/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/repos/vshulcz/deja-vu/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		m.apiLatestCalls.Add(1)
		if cfg.latestTag == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"tag_name":%q}`, cfg.latestTag)
	})
	mux.HandleFunc("/vshulcz/deja-vu/releases/download/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/vshulcz/deja-vu/releases/download/")
		tag, file, ok := strings.Cut(rest, "/")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		tarball, exists := cfg.tags[tag]
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		releaseVer := strings.TrimPrefix(tag, "v")
		wantArchive := fmt.Sprintf("deja-vu_%s_%s_%s.tar.gz", releaseVer, archiveOS, archiveArch)
		switch file {
		case wantArchive:
			w.Header().Set("Content-Type", "application/gzip")
			if _, err := w.Write(tarball); err != nil {
				t.Errorf("write tarball response: %v", err)
			}
		case "checksums.txt":
			sum := sha256.Sum256(tarball)
			digest := hex.EncodeToString(sum[:])
			if cfg.corruptChecksum[tag] {
				digest = strings.Repeat("0", 64)
			}
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprintf(w, "%s  %s\n", digest, wantArchive) //nolint:gosec // test server returns plain text checksums
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func hostArchiveTarget(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skipf("install.sh only supports darwin/linux, got %s", runtime.GOOS)
	}
	var arch string
	switch runtime.GOARCH {
	case "amd64", "arm64":
		arch = runtime.GOARCH
	default:
		t.Skipf("install.sh only supports amd64/arm64, got %s", runtime.GOARCH)
	}
	return runtime.GOOS, arch
}

func buildMockDejaTarball(t *testing.T, tag string) []byte {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\nprintf 'mock-deja %%s\\n' %q\n", tag)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: "deja",
		Mode: 0o755,
		Size: int64(len(script)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write([]byte(script)); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	return buf.Bytes()
}

func runInstallSh(t *testing.T, shellBin string, args []string, extraEnv map[string]string) (string, error) {
	t.Helper()
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatalf("resolve install.sh: %v", err)
	}
	cmdArgs := make([]string, 0, 1+len(args))
	cmdArgs = append(cmdArgs, scriptPath)
	cmdArgs = append(cmdArgs, args...)

	cmd := exec.CommandContext(t.Context(), shellBin, cmdArgs...)
	env := []string{
		"PATH=" + os.Getenv("PATH"),
	}
	for k, v := range extraEnv {
		if k == "PATH" {
			env[0] = "PATH=" + v
			continue
		}
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, runErr := cmd.CombinedOutput()
	return string(out), runErr
}

func assertInstalledBinaryRuns(t *testing.T, destDir, wantTag string) {
	t.Helper()
	binPath := filepath.Join(destDir, "deja")
	out, err := exec.CommandContext(t.Context(), binPath).CombinedOutput()
	if err != nil {
		t.Fatalf("run installed binary %s: %v\n%s", binPath, err, out)
	}
	want := "mock-deja " + wantTag
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("installed binary output = %q, want %q", got, want)
	}
}

func TestInstallShScriptLatestRedirectAndAPIFallback(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.99.0"
	tarball := buildMockDejaTarball(t, tag)

	t.Run("redirect_url_effective", func(t *testing.T) {
		mock := startMockReleaseServer(t, mockReleaseConfig{
			latestTag: tag,
			tags:      map[string][]byte{tag: tarball},
		})
		home := t.TempDir()
		destDir := filepath.Join(home, "bin")
		out, err := runInstallSh(t, "sh", nil, map[string]string{
			"HOME":                      home,
			"SHELL":                     "/bin/bash",
			"DEJA_INSTALL_DIR":          destDir,
			"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
			"DEJA_INSTALL_BASE_URL":     mock.server.URL,
			"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
		})
		if err != nil {
			t.Fatalf("install.sh failed: %v\n%s", err, out)
		}
		if mock.latestCalls.Load() != 1 {
			t.Fatalf("expected 1 redirect check, got %d", mock.latestCalls.Load())
		}
		if mock.apiLatestCalls.Load() != 0 {
			t.Fatalf("expected 0 API fallback calls when redirect succeeds, got %d", mock.apiLatestCalls.Load())
		}
		assertInstalledBinaryRuns(t, destDir, tag)
	})

	t.Run("api_fallback", func(t *testing.T) {
		mock := startMockReleaseServer(t, mockReleaseConfig{
			latestTag:       tag,
			disableRedirect: true,
			tags:            map[string][]byte{tag: tarball},
		})
		home := t.TempDir()
		destDir := filepath.Join(home, "bin")
		out, err := runInstallSh(t, "sh", nil, map[string]string{
			"HOME":                      home,
			"SHELL":                     "/bin/bash",
			"DEJA_INSTALL_DIR":          destDir,
			"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
			"DEJA_INSTALL_BASE_URL":     mock.server.URL,
			"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
		})
		if err != nil {
			t.Fatalf("install.sh failed: %v\n%s", err, out)
		}
		if mock.apiLatestCalls.Load() != 1 {
			t.Fatalf("expected 1 API fallback call, got %d", mock.apiLatestCalls.Load())
		}
		assertInstalledBinaryRuns(t, destDir, tag)
	})
}

func TestInstallShScriptInstallAutoRunsInstalledBinary(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.99.0"
	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag: tag,
		tags:      map[string][]byte{tag: buildMockDejaTarball(t, tag)},
	})
	home := t.TempDir()
	out, err := runInstallSh(t, "sh", []string{"--install-auto"}, map[string]string{
		"HOME":                  home,
		"SHELL":                 "/bin/sh",
		"DEJA_INSTALL_DIR":      filepath.Join(home, "custom $ bin"),
		"DEJA_INSTALL_TMPDIR":   filepath.Join(t.TempDir(), "stage"),
		"DEJA_INSTALL_BASE_URL": mock.server.URL,
	})
	if err != nil {
		t.Fatalf("install.sh failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "mock-deja "+tag+"\n") {
		t.Fatalf("install.sh did not run the installed binary:\n%s", out)
	}
}

func TestInstallShScriptVersionPinning(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag: "v0.99.9",
		tags: map[string][]byte{
			"v0.25.1": buildMockDejaTarball(t, "v0.25.1"),
			"v0.25.2": buildMockDejaTarball(t, "v0.25.2"),
			"v0.25.3": buildMockDejaTarball(t, "v0.25.3"),
		},
	})

	cases := []struct {
		name    string
		args    []string
		envVer  string
		wantTag string
	}{
		{name: "flag_without_v_prefix", args: []string{"--version", "0.25.1"}, wantTag: "v0.25.1"},
		{name: "flag_equals_with_v_prefix", args: []string{"--version=v0.25.2"}, wantTag: "v0.25.2"},
		{name: "env_var", envVer: "0.25.3", wantTag: "v0.25.3"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			destDir := filepath.Join(home, "bin")
			env := map[string]string{
				"HOME":                      home,
				"SHELL":                     "/bin/bash",
				"DEJA_INSTALL_DIR":          destDir,
				"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
				"DEJA_INSTALL_BASE_URL":     mock.server.URL,
				"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
			}
			if tc.envVer != "" {
				env["DEJA_INSTALL_VERSION"] = tc.envVer
			}
			out, err := runInstallSh(t, "sh", tc.args, env)
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			if !strings.Contains(out, "installed deja "+tc.wantTag) {
				t.Fatalf("expected output to report %s, got:\n%s", tc.wantTag, out)
			}
			assertInstalledBinaryRuns(t, destDir, tc.wantTag)
		})
	}

	if mock.latestCalls.Load() != 0 || mock.apiLatestCalls.Load() != 0 {
		t.Fatalf("pinned version installs must not query latest endpoints (latest=%d, api=%d)",
			mock.latestCalls.Load(), mock.apiLatestCalls.Load())
	}
}

func TestInstallShScriptChecksumMismatchRejected(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.25.5"
	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag:       tag,
		tags:            map[string][]byte{tag: buildMockDejaTarball(t, tag)},
		corruptChecksum: map[string]bool{tag: true},
	})

	home := t.TempDir()
	destDir := filepath.Join(home, "bin")
	out, err := runInstallSh(t, "sh", []string{"--version", tag}, map[string]string{
		"HOME":                      home,
		"SHELL":                     "/bin/bash",
		"DEJA_INSTALL_DIR":          destDir,
		"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
		"DEJA_INSTALL_BASE_URL":     mock.server.URL,
		"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
	})
	if err == nil {
		t.Fatalf("expected checksum mismatch to fail, got success:\n%s", out)
	}
	if !strings.Contains(out, "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(destDir, "deja")); statErr == nil {
		t.Fatalf("binary must not be installed when checksum verification fails")
	}
}

func TestInstallShScriptNonTTYCI(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.25.5"
	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag: tag,
		tags:      map[string][]byte{tag: buildMockDejaTarball(t, tag)},
	})

	cases := []struct {
		name      string
		shellEnv  string
		customXDG bool
		wantRC    func(home, xdg string) string
		wantLine  func(destDir string) string
		forbid    string
	}{
		{
			name:     "bash",
			shellEnv: "/bin/bash",
			wantRC:   func(home, _ string) string { return filepath.Join(home, ".bashrc") },
			wantLine: func(destDir string) string { return `export PATH="` + destDir + `:$PATH"` },
		},
		{
			name:     "zsh",
			shellEnv: "/bin/zsh",
			wantRC:   func(home, _ string) string { return filepath.Join(home, ".zshrc") },
			wantLine: func(destDir string) string { return `export PATH="` + destDir + `:$PATH"` },
		},
		{
			name:     "fish_default_xdg",
			shellEnv: "/usr/local/bin/fish",
			wantRC:   func(home, _ string) string { return filepath.Join(home, ".config", "fish", "config.fish") },
			wantLine: func(destDir string) string { return `fish_add_path "` + destDir + `"` },
			forbid:   "export PATH=",
		},
		{
			name:      "fish_custom_xdg",
			shellEnv:  "/opt/homebrew/bin/fish",
			customXDG: true,
			wantRC:    func(_, xdg string) string { return filepath.Join(xdg, "fish", "config.fish") },
			wantLine:  func(destDir string) string { return `fish_add_path "` + destDir + `"` },
			forbid:    "export PATH=",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			xdg := filepath.Join(t.TempDir(), "xdg")
			destDir := filepath.Join(home, "custom-bin")
			env := map[string]string{
				"HOME":                      home,
				"SHELL":                     tc.shellEnv,
				"DEJA_INSTALL_DIR":          destDir,
				"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
				"DEJA_INSTALL_BASE_URL":     mock.server.URL,
				"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
			}
			if tc.customXDG {
				env["XDG_CONFIG_HOME"] = xdg
			}

			out, err := runInstallSh(t, "sh", []string{"--version", tag}, env)
			if err != nil {
				t.Fatalf("install.sh failed in non-TTY CI mode: %v\n%s", err, out)
			}
			wantRC := tc.wantRC(home, xdg)
			wantLine := tc.wantLine(destDir)
			if !strings.Contains(out, "ACTION REQUIRED: add this line to "+wantRC+":") {
				t.Fatalf("missing ACTION REQUIRED for %s:\n%s", wantRC, out)
			}
			if !strings.Contains(out, wantLine) {
				t.Fatalf("missing expected PATH line %q:\n%s", wantLine, out)
			}
			if tc.forbid != "" && strings.Contains(out, tc.forbid) {
				t.Fatalf("output for %s must not contain %q:\n%s", tc.name, tc.forbid, out)
			}
			if _, statErr := os.Stat(wantRC); statErr == nil {
				t.Fatalf("non-TTY mode without --yes must not create %s", wantRC)
			}
		})
	}
}

func TestInstallShScriptIdempotentShellRCSetup(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.25.5"
	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag: tag,
		tags:      map[string][]byte{tag: buildMockDejaTarball(t, tag)},
	})

	cases := []struct {
		name      string
		shellEnv  string
		customXDG bool
		wantRC    func(home, xdg string) string
		wantLine  func(destDir string) string
		forbid    string
	}{
		{
			name:     "bash",
			shellEnv: "/bin/bash",
			wantRC:   func(home, _ string) string { return filepath.Join(home, ".bashrc") },
			wantLine: func(destDir string) string { return `export PATH="` + destDir + `:$PATH"` },
		},
		{
			name:     "zsh",
			shellEnv: "/bin/zsh",
			wantRC:   func(home, _ string) string { return filepath.Join(home, ".zshrc") },
			wantLine: func(destDir string) string { return `export PATH="` + destDir + `:$PATH"` },
		},
		{
			name:     "fish_default",
			shellEnv: "/usr/bin/fish",
			wantRC:   func(home, _ string) string { return filepath.Join(home, ".config", "fish", "config.fish") },
			wantLine: func(destDir string) string { return `fish_add_path "` + destDir + `"` },
			forbid:   "export PATH=",
		},
		{
			name:      "fish_xdg",
			shellEnv:  "/opt/homebrew/bin/fish",
			customXDG: true,
			wantRC:    func(_, xdg string) string { return filepath.Join(xdg, "fish", "config.fish") },
			wantLine:  func(destDir string) string { return `fish_add_path "` + destDir + `"` },
			forbid:    "export PATH=",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			xdg := filepath.Join(t.TempDir(), "xdg-config")
			destDir := filepath.Join(home, "local bin")
			wantRC := tc.wantRC(home, xdg)
			wantLine := tc.wantLine(destDir)

			runOnce := func(stageName string) string {
				t.Helper()
				env := map[string]string{
					"HOME":                      home,
					"SHELL":                     tc.shellEnv,
					"DEJA_INSTALL_DIR":          destDir,
					"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), stageName),
					"DEJA_INSTALL_BASE_URL":     mock.server.URL,
					"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
				}
				if tc.customXDG {
					env["XDG_CONFIG_HOME"] = xdg
				}
				out, err := runInstallSh(t, "sh", []string{"--yes", "--version", tag}, env)
				if err != nil {
					t.Fatalf("install.sh --yes failed (%s): %v\n%s", stageName, err, out)
				}
				return out
			}

			firstOut := runOnce("run1")
			if !strings.Contains(firstOut, "updated "+wantRC) {
				t.Fatalf("first run should update %s:\n%s", wantRC, firstOut)
			}

			secondOut := runOnce("run2")
			if !strings.Contains(secondOut, "already configured in "+wantRC) {
				t.Fatalf("second run should recognize existing line in %s:\n%s", wantRC, secondOut)
			}

			raw, err := os.ReadFile(wantRC)
			if err != nil {
				t.Fatalf("read rc file %s: %v", wantRC, err)
			}
			content := string(raw)
			if got := strings.Count(content, wantLine); got != 1 {
				t.Fatalf("rc file %s has %d occurrences of %q, want 1:\n%s", wantRC, got, wantLine, content)
			}
			if tc.forbid != "" && strings.Contains(content, tc.forbid) {
				t.Fatalf("rc file %s must not contain %q:\n%s", wantRC, tc.forbid, content)
			}
		})
	}
}

func TestInstallShScriptUnsupportedOSFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh targets POSIX shells on darwin/linux")
	}

	fakeBin := t.TempDir()
	fakeUname := filepath.Join(fakeBin, "uname")
	if err := os.WriteFile(fakeUname, []byte("#!/bin/sh\necho FreeBSD\n"), 0o755); err != nil {
		t.Fatalf("write fake uname: %v", err)
	}

	out, err := runInstallSh(t, "sh", nil, map[string]string{
		"HOME": t.TempDir(),
		"PATH": fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
	})
	if err == nil {
		t.Fatalf("expected unsupported OS to fail, got success:\n%s", out)
	}
	if !strings.Contains(out, "unsupported OS: freebsd") {
		t.Fatalf("expected unsupported OS error, got:\n%s", out)
	}
}

func TestInstallShScriptPOSIXShellCompatibility(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.25.5"
	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag: tag,
		tags:      map[string][]byte{tag: buildMockDejaTarball(t, tag)},
	})

	for _, shellName := range []string{"sh", "dash", "bash"} {
		shellPath, err := exec.LookPath(shellName)
		if err != nil {
			continue
		}
		t.Run(shellName, func(t *testing.T) {
			home := t.TempDir()
			destDir := filepath.Join(home, "bin")
			out, runErr := runInstallSh(t, shellPath, []string{"--yes", "--version", tag}, map[string]string{
				"HOME":                      home,
				"SHELL":                     "/usr/bin/fish",
				"DEJA_INSTALL_DIR":          destDir,
				"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
				"DEJA_INSTALL_BASE_URL":     mock.server.URL,
				"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
			})
			if runErr != nil {
				t.Fatalf("%s install.sh failed: %v\n%s", shellName, runErr, out)
			}
			assertInstalledBinaryRuns(t, destDir, tag)
		})
	}
}

func TestInstallShScriptPreservesExistingTmpDirContents(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.25.6"
	tarball := buildMockDejaTarball(t, tag)

	for _, tc := range []struct {
		name            string
		corruptChecksum bool
		wantErr         bool
	}{
		{name: "success", corruptChecksum: false, wantErr: false},
		{name: "checksum_failure", corruptChecksum: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := mockReleaseConfig{
				latestTag: tag,
				tags:      map[string][]byte{tag: tarball},
			}
			if tc.corruptChecksum {
				cfg.corruptChecksum = map[string]bool{tag: true}
			}
			mock := startMockReleaseServer(t, cfg)
			callerTmp := t.TempDir()
			keepPath := filepath.Join(callerTmp, "keep.txt")
			if err := os.WriteFile(keepPath, []byte("preserve me"), 0o600); err != nil {
				t.Fatalf("write sentinel: %v", err)
			}
			home := t.TempDir()
			destDir := filepath.Join(home, "bin")
			out, runErr := runInstallSh(t, "sh", []string{"--version", tag}, map[string]string{
				"HOME":                      home,
				"SHELL":                     "/bin/bash",
				"DEJA_INSTALL_DIR":          destDir,
				"DEJA_INSTALL_TMPDIR":       callerTmp,
				"DEJA_INSTALL_BASE_URL":     mock.server.URL,
				"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
			})
			if tc.wantErr && runErr == nil {
				t.Fatalf("expected failure, got success:\n%s", out)
			}
			if !tc.wantErr && runErr != nil {
				t.Fatalf("install.sh failed: %v\n%s", runErr, out)
			}
			got, readErr := os.ReadFile(keepPath)
			if readErr != nil {
				t.Fatalf("caller DEJA_INSTALL_TMPDIR sentinel removed: %v", readErr)
			}
			if string(got) != "preserve me" {
				t.Fatalf("sentinel content = %q, want %q", string(got), "preserve me")
			}
			entries, err := os.ReadDir(callerTmp)
			if err != nil {
				t.Fatalf("read caller tmpdir: %v", err)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), "deja-install.") {
					t.Fatalf("leftover staging directory %q in caller tmpdir", e.Name())
				}
			}
		})
	}
}

func TestInstallShScriptEscapesShellMetacharactersInRCLine(t *testing.T) {
	hostArchiveTarget(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	const tag = "v0.25.6"
	mock := startMockReleaseServer(t, mockReleaseConfig{
		latestTag: tag,
		tags:      map[string][]byte{tag: buildMockDejaTarball(t, tag)},
	})

	cases := []struct {
		name     string
		shellEnv string
		wantRC   func(home string) string
		wantLine func(escaped string) string
		verifySh bool
	}{
		{
			name:     "bash",
			shellEnv: "/bin/bash",
			wantRC:   func(home string) string { return filepath.Join(home, ".bashrc") },
			wantLine: func(escaped string) string { return `export PATH="` + escaped + `:$PATH"` },
			verifySh: true,
		},
		{
			name:     "fish",
			shellEnv: "/usr/bin/fish",
			wantRC:   func(home string) string { return filepath.Join(home, ".config", "fish", "config.fish") },
			wantLine: func(escaped string) string { return `fish_add_path "` + escaped + `"` },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			destDir := filepath.Join(home, "custom $bin")
			escaped := strings.ReplaceAll(destDir, "$", `\$`)
			out, err := runInstallSh(t, "sh", []string{"--yes", "--version", tag}, map[string]string{
				"HOME":                      home,
				"SHELL":                     tc.shellEnv,
				"DEJA_INSTALL_DIR":          destDir,
				"DEJA_INSTALL_TMPDIR":       filepath.Join(t.TempDir(), "stage"),
				"DEJA_INSTALL_BASE_URL":     mock.server.URL,
				"DEJA_INSTALL_API_BASE_URL": mock.server.URL,
			})
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			rcPath := tc.wantRC(home)
			raw, readErr := os.ReadFile(rcPath)
			if readErr != nil {
				t.Fatalf("read %s: %v", rcPath, readErr)
			}
			wantLine := tc.wantLine(escaped)
			if !strings.Contains(string(raw), wantLine) {
				t.Fatalf("rc file %s = %q, want line containing %q", rcPath, string(raw), wantLine)
			}
			if tc.verifySh {
				cmd := exec.CommandContext(t.Context(), "sh", "-c", `. "$1"; printf "%s" "$PATH"`, "sh", rcPath)
				cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home}
				pathOut, pathErr := cmd.CombinedOutput()
				if pathErr != nil {
					t.Fatalf("source %s: %v\n%s", rcPath, pathErr, pathOut)
				}
				if !strings.Contains(string(pathOut), destDir) {
					t.Fatalf("sourced PATH = %q, want literal %q", string(pathOut), destDir)
				}
			}
		})
	}
}
