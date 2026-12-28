package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// A rule someone gives one agent never reaches the others. On the machine this
// was measured on, seven rules had been given again in at least two sessions and
// two different harnesses, and the opencode rules file — the harness with the
// most sessions in the index — held none of what the Claude Code one did
// (#4086). So the reader keeps their rules in one file, and deja copies it as a
// marked block into each agent's own global rules file, the way it already
// shares AGENTS.md with its reader for guidance.

const (
	rulesStart = "<!-- deja rules:start -->"
	rulesEnd   = "<!-- deja rules:end -->"
	// Every agent carries the block in every session, whether or not the
	// question has anything to do with it, so the file is kept to what a person
	// would write as standing rules rather than a manual.
	rulesMaxBytes = 8 << 10
)

// rulesHarnesses are the harnesses whose global rules file deja knows, in the
// order `deja rules` lists them.
var rulesHarnesses = []string{"claude-code", "codex", "opencode", "gemini", "qwen", "gigacode", "kimi", "grok", "goose", "copilot", "vscode", "cline", "kilocode", "mimo", "omnigent", "orca", "zed", "antigravity", "cherrystudio", "hermes", "aider", "continue", "trae", "trae-ide", "pi", "omp", "senpi", "gjc", "prime", "kimchi", "codewhale", "junie", "crush", "codebuddy", "workbuddy", "commandcode", "kiro", "roo", "zcode", "amp", "cursor", "windsurf", "deepseek", "openclaw", "reasonix", "muse", "devin", "ante", "freehand", "qoder"}

// rulesPath is the file a harness reads its global rules from, or "" when deja
// does not know one. Only paths something already showed reach the model —
// most of them a marker in the file arriving at a stub endpoint, Zed, the
// Cline extension and Cursor from their source, prime and Senpi from theirs: a
// block in a file the agent never reads looks like a rule that was delivered.
func rulesPath(harness string) string {
	return rulesFileFor(harness).path
}

// rulesFile is where one harness's copy goes. A shared file is the user's own
// and gets a marked block; a file deja owns alone sits in a rules directory the
// harness loads whole, and carries header (frontmatter the harness needs to
// load it in every session) above the block. root is the agent's own directory:
// it has to exist, because a file under a directory the agent never made is one
// nothing reads, but the rules directory under it may be created.
type rulesFile struct {
	path, root, header string
	// existing is a file deja may add to but never create.
	existing bool
	// maxRunes is an optional character cap the host enforces on the whole file.
	maxRunes int
}

// ready is whether deja can write f: the agent's directory is there, and so is
// the file when it is one deja must not create.
func (f rulesFile) ready() bool {
	return f.path != "" && dirExists(f.root) && (!f.existing || fileExists(f.path))
}

func sharedRules(path string) rulesFile {
	return rulesFile{path: path, root: filepath.Dir(path)}
}

func firstClaudeFallbackRules(dir string) rulesFile {
	return rulesFile{path: firstExisting(filepath.Join(dir, "AGENTS.md"), filepath.Join(sources.ClaudeConfigDir(), "CLAUDE.md")), root: dir}
}

func cherrystudioRules() rulesFile {
	for _, r := range sources.CherryStudioRoots() {
		if dir := filepath.Dir(r); filepath.Base(filepath.Dir(dir)) == "Agents" {
			return sharedRules(filepath.Join(dir, "CLAUDE.md"))
		}
	}
	return rulesFile{}
}

func kilocodeRules() rulesFile {
	dir := kilocodeCLIConfigDir()
	if p := os.Getenv("KILO_CONFIG_DIR"); p != "" {
		dir = p
	}
	return firstClaudeFallbackRules(dir)
}

func clineRules() rulesFile {
	dir := os.Getenv("CLINE_DIR")
	if dir == "" {
		dir = filepath.Join(homeDir(), ".cline")
	}
	return rulesFile{path: filepath.Join(dir, "rules", "deja-rules.md"), root: dir}
}

func ompGjcRules(harness string) rulesFile {
	dir := sources.OmpConfigDir()
	if harness == "gjc" {
		dir = sources.GjcConfigDir()
	}
	return rulesFile{root: dir, path: firstExisting(filepath.Join(dir, "AGENTS.md"),
		filepath.Join(sources.ClaudeConfigDir(), "CLAUDE.md"),
		filepath.Join(sources.CodexHome(), "AGENTS.md"),
		filepath.Join(sources.GeminiHome(), "GEMINI.md"))}
}

func rulesFileFor(harness string) rulesFile {
	if name, ok := strings.CutPrefix(harness, "hermes:"); ok {
		dir := filepath.Join(sources.HermesProfilesRoot(), name)
		return rulesFile{path: filepath.Join(dir, "SOUL.md"), root: dir, existing: true}
	}
	switch harness {
	case "claude-code":
		return sharedRules(filepath.Join(sources.ClaudeConfigDir(), "CLAUDE.md"))
	case "codex":
		return sharedRules(filepath.Join(sources.CodexHome(), "AGENTS.md"))
	case "opencode":
		// Same first-file-wins loader as Kilo (see below).
		return firstClaudeFallbackRules(filepath.Join(opencodeConfigHome(), "opencode"))
	case "gemini":
		return sharedRules(filepath.Join(sources.GeminiHome(), "GEMINI.md"))
	case "qwen":
		return sharedRules(filepath.Join(sources.QwenConfigDir(), "QWEN.md"))
	case "gigacode":
		return sharedRules(filepath.Join(sources.GigaCodeConfigDir(), "GIGACODE.md"))
	case "kimi":
		return sharedRules(filepath.Join(sources.KimiConfigDir(), "AGENTS.md"))
	case "grok":
		return sharedRules(filepath.Join(sources.GrokHome(), "AGENTS.md"))
	case "goose":
		return sharedRules(gooseHintsPath())
	case "copilot":
		// Copilot CLI 1.0.92 puts $COPILOT_HOME/copilot-instructions.md in
		// front of every session; a stub endpoint saw it arrive.
		return sharedRules(filepath.Join(sources.CopilotHome(), "copilot-instructions.md"))
	case "vscode", "copilot-chat":
		// Copilot Chat 0.68 attaches ~/.copilot/copilot-instructions.md to
		// every request (useInstructionFiles, on by default) from the real
		// home, whatever COPILOT_HOME says. Without COPILOT_HOME it is the
		// same file Copilot CLI reads, and the second write is a no-op.
		return rulesFile{path: filepath.Join(homeDir(), ".copilot", "copilot-instructions.md"), root: vsCodeFirstRoot()}
	case "cline":
		return clineRules()
	case "kilocode":
		return kilocodeRules()
	case "mimo":
		return firstClaudeFallbackRules(sources.MimoConfigDir())
	case "omnigent":
		return firstClaudeFallbackRules(sources.OmnigentRoot())
	case "orca":
		return firstClaudeFallbackRules(sources.OrcaRoot())
	case "ante":
		return firstClaudeFallbackRules(sources.AnteConfigDir())
	case "freehand":
		return sharedRules(freeHandAgentsPath())
	case "qoder":
		return sharedRules(filepath.Join(sources.QoderConfigDir(), "AGENTS.md"))
	case "zed":
		// <config dir>/AGENTS.md, the "Personal AGENTS.md" in every request
		// of Zed's own agent (crates/agent_settings/src/user_agents_md.rs on
		// 1.22.0; Zed also writes its Rules Library defaults there, which is
		// why it is a block).
		return sharedRules(filepath.Join(filepath.Dir(sources.ZedSettingsPath()), "AGENTS.md"))
	case "antigravity":
		// agy loads ~/.gemini/GEMINI.md as a user_global rule (stub endpoint),
		// the same file as Gemini CLI, so the two never carry it twice.
		return rulesFile{path: filepath.Join(homeDir(), ".gemini", "GEMINI.md"), root: antigravityConfigHome()}
	case "cherrystudio":
		return cherrystudioRules()
	case "hermes":
		// SOUL.md opens the system prompt; $HERMES_HOME/AGENTS.md is not read
		// (prompt_builder.py load_soul_md, stand on 0.17.0). It is also the
		// agent's identity, which Hermes seeds only when the file is missing,
		// so deja adds to one that exists and never creates it.
		p := filepath.Join(sources.HermesHome(), "SOUL.md")
		return rulesFile{path: p, root: sources.HermesHome(), existing: true}
	case "aider":
		// The read-only file install lists under read:, re-read on every
		// message (stand on 0.86.2). The file sits in deja's own config directory,
		// which exists as soon as deja keeps a tombstone or a lock, so the
		// directory says nothing about aider: the file does, since install
		// writes it and uninstall removes it (#5052).
		p := aiderContextPath()
		return rulesFile{path: p, root: filepath.Dir(p), existing: true}
	case "continue":
		// Every .md under <global dir>/rules without globs or invokable is
		// in the system prompt's userRules (cn 1.5.47, stub endpoint).
		return rulesFile{path: filepath.Join(sources.ContinueRoot(), "rules", "deja-rules.md"), root: sources.ContinueRoot()}
	case "trae":
		// codex-rs's global AGENTS.md, at $TRAE_HOME rather than under cli/
		// (traex debug prompt-input on 0.208.1).
		return sharedRules(filepath.Join(sources.TraeHome(), "AGENTS.md"))
	case "trae-ide":
		// TRAE IDE 3.5.104 sends its agent every .md under
		// ~/<dataFolderName>/user_rules as <user_rules>, plus the older
		// user_rules.md beside it (MultiRuleService.getUserRules, fetched by
		// the agent through icube.common.commands.tooling.getRulesDetails).
		// A file without frontmatter is always applied; the header says so
		// anyway. The IDE's user data directory is what says it is here.
		e := traeIDEPresent()[0]
		return rulesFile{
			path:   filepath.Join(sources.Home(), e.dataFolder, "user_rules", "deja-rules.md"),
			root:   e.userDir(),
			header: "---\nalwaysApply: true\n---\n\n",
		}
	}
	return rulesFileForExtended(harness)
}

func rulesFileForExtended(harness string) rulesFile {
	switch harness {
	case "pi":
		return piRules(sources.PiConfigDir())
	case "omp", "gjc":
		return ompGjcRules(harness)
	case "senpi":
		return piRules(sources.SenpiConfigDir(), "AGENTS.override.md")
	case "prime":
		return piRules(sources.PrimeConfigDir())
	case "kimchi":
		// Kimchi kept pi's context file (stand on 0.1.99).
		return piRules(sources.KimchiConfigDir())
	case "codewhale":
		return sharedRules(codeWhaleRulesPath())
	case "junie":
		// $JUNIE_HOME/AGENTS.md is in front of every task, project or not
		// (stand on 3110.7).
		return sharedRules(filepath.Join(sources.JunieHome(), "AGENTS.md"))
	case "devin":
		// Devin reads the AGENTS.md convention; its user config dir carries the
		// global copy, beside the hooks and MCP config deja already writes there.
		return sharedRules(filepath.Join(devinConfigDir(), "AGENTS.md"))
	case "crush":
		// <config dir>/CRUSH.md goes into every system prompt as a user
		// preference (internal/config/load.go:575-580 on v0.97.1, and a stub
		// endpoint saw it). CRUSH_GLOBAL_CONFIG moves it with the config.
		return sharedRules(filepath.Join(crushConfigDir(), "CRUSH.md"))
	case "codebuddy":
		// The user memory file, sent with every first message as "user's
		// private global instructions"; AGENTS.md is read in projects only.
		return sharedRules(filepath.Join(sources.CodeBuddyConfigDir(), "CODEBUDDY.md"))
	case "workbuddy":
		// The app runs CodeBuddy's CLI with its own config dir, so the same
		// file name there (measured on the bundled CLI 2.147.0).
		return sharedRules(filepath.Join(sources.WorkBuddyConfigDir(), "CODEBUDDY.md"))
	case "zcode":
		// zcode-app-cli 3.14.4 reads ~/.zcode/AGENTS.md as the user scope of
		// its instructions, ahead of the workspace's (bls and mls in
		// vendor/zcode.cjs); a stub endpoint saw it as "user default
		// instructions".
		return sharedRules(filepath.Join(homeDir(), ".zcode", "AGENTS.md"))
	case "amp":
		// $HOME/.config/amp/AGENTS.md is always included when it exists
		// (ampcode.com/docs/customize/agents-md). The directory is the one Amp
		// keeps settings.json and its plugins in.
		return sharedRules(filepath.Join(homeDir(), ".config", "amp", "AGENTS.md"))
	case "commandcode":
		// getUserMemoryPath in 1.77.0: ~/.commandcode/AGENTS.md, no override.
		return sharedRules(filepath.Join(homeDir(), ".commandcode", "AGENTS.md"))
	case "kiro":
		// Global steering with `inclusion: always` reached the model as a
		// <user-rule> under both engines of kiro-cli 2.28 (see kiroSteeringPath).
		return rulesFile{
			path:   filepath.Join(sources.KiroConfigDir(), "steering", "deja-rules.md"),
			root:   sources.KiroConfigDir(),
			header: "---\ninclusion: always\n---\n\n",
		}
	case "roo":
		// Every file in ~/.roo/rules goes into the system prompt of every task
		// and mode (see rooRulesPath). The extension's own storage is what says
		// Roo is here; the rules directory is ours to create.
		return rulesFile{path: filepath.Join(homeDir(), ".roo", "rules", "deja-rules.md"), root: rooFirstRoot()}
	case "cursor":
		// cursor-agent loads <dir>/.cursor/rules/*.mdc in every directory from
		// the working directory up to / (loadRulesFromDirAndAncestors on
		// 2026.10.01), and its own "User Rule" goes to ~/.cursor/rules. So the
		// rule reaches projects under the home directory only; the IDE's user
		// rules live on Cursor's server.
		dir := filepath.Join(homeDir(), ".cursor")
		return rulesFile{
			path:   filepath.Join(dir, "rules", "deja-rules.mdc"),
			root:   dir,
			header: "---\nalwaysApply: true\n---\n\n",
		}
	case "deepseek":
		// $DSH_HOME/AGENTS.md opens the instruction chain of every session
		// (dsh-agent-instructions; a stub endpoint saw it on 0.2.0-rc.2).
		return sharedRules(filepath.Join(sources.DSHHome(), "AGENTS.md"))
	case "reasonix":
		// User-global instruction files sit in the Reasonix home, AGENTS.md
		// and REASONIX.md alike, and REASONIX_HOME moves them (stub endpoint
		// on 2.30.0).
		return sharedRules(filepath.Join(sources.ReasonixHome(), "AGENTS.md"))
	case "openclaw":
		// The agent workspace's AGENTS.md goes into the Project Context of
		// every session (stub endpoint on 2026.9.8). OpenClaw seeds it on
		// setup, and a workspace with any bootstrap file in it never gets the
		// first-run ritual, so deja adds to one that exists and never creates it.
		ws := openclawWorkspace()
		return rulesFile{path: filepath.Join(ws, "AGENTS.md"), root: ws, existing: true}
	case "windsurf":
		// Cascade includes ~/.codeium/windsurf/memories/global_rules.md in
		// every conversation up to its 6,000-character limit
		// (docs.devin.ai/desktop/cascade/memories).
		return rulesFile{path: windsurfRulesPath(), root: sources.WindsurfRoot(), maxRunes: windsurfRulesCap}
	case "muse":
		return museRules()
	}
	return rulesFile{}
}

// openclawWorkspace is the default agent's workspace: OPENCLAW_WORKSPACE_DIR,
// then agents.defaults.workspace in openclaw.json, then <state dir>/workspace.
func openclawWorkspace() string {
	if v := strings.TrimSpace(os.Getenv("OPENCLAW_WORKSPACE_DIR")); v != "" {
		return v
	}
	if v, _ := openclawConfigAt("agents", "defaults", "workspace").(string); strings.TrimSpace(v) != "" {
		v = strings.TrimSpace(v)
		if v == "~" || strings.HasPrefix(v, "~/") || strings.HasPrefix(v, `~\`) {
			return filepath.Join(homeDir(), strings.TrimLeft(v[1:], `/\`))
		}
		return v
	}
	return filepath.Join(sources.OpenClawStateDir(), "workspace")
}

// museRules: Muse 1.4.3 loads one personal rules file, the first of its own
// <config>/muse/AGENTS.md, ~/.claude/CLAUDE.md and $CODEX_HOME/AGENTS.md (a stub
// endpoint saw each win in turn). Creating its own file would hide the
// reader's CLAUDE.md, so the block goes into whichever already wins. With
// context.foreign_personal_rules off only its own file loads. CLAUDE_CONFIG_DIR
// does not move the second one.
func museRules() rulesFile {
	dir := filepath.Join(xdgConfigHome(), "muse")
	own := filepath.Join(dir, "AGENTS.md")
	var settings struct {
		Context struct {
			ForeignPersonalRules *bool `json:"foreign_personal_rules"`
		} `json:"context"`
	}
	if b, err := os.ReadFile(museSettingsPath()); err == nil {
		_ = json.Unmarshal(b, &settings)
	}
	if p := settings.Context.ForeignPersonalRules; p != nil && !*p {
		return rulesFile{path: own, root: dir}
	}
	return rulesFile{path: firstExisting(own,
		filepath.Join(homeDir(), ".claude", "CLAUDE.md"),
		filepath.Join(sources.CodexHome(), "AGENTS.md")), root: dir}
}

// firstExisting is for a harness that loads the first of several files and
// skips the rest: the block goes into the one already winning, or def.
func firstExisting(def string, others ...string) string {
	for _, p := range append([]string{def}, others...) {
		if fileExists(p) {
			return p
		}
	}
	return def
}

// piRules is the global context file of pi and its descendants:
// <agent dir>/AGENTS.md, which every one of them put in the system prompt on a
// stand (prime from source), with the first of the names below winning. Senpi
// lets AGENTS.override.md win over all of them.
func piRules(dir string, overrides ...string) rulesFile {
	def := filepath.Join(dir, "AGENTS.md")
	for _, n := range append(overrides, "AGENTS.md", "AGENTS.MD", "CLAUDE.md", "CLAUDE.MD") {
		if p := filepath.Join(dir, n); fileExists(p) {
			return rulesFile{path: p, root: dir}
		}
	}
	return rulesFile{path: def, root: dir}
}

// codeWhaleRulesPath is the global file CodeWhale 0.10.0 loads, which is the
// first of these that exists (project_context.rs). Writing ~/.codewhale's copy
// beside an existing ~/.agents one would hide the reader's own rules, so the
// block goes into whichever already wins. $CODEWHALE_HOME does not move it: a
// stand with it set loaded nothing from the moved directory.
func codeWhaleRulesPath() string {
	others := make([]string, 0, 6)
	for _, name := range []string{"AGENTS.md", "instructions.md"} {
		for _, dir := range []string{".codewhale", ".agents", ".deepseek"} {
			others = append(others, filepath.Join(homeDir(), dir, name))
		}
	}
	return firstExisting(others[0], others[1:]...)
}

func rulesSourcePath() string {
	return filepath.Join(xdgConfigHome(), "deja", "rules.md")
}

// readRules returns the rules as they go into the block: without a byte order
// mark, with \n line endings and without trailing blank lines. An absent file
// and an empty one are the same answer — nothing to copy — and exists says
// which it was only so the status can say how to create it.
func readRules() (body string, exists bool, err error) {
	b, err := os.ReadFile(rulesSourcePath())
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if len(b) > rulesMaxBytes {
		return "", true, fmt.Errorf("%s is %d bytes; the limit is %d, because every agent carries these rules in every session",
			shortHome(rulesSourcePath()), len(b), rulesMaxBytes)
	}
	b = bytes.TrimPrefix(b, utf8BOM)
	body = strings.ReplaceAll(string(b), "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.TrimRight(body, " \t\n")
	// A marker inside the rules would end up inside the block, and the next
	// sync would cut the reader's file at it.
	for _, m := range []string{rulesStart, rulesEnd, guidanceStart, guidanceEnd, gooseRecallStart, gooseRecallEnd} {
		if strings.Contains(body, m) {
			return "", true, fmt.Errorf("%s contains %q, one of deja's own block markers — take it out", shortHome(rulesSourcePath()), m)
		}
	}
	return body, true, nil
}

func rulesBlock(body string) string {
	if body == "" {
		return ""
	}
	return rulesStart + "\n" + body + "\n" + rulesEnd + "\n"
}

// rulesTargets splits the harnesses deja is installed for into the ones with a
// known rules file and the ones without. Installed means named in the wiring
// record; a machine with no record — deja wired by hand, or by a version before
// the record — falls back to the harnesses whose config directory exists.
func rulesTargets() (known, unknown []string) {
	installed := map[string]bool{}
	for _, t := range readWiringState().Targets {
		h := guidanceHarness(t)
		// statusline, sync-timer and the like are not agents and have no
		// rules to read.
		if rulesPath(h) != "" || guidancePath(h) != "" {
			installed[h] = true
		}
	}
	if len(installed) == 0 {
		for _, h := range rulesHarnesses {
			if rulesFileFor(h).ready() {
				installed[h] = true
			}
		}
	}
	for _, h := range rulesHarnesses {
		// The directory has to be there: a file created in a directory the
		// agent never made is one nothing reads.
		if installed[h] && rulesFileFor(h).ready() {
			known = append(known, h)
		}
		// Profiles are enumerated whether or not the default home has a
		// SOUL.md: each profile reads only its own.
		if installed[h] && h == "hermes" {
			known = append(known, hermesProfileRules()...)
		}
		delete(installed, h)
	}
	for h := range installed {
		unknown = append(unknown, h)
	}
	sort.Strings(unknown)
	return known, unknown
}

// hermesProfileRules names a rules target, "hermes:<profile>", for each
// profile home that Hermes accepts as a profile and that has its SOUL.md.
func hermesProfileRules() []string {
	entries, _ := os.ReadDir(sources.HermesProfilesRoot())
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !hermesProfilePattern.MatchString(n) || hermesReservedProfiles[n] {
			continue
		}
		if rulesFileFor("hermes:" + n).ready() {
			out = append(out, "hermes:"+n)
		}
	}
	return out
}

// rulesState compares a harness's file with the rules: "in sync", "stale" (a
// block with other text, or one left after the rules were emptied), "missing"
// (rules to copy and no block), "none" (no rules and no block), or
// "unbounded" when a marker has lost its pair and only the reader can say where
// the block ends.
func rulesState(path, body string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	doc := string(bytes.TrimPrefix(b, utf8BOM))
	if checkMarkerPairs(doc, rulesStart, rulesEnd, "rules") != nil {
		return "unbounded", nil //nolint:nilerr // a lost marker is the "unbounded" state, not a failure
	}
	start, end := markerLines(doc, rulesStart, rulesEnd)
	if start < 0 || end < 0 {
		if body == "" {
			return "none", nil
		}
		return "missing", nil
	}
	if body == "" {
		return "stale", nil
	}
	inner := strings.ReplaceAll(doc[start:end], "\r\n", "\n")
	inner = strings.ReplaceAll(inner, "\r", "\n")
	if strings.TrimSuffix(inner, "\n") == strings.TrimSuffix(rulesBlock(body), "\n") {
		return "in sync", nil
	}
	return "stale", nil
}

func runRules(dir string, args []string) error {
	if len(args) > 0 && args[0] == "candidates" {
		return runRulesCandidates(dir, os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "promote" {
		return runRulesPromote(dir, os.Stdout, args[1:])
	}
	return runRulesTo(os.Stdout, args)
}

func runRulesTo(w io.Writer, args []string) error {
	subcommand := ""
	for _, a := range args {
		switch a {
		case "candidates":
			return errors.New("rules: candidates goes first and takes no other subcommand — `deja rules candidates [--json] [--limit n] [--since 90d]`")
		case "promote":
			return errors.New("rules: promote goes first and takes no other subcommand — `deja rules promote <#n> [--target name] [--dry-run]`")
		case "sync", "status":
			if subcommand != "" {
				return fmt.Errorf("rules: one subcommand at a time — got %q and %q", subcommand, a)
			}
			subcommand = a
		default:
			// A token that starts with a dash is a flag this command does not take; a
			// bare word was meant to be a subcommand, and saying "unknown flag" about
			// it hid the near miss (#6394).
			if strings.HasPrefix(a, "-") {
				// `deja rules` takes no flag of its own: the flags its help documents
				// belong to `candidates`, which runRules dispatches before this parser
				// sees anything. An empty list says exactly that, so the refusal names
				// the flag without guessing at one.
				return unknownFlag("rules", a, []string{})
			}
			return unknownSubcommand("rules", a, []string{"sync", "status", "candidates", "promote"})
		}
	}
	sync := subcommand == "sync"
	body, exists, err := readRules()
	if err != nil {
		return err
	}
	known, unknown := rulesTargets()
	if sync {
		return syncRules(w, body, known)
	}
	switch {
	case !exists:
		fmt.Fprintf(w, "rules: %s is not there — write your standing rules in it, then `deja rules sync` copies them to every agent below\n", shortHome(rulesSourcePath()))
	case body == "":
		fmt.Fprintf(w, "rules: %s is empty — `deja rules sync` removes the copies below\n", shortHome(rulesSourcePath()))
	default:
		fmt.Fprintf(w, "rules: %s, %d lines, %d bytes\n", shortHome(rulesSourcePath()), strings.Count(body, "\n")+1, len(body))
	}
	behind := false
	labelW := 12
	for _, h := range known {
		labelW = max(labelW, len(h))
	}
	for _, h := range known {
		path := rulesPath(h)
		state, err := rulesState(path, body)
		if err != nil {
			return err
		}
		if state == "missing" || state == "stale" {
			behind = true
		}
		if state == "unbounded" {
			state = "marker without its pair — fix by hand"
		}
		fmt.Fprintf(w, "  %-*s %-9s %s\n", labelW, h, state, shortHome(path))
	}
	for _, h := range unknown {
		fmt.Fprintf(w, "  %-*s no global rules file known\n", labelW, h)
	}
	if len(known) == 0 && len(unknown) == 0 {
		fmt.Fprintln(w, "  no agents found — `deja install` first")
	}
	if behind {
		fmt.Fprintln(w, "run `deja rules sync` to bring them in line")
	}
	return nil
}

// syncRules writes the block into every known file, or takes it out when there
// are no rules. Every file is attempted: one the reader has to fix by hand is
// named at the end rather than stopping the rest.
func syncRules(w io.Writer, body string, known []string) error {
	// No agent to write for is no reason to create deja's config directory
	// for the lock (#5052).
	if len(known) == 0 {
		return nil
	}
	release, _, _ := holdInstallLock(true)
	defer release()
	var refused []string
	for _, h := range known {
		path := rulesPath(h)
		action, err := writeRulesFile(rulesFileFor(h), body)
		if err != nil {
			refused = append(refused, err.Error())
			continue
		}
		fmt.Fprintf(w, "%s: rules %s %s\n", h, action, shortHome(path))
	}
	if len(refused) > 0 {
		return fmt.Errorf("left as they are:\n  %s", strings.Join(refused, "\n  "))
	}
	return nil
}

// writeRulesFile puts body into f as deja's rules block, or removes the block
// when body is empty. A file that held nothing but the block goes with it: it
// was deja's to begin with, and an empty CLAUDE.md is litter. A file deja owns
// starts from its header and goes once nothing but the header is left.
func writeRulesFile(f rulesFile, body string) (string, error) {
	path := f.path
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if len(old) == 0 && body == "" {
		return "unchanged", nil
	}
	base := string(old)
	if len(old) == 0 {
		base = f.header
	}
	next, err := replaceMarkedBlock(base, rulesStart, rulesEnd, "rules", rulesBlock(body))
	if err != nil {
		return "", markerErrorFor(path, err)
	}
	if body == "" && strings.TrimSpace(next) == strings.TrimSpace(f.header) {
		if err := installRemove(path); err != nil {
			return "", err
		}
		return "removed", nil
	}
	if body != "" && f.maxRunes > 0 {
		if n := utf8.RuneCountInString(next); n > f.maxRunes {
			return "", fmt.Errorf("%s: would be %d characters with deja's rules block, over Cascade's %d", shortHome(path), n, f.maxRunes)
		}
	}
	if err := installMkdirAll(filepath.Dir(path)); err != nil {
		return "", err
	}
	return writeIfChanged(path, old, []byte(next))
}

// dropRulesBlock is uninstall's half: the harness is leaving, so the copy of
// the rules goes with it, the same way its guidance does.
func dropRulesBlock(target string) (path, action string, err error) {
	h := guidanceHarness(target)
	path, action, err = dropRulesBlockFor(h)
	if h != "hermes" {
		return path, action, err
	}
	// Each Hermes profile's SOUL.md got a block of its own from sync.
	for _, p := range hermesProfileRules() {
		pp, pa, perr := dropRulesBlockFor(p)
		if err == nil && (perr != nil || (pa != "unchanged" && action == "unchanged")) {
			path, action, err = pp, pa, perr
		}
	}
	return path, action, err
}

func dropRulesBlockFor(h string) (path, action string, err error) {
	f := rulesFileFor(h)
	path = f.path
	if path == "" {
		return "", "", nil
	}
	// Copilot CLI and Copilot Chat can share one file; the copy stays while
	// the other one is still installed.
	for _, t := range readWiringState().Targets {
		if other := guidanceHarness(t); other != h && rulesPath(other) == path {
			return path, "unchanged", nil
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return path, "unchanged", nil
		}
		return path, "", err
	}
	if start, end := markerLines(string(b), rulesStart, rulesEnd); start < 0 || end < 0 {
		return path, "unchanged", nil
	}
	action, err = writeRulesFile(f, "")
	return path, action, err
}

// rulesDoctorNote is the one line doctor prints when rules exist and some
// agent's copy is behind them. Silence otherwise: most machines have no rules
// file, and a line about a feature nobody uses is noise on every run.
func rulesDoctorNote() string {
	body, _, err := readRules()
	if err != nil {
		return err.Error()
	}
	if body == "" {
		return ""
	}
	known, _ := rulesTargets()
	var behind []string
	for _, h := range known {
		if state, err := rulesState(rulesPath(h), body); err == nil && state != "in sync" {
			behind = append(behind, h)
		}
	}
	if len(behind) == 0 {
		return ""
	}
	return fmt.Sprintf("%s behind %s — `deja rules sync`", strings.Join(behind, ", "), shortHome(rulesSourcePath()))
}

// repoRulesDriftNote reports when two or more repository instruction files
// (CLAUDE.md, AGENTS.md, .cursorrules, .windsurfrules,
// .github/copilot-instructions.md) exist in cwd and their non-managed bullet
// rule sets differ (#5775).
func repoRulesDriftNote(cwd string) string {
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil || cwd == "" {
			return ""
		}
	}
	if h := homeDir(); h != "" && filepath.Clean(cwd) == filepath.Clean(h) {
		return ""
	}
	var names []string
	var fingerprints []string
	for _, rel := range repoConventionHubFiles {
		full := filepath.Join(cwd, filepath.FromSlash(rel))
		fi, err := os.Stat(full)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		fp := repoRuleFingerprint(string(b))
		if fp == "" {
			continue
		}
		names = append(names, filepath.ToSlash(rel))
		fingerprints = append(fingerprints, fp)
	}
	if len(names) < 2 {
		return ""
	}
	differ := false
	for i := 1; i < len(fingerprints); i++ {
		if fingerprints[i] != fingerprints[0] {
			differ = true
			break
		}
	}
	if !differ {
		return ""
	}
	return fmt.Sprintf("repo rules %s differ — `deja rules` keeps agent rules in one place", strings.Join(names, ", "))
}

func repoRuleFingerprint(text string) string {
	inManaged := false
	seen := map[string]bool{}
	var rules []string
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == rulesStart || trimmed == guidanceStart {
			inManaged = true
			continue
		}
		if trimmed == rulesEnd || trimmed == guidanceEnd {
			inManaged = false
			continue
		}
		if inManaged {
			continue
		}
		var body string
		switch {
		case strings.HasPrefix(trimmed, "- "):
			body = strings.TrimSpace(trimmed[2:])
		case strings.HasPrefix(trimmed, "* "):
			body = strings.TrimSpace(trimmed[2:])
		default:
			continue
		}
		norm := strings.ToLower(strings.Join(strings.Fields(body), " "))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		rules = append(rules, norm)
	}
	sort.Strings(rules)
	return strings.Join(rules, "\n")
}
