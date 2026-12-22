package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/wiring"
)

func dejaEntryKey(m map[string]any) string {
	return wiring.DejaEntryKey(m, isDejaBinaryToken)
}

func leftDejaEntriesNote(m map[string]any) string {
	return wiring.LeftDejaEntriesNote(m, mcpEntryRunsDeja)
}

func leftNamedDejaEntriesNote(keys []string) string {
	return wiring.LeftNamedDejaEntriesNote(keys)
}

func naturalList(xs []string) string {
	return wiring.NaturalList(xs)
}

func replacedEntryNote(prev, entry any) string {
	return wiring.ReplacedEntryNote(prev, entry, sameDejaCommand, safeForStatusline)
}

// sameDejaCommand reports whether an entry that ran was runs the deja that now
// does: the same path or, now being the launcher, the binary it wraps or a
// launcher an older install wrote. The MCP entries moved to the launcher
// (#5323) said "replaced … which ran <deja>" on every upgrade from this very
// binary — the noise #2479 took out.
func sameDejaCommand(was, now string) bool {
	if was == now {
		return true
	}
	l := dejaLauncherPath()
	if l == "" || now != l {
		return false
	}
	if filepath.Base(was) == filepath.Base(l) {
		return true
	}
	cur, err := os.ReadFile(l)
	if err != nil {
		return false
	}
	if string(cur) == dejaLauncherScript(was) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(was)
	return err == nil && string(cur) == dejaLauncherScript(resolved)
}

func entryRunsDeja(entry map[string]any) bool {
	return wiring.EntryRunsDeja(entry, isDejaBinaryToken)
}

func withOtherDejaEntries(note string, servers map[string]any, mine string) string {
	return wiring.WithOtherDejaEntries(note, servers, mine, isDejaBinaryToken)
}

func otherDejaEntriesNote(servers map[string]any, mine string) string {
	return wiring.OtherDejaEntriesNote(servers, mine, isDejaBinaryToken)
}

func withOtherDejaNames(note string, names []string) string {
	return wiring.WithOtherDejaNames(note, names)
}

func otherDejaNamesNote(names []string) string {
	return wiring.OtherDejaNamesNote(names)
}

func entryIsDejaServer(entry map[string]any) bool {
	return wiring.EntryIsDejaServer(entry, isDejaBinaryToken)
}

func dejaServerArgs(entry map[string]any) bool {
	return wiring.DejaServerArgs(entry)
}

func commandListRunsMCP(words []any) bool {
	return wiring.CommandListRunsMCP(words)
}

func isPortableDejaToken(tok string) bool {
	return wiring.IsPortableDejaToken(tok)
}

func portablePathCommand(entry map[string]any) bool {
	return wiring.PortablePathCommand(entry)
}

func mergeDejaEntry(prev any, entry map[string]any) (map[string]any, string) {
	return wiring.MergeDejaEntry(prev, entry, isDejaBinaryToken, sameDejaCommand, safeForStatusline)
}

// installClientOffNotes are the lines an install adds when the client it just
// wrote has deja switched off by a switch install does not touch, so a plain
// `updated` does not read as working (#4468, #4469). The entry's own switch
// is left to the writer, which knows whether it kept it.
func installClientOffNotes(target string) []string {
	base := strings.TrimSuffix(target, "-auto")
	mcp, hooks := base, base
	switch base {
	case "claude", "claude-code":
		mcp, hooks = "claude-code", "claude-code"
	case "codex":
		hooks = "codex-hook"
	}
	var notes []string
	if base != target {
		if n := clientHooksOff(hooks); n != "" {
			notes = append(notes, n)
		}
	}
	if !skippingMCP {
		if n := clientMCPDenied(mcp); n != "" {
			notes = append(notes, n)
		}
		if mcp == "workbuddy" {
			if n := workBuddyUntrustedNote(); n != "" {
				notes = append(notes, n)
			}
		}
	}
	return notes
}

// claudeCleanupNote is what install says over Claude Code wiring when its
// cleanupPeriodDays sweep runs at the default 30 days or sooner: it deletes
// transcripts without a word, and nobody learns deja kept them until one is
// missing. The setting is the person's, so it is named and left alone.
func claudeCleanupNote(target string) string {
	if base := strings.TrimSuffix(target, "-auto"); base != "claude" && base != "claude-code" {
		return ""
	}
	days, ok := claudeCleanupDays(filepath.Join(sources.ClaudeConfigDir(), "settings.json"))
	if !ok || days > 30 {
		return ""
	}
	return fmt.Sprintf("Claude Code deletes transcripts after %d day%s; deja keeps a copy of each one it indexes from now on", days, pluralS(days))
}

const switchedOffNote = wiring.SwitchedOffNote

func keepSwitch(prev any, next map[string]any) string {
	return wiring.KeepSwitch(prev, next)
}

func entrySwitchHonored(client string) bool {
	return wiring.EntrySwitchHonored(client)
}

func entrySwitchKeys(client string) []string {
	return wiring.EntrySwitchKeys(client)
}

func entrySwitchedOffFor(client string, entry map[string]any) bool {
	return wiring.EntrySwitchedOffFor(client, entry)
}

func dropNotePart(note, part string) string {
	return wiring.DropNotePart(note, part)
}

func entrySwitchedOff(entry map[string]any) bool {
	return wiring.EntrySwitchedOff(entry)
}

func sameEntry(a, b any) bool {
	return wiring.SameEntry(a, b)
}

func entryCommandName(entry any) string {
	return wiring.EntryCommandName(entry)
}

func mcpServerEntry(exe string) map[string]any {
	return wiring.MCPServerEntry(exe)
}

func mcpCommandArgs(exe string) (string, []string) {
	return wiring.MCPCommandArgs(exe)
}

// installCursor wires the MCP server into Cursor's global config
// (~/.cursor/mcp.json). Gemini CLI and Antigravity use the identical
// mcpServers shape in their own files.
func installCursor(exe string, uninstall bool) (installResult, error) {
	res, err := wireRegisteredJSONMCP("cursor", exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	if !entrySwitchHonored("cursor") {
		res.Note = dropNotePart(res.Note, switchedOffNote)
	}
	dropRes, err := installMCPTier1DropIn(filepath.Join(sources.CursorCLIHome(), "rules", "deja.mdc"), cursorRulesFile(), retiredCursorDropIns(), false, uninstall)
	if err != nil {
		return installResult{}, err
	}
	return wroteAll(res, dropRes), nil
}

// copilotMCPConfigPath is where Copilot CLI reads its MCP servers. Doctor reads
// the same file install writes; it used to read the guidance skill instead and
// said wired with no server registered (#4232).
func copilotMCPConfigPath() string {
	return filepath.Join(sources.CopilotHome(), "mcp-config.json")
}

// installCopilotMCP wires deja into GitHub Copilot CLI's MCP registry
// (mcp-config.json under $COPILOT_HOME, or ~/.copilot). Copilot's schema
// differs from the common mcpServers shape: entries carry a type and an
// enabled-tools list.
func installCopilotMCP(exe string, uninstall bool) (installResult, error) {
	return wireRegisteredJSONMCP("copilot", exe, uninstall)
}

// installOpenClawMCP wires deja into openclaw.json — OpenClaw keeps MCP
// servers under mcp.servers, not the common mcpServers root.
func installOpenClawMCP(exe string, uninstall bool) (installResult, error) {
	if !uninstall {
		if err := openclawIncludeRefuse(exe, false); err != nil {
			return installResult{}, err
		}
	}
	res, err := installOpenClawMCPEntry(exe, uninstall)
	if err == nil && uninstall {
		res.Note = joinNotesWith("; ", res.Note, openclawIncludedLeftNote(false))
	}
	return res, err
}

func installOpenClawMCPEntry(exe string, uninstall bool) (installResult, error) {
	return wireRegisteredMCP("openclaw", exe, uninstall)
}

// firstDirThatTakesAWrite is the directory a write would actually land in: the
// config's own directory once it exists, and otherwise the nearest parent that
// does, since install creates what is missing under it. os.Stat rather than a
// Lstat: the write follows a symlinked directory, so the question has to
// follow it too.
func firstDirThatTakesAWrite(dir string) string {
	return wiring.FirstDirThatTakesAWrite(dir)
}

// mcpConfigReadable asks only whether the config can be read and parsed —
// deliberately not whether its block is a shape deja edits. On the way out,
// a block deja never wrote is left alone and reported unchanged (#2399), so
// naming it as a host deja gave up on would be wrong.
func mcpConfigReadable(path string) error {
	old, err := readConfig(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(old)) == 0 {
		return nil
	}
	_, err = parseConfigRoot(path, old)
	return err
}

// parseConfigRoot decodes a config the writers edit, comments and all. It
// returns a nil root only for an empty file; `null` is an error, since it
// decodes into a nil map without one and the writer then assigns into it.
func parseConfigRoot(path string, old []byte) (map[string]any, error) {
	return wiring.ParseConfigRoot(path, old, configIsJSONC, stripJSONComments)
}

// mcpEntryWritable asks whether installMCPJSON could write its entry into this
// config, without writing anything.
//
// It has to accept exactly what the writer accepts: a comment is not a broken
// file (#1664), so a JSONC config passes here and is edited as text. What it
// catches is the config the writer would refuse — one that does not parse, or
// whose block is something other than an object.
func mcpEntryWritable(path, blockKey string) error {
	old, err := readConfig(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(old)) == 0 {
		return nil
	}
	jsonc := configIsJSONC(old)
	root, err := parseConfigRoot(path, old)
	if err != nil {
		return err
	}
	if jsonc {
		// The text writer inserts rather than replaces, so a key holding
		// anything but an object would end up in the file twice with the
		// reader's value winning — writeJSONCEntry refuses those, and so must
		// this (#2740). It also needs a top-level object to insert into.
		if v, present := root[blockKey]; present {
			if _, isObject := v.(map[string]any); !isObject {
				return fmt.Errorf("%s: %q is not an object deja can edit — left as it was", path, blockKey)
			}
		}
		if zedTopLevelOpen(string(old)) < 0 {
			return fmt.Errorf("%s: does not look like a settings object; add %q by hand", path, blockKey)
		}
	}
	_, _, err = mcpBlock(root, blockKey, path)
	return err
}

func installMCPJSON(path, exe string, uninstall bool) (installResult, error) {
	command, args := mcpCommandArgs(exe)
	return installMCPJSONEntry(path, map[string]any{"command": command, "args": args}, uninstall)
}

// installMCPJSONEntry is installMCPJSON for an entry that carries more than
// the command (#4709).
func installMCPJSONEntry(path string, entry map[string]any, uninstall bool) (installResult, error) {
	return runJSONMCPSpec(path, "mcpServers", entry, uninstall, false)
}

// autoTargetFor maps a detected harness to the deepest integration it has: the
// -auto target where one exists, the plain one otherwise (the IDE extensions,
// where an MCP server is as far as it goes).
//
// This was a hand-written switch, and the two harnesses added after it was
// written fell through to the default — so `deja install --auto` wired their
// MCP server and quietly left auto-recall off on a machine that has it.
func autoTargetFor(detected string) string {
	// Detection reports Claude as "claude-code" while its target is "claude".
	base := detected
	if base == "claude-code" {
		base = "claude"
	}
	for _, name := range installTargetNames() {
		if name == base+"-auto" {
			return name
		}
	}
	return detected
}

// claudeHooksOnDisk reports whether Claude Code's settings.json already holds at
// least one of deja's wired hook entries.
func claudeHooksOnDisk() bool {
	b, err := os.ReadFile(filepath.Join(sources.ClaudeConfigDir(), "settings.json"))
	if err != nil {
		return false
	}
	var root map[string]any
	if json.Unmarshal(b, &root) != nil {
		return false
	}
	hooks, _ := root["hooks"].(map[string]any)
	for _, h := range claudeWiring() {
		if hookEventWired(hooks, h.Event, h.Sub) {
			return true
		}
	}
	return false
}

// codexHooksOnDisk reports whether Codex's hooks.json holds any of deja's
// entries, ignoring plugin-only installs and user-defined hooks.
func codexHooksOnDisk() bool {
	b, err := os.ReadFile(filepath.Join(sources.CodexHome(), "hooks.json"))
	if err != nil {
		return false
	}
	var root map[string]any
	if json.Unmarshal(b, &root) != nil {
		return false
	}
	hooks, _ := root["hooks"].(map[string]any)
	return codexHooksHoldDejas(hooks)
}

// vsCodeStatusOnDisk reports whether vscode-auto's status extension directory
// exists on disk; vscode shares its hook file with copilot-auto, so checking
// the hook file alone would misclassify a copilot-auto install as vscode-auto.
func vsCodeStatusOnDisk() bool {
	prefix := vsCodeStatusID + "-"
	for _, extDir := range vsCodeExtensionDirs() {
		entries, err := os.ReadDir(extDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
				return true
			}
		}
	}
	return false
}

// autoHookOnDisk reports whether an auto-wiring row has deja's hook or plugin
// present on disk. Non-hook guidance/context rows (a.kind != "") are skipped so
// plain MCP installs cannot falsely promote to -auto.
func autoHookOnDisk(a autoWiring) bool {
	if a.kind != "" {
		return false
	}
	if a.name == "vscode" {
		return vsCodeStatusOnDisk()
	}
	b, err := os.ReadFile(a.path())
	if err != nil {
		return false
	}
	text := string(b)
	return (a.marker != "" && strings.Contains(text, a.marker)) || dejaHookIn(text)
}

// withWiredAutoTargets appends the -auto sibling of each target that is already
// recorded in wiring.json or still has deja hooks on disk, so `deja install --all`
// refreshes the hook layer it finds rather than dropping unrecorded hooks or
// writing only the server one.
//
// It exists for DeepSeek Harness, where both layers are entries in one patch
// list: installing the plain target there takes the auto row out and deletes
// the plugin, which is the documented way to drop back from --auto — and it
// meant `install --all`, the ordinary "wire everything again" command, ended
// auto-recall for anyone who had it, with the report saying only "updated"
// (#3687). Added after the target rather than instead of it, because most
// -auto writers write hooks alone and the server layer still has to be run.
func withWiredAutoTargets(targets []string) []string {
	wired := map[string]bool{}
	for _, t := range readWiringState().Targets {
		wired[t] = true
	}
	// `deja install dsh-auto` went unrecorded until the alias was fixed, so
	// those machines' record says nothing about deepseek-auto and --all took
	// auto.js away (#3687). deja's own auto.js on disk says it was wired.
	if dshGeneratedAutoOnDisk() {
		wired["deepseek-auto"] = true
	}
	autoNameFor := func(t string) string {
		// Claude's detected name is not its hook target's stem, the one case
		// withAutoTargets also has to spell out.
		if t == "claude-code" {
			return "claude-auto"
		}
		return strings.TrimSuffix(t, "-auto") + "-auto"
	}
	needed := make(map[string]bool, len(targets))
	for _, t := range targets {
		auto := autoNameFor(t)
		if auto != t && !wired[auto] {
			needed[auto] = true
		}
	}
	if len(needed) > 0 {
		if needed["claude-auto"] && claudeHooksOnDisk() {
			wired["claude-auto"] = true
		}
		if needed["codex-auto"] && codexHooksOnDisk() {
			wired["codex-auto"] = true
		}
		for _, a := range autoWirings() {
			auto := a.name + "-auto"
			if needed[auto] && !wired[auto] && autoHookOnDisk(a) {
				wired[auto] = true
			}
		}
	}
	out := make([]string, 0, len(targets))
	for _, t := range targets {
		out = append(out, t)
		auto := autoNameFor(t)
		if auto != t && wired[auto] && !slices.Contains(targets, auto) {
			out = append(out, auto)
		}
	}
	return out
}

// withAutoTargets pairs each target with its -auto sibling where one exists,
// keeping the original order so the report reads harness by harness.
func withAutoTargets(targets []string) []string {
	known := map[string]bool{}
	for _, name := range installTargetNames() {
		known[name] = true
	}
	// Detection reports Claude as "claude-code" while its hook target is
	// "claude-auto"; without this the slash command and hooks survive a
	// full uninstall.
	autoName := map[string]string{"claude-code": "claude-auto"}
	out := make([]string, 0, len(targets)*2)
	seen := map[string]bool{}
	for _, t := range targets {
		// `deja install dsh-auto` works, so `deja uninstall dsh-auto` has to:
		// an alias missed the name list here and the run was refused.
		if canonical, ok := installTargetAliases[t]; ok {
			t = canonical
		}
		base := strings.TrimSuffix(t, "-auto")
		if alias, ok := autoName[base]; ok {
			for _, candidate := range []string{base, alias} {
				if !seen[candidate] {
					seen[candidate] = true
					out = append(out, candidate)
				}
			}
			continue
		}
		for _, candidate := range []string{base, base + "-auto"} {
			if !known[candidate] || seen[candidate] {
				continue
			}
			seen[candidate] = true
			out = append(out, candidate)
		}
	}
	return out
}

// targetUnknownError marks a refusal for a name that is no target at all, so a
// run made only of those can say so without the partial-run summary.
type targetUnknownError struct{ error }

func allUnknownTargets(errs []error) bool {
	for _, e := range errs {
		var u targetUnknownError
		if !errors.As(e, &u) {
			return false
		}
	}
	return len(errs) > 0
}

// unknownTargetError names what would have worked. There are two dozen targets
// and the difference between them is a few characters, so a bare "unknown
// target" leaves someone who typed `claud` guessing — while `deja completion`
// two commands away lists its three valid values.
func unknownTargetError(target string) error {
	return targetUnknownError{unknownTargetMessage(target)}
}

func unknownTargetMessage(target string) error {
	names := installTargetNames()
	// `kiro-auto` is one edit from `kimi-auto`, and following that hint wires a
	// different agent. A known target with `-auto` on it is someone asking for
	// recall wiring that target does not have (#4301).
	if base, ok := strings.CutSuffix(strings.ToLower(strings.TrimSpace(target)), "-auto"); ok && base != "" {
		if slices.Contains(names, base) {
			return fmt.Errorf("unknown target %q — %s has no -auto target; `deja install %s` wires it", target, base, base)
		}
	}
	if near := nearestTarget(target, names); near != "" {
		return fmt.Errorf("unknown target %q — did you mean %q?", target, near)
	}
	return fmt.Errorf("unknown target %q — try one of: %s, or --all / --auto", target, strings.Join(names, ", "))
}

// nearestTarget finds a target within one edit of what was typed, which covers
// the ways a name is actually got wrong: a dropped letter, a doubled one, a
// transposition.
func nearestTarget(typed string, names []string) string {
	typed = strings.ToLower(strings.TrimSpace(typed))
	if typed == "" {
		return ""
	}
	// A truncated name is the commonest miss — `claud` for claude-code — and it
	// is far from the full string by edit distance, so check prefixes first.
	for _, n := range names {
		if strings.HasPrefix(n, typed) {
			return n
		}
	}
	best, bestDist := "", 3
	for _, n := range names {
		if d := editDistance(typed, n); d < bestDist {
			best, bestDist = n, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// installTargetNames is the one list of what `deja install` accepts. Shell
// completion and doctor's coverage test both read it, so a harness added to
// installTarget without appearing here is caught rather than quietly missing
// from both.
func installTargetNames() []string {
	names := []string{
		"claude-code", "claude-auto",
		"codex", "codex-auto",
		"opencode", "opencode-auto",
		"cursor", "cursor-auto",
		"gemini", "gemini-auto",
		"antigravity", "antigravity-auto",
		"qwen", "qwen-auto",
		"gigacode", "gigacode-auto",
		"codebuddy", "codebuddy-auto",
		"workbuddy", "workbuddy-auto",
		"trae", "trae-auto",
		"trae-ide", "trae-ide-auto",
		"muse", "muse-auto",
		// MiniMax Code: the MCP entry alone, and the package that adds the
		// hooks beside it.
		"mcode", "mcode-auto",
		"kimi", "kimi-auto",
		"hermes", "hermes-auto",
		"pi", "pi-auto",
		"omp", "omp-auto",
		"amp", "amp-auto",
		"prime", "prime-auto",
		"deepseek", "deepseek-auto",
		"openclaw", "openclaw-auto",
		"reasonix", "reasonix-auto",
		"cline", "cline-auto",
		"goose", "goose-auto",
		"crush", "crush-auto",
		"grok", "grok-auto", "copilot", "copilot-auto", "roo", "kilocode", "kilocode-auto", "mimo", "mimo-auto", "omnigent", "omnigent-auto", "orca", "orca-auto", "cherrystudio", "cherrystudio-auto", "kiro", "kiro-auto", "senpi", "senpi-auto", "kimchi", "kimchi-auto", "codewhale", "codewhale-auto", "junie", "junie-auto", "jetbrains", "windsurf", "gjc", "gjc-auto", "zcode", "zcode-auto", "commandcode", "commandcode-auto", "clawcode", "clawcode-auto", "ante", "aider",
		// Continue keeps the server and the slash command in one assistant
		// config, and its skill in the folder beside it; there is no hook to
		// wire, so there is nothing an -auto target would add (#3062).
		"continue",
		// VS Code Copilot Chat's hooks are the file Copilot CLI's are in, so
		// vscode-auto and copilot-auto write the same one.
		"vscode", "vscode-auto",
		// Zed's agent takes MCP servers and nothing else: no CLI to hand a
		// prompt to, so there is no -auto pair to install.
		"zed",
		// Devin CLI reads Claude-shaped hooks from its own config.json and
		// MCP servers from mcp_config.json — the pair exists.
		"devin", "devin-auto",
		"freehand", "freehand-auto",
		"qoder", "qoder-auto",
		"statusline",
	}
	// Not a harness, and deliberately not "-auto": that suffix means a
	// harness's auto-recall hook, and this is the timer that keeps this
	// machine's memory in step with the others. It belongs in this list
	// because `deja install --all` is where someone setting up a second
	// machine looks — but only where deja can actually schedule anything.
	// Offering a target that always fails is worse than not offering it.
	if syncTimerSchedulable(runtime.GOOS) {
		names = append(names, "sync-timer")
	}
	return names
}

// syncTimerSchedulable reports whether this platform has a service manager the
// timer knows how to write for. Taking the platform as an argument keeps the
// answer checkable from any machine.
func syncTimerSchedulable(goos string) bool {
	return goos == "darwin" || goos == "linux" || goos == "windows"
}

// noAgentConfigHere answers the machine that has never run one of these agents.
//
// Every other empty answer in this binary says what it looked for and what to do
// next — a bare word someone has to go look up is the worst possible answer in
// this position (#830), and `deja last` on the same machine prints "no agent
// history was found on this machine; `deja sources` shows where deja looked".
// `--auto` and `--all` printed one line, "no known agent config directories
// found", and stopped. It is the second command the README hands someone, so
// that line was read as a failure with nothing after it.
func noAgentConfigHere(uninstall bool) {
	fmt.Printf("no agent config found on this machine — deja looked for the config of all %d agents it can wire; `deja doctor --sources` lists every store it reads\n", len(existingTargetChecks()))
	if uninstall {
		fmt.Println("nothing to remove.")
		return
	}
	fmt.Println("nothing to wire yet: run this again once an agent has written its first session, or name one now to wire it ahead of time — `deja install claude`")
}

// existingTargetChecks is what says a harness is on this machine: one path the
// harness itself creates, per install target. Named rather than inline so the
// test that holds it to the target list can ask for a path instead of
// repeating the platform switches (#3192).
func existingTargetChecks() map[string]string {
	descs := harnessRegistry().Descriptors()
	checks := make(map[string]string, len(descs))
	for _, d := range descs {
		if d.AppSentinels == nil {
			continue
		}
		sentinels := d.AppSentinels()
		if len(sentinels) > 0 {
			checks[d.Name] = sentinels[0]
		}
	}
	return checks
}
