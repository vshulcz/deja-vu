// Command pinmanifests rewrites the scoop, winget and plugin manifests for a
// release.
//
// Rewrites release versions and Windows archive SHA-256 digests across package
// and plugin manifests so release pins stay synchronized.
//
//	go run ./scripts/pinmanifests -version 0.16.1 -checksums dist/checksums.txt
//	go run ./scripts/pinmanifests -check          # fails if they lag the newest release
//
// -check is what CI runs. It fetches the newest published release, regenerates
// the manifests in memory and compares: a pin that was forgotten fails the build
// with the exact diff instead of going unnoticed until a user reports an old
// version.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	scoopPath   = "packaging/scoop/deja-vu.json"
	versionPath = "packaging/winget/vshulcz.deja-vu.yaml"
	localePath  = "packaging/winget/vshulcz.deja-vu.locale.en-US.yaml"
	installer   = "packaging/winget/vshulcz.deja-vu.installer.yaml"
	// Codex plugin manifests read directly from the default branch.
	codexPlugin     = "codex-plugin/.codex-plugin/plugin.json"
	codexRootPlugin = ".codex-plugin/plugin.json"
	// Claude plugin manifest mirrored from the default branch.
	claudePlugin = "claude-plugin/.claude-plugin/plugin.json"
	// The same plugin in the Agent Plugins v1 layout, which directories such as
	// awesome-copilot read: plugin.json at the plugin root.
	claudeAgentPlugin = "claude-plugin/plugin.json"
	// The CodeBuddy marketplace installs from the default branch too, so the
	// version committed here is the one its listing shows.
	codebuddyPlugin = "codebuddy-plugin/.codebuddy-plugin/plugin.json"
	// The Devin plugin installs from the default branch the same way
	// (`devin plugins install vshulcz/deja-vu#devin-plugin`), so the version
	// committed here is the one `devin plugins list` reports.
	devinPlugin = "devin-plugin/.devin-plugin/plugin.json"
	// The Cursor marketplace and cursor.directory list the plugin from the
	// default branch, so the version committed here is the one they show.
	cursorPlugin = "cursor-plugin/.cursor-plugin/plugin.json"
	// The Antigravity marketplace and `agy plugin install` read either the
	// dedicated bundle or the root .antigravity-plugin manifest from the
	// default branch, so their versions are what the listing shows.
	antigravityPlugin     = "antigravity-plugin/plugin.json"
	antigravityRootPlugin = ".antigravity-plugin/plugin.json"
	// The Gemini and Qwen galleries crawl the manifests at the repository root
	// and show their version, and extensions install reads the same files.
	geminiExtension = "gemini-extension.json"
	qwenExtension   = "qwen-extension.json"
	// The Agent Plugins manifest at the root: directories that read that
	// layout take it straight from the default branch, so its version is the
	// one a listing shows.
	agentPlugin = "plugin.json"
	// MCP registry manifests stamped at publish time and kept in sync in-repo.
	serverJSON         = "server.json"
	mcpbRegistryServer = "packaging/mcpb/registry-server.json"

	// Kimi Code plugin manifest packed into the release archive.
	kimiPlugin = "kimi.plugin.json"
	// Packed under extensions/, and a test pins the two to agree.
	kimiPacked = "extensions/kimi/kimi.plugin.json"
	// doctor compares the installed copy against this constant to tell a
	// user their zip install is behind, so it has to move with the manifest.
	kimiConst = "cmd/deja/kimi_plugin.go"
	// The Spec Kit extension is packed into deja-spec-kit.zip after this pin
	// runs, and its catalog entry names the version inside the zip, so the
	// two have to be the release's.
	specKitExtension = "extensions/spec-kit/extension.yml"
	vscodeExtension  = "extensions/vscode/package.json"
	orcaPlugin       = "extensions/orca/orca-plugin.json"
	orcaPackage      = "extensions/orca/package.json"
	codewhalePlugin  = "extensions/codewhale/.claude-plugin/plugin.json"
	codewhalePackage = "extensions/codewhale/package.json"
	siteIndex        = "docs/index.html"
	releaseAPI       = "https://api.github.com/repos/vshulcz/deja-vu/releases/latest"
	assetBase        = "https://github.com/vshulcz/deja-vu/releases/download"
)

// npmHarnessPackages are the plugins published to npm that install the deja
// binary package as a dependency. Their own version is set at publish time;
// what is pinned here is which deja they ask for.
var npmHarnessPackages = []string{"dsh", "opencode", "openclaw", "pi", "magpie"}

type pins struct {
	version string
	amd64   string
	arm64   string
}

func main() {
	version := flag.String("version", "", "release version without the leading v")
	checksums := flag.String("checksums", "", "path to the release checksums.txt")
	check := flag.Bool("check", false, "verify the committed manifests match the newest release")
	root := flag.String("root", ".", "repository root")
	flag.Parse()

	if *check {
		if err := runCheck(*root); err != nil {
			fmt.Fprintln(os.Stderr, "pinmanifests:", err)
			os.Exit(1)
		}
		fmt.Println("scoop, winget and the plugin manifests match the newest release")
		return
	}

	if *version == "" || *checksums == "" {
		fmt.Fprintln(os.Stderr, "pinmanifests: -version and -checksums are required")
		os.Exit(1)
	}
	b, err := os.ReadFile(*checksums)
	if err != nil {
		fail(err)
	}
	p, err := parse(*version, string(b))
	if err != nil {
		fail(err)
	}
	if err := write(*root, p); err != nil {
		fail(err)
	}
	fmt.Printf("pinned scoop, winget and the plugin manifests to %s\n", p.version)
}

// parse pulls the two Windows hashes out of a checksums file. Both must be
// present: a manifest with one stale hash installs a mismatched binary for half
// the users and passes every check we have.
func parse(version, checksums string) (pins, error) {
	p := pins{version: version}
	s := bufio.NewScanner(strings.NewReader(checksums))
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) != 2 {
			continue
		}
		sum, name := fields[0], filepath.Base(fields[1])
		switch name {
		case fmt.Sprintf("deja-vu_%s_windows_amd64.zip", version):
			p.amd64 = sum
		case fmt.Sprintf("deja-vu_%s_windows_arm64.zip", version):
			p.arm64 = sum
		}
	}
	if err := s.Err(); err != nil {
		return p, err
	}
	if p.amd64 == "" || p.arm64 == "" {
		return p, fmt.Errorf("checksums for %s are missing a windows zip (amd64=%q arm64=%q)", version, p.amd64, p.arm64)
	}
	return p, nil
}

// targets is the whole pinned set, in one place. The writer and the check used
// to carry their own copy of this list, so a target added to one and not the
// other was pinned at release time and never verified again — or verified and
// never written.
func targets() map[string]func(pins) ([]byte, error) {
	t := map[string]func(pins) ([]byte, error){
		scoopPath:             renderScoop,
		versionPath:           renderVersion,
		localePath:            renderLocale,
		installer:             renderInstaller,
		codexPlugin:           renderPluginVersion(codexPlugin),
		codexRootPlugin:       renderPluginVersion(codexRootPlugin),
		claudePlugin:          renderPluginVersion(claudePlugin),
		claudeAgentPlugin:     renderPluginVersion(claudeAgentPlugin),
		codebuddyPlugin:       renderPluginVersion(codebuddyPlugin),
		devinPlugin:           renderPluginVersion(devinPlugin),
		cursorPlugin:          renderPluginVersion(cursorPlugin),
		antigravityPlugin:     renderPluginVersion(antigravityPlugin),
		antigravityRootPlugin: renderPluginVersion(antigravityRootPlugin),
		geminiExtension:       renderPluginVersion(geminiExtension),
		qwenExtension:         renderPluginVersion(qwenExtension),
		kimiPlugin:            renderPluginVersion(kimiPlugin),
		kimiPacked:            renderPluginVersion(kimiPacked),
		kimiConst:             renderGoVersionConst(kimiConst, "kimiPluginVersion"),
		agentPlugin:           renderPluginVersion(agentPlugin),
		serverJSON:            renderPluginVersion(serverJSON),
		mcpbRegistryServer:    renderMCPBRegistryServer(mcpbRegistryServer),
		specKitExtension:      renderYAMLExtensionVersion(specKitExtension),
		vscodeExtension:       renderPluginVersion(vscodeExtension),
		orcaPlugin:            renderPluginVersion(orcaPlugin),
		orcaPackage:           renderPluginVersion(orcaPackage),
		codewhalePlugin:       renderPluginVersion(codewhalePlugin),
		codewhalePackage:      renderPluginVersion(codewhalePackage),
		siteIndex:             renderSiteIndex(siteIndex),
	}
	// The harness packages depend on the deja binary package. The pin is a
	// caret on a 0.x version, which npm reads as "this minor and no further",
	// so a plugin left behind installs a binary from an older release for the
	// one user who has no deja on PATH — the user who installed the plugin to
	// get one (#2993).
	for _, dir := range npmHarnessPackages {
		path := filepath.ToSlash(filepath.Join("extensions", dir, "package.json"))
		t[path] = renderNpmDejaDep(path)
	}
	// The root manifest mirrors the dsh plugin — DSH installs a plugin from a
	// repository root — and a test pins the two to agree, so it carries the
	// same dependency and moves with it.
	t["package.json"] = renderNpmDejaDep("package.json")
	return t
}

func write(root string, p pins) error {
	for path, render := range targets() {
		body, err := render(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, path), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// scoopManifest is a struct rather than a map because Scoop's own bucket
// tooling formats manifests in this key order, and a map marshals alphabetical.
// A submission that arrives sorted differently comes back from their formatter
// as a diff on every line.
type scoopManifest struct {
	Version      string               `json:"version"`
	Description  string               `json:"description"`
	Homepage     string               `json:"homepage"`
	License      string               `json:"license"`
	Architecture map[string]scoopArch `json:"architecture"`
	Bin          string               `json:"bin"`
	Checkver     string               `json:"checkver"`
	Autoupdate   scoopAutoupdate      `json:"autoupdate"`
}

type scoopArch struct {
	URL  string `json:"url"`
	Hash string `json:"hash,omitempty"`
}

type scoopAutoupdate struct {
	Architecture map[string]scoopArch `json:"architecture"`
	// Without this the updater can raise the version but has nothing to put in
	// the hash fields. goreleaser publishes checksums.txt beside the archives,
	// which is $baseurl here, and that is the shape the bucket's own manifests
	// use.
	Hash map[string]string `json:"hash"`
}

func renderScoop(p pins) ([]byte, error) {
	m := scoopManifest{
		Version:     p.version,
		Description: "Search Claude Code, Codex and Cursor session history locally",
		Homepage:    "https://vshulcz.github.io/deja-vu/",
		License:     "MIT",
		Architecture: map[string]scoopArch{
			"64bit": {
				URL:  fmt.Sprintf("%s/v%s/deja-vu_%s_windows_amd64.zip", assetBase, p.version, p.version),
				Hash: p.amd64,
			},
			"arm64": {
				URL:  fmt.Sprintf("%s/v%s/deja-vu_%s_windows_arm64.zip", assetBase, p.version, p.version),
				Hash: p.arm64,
			},
		},
		Bin:      "deja.exe",
		Checkver: "github",
		Autoupdate: scoopAutoupdate{
			Architecture: map[string]scoopArch{
				"64bit": {URL: assetBase + "/v$version/deja-vu_$version_windows_amd64.zip"},
				"arm64": {URL: assetBase + "/v$version/deja-vu_$version_windows_arm64.zip"},
			},
			Hash: map[string]string{"url": "$baseurl/checksums.txt"},
		},
	}
	b, err := json.MarshalIndent(m, "", "    ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// The winget files are edited rather than regenerated: they carry tags and
// descriptions that are not derived from a release, and rewriting them from a
// template here would quietly drop whatever someone adds later.
// renderVersion updates PackageVersion in the winget version manifest.
func renderVersion(p pins) ([]byte, error) { return edit(versionPath, p) }

func renderLocale(p pins) ([]byte, error) { return edit(localePath, p) }

func renderInstaller(p pins) ([]byte, error) { return edit(installer, p) }

// renderPluginVersion rewrites only the version field. These manifests carry
// descriptions, prompts and pointers that no release derives, so regenerating
// them from a template here would drop whatever someone adds later — the same
// reason the winget files are edited rather than rendered.
// renderGoVersionConst pins a Go constant that mirrors a manifest's version.
// Without it the constant and the manifest drift, and the drift is exactly
// what the constant exists to report.
func renderGoVersionConst(path, name string) func(pins) ([]byte, error) {
	re := regexp.MustCompile(`(const ` + name + ` = )"[^"]*"`)
	return func(p pins) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !re.Match(b) {
			return nil, fmt.Errorf("%s has no %s to pin", path, name)
		}
		return []byte(re.ReplaceAllString(string(b), `${1}"`+p.version+`"`)), nil
	}
}

// renderNpmDejaDep pins a harness package's dependency on the deja binary
// package. Only that one line: these manifests carry keywords, engines and a
// description no release derives.
func renderNpmDejaDep(path string) func(pins) ([]byte, error) {
	re := regexp.MustCompile(`("@vshulcz/deja-vu":\s*)"[^"]*"`)
	return func(p pins) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !re.Match(b) {
			return nil, fmt.Errorf("%s does not depend on @vshulcz/deja-vu", path)
		}
		return re.ReplaceAll(b, []byte(`${1}"^`+p.version+`"`)), nil
	}
}

// renderYAMLExtensionVersion pins the `version:` under `extension:` in a Spec
// Kit manifest and nothing else: `requires.tools` carries a version range for
// deja itself that only moves when the command needs a newer deja.
func renderYAMLExtensionVersion(path string) func(pins) ([]byte, error) {
	return func(p pins) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if n := len(yamlExtensionVersion.FindAllIndex(b, -1)); n != 1 {
			return nil, fmt.Errorf("%s has %d extension version lines, want 1", path, n)
		}
		return yamlExtensionVersion.ReplaceAll(b, []byte(`${1}"`+p.version+`"`)), nil
	}
}

func renderPluginVersion(path string) func(pins) ([]byte, error) {
	return func(p pins) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !jsonVersion.Match(b) {
			return nil, fmt.Errorf("%s has no version field to pin", path)
		}
		return []byte(jsonVersion.ReplaceAllString(string(b), `${1}"`+p.version+`"`)), nil
	}
}

// renderMCPBRegistryServer updates the version fields and release bundle URL
// in packaging/mcpb/registry-server.json. fileSha256 is stamped at publish time
// from the uploaded release bundle because checksums.txt only covers archives.
func renderMCPBRegistryServer(path string) func(pins) ([]byte, error) {
	return func(p pins) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		s := string(b)
		if !jsonVersion.MatchString(s) {
			return nil, fmt.Errorf("%s has no version field to pin", path)
		}
		s = jsonVersion.ReplaceAllString(s, `${1}"`+p.version+`"`)
		s = tagRefs.ReplaceAllString(s, "/v"+p.version+"$1")
		s = mcpbFileRefs.ReplaceAllString(s, "deja-vu_"+p.version+"_registry.mcpb")
		return []byte(s), nil
	}
}

func renderSiteIndex(path string) func(pins) ([]byte, error) {
	return func(p pins) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if n := len(siteSoftwareVersion.FindAllIndex(b, -1)); n != 1 {
			return nil, fmt.Errorf("%s has %d softwareVersion fields, want 1", path, n)
		}
		if n := len(siteDemoVersion.FindAllIndex(b, -1)); n != 1 {
			return nil, fmt.Errorf("%s has %d demo version elements, want 1", path, n)
		}
		b = siteSoftwareVersion.ReplaceAll(b, []byte(`"softwareVersion": "`+p.version+`"`))
		b = siteDemoVersion.ReplaceAll(b, []byte(`${1}`+p.version+`${2}`))
		return b, nil
	}
}

var (
	versionLine = regexp.MustCompile(`(?m)^PackageVersion: .*$`)
	// (?m) matches tag references both mid-URL and at end-of-line (e.g. ReleaseNotesUrl).
	tagRefs      = regexp.MustCompile(`(?m)/v\d+\.\d+\.\d+(/|$)`)
	fileRefs     = regexp.MustCompile(`deja-vu_\d+\.\d+\.\d+_windows`)
	mcpbFileRefs = regexp.MustCompile(`deja-vu_\d+\.\d+\.\d+_registry\.mcpb`)
	jsonVersion  = regexp.MustCompile(`(?m)^(\s*"version":\s*)"[^"]*"`)
	// Two-space indent: the extension block's own field, not a tool's
	// `version:` under requires, which sits deeper.
	yamlExtensionVersion = regexp.MustCompile(`(?m)^(  version:[ \t]*)"[^"\n]*"`)
	amdSha               = regexp.MustCompile(`(?m)^(\s*InstallerSha256: )[0-9A-Fa-f]{64}(\s*)$`)
	siteSoftwareVersion  = regexp.MustCompile(`"softwareVersion":\s*"\d+\.\d+\.\d+"`)
	siteDemoVersion      = regexp.MustCompile(`(<p class="none">deja )\d+\.\d+\.\d+(</p>)`)
	changelogTopVersion  = regexp.MustCompile(`(?m)^## \[(\d+\.\d+\.\d+)\]`)
)

func edit(path string, p pins) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := string(b)
	s = versionLine.ReplaceAllString(s, "PackageVersion: "+p.version)
	s = tagRefs.ReplaceAllString(s, "/v"+p.version+"$1")
	s = fileRefs.ReplaceAllString(s, "deja-vu_"+p.version+"_windows")

	// Two hashes in file order: amd64 first, then arm64, matching the
	// Installers list. Anything else means the file was reordered and the
	// rewrite would put the wrong hash against an architecture.
	want := []string{strings.ToUpper(p.amd64), strings.ToUpper(p.arm64)}
	i := 0
	var bad error
	s = amdSha.ReplaceAllStringFunc(s, func(m string) string {
		if i >= len(want) {
			bad = fmt.Errorf("%s has more InstallerSha256 lines than architectures", path)
			return m
		}
		sub := amdSha.FindStringSubmatch(m)
		out := sub[1] + want[i] + sub[2]
		i++
		return out
	})
	if bad != nil {
		return nil, bad
	}
	if i != 0 && i != len(want) {
		return nil, fmt.Errorf("%s has %d InstallerSha256 lines, want %d", path, i, len(want))
	}
	return []byte(s), nil
}

func runCheck(root string) error {
	version, err := latestRelease()
	if err != nil {
		return err
	}
	sums, err := fetch(fmt.Sprintf("%s/v%s/checksums.txt", assetBase, version))
	if err != nil {
		return err
	}
	p, err := parse(version, string(sums))
	if err != nil {
		return err
	}
	sitePins := siteTargetPins(root, p)
	for path, render := range targets() {
		tp := p
		if path == siteIndex {
			tp = sitePins
		}
		want, err := render(tp)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("%s is not pinned to %s — run: go run ./scripts/pinmanifests -version %s -checksums <checksums.txt>", path, tp.version, tp.version)
		}
	}
	return nil
}

// siteTargetPins lets a release-prep PR advance docs/index.html alongside its
// CHANGELOG section before the tag exists, while catching stale site pins when
// CHANGELOG.md is edited or after the release ships.
func siteTargetPins(root string, p pins) pins {
	if cv := topChangelogVersion(filepath.Join(root, "CHANGELOG.md")); cv != "" && compareSemver(cv, p.version) > 0 {
		p.version = cv
	}
	return p
}

func topChangelogVersion(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	m := changelogTopVersion.FindSubmatch(b)
	if len(m) < 2 {
		return ""
	}
	return string(m[1])
}

func compareSemver(a, b string) int {
	pa, okA := parseSemverTuple(a)
	pb, okB := parseSemverTuple(b)
	if !okA || !okB {
		return 0
	}
	for i := range 3 {
		if c := cmp.Compare(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	return 0
}

func parseSemverTuple(v string) ([3]int, bool) {
	var out [3]int
	core := strings.TrimPrefix(strings.TrimSpace(v), "v")
	core, _, _ = strings.Cut(core, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func latestRelease() (string, error) {
	b, err := fetch(releaseAPI)
	if err != nil {
		return "", err
	}
	var r struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	if r.TagName == "" {
		return "", errors.New("no tag_name in the latest release")
	}
	return strings.TrimPrefix(r.TagName, "v"), nil
}

var retryBackoffs = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

func fetch(url string) ([]byte, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	var lastErr error
	for attempt := range len(retryBackoffs) + 1 {
		if attempt > 0 {
			time.Sleep(retryBackoffs[attempt-1])
		}
		status, body, err := fetchOnce(client, url)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if status != 0 && status != http.StatusTooManyRequests && status < http.StatusInternalServerError {
			return nil, err
		}
	}
	return nil, lastErr
}

func fetchOnce(client *http.Client, url string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	if token := os.Getenv("GITHUB_TOKEN"); token != "" && strings.HasPrefix(url, "https://api.github.com") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "pinmanifests:", err)
	os.Exit(1)
}
