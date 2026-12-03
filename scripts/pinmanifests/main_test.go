package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const sample = `aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111  deja-vu_1.2.3_windows_amd64.zip
bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222  deja-vu_1.2.3_windows_arm64.zip
cccc3333cccc3333cccc3333cccc3333cccc3333cccc3333cccc3333cccc3333  deja-vu_1.2.3_linux_amd64.tar.gz
`

// A manifest with one stale hash installs a mismatched binary for half the
// users and passes every other check we have, so a missing checksum has to stop
// the run rather than leave the old value in place.
func TestParseRefusesAnIncompleteChecksumFile(t *testing.T) {
	p, err := parse("1.2.3", sample)
	if err != nil {
		t.Fatal(err)
	}
	if p.amd64 != "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111" {
		t.Fatalf("amd64 = %q", p.amd64)
	}
	if p.arm64 != "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222" {
		t.Fatalf("arm64 = %q", p.arm64)
	}

	onlyOne, _, _ := strings.Cut(sample, "\n")
	if _, err := parse("1.2.3", onlyOne); err == nil {
		t.Fatal("a checksums file missing arm64 was accepted")
	}
	// A file for a different version must not half-match: every name carries
	// the version, so nothing should be picked up at all.
	if _, err := parse("9.9.9", sample); err == nil {
		t.Fatal("checksums for another version were accepted")
	}
}

// The two hashes are written in file order. If that mapping ever slipped, the
// arm64 entry would carry the amd64 hash and every arm64 install would fail its
// integrity check with no clue why.
func TestEditKeepsHashesWithTheirArchitectures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "installer.yaml")
	original := `PackageIdentifier: vshulcz.deja-vu
PackageVersion: 0.0.1
Installers:
- Architecture: x64
  InstallerUrl: https://github.com/vshulcz/deja-vu/releases/download/v0.0.1/deja-vu_0.0.1_windows_amd64.zip
  InstallerSha256: 1111111111111111111111111111111111111111111111111111111111111111
- Architecture: arm64
  InstallerUrl: https://github.com/vshulcz/deja-vu/releases/download/v0.0.1/deja-vu_0.0.1_windows_arm64.zip
  InstallerSha256: 2222222222222222222222222222222222222222222222222222222222222222
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := parse("1.2.3", sample)
	if err != nil {
		t.Fatal(err)
	}
	out, err := edit(path, p)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)

	x64 := strings.Index(got, "Architecture: x64")
	arm := strings.Index(got, "Architecture: arm64")
	amdHash := strings.Index(got, strings.ToUpper(p.amd64))
	armHash := strings.Index(got, strings.ToUpper(p.arm64))
	if amdHash < x64 || amdHash > arm {
		t.Fatalf("amd64 hash did not land in the x64 block:\n%s", got)
	}
	if armHash < arm {
		t.Fatalf("arm64 hash did not land in the arm64 block:\n%s", got)
	}
	// Version and every URL move together; a leftover 0.0.1 anywhere means a
	// user downloads one release and validates against another.
	if strings.Contains(got, "0.0.1") {
		t.Fatalf("stale version left behind:\n%s", got)
	}
	if !strings.Contains(got, "PackageVersion: 1.2.3") {
		t.Fatalf("version not updated:\n%s", got)
	}
}

// A reordered file would silently pair the wrong hash with an architecture, so
// an unexpected count is an error rather than a best effort.
func TestEditRefusesAnUnexpectedNumberOfHashes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "installer.yaml")
	if err := os.WriteFile(path, []byte(`PackageVersion: 0.0.1
Installers:
- Architecture: x64
  InstallerSha256: 1111111111111111111111111111111111111111111111111111111111111111
- Architecture: arm64
  InstallerSha256: 2222222222222222222222222222222222222222222222222222222222222222
- Architecture: x86
  InstallerSha256: 3333333333333333333333333333333333333333333333333333333333333333
`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, _ := parse("1.2.3", sample)
	if _, err := edit(path, p); err == nil {
		t.Fatal("three hashes against two architectures were rewritten anyway")
	}
}

// The generator is what -check compares against, so it has to be deterministic:
// otherwise CI fails on a correctly pinned repository.
func TestRenderScoopIsStableAndComplete(t *testing.T) {
	p, _ := parse("1.2.3", sample)
	first, err := renderScoop(p)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		again, err := renderScoop(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(again, first) {
			t.Fatal("renderScoop output varies between calls")
		}
	}
	var m map[string]any
	if err := json.Unmarshal(first, &m); err != nil {
		t.Fatalf("not json: %v", err)
	}
	if m["version"] != "1.2.3" || m["bin"] != "deja.exe" || m["checkver"] != "github" {
		t.Fatalf("manifest lost a field: %v", m)
	}
	arch := objAt(t, m, "architecture")
	if objAt(t, arch, "64bit")["hash"] != p.amd64 {
		t.Fatal("64bit hash is not the amd64 one")
	}
	if objAt(t, arch, "arm64")["hash"] != p.arm64 {
		t.Fatal("arm64 hash is not the arm64 one")
	}
}

// A tag reference at the end of a line is still a tag reference. `$` without
// the multiline flag matches only the end of the whole file, so the
// ReleaseNotesUrl in the winget locale — the last thing on its line — kept
// pointing at v0.16.1 through three releases while every other reference moved
// (#2088).
func TestEditMovesATagReferenceAtTheEndOfALine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locale.yaml")
	original := `PackageIdentifier: vshulcz.deja-vu
PackageVersion: 0.0.1
LicenseUrl: https://github.com/vshulcz/deja-vu/blob/v0.0.1/LICENSE
ReleaseNotesUrl: https://github.com/vshulcz/deja-vu/releases/tag/v0.0.1
ShortDescription: memory for coding agents
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := parse("1.2.3", sample)
	if err != nil {
		t.Fatal(err)
	}
	out, err := edit(path, p)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "/releases/tag/v1.2.3") {
		t.Errorf("the release notes still point at the old tag:\n%s", got)
	}
	if strings.Contains(got, "v0.0.1") {
		t.Errorf("a stale tag reference is left behind:\n%s", got)
	}
}

func TestRenderMCPBRegistryServerMovesVersionAndBundleURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry-server.json")
	original := `{
  "version": "0.23.0",
  "packages": [
    {
      "registryType": "mcpb",
      "identifier": "https://github.com/vshulcz/deja-vu/releases/download/v0.23.0/deja-vu_0.23.0_registry.mcpb",
      "fileSha256": "deadbeef",
      "version": "0.23.0"
    }
  ]
}
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	p, err := parse("1.2.3", sample)
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderMCPBRegistryServer("registry-server.json")(p)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "0.23.0") {
		t.Fatalf("stale version left behind:\n%s", got)
	}
	if !strings.Contains(got, `"version": "1.2.3"`) || !strings.Contains(got, `/v1.2.3/deja-vu_1.2.3_registry.mcpb"`) {
		t.Fatalf("version or bundle URL not updated:\n%s", got)
	}
	if !strings.Contains(got, `"fileSha256": "deadbeef"`) {
		t.Fatalf("fileSha256 was unexpectedly altered:\n%s", got)
	}
}

func TestRenderMCPBRegistryServerErrorsAndRegistration(t *testing.T) {
	if fn := targets()[mcpbRegistryServer]; fn == nil {
		t.Fatalf("targets()[%q] is nil", mcpbRegistryServer)
	}
	p, err := parse("1.2.3", sample)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := renderMCPBRegistryServer(filepath.Join(dir, "missing.json"))(p); err == nil {
		t.Fatal("expected error for missing manifest")
	}
	noVer := filepath.Join(dir, "no-version.json")
	if err := os.WriteFile(noVer, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := renderMCPBRegistryServer(noVer)(p); err == nil || !strings.Contains(err.Error(), "has no version field to pin") {
		t.Fatalf("got err %v, want has no version field to pin", err)
	}
}

func objAt(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("%s is a %T, want an object", key, m[key])
	}
	return v
}

func TestRenderSiteIndexAndSiteTargetPins(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	if err := os.MkdirAll("docs", 0o755); err != nil {
		t.Fatal(err)
	}
	const sampleHTML = `<html><head><script type="application/ld+json">{"softwareVersion": "0.25.2"}</script></head>` +
		`<body>'version':'<p class="none">deja 0.25.2</p>'</body></html>`
	if err := os.WriteFile(siteIndex, []byte(sampleHTML), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := renderSiteIndex(siteIndex)(pins{version: "0.25.3"})
	if err != nil {
		t.Fatalf("renderSiteIndex: %v", err)
	}
	want := `<html><head><script type="application/ld+json">{"softwareVersion": "0.25.3"}</script></head>` +
		`<body>'version':'<p class="none">deja 0.25.3</p>'</body></html>`
	if string(got) != want {
		t.Fatalf("renderSiteIndex output mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// Missing or duplicate markers must error rather than partially rewriting docs/index.html.
	badSoftware := filepath.Join(dir, "missing-software.html")
	if err := os.WriteFile(badSoftware, []byte(`<p class="none">deja 0.25.2</p>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := renderSiteIndex(badSoftware)(pins{version: "0.25.3"}); err == nil {
		t.Fatal("renderSiteIndex with missing softwareVersion succeeded, want error")
	}

	badDemo := filepath.Join(dir, "missing-demo.html")
	if err := os.WriteFile(badDemo, []byte(`{"softwareVersion": "0.25.2"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := renderSiteIndex(badDemo)(pins{version: "0.25.3"}); err == nil {
		t.Fatal("renderSiteIndex with missing demo version succeeded, want error")
	}
	if _, err := renderSiteIndex(filepath.Join(dir, "missing.html"))(pins{version: "0.25.3"}); err == nil {
		t.Fatal("renderSiteIndex on missing file succeeded, want error")
	}

	if got := compareSemver("0.25.3", "0.25.2"); got <= 0 {
		t.Fatalf("compareSemver(0.25.3, 0.25.2) = %d, want > 0", got)
	}
	if got := compareSemver("0.25.2", "0.25.2"); got != 0 {
		t.Fatalf("compareSemver(0.25.2, 0.25.2) = %d, want 0", got)
	}
	if got := compareSemver("bad", "0.25.2"); got != 0 {
		t.Fatalf("compareSemver(bad, 0.25.2) = %d, want 0", got)
	}
	if got := compareSemver("0.25.x", "0.25.2"); got != 0 {
		t.Fatalf("compareSemver(0.25.x, 0.25.2) = %d, want 0", got)
	}
	if got := compareSemver("0.-1.2", "0.25.2"); got != 0 {
		t.Fatalf("compareSemver(0.-1.2, 0.25.2) = %d, want 0", got)
	}

	// No CHANGELOG.md: keeps released pins.
	base := pins{version: "0.25.2"}
	if got := siteTargetPins(dir, base); got != base {
		t.Fatalf("siteTargetPins without CHANGELOG.md = %+v, want %+v", got, base)
	}

	// CHANGELOG.md with only Unreleased: keeps released pins.
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("# Changelog\n\n## [Unreleased]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := siteTargetPins(dir, base); got != base {
		t.Fatalf("siteTargetPins with only Unreleased = %+v, want %+v", got, base)
	}

	// Older CHANGELOG section keeps released pins.
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("## [Unreleased]\n\n## [0.25.1] - 2026-11-24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := siteTargetPins(dir, base); got != base {
		t.Fatalf("siteTargetPins with older changelog = %+v, want %+v", got, base)
	}

	// Equal CHANGELOG section keeps released pins.
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("## [Unreleased]\n\n## [0.25.2] - 2026-11-28\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := siteTargetPins(dir, base); got != base {
		t.Fatalf("siteTargetPins with equal changelog = %+v, want %+v", got, base)
	}

	// Newer CHANGELOG section advances site pins for release-prep PRs.
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("## [Unreleased]\n\n## [0.25.3] - 2026-12-02\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := siteTargetPins(dir, base); got.version != "0.25.3" {
		t.Fatalf("siteTargetPins with newer changelog = %+v, want version 0.25.3", got)
	}
}

func TestFetchRetriesTransientErrorsAndFailsFastOn404(t *testing.T) {
	origBackoffs := retryBackoffs
	retryBackoffs = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryBackoffs = origBackoffs })

	t.Run("retries 502 then succeeds", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte("recovered"))
		}))
		defer srv.Close()

		got, err := fetch(srv.URL)
		if err != nil {
			t.Fatalf("fetch failed after retries: %v", err)
		}
		if string(got) != "recovered" {
			t.Fatalf("got body %q, want %q", got, "recovered")
		}
		if attempts.Load() != 3 {
			t.Fatalf("attempts = %d, want 3", attempts.Load())
		}
	})

	t.Run("retries 429 then succeeds", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()

		got, err := fetch(srv.URL)
		if err != nil {
			t.Fatalf("fetch failed after 429 retry: %v", err)
		}
		if string(got) != "ok" {
			t.Fatalf("got body %q, want %q", got, "ok")
		}
		if attempts.Load() != 2 {
			t.Fatalf("attempts = %d, want 2", attempts.Load())
		}
	})

	t.Run("fails fast on 404 without retrying", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			http.NotFound(w, r)
		}))
		defer srv.Close()

		if _, err := fetch(srv.URL); err == nil {
			t.Fatal("fetch on 404 succeeded, want error")
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts on 404 = %d, want 1", attempts.Load())
		}
	})

	t.Run("exhausts retries on persistent 502", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer srv.Close()

		if _, err := fetch(srv.URL); err == nil {
			t.Fatal("fetch on persistent 502 succeeded, want error")
		}
		if attempts.Load() != 3 {
			t.Fatalf("attempts on persistent 502 = %d, want 3", attempts.Load())
		}
	})

	t.Run("handles invalid URL and transport error", func(t *testing.T) {
		if _, err := fetch("://bad-url"); err == nil {
			t.Fatal("fetch on invalid URL succeeded, want error")
		}

		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
		srv.Close()
		if _, err := fetch(srv.URL); err == nil {
			t.Fatal("fetch on closed server succeeded, want transport error")
		}
	})
}
