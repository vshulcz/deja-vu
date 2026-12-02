package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/vshulcz/deja-vu/internal/proc"
)

const kimiBinaryTimeout = 500 * time.Millisecond

type kimiHostKind int

const (
	kimiHostUnknown kimiHostKind = iota
	kimiHostCLI
	kimiHostDesktop
)

type kimiHostInfo struct {
	kind       kimiHostKind
	binPath    string
	pkgPath    string
	desktopVer string
}

type kimiAncestor struct {
	exe     string
	cmdLine string
	args    []string
}

var (
	runKimiVersion = func(ctx context.Context, bin string) ([]byte, error) {
		return proc.CommandContext(ctx, bin, "--version").Output()
	}
	detectKimiHost = kimiDetectHostReal

	plistShortVersionRe  = regexp.MustCompile(`(?s)<key>\s*CFBundleShortVersionString\s*</key>\s*<string>\s*([^<]+?)\s*</string>`)
	plistBundleVersionRe = regexp.MustCompile(`(?s)<key>\s*CFBundleVersion\s*</key>\s*<string>\s*([^<]+?)\s*</string>`)
	plistIdentityRe      = regexp.MustCompile(`(?is)<key>\s*CFBundle(?:Identifier|Name|DisplayName)\s*</key>\s*<string>\s*([^<]*kimi[^<]*)\s*</string>`)
)

// kimiSupportsHookOutputs reports whether the active Kimi Code host supports
// SessionStart hookSpecificOutput.additionalContext and PostToolUse
// hookSpecificOutput.updatedToolOutput (#6198, #6235): CLI >= 2.9.0 or Kimi
// Desktop >= 1.6.0.
//
// DEJA_KIMI_HOOK_OUTPUTS=1/0 overrides host and version detection outright;
// DEJA_KIMI_DESKTOP_VERSION and DEJA_KIMI_VERSION override Desktop and CLI
// version checks independently.
func kimiSupportsHookOutputs() bool {
	return kimiSupportsHookOutputsFor(nil)
}

func kimiSupportsHookOutputsFor(rawStdin []byte) bool {
	if override, ok := kimiHookOutputsOverride(); ok {
		return override
	}
	host := detectKimiHost()
	if payloadKind := kimiPayloadHostKind(rawStdin); payloadKind != kimiHostUnknown {
		host.kind = payloadKind
	}
	switch host.kind {
	case kimiHostDesktop:
		if raw := strings.TrimSpace(os.Getenv("DEJA_KIMI_DESKTOP_VERSION")); raw != "" {
			return kimiDesktopSemverAtLeast16(raw)
		}
		if host.desktopVer != "" {
			return kimiDesktopSemverAtLeast16(host.desktopVer)
		}
		return false
	case kimiHostCLI:
		if raw := strings.TrimSpace(os.Getenv("DEJA_KIMI_VERSION")); raw != "" {
			return kimiSemverAtLeast29(raw)
		}
		return kimiCLISupportsHookOutputs(host.binPath, host.pkgPath)
	case kimiHostUnknown:
		if raw := strings.TrimSpace(os.Getenv("DEJA_KIMI_VERSION")); raw != "" {
			return kimiSemverAtLeast29(raw)
		}
		if raw := strings.TrimSpace(os.Getenv("DEJA_KIMI_DESKTOP_VERSION")); raw != "" {
			return kimiDesktopSemverAtLeast16(raw)
		}
		return kimiCLISupportsHookOutputs("", "")
	default:
		return false
	}
}

func kimiPayloadHostKind(raw []byte) kimiHostKind {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return kimiHostUnknown
	}
	var p struct {
		ClientType      string `json:"client_type"`
		ClientTypeCamel string `json:"clientType"`
	}
	if json.Unmarshal(trimmed, &p) != nil {
		return kimiHostUnknown
	}
	ct := strings.ToLower(strings.TrimSpace(adoptGrok(p.ClientType, p.ClientTypeCamel)))
	switch {
	case ct == "":
		return kimiHostUnknown
	case strings.Contains(ct, "desktop"):
		return kimiHostDesktop
	case ct == "kimi_code_cli" || ct == "cli":
		return kimiHostCLI
	default:
		return kimiHostUnknown
	}
}

func kimiCLISupportsHookOutputs(binPath, pkgPath string) bool {
	if pkgPath != "" {
		if ver := kimiPackageVersionNear(pkgPath); ver != "" {
			return kimiSemverAtLeast29(ver)
		}
	}
	bin := binPath
	if bin == "" {
		var err error
		bin, err = exec.LookPath("kimi")
		if err != nil || bin == "" {
			return false
		}
	}
	if ver := kimiPackageVersionNear(bin); ver != "" {
		return kimiSemverAtLeast29(ver)
	}
	ctx, cancel := context.WithTimeout(context.Background(), kimiBinaryTimeout)
	defer cancel()
	out, err := runKimiVersion(ctx, bin)
	if err != nil {
		return false
	}
	return kimiSemverAtLeast29(string(out))
}

func kimiHookOutputsOverride() (val, ok bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DEJA_KIMI_HOOK_OUTPUTS"))) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func kimiDetectHostReal() kimiHostInfo {
	info := classifyKimiAncestors(kimiAncestors(8))
	if info.kind == kimiHostUnknown && os.Getenv("KIMI_CLI") != "" {
		info.kind = kimiHostCLI
	}
	return info
}

func classifyKimiAncestors(ancestors []kimiAncestor) kimiHostInfo {
	var (
		desktopIdx    = -1
		desktopVer    string
		cliIdx        = -1
		cliBin        string
		cliPkgPath    string
		kapServerPath string
	)
	for i, a := range ancestors {
		if match, ver := kimiDesktopAncestorMatch(a); match {
			if desktopIdx < 0 {
				desktopIdx = i
			}
			if desktopVer == "" && ver != "" {
				desktopVer = ver
			}
		}
		if p := kimiKapServerPath(a); p != "" && kapServerPath == "" {
			kapServerPath = p
			if desktopVer == "" {
				desktopVer = kimiDesktopVersionFromPath(p)
			}
		}
		if bin, pkg, ok := kimiCLIAncestorMatch(a); ok {
			if cliIdx < 0 {
				cliIdx = i
			}
			if cliBin == "" && bin != "" {
				cliBin = bin
			}
			if cliPkgPath == "" && pkg != "" {
				cliPkgPath = pkg
			}
		}
	}
	switch {
	case desktopIdx >= 0 && (cliIdx < 0 || desktopIdx <= cliIdx):
		return kimiHostInfo{kind: kimiHostDesktop, desktopVer: desktopVer}
	case cliIdx >= 0:
		return kimiHostInfo{kind: kimiHostCLI, binPath: cliBin, pkgPath: cliPkgPath}
	case kapServerPath != "":
		return kimiHostInfo{kind: kimiHostDesktop, desktopVer: desktopVer}
	default:
		return kimiHostInfo{}
	}
}

func kimiAncestorCandidates(a kimiAncestor) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	add(a.exe)
	for _, arg := range a.args {
		add(arg)
	}
	if a.cmdLine != "" {
		if app := kimiAppBundleFromCmdLine(a.cmdLine); app != "" {
			add(app)
		}
	}
	return out
}

func kimiAppBundleFromCmdLine(cmdLine string) string {
	lower := strings.ToLower(cmdLine)
	idx := strings.Index(lower, ".app")
	if idx < 0 {
		return ""
	}
	end := idx + len(".app")
	if end < len(cmdLine) && !strings.ContainsRune(`/\ "'`+"\t", rune(cmdLine[end])) {
		return ""
	}
	start := 0
	for _, sep := range []string{" /", "\t/", "\"/", "'/", "=/"} {
		if i := strings.LastIndex(cmdLine[:idx], sep); i >= 0 && i+1 > start {
			start = i + 1
		}
	}
	return strings.TrimSpace(strings.Trim(cmdLine[start:end], `"'`))
}

func kimiAppBundleRoot(p string) string {
	norm := strings.ReplaceAll(p, "\\", "/")
	lower := strings.ToLower(norm)
	idx := strings.Index(lower, ".app")
	if idx < 0 {
		return ""
	}
	end := idx + len(".app")
	if end < len(norm) && norm[end] != '/' {
		return ""
	}
	return filepath.FromSlash(norm[:end])
}

func kimiExeStem(p string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(p)))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".app"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

func kimiDesktopAncestorMatch(a kimiAncestor) (bool, string) {
	for _, cand := range kimiAncestorCandidates(a) {
		if appRoot := kimiAppBundleRoot(cand); appRoot != "" {
			if kimiIsDesktopAppBundle(appRoot) {
				return true, kimiDesktopVersionFromAppBundle(appRoot)
			}
		}
	}
	for _, p := range kimiPrimaryExeCandidates(a) {
		stem := kimiExeStem(p)
		switch stem {
		case "kimi-code-desktop", "kimi-code-app", "kimi-desktop",
			"kimi code", "kimi desktop", "kimi code desktop":
			return true, kimiDesktopVersionFromPath(p)
		case "kimi", "kimi-code":
			if ver := kimiDesktopBundleVersionNear(p); ver != "" {
				return true, ver
			}
			if kimiHasElectronBundle(p) {
				return true, kimiDesktopVersionFromPath(p)
			}
		case "electron":
			if ver := kimiDesktopBundleVersionNear(p); ver != "" {
				return true, ver
			}
		}
	}
	return false, ""
}

func kimiPrimaryExeCandidates(a kimiAncestor) []string {
	var out []string
	if a.exe != "" {
		out = append(out, a.exe)
	}
	if len(a.args) > 0 && a.args[0] != "" {
		out = append(out, a.args[0])
	}
	return out
}

func kimiIsDesktopAppBundle(appRoot string) bool {
	stem := kimiExeStem(appRoot)
	if strings.Contains(stem, "kimi") {
		return true
	}
	b, err := readLimitedFile(filepath.Join(appRoot, "Contents", "Info.plist"), 1<<20)
	if err != nil {
		return false
	}
	return plistIdentityRe.Match(b)
}

func kimiKapServerPath(a kimiAncestor) string {
	for _, cand := range kimiAncestorCandidates(a) {
		lower := strings.ToLower(strings.ReplaceAll(cand, "\\", "/"))
		if kimiExeStem(cand) == "kap-server" ||
			strings.Contains(lower, "/kap-server/") ||
			strings.HasSuffix(lower, "/kap-server") ||
			strings.Contains(lower, "/packages/kap-server") {
			return cand
		}
	}
	if strings.Contains(strings.ToLower(a.cmdLine), "kap-server") {
		return a.cmdLine
	}
	return ""
}

func kimiCLIAncestorMatch(a kimiAncestor) (binPath, pkgPath string, ok bool) {
	for _, p := range kimiPrimaryExeCandidates(a) {
		if kimiExeStem(p) == "kimi" && !kimiHasElectronBundle(p) && kimiDesktopBundleVersionNear(p) == "" {
			return p, "", true
		}
	}
	for _, arg := range a.args {
		lower := strings.ToLower(strings.ReplaceAll(arg, "\\", "/"))
		if strings.Contains(lower, "@moonshot-ai/kimi-code") || strings.Contains(lower, "/apps/kimi-code/") {
			return "", arg, true
		}
	}
	return "", "", false
}

func kimiHasElectronBundle(exePath string) bool {
	if !filepath.IsAbs(exePath) {
		return false
	}
	dir := filepath.Dir(exePath)
	for _, rel := range []string{
		filepath.Join("resources", "app.asar"),
		filepath.Join("resources", "app", "package.json"),
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
			return true
		}
	}
	return false
}

func kimiDesktopVersionFromPath(p string) string {
	if p == "" {
		return ""
	}
	if appRoot := kimiAppBundleRoot(p); appRoot != "" {
		if ver := kimiDesktopVersionFromAppBundle(appRoot); ver != "" {
			return ver
		}
	}
	if ver := kimiDesktopBundleVersionNear(p); ver != "" {
		return ver
	}
	if strings.HasSuffix(strings.ToLower(p), ".exe") && filepath.IsAbs(p) && isKimiDesktopExeForPE(p) {
		if v, ok := peFixedFileVersion(p); ok {
			return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
		}
	}
	return ""
}

func isKimiDesktopExeForPE(p string) bool {
	switch kimiExeStem(p) {
	case "kimi-code-desktop", "kimi-code-app", "kimi-desktop",
		"kimi code", "kimi desktop", "kimi code desktop":
		return true
	case "kimi", "kimi-code":
		return kimiHasElectronBundle(p)
	default:
		return false
	}
}

func kimiDesktopVersionFromAppBundle(appRoot string) string {
	if ver := kimiInfoPlistVersion(filepath.Join(appRoot, "Contents", "Info.plist")); ver != "" {
		return ver
	}
	if ver := kimiDesktopPackageJSONVersion(filepath.Join(appRoot, "Contents", "Resources", "app", "package.json")); ver != "" {
		return ver
	}
	return kimiAsarPackageVersion(filepath.Join(appRoot, "Contents", "Resources", "app.asar"))
}

func kimiDesktopBundleVersionNear(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err == nil && resolved != "" {
		p = resolved
	}
	dir := p
	if fi, statErr := os.Stat(p); statErr != nil || !fi.IsDir() {
		dir = filepath.Dir(p)
	}
	for range 5 {
		for _, pkgPath := range []string{
			filepath.Join(dir, "package.json"),
			filepath.Join(dir, "resources", "app", "package.json"),
			filepath.Join(dir, "Contents", "Resources", "app", "package.json"),
		} {
			if ver := kimiDesktopPackageJSONVersion(pkgPath); ver != "" {
				return ver
			}
		}
		for _, asarPath := range []string{
			filepath.Join(dir, "resources", "app.asar"),
			filepath.Join(dir, "Contents", "Resources", "app.asar"),
		} {
			if ver := kimiAsarPackageVersion(asarPath); ver != "" {
				return ver
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func kimiInfoPlistVersion(plistPath string) string {
	b, err := readLimitedFile(plistPath, 1<<20)
	if err != nil {
		return ""
	}
	if m := plistShortVersionRe.FindSubmatch(b); len(m) == 2 {
		return strings.TrimSpace(string(m[1]))
	}
	if m := plistBundleVersionRe.FindSubmatch(b); len(m) == 2 {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}

func isKimiDesktopPackageName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "kimi-code-app", "kimi-code-desktop", "kimi-desktop",
		"@moonshot-ai/kimi-code-app", "@moonshot-ai/kimi-code-desktop":
		return true
	default:
		return false
	}
}

func kimiDesktopPackageJSONVersion(path string) string {
	b, err := readLimitedFile(path, 256*1024)
	if err != nil {
		return ""
	}
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &pkg) != nil || !isKimiDesktopPackageName(pkg.Name) {
		return ""
	}
	return strings.TrimSpace(pkg.Version)
}

func kimiAsarPackageVersion(asarPath string) string {
	f, err := os.Open(asarPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	var hdr [16]byte
	if _, readErr := io.ReadFull(f, hdr[:]); readErr != nil {
		return ""
	}
	if binary.LittleEndian.Uint32(hdr[0:4]) != 4 {
		return ""
	}
	headerSize := binary.LittleEndian.Uint32(hdr[4:8])
	jsonLen := binary.LittleEndian.Uint32(hdr[12:16])
	if headerSize < 8 || headerSize > 8*1024*1024 || jsonLen == 0 || jsonLen > headerSize-8 || jsonLen > 4*1024*1024 {
		return ""
	}
	jsonBuf := make([]byte, jsonLen)
	if _, readErr := io.ReadFull(f, jsonBuf); readErr != nil {
		return ""
	}
	var idx struct {
		Files map[string]struct {
			Offset string `json:"offset"`
			Size   int64  `json:"size"`
		} `json:"files"`
	}
	if json.Unmarshal(jsonBuf, &idx) != nil {
		return ""
	}
	entry, ok := idx.Files["package.json"]
	if !ok || entry.Size <= 0 || entry.Size > 256*1024 {
		return ""
	}
	offset, err := strconv.ParseInt(entry.Offset, 10, 64)
	if err != nil || offset < 0 {
		return ""
	}
	dataStart := int64(8) + int64(headerSize)
	if offset > math.MaxInt64-dataStart {
		return ""
	}
	if _, seekErr := f.Seek(dataStart+offset, io.SeekStart); seekErr != nil {
		return ""
	}
	pkgBuf := make([]byte, entry.Size)
	if _, readErr := io.ReadFull(f, pkgBuf); readErr != nil {
		return ""
	}
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(pkgBuf, &pkg) != nil || !isKimiDesktopPackageName(pkg.Name) {
		return ""
	}
	return strings.TrimSpace(pkg.Version)
}

func readLimitedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, statErr := f.Stat(); statErr == nil && fi.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, maxBytes)
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func kimiPackageVersionNear(bin string) string {
	resolved, err := filepath.EvalSymlinks(bin)
	if err != nil {
		resolved = bin
	}
	dir := filepath.Dir(resolved)
	for range 5 {
		candidates := []string{
			filepath.Join(dir, "package.json"),
			filepath.Join(dir, "node_modules", "@moonshot-ai", "kimi-code", "package.json"),
			filepath.Join(dir, "lib", "node_modules", "@moonshot-ai", "kimi-code", "package.json"),
		}
		for _, p := range candidates {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			var pkg struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if json.Unmarshal(b, &pkg) == nil && pkg.Name == "@moonshot-ai/kimi-code" && pkg.Version != "" {
				return pkg.Version
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func kimiSemverAtLeast29(raw string) bool {
	return kimiSemverAtLeast(raw, 2, 9)
}

func kimiDesktopSemverAtLeast16(raw string) bool {
	return kimiSemverAtLeast(raw, 1, 6)
}

func kimiSemverAtLeast(raw string, wantMajor, wantMinor int) bool {
	major, minor, _, ok := parseKimiSemver(raw)
	if !ok {
		return false
	}
	return major > wantMajor || (major == wantMajor && minor >= wantMinor)
}

func hasSemverBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}
	prev := rune(s[i-1])
	if prev == 'v' || prev == 'V' {
		if i == 1 {
			return true
		}
		pprev := rune(s[i-2])
		return !unicode.IsLetter(pprev) && !unicode.IsDigit(pprev) && pprev != '.'
	}
	return !unicode.IsLetter(prev) && !unicode.IsDigit(prev) && prev != '.'
}

func parseKimiSemver(s string) (major, minor, patch int, ok bool) {
	for i := 0; i < len(s); i++ {
		if !unicode.IsDigit(rune(s[i])) {
			continue
		}
		// Require a word boundary (or standalone v prefix) so rejected prefixes cannot match via a following dot.
		if !hasSemverBoundary(s, i) {
			continue
		}
		j := i
		for j < len(s) && (unicode.IsDigit(rune(s[j])) || s[j] == '.') {
			j++
		}
		parts := strings.Split(s[i:j], ".")
		if len(parts) < 2 {
			i = j
			continue
		}
		maj, err1 := strconv.Atoi(parts[0])
		mn, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil {
			i = j
			continue
		}
		var pat int
		if len(parts) >= 3 && parts[2] != "" {
			pat, _ = strconv.Atoi(parts[2])
		}
		return maj, mn, pat, true
	}
	return 0, 0, 0, false
}

// runKimiHook handles Kimi Code's version-gated SessionStart and PostToolUse
// hooks while keeping <= 2.8.x behavior intact on older installs.
func runKimiHook(dir, name string, rest []string, cmd command) error {
	clean, _ := withoutFlag(rest, "--kimi")
	if stdinIsTerminal() {
		return cmd(dir, clean)
	}
	switch name {
	case "hook-context":
		return runKimiContextHook(dir, clean, cmd)
	case "hook-tool-after":
		return runKimiToolAfterHook(dir, clean, cmd)
	default:
		return runHookDeferred(dir, name, clean, cmd)
	}
}

func runKimiToolAfterHook(dir string, rest []string, cmd command) error {
	raw := readHookStdin()
	key, _ := readDeferredPayload(raw)
	var payload struct {
		HookEventName string          `json:"hook_event_name"`
		ToolName      string          `json:"tool_name"`
		LLMToolName   string          `json:"llm_tool_name"`
		IsError       bool            `json:"is_error"`
		ToolOutput    json.RawMessage `json:"tool_output"`
		ToolOutputCam json.RawMessage `json:"toolOutput"`
	}
	_ = json.Unmarshal(raw, &payload)
	toolName := adoptGrok(payload.ToolName, payload.LLMToolName)
	toolOutput, hasOutput := parseKimiToolOutput(payload.ToolOutput, payload.ToolOutputCam)

	var out []byte
	err := withStdin(raw, func() error {
		var cerr error
		out, cerr = captureDeferredStdout(func() error { return cmd(dir, rest) })
		return cerr
	})
	afterText := hookOutputContext(out)

	// Kimi CLI >= 2.9 / Desktop >= 1.6 passes output.slice(0, 2000) in UTF-16
	// code units; replacing at the 2000-unit boundary would drop the tail of
	// longer tool results (#6198). Probe host capability last so Bash, errors,
	// and oversized results skip process inspection.
	canInline := (payload.HookEventName == "" || payload.HookEventName == "PostToolUse") &&
		!payload.IsError &&
		(toolName == "Edit" || toolName == "Write") &&
		hasOutput &&
		len(utf16.Encode([]rune(toolOutput))) < 2000 &&
		kimiSupportsHookOutputsFor(raw)
	if !canInline {
		if afterText != "" {
			deferText(dir, key, "hook-tool-after", afterText)
		}
		return err
	}

	note := joinKimiRecallParts(takeDeferred(dir, key), afterText)
	if note == "" {
		return err
	}
	combined := note
	if toolOutput != "" {
		combined = toolOutput + "\n\n" + note
	}
	var resp struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			UpdatedToolOutput string `json:"updatedToolOutput"`
		} `json:"hookSpecificOutput"`
	}
	resp.HookSpecificOutput.HookEventName = "PostToolUse"
	resp.HookSpecificOutput.UpdatedToolOutput = combined
	b, merr := json.Marshal(resp)
	if merr != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, string(b))
	return err
}

func parseKimiToolOutput(candidates ...json.RawMessage) (string, bool) {
	for _, raw := range candidates {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '"' {
			continue
		}
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s, true
		}
	}
	return "", false
}

func joinKimiRecallParts(parts ...string) string {
	var nonEmpty []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	return strings.Join(nonEmpty, "\n\n")
}

func runKimiContextHook(dir string, rest []string, cmd command) error {
	raw := readHookStdin()
	if !kimiSupportsHookOutputsFor(raw) {
		return nil
	}
	key, event := readDeferredPayload(raw)
	args := rest
	if !hasFlag(args, "--once") {
		args = append(append([]string(nil), args...), "--once")
	}
	var out []byte
	err := withStdin(raw, func() error {
		var cerr error
		out, cerr = captureDeferredStdout(func() error { return cmd(dir, args) })
		return cerr
	})
	plain := hasFlag(args, "--plain")
	if len(bytes.TrimSpace(out)) > 0 || hasDeferredFor(dir, key) {
		_, _ = os.Stdout.Write(withDeferred(out, takeDeferred(dir, key), plain, claudeEventName(event, "hook-context")))
	}
	return err
}
