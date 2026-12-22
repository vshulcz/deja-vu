// Command gennav writes the sidebar of every page under docs/guide.
//
// The sidebar used to be written into each page by hand. By September it was
// 84 links in one column, and the 68 copies had drifted into three versions.
// Here it is defined once, grouped, and each group folds: a page opens the
// group it belongs to and leaves the rest closed.
//
// A page on disk that no group names is an error, so a new guide page cannot
// ship without a way to reach it.
//
// Run from the repository root:
//
//	go run ./scripts/gennav
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type link struct{ href, label string }

type group struct {
	title string
	fold  bool // a <details> that opens only on its own pages
	links []link
}

// The first group is the reading path guide.js counts ("5/8"); keep the two
// lists in step.
var groups = []group{
	{title: "Guide", links: []link{
		{"getting-started.html", "Getting started"},
		{"agents.html", "Agents &amp; MCP"},
		{"search.html", "Search"},
		{"team-memory.html", "Team memory"},
		{"commands.html", "CLI reference"},
		{"configuration.html", "Configuration"},
		{"harnesses.html", "Harnesses"},
		{"privacy.html", "Privacy"},
	}},
	{title: "Why agents forget", fold: true, links: []link{
		{"forgetting.html", "Why agents forget"},
		{"does-my-agent-remember.html", "Does my agent remember?"},
		{"lost-context.html", "Lost context"},
		{"context-window-full.html", "Context window full"},
		{"after-compaction.html", "After compaction"},
		{"repeated-mistakes.html", "Repeated mistakes"},
		{"switching-agents.html", "Switching agents"},
		{"switch-agents-without-losing-context.html", "Session handoffs"},
		{"claude-code-usage-limit-handoff.html", "When usage limits hit"},
		{"parallel-sessions.html", "Parallel sessions"},
		{"rules-files.html", "When CLAUDE.md grows"},
		{"claude-code-memory-md-limit.html", "MEMORY.md 200-line limit"},
		{"claude-code-memory-hooks.html", "Claude Code memory hooks"},
		{"codex-memories-config.html", "Codex memories &amp; config"},
		{"cursor-mcp-memory.html", "Cursor MCP memory"},
		{"one-rules-file.html", "One rules file"},
		{"token-cost.html", "What memory costs"},
	}},
	{title: "Session history", fold: true, links: []link{
		{"where-sessions-are-stored.html", "Where history lives"},
		{"find-a-session.html", "Finding a session"},
		{"codex-history.html", "Codex history"},
		{"resume-a-session.html", "Resuming a session"},
		{"codex-resume-session.html", "Codex resume"},
		{"export-conversations.html", "Exporting sessions"},
		{"sync-across-machines.html", "Across machines"},
		{"auditing-agents.html", "Auditing an agent"},
		{"credentials-in-transcripts.html", "Credentials in transcripts"},
		{"recover-a-deleted-session.html", "Recover a deleted session"},
		{"recover-overwritten-files.html", "Recover overwritten files"},
		{"no-conversation-found-claude-code.html", "No conversation found"},
	}},
	{title: "Deleting sessions", fold: true, links: []link{
		{"session-files-on-disk.html", "Claude Code"},
		{"delete-old-claude-sessions.html", "Old sessions"},
		{"delete-codex-sessions.html", "Codex"},
		{"delete-cursor-chat-history.html", "Cursor"},
		{"cursor-state-vscdb-too-large.html", "Cursor state.vscdb too large"},
		{"delete-copilot-chat-history.html", "Copilot Chat"},
		{"delete-copilot-cli-session-history.html", "Copilot CLI"},
		{"delete-gemini-cli-history.html", "Gemini CLI"},
		{"delete-opencode-session-history.html", "opencode"},
		{"delete-cline-task-history.html", "Cline"},
		{"delete-roo-task-history.html", "Roo Code"},
		{"delete-zed-thread-history.html", "Zed"},
		{"delete-kilo-code-task-history.html", "Kilo Code"},
		{"delete-amp-thread-history.html", "Amp"},
		{"delete-continue-session-history.html", "Continue"},
		{"delete-kiro-session-history.html", "Kiro"},
		{"delete-kimi-code-session-history.html", "Kimi Code"},
		{"delete-dsh-session-history.html", "dsh"},
		{"delete-commandcode-session-history.html", "Command Code"},
		{"delete-junie-session-history.html", "Junie"},
		{"delete-goose-session-history.html", "Goose"},
		{"delete-windsurf-cascade-history.html", "Windsurf"},
		{"delete-qwen-code-chat-history.html", "Qwen Code"},
		{"delete-trae-sessions.html", "TRAE CLI"},
		{"delete-codebuddy-sessions.html", "CodeBuddy"},
		{"delete-antigravity-history.html", "Antigravity"},
		{"delete-pi-session-history.html", "pi"},
		{"delete-senpi-session-history.html", "Senpi"},
		{"delete-crush-session-history.html", "Crush"},
		{"delete-hermes-session-history.html", "Hermes"},
		{"delete-cherrystudio-session-history.html", "Cherry Studio"},
		{"delete-codewhale-session-history.html", "CodeWhale"},
		{"delete-aider-chat-history.html", "aider"},
		{"delete-openclaw-session-history.html", "OpenClaw"},
		{"delete-grok-session-history.html", "Grok Build"},
		{"delete-devin-session-history.html", "Devin CLI"},
		{"delete-mimo-session-history.html", "MiMo-Code"},
		{"delete-teleagent-session-history.html", "TeleAgent"},
		{"delete-omnigent-session-history.html", "Omnigent"},
		{"delete-orca-session-history.html", "Orca"},
		{"delete-qoder-session-history.html", "Qoder"},
		{"delete-gigacode-session-history.html", "GigaCode CLI"},
		{"delete-freehand-sessions.html", "FreeHand"},
	}},
	{title: "Per-agent guides", fold: true, links: []link{
		{"memory-for-aider.html", "aider"},
		{"memory-for-amp.html", "Amp"},
		{"memory-for-ante.html", "Ante"},
		{"memory-for-antigravity.html", "Antigravity"},
		{"memory-for-cherrystudio.html", "Cherry Studio"},
		{"memory-for-claude-code.html", "Claude Code"},
		{"memory-for-claw-code.html", "Claw Code"},
		{"memory-for-cline.html", "Cline"},
		{"memory-for-cmux.html", "cmux"},
		{"memory-for-codearts.html", "CodeArts Desktop"},
		{"memory-for-codebuddy.html", "CodeBuddy Code"},
		{"memory-for-codewhale.html", "CodeWhale"},
		{"memory-for-codex.html", "Codex"},
		{"memory-for-commandcode.html", "Command Code"},
		{"memory-for-continue.html", "Continue"},
		{"memory-for-copilot.html", "Copilot CLI"},
		{"memory-for-crush.html", "Crush"},
		{"memory-for-cursor.html", "Cursor"},
		{"memory-for-devin.html", "Devin CLI"},
		{"memory-for-dsh.html", "DeepSeek Harness (dsh)"},
		{"memory-for-freehand.html", "FreeHand"},
		{"memory-for-gjc.html", "gajae-code"},
		{"memory-for-gemini.html", "Gemini CLI"},
		{"memory-for-gigacode.html", "GigaCode CLI"},
		{"memory-for-goose.html", "Goose"},
		{"memory-for-grok.html", "Grok Build"},
		{"memory-for-herdr.html", "herdr"},
		{"memory-for-hermes.html", "Hermes"},
		{"memory-for-jetbrains.html", "JetBrains AI Assistant"},
		{"memory-for-junie.html", "Junie"},
		{"memory-for-kilocode.html", "Kilo Code"},
		{"memory-for-kimchi.html", "Kimchi Coding"},
		{"memory-for-kimi.html", "Kimi Code"},
		{"memory-for-kiro.html", "Kiro"},
		{"memory-for-mimo.html", "MiMo-Code"},
		{"memory-for-teleagent.html", "TeleAgent"},
		{"memory-for-mcode.html", "MiniMax Code"},
		{"memory-for-muse.html", "Muse Code"},
		{"memory-for-oh-my-claudecode.html", "oh-my-claudecode"},
		{"memory-for-omp.html", "omp"},
		{"memory-for-omnigent.html", "Omnigent"},
		{"memory-for-openclaw.html", "OpenClaw"},
		{"memory-for-opencode.html", "opencode"},
		{"memory-for-orca.html", "Orca"},
		{"memory-for-pi.html", "pi"},
		{"memory-for-prime.html", "prime-agent"},
		{"memory-for-qoder.html", "Qoder"},
		{"memory-for-qwen.html", "Qwen Code"},
		{"memory-for-reasonix.html", "Reasonix"},
		{"memory-for-roo.html", "Roo Code"},
		{"memory-for-senpi.html", "Senpi"},
		{"memory-for-trae.html", "TRAE CLI"},
		{"memory-for-copilot-chat.html", "VS Code Copilot Chat"},
		{"memory-for-windsurf.html", "Windsurf"},
		{"memory-for-zcode.html", "ZCode"},
		{"memory-for-zed.html", "Zed"},
	}},
	{title: "Evidence", links: []link{
		{"benchmarks.html", "Benchmarks"},
		{"compare.html", "Compare"},
		{"claude-mem-alternative.html", "claude-mem alternative"},
		{"mem0-alternative.html", "Mem0 alternative"},
		{"specstory-alternative.html", "SpecStory alternative"},
		{"basic-memory-alternative.html", "Basic Memory alternative"},
		{"day-zero.html", "Day zero"},
	}},
	{title: "Reference", links: []link{
		{"https://github.com/vshulcz/deja-vu/blob/main/docs/ARCHITECTURE.md", "Architecture"},
		{"https://github.com/vshulcz/deja-vu/blob/main/docs/SECURITY-MODEL.md", "Security model"},
		{"../registry/README.html", "Format registry"},
	}},
}

const tail = `<a class="sidecat" href="../"><img src="../assets/icon-live.svg" width="46" height="46" alt=""><span>it remembers, so you do not have to</span></a>`

var aside = regexp.MustCompile(`(?s)<aside>.*?</aside>`)

func render(page string) string {
	var b strings.Builder
	b.WriteString(`<aside><a href="../">← deja-vu</a>`)
	for _, g := range groups {
		here := false
		for _, l := range g.links {
			here = here || l.href == page
		}
		if g.fold {
			open := ""
			if here {
				open = " open"
			}
			fmt.Fprintf(&b, "\n<details class=\"grpfold\"%s><summary>%s <span class=\"n\">%d</span></summary>", open, g.title, len(g.links))
		} else {
			fmt.Fprintf(&b, "\n<div class=\"grp\">%s</div>", g.title)
		}
		for _, l := range g.links {
			cur := ""
			if l.href == page {
				cur = ` aria-current="page"`
			}
			fmt.Fprintf(&b, "\n<a href=\"%s\"%s>%s</a>", l.href, cur, l.label)
		}
		if g.fold {
			b.WriteString("\n</details>")
		}
	}
	b.WriteString(tail + `</aside>`)
	return b.String()
}

func main() {
	dir := filepath.Join("docs", "guide")
	named := map[string]bool{}
	for _, g := range groups {
		for _, l := range g.links {
			if named[l.href] {
				fail("%s is in the sidebar twice", l.href)
			}
			named[l.href] = true
		}
	}
	pages, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil {
		fail("%v", err)
	}
	sort.Strings(pages)
	var missing []string
	for _, p := range pages {
		name := filepath.Base(p)
		b, err := os.ReadFile(p)
		if err != nil {
			fail("%v", err)
		}
		if strings.Contains(strings.ToLower(string(b)), `http-equiv="refresh"`) {
			continue
		}
		if !named[name] {
			missing = append(missing, name)
			continue
		}
		if !aside.Match(b) {
			fail("%s has no <aside> to replace", p)
		}
		out := aside.ReplaceAllLiteral(b, []byte(render(name)))
		if err := os.WriteFile(p, out, 0o644); err != nil {
			fail("%v", err)
		}
	}
	for href := range named {
		if strings.HasSuffix(href, ".html") && !strings.Contains(href, "/") {
			if _, err := os.Stat(filepath.Join(dir, href)); err != nil {
				missing = append(missing, href+" (named, not on disk)")
			}
		}
	}
	if len(missing) > 0 {
		fail("not in the sidebar groups in scripts/gennav: %s", strings.Join(missing, ", "))
	}
}

func fail(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "gennav: "+f+"\n", a...)
	os.Exit(1)
}
