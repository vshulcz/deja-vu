package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// runCompletion writes a shell-specific script so the binary stays dependency-free.
func runCompletion(args []string) error {
	if len(args) > 1 {
		// One shell was given; "needs bash, ..." read as if none was (#5077).
		return fmt.Errorf("completion takes one shell, got %q and %q", args[0], args[1])
	}
	if len(args) != 1 {
		return errors.New("completion needs bash, zsh, fish, or powershell")
	}
	script, ok := completionScripts[args[0]]
	if !ok {
		return fmt.Errorf("unknown shell %q; want bash, zsh, fish, powershell, or pwsh", args[0])
	}
	// Every list a shell offers is substituted rather than duplicated per shell:
	// three hand-maintained copies is how this one fell seven harnesses behind.
	// The harness names went the same way — six copies of a list written when
	// there were eleven, so tab completion stopped at copilot while deja read
	// hermes, goose, kimi, cline, roo, openclaw and zed as well.
	script = strings.ReplaceAll(script, "%INSTALL_TARGETS%", strings.Join(installTargetNames(), " "))
	script = strings.ReplaceAll(script, "%HARNESSES%", strings.Join(sources.HarnessNames(), " "))
	script = strings.ReplaceAll(script, "%HANDOFF_TARGETS%", strings.Join(handoffTargets(), " "))
	// The last hand-written list: seven copies of "user assistant tool" while
	// --role accepted four more (#1658).
	script = strings.ReplaceAll(script, "%ROLES%", strings.Join(app.KnownRoles(), " "))
	// And the command list itself, which was the last copy left: `deja recap`
	// and `deja tests` shipped in 0.21.0 and bash and fish had never heard of
	// either, while the PowerShell array had grown three overlapping copies of
	// itself from merges landing beside each other.
	script = strings.ReplaceAll(script, "%COMMANDS%", strings.Join(completionCommands(), " "))
	script = strings.ReplaceAll(script, "%COMMANDS_QUOTED%", "'"+strings.Join(completionCommands(), "', '")+"'")
	_, err := fmt.Fprint(os.Stdout, script)
	return err
}

var completionScripts = map[string]string{
	"bash":       bashCompletion,
	"zsh":        zshCompletion,
	"fish":       fishCompletion,
	"powershell": powershellCompletion,
	"pwsh":       powershellCompletion,
}

const bashCompletion = `# bash completion for deja
_deja_completion() {
    local cur prev command action
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev=""
    if (( COMP_CWORD > 0 )); then
        prev="${COMP_WORDS[COMP_CWORD-1]}"
    fi
    # Defaulted, like prev above: a shell with set -u is one people run, and
    # reading these bare made the first Tab after "deja " print
    # "COMP_WORDS[2]: unbound variable" instead of the candidates (#1656).
    command="${COMP_WORDS[1]-}"
    action="${COMP_WORDS[2]-}"

    local commands="%COMMANDS%"
    local harnesses="%HARNESSES%"
    local install_targets="%INSTALL_TARGETS% --all --auto"

    if (( COMP_CWORD == 1 )); then
        COMPREPLY=( $(compgen -W "$commands --version -version --json --re --all --no-embed --harness --project --since --role --session --rebuild --limit --sort --scope" -- "$cur") )
        return
    fi

    case "$command" in
        blame)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" ]]; then
                COMPREPLY=()
            elif [[ "$cur" == -* ]]; then
                COMPREPLY=( $(compgen -W "--all --all-projects --json --harness --project --since --attribution --scope" -- "$cur") )
            else
                COMPREPLY=( $(compgen -f -- "$cur") )
            fi
            ;;
        review)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --harness --project --limit --scope" -- "$cur") )
            fi
            ;;
        orient)
            if [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--limit" || "$prev" == "--since" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --since --limit --json --scope" -- "$cur") )
            fi
            ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish powershell pwsh" -- "$cur") )
            ;;
        doctor)
            COMPREPLY=( $(compgen -W "--json --offline --deep --all --sources --secrets --fail-on-secrets --verify" -- "$cur") )
            ;;
        delete)
            if [[ "$prev" == "--session" || "$prev" == "--sessions-from" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--dry-run --yes --session --sessions-from --defer-rebuild --json" -- "$cur") )
            fi
            ;;
        forget)
            if [[ "$prev" == "--session" || "$prev" == "--sessions-from" || "$prev" == "--project" || "$prev" == "--before" || "$prev" == "--unforget" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--list --dry-run --session --sessions-from --project --before --unforget --all-matches --defer-rebuild --json" -- "$cur") )
            fi
            ;;
        handoff)
            if [[ "$prev" == "--to" ]]; then
                COMPREPLY=( $(compgen -W "%HANDOFF_TARGETS%" -- "$cur") )
            elif [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--to --project --harness --exec --json --scope" -- "$cur") )
            fi
            ;;
        hook-context)
            COMPREPLY=( $(compgen -W "--plain --once --strict --copilot --notes --junie --mcode" -- "$cur") )
            ;;
        hook-prompt)
            COMPREPLY=( $(compgen -W "--plain --copilot --strict --junie --mcode" -- "$cur") )
            ;;
        hook-tool)
            COMPREPLY=( $(compgen -W "--plain --copilot --crush --junie --mcode" -- "$cur") )
            ;;
        hook-tool-after)
            COMPREPLY=( $(compgen -W "--plain --copilot --mcode" -- "$cur") )
            ;;
        hook-ext)
            if [[ "$prev" == "--host" || "$prev" == "--op" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--host --op" -- "$cur") )
            fi
            ;;
        hook-session-end)
            COMPREPLY=( $(compgen -W "--json" -- "$cur") )
            ;;
        index)
            COMPREPLY=( $(compgen -W "--rebuild -rebuild --quiet -quiet --allow-partial -allow-partial" -- "$cur") )
            ;;
        install)
            if [[ "$prev" == "--no-hook" ]]; then
                COMPREPLY=( $(compgen -W "SessionStart UserPromptSubmit PreToolUse PostToolUse PostToolUseFailure PreCompact PostCompaction Stop SessionEnd BeforeAgent AfterAgent BeforeTool AfterTool beforeSubmitPrompt userPromptSubmitted agentSpawn" -- "$cur") )
            else
                COMPREPLY=( $(compgen -W "$install_targets --no-guidance --no-index --no-mcp --no-hook --force --dry-run" -- "$cur") )
            fi
            ;;
        uninstall)
            COMPREPLY=( $(compgen -W "$install_targets --no-guidance" -- "$cur") )
            ;;
        last)
            # Bash reads suggestions from COMPREPLY; an empty array leaves values alone.
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--role" ]]; then
                COMPREPLY=( $(compgen -W "%ROLES%" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" || "$prev" == "--from" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --from --harness --project --since --role" -- "$cur") )
            fi
            ;;
        recall)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--limit" || "$prev" == "--offset" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --harness --limit --offset --scope" -- "$cur") )
            fi
            ;;
        remember)
            if [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "personal team auto" -- "$cur") )
            elif [[ "$prev" == "--kind" ]]; then
                COMPREPLY=( $(compgen -W "decision gotcha fix topic handoff" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--tag" || "$prev" == "--topic" || "$prev" == "--body" || "$prev" == "--team" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --tag --scope --kind --topic --body --team" -- "$cur") )
            fi
            ;;
        rules)
            if (( COMP_CWORD == 2 )); then
                COMPREPLY=( $(compgen -W "sync status candidates promote" -- "$cur") )
            elif [[ "$action" == "candidates" && "$prev" != "--limit" && "$prev" != "--since" && "$prev" != "--project" ]]; then
                COMPREPLY=( $(compgen -W "--json --limit --since --project" -- "$cur") )
            elif [[ "$action" == "promote" ]]; then
                if [[ "$prev" == "--target" ]]; then
                    COMPREPLY=( $(compgen -W "AGENTS.md CODING_STANDARDS.md CLAUDE.md rules team" -- "$cur") )
                elif [[ "$prev" == "--project" || "$prev" == "--text" || "$prev" == "--since" ]]; then
                    COMPREPLY=()
                else
                    COMPREPLY=( $(compgen -W "--target --project --text --since --dry-run --json" -- "$cur") )
                fi
            else
                COMPREPLY=()
            fi
            ;;
        resume)
            COMPREPLY=( $(compgen -W "--exec --write-back --app" -- "$cur") )
            ;;
        restore)
            if [[ "$prev" == "-o" || "$prev" == "--out" ]]; then
                COMPREPLY=( $(compgen -f -- "$cur") )
            elif [[ "$prev" == "--span" ]]; then
                COMPREPLY=()
            elif [[ "$cur" == -* ]]; then
                COMPREPLY=( $(compgen -W "--span -o --out --force --all" -- "$cur") )
            else
                COMPREPLY=( $(compgen -f -- "$cur") )
            fi
            ;;
        secrets)
            if [[ "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--limit --json --scrub --dry-run" -- "$cur") )
            fi
            ;;
        stats)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--role" ]]; then
                COMPREPLY=( $(compgen -W "%ROLES%" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --redaction --no-index --harness --project --since --role" -- "$cur") )
            fi
            ;;
        sync)
            if (( COMP_CWORD == 2 )); then
                COMPREPLY=( $(compgen -W "export ack import ssh forget --full" -- "$cur") )
            elif [[ "$action" == "export" ]]; then
                if [[ "$prev" == "--peer" ]]; then
                    COMPREPLY=()
                elif [[ "$cur" == -* ]]; then
                    COMPREPLY=( $(compgen -W "--full --include-imported --peer --defer-watermark" -- "$cur") )
                else
                    COMPREPLY=( $(compgen -d -- "$cur") )
                fi
            elif [[ "$action" == "ssh" ]]; then
                COMPREPLY=( $(compgen -W "--pull --full --both" -- "$cur") )
            elif [[ "$action" == "import" || "$action" == "ack" ]]; then
                COMPREPLY=( $(compgen -d -- "$cur") )
            elif [[ "$action" == "forget" || "$action" == "--full" ]]; then
                COMPREPLY=()
            else
                # Every valid sub-action has its branch above; whatever lands
                # here is a typo, and offering directory names for it reads as
                # deja accepting the word.
                COMPREPLY=()
            fi
            ;;
        team)
            if (( COMP_CWORD == 2 )); then
                COMPREPLY=( $(compgen -W "init join sync status search show verify retract queue leave import-repo" -- "$cur") )
            elif [[ "$prev" == "--mode" ]]; then
                COMPREPLY=( $(compgen -W "autopilot manual" -- "$cur") )
            elif [[ "$prev" == "--kind" ]]; then
                COMPREPLY=( $(compgen -W "decision gotcha fix topic handoff" -- "$cur") )
            elif [[ "$prev" == "--remote" || "$prev" == "--bare" ]]; then
                COMPREPLY=( $(compgen -d -- "$cur") )
            elif [[ "$prev" == "--team" || "$prev" == "--name" || "$prev" == "--member" || "$prev" == "--project" || "$prev" == "--limit" || "$prev" == "--reason" || "$prev" == "--summary" || "$prev" == "--body" || "$prev" == "--topic" ]]; then
                COMPREPLY=()
            else
                if [[ "$action" == "init" ]]; then
                    COMPREPLY=( $(compgen -W "--remote --bare --team --name --mode --member --offline --no-push --dry-run --json" -- "$cur") )
                elif [[ "$action" == "join" ]]; then
                    COMPREPLY=( $(compgen -W "--remote --team --mode --member --dry-run --json" -- "$cur") )
                elif [[ "$action" == "sync" ]]; then
                    COMPREPLY=( $(compgen -W "--team --all --pull --no-push --offline --dry-run --json" -- "$cur") )
                elif [[ "$action" == "status" || "$action" == "show" ]]; then
                    COMPREPLY=( $(compgen -W "--team --json --framed" -- "$cur") )
                elif [[ "$action" == "search" ]]; then
                    COMPREPLY=( $(compgen -W "--team --project --kind --limit --include-unverified --verified-only --re --json --framed" -- "$cur") )
                elif [[ "$action" == "verify" ]]; then
                    COMPREPLY=( $(compgen -W "--team --json" -- "$cur") )
                elif [[ "$action" == "retract" ]]; then
                    COMPREPLY=( $(compgen -W "--team --reason --json" -- "$cur") )
                elif [[ "$action" == "queue" ]]; then
                    COMPREPLY=( $(compgen -W "list approve drop edit --team --all --summary --body --topic --kind --json --framed" -- "$cur") )
                elif [[ "$action" == "leave" ]]; then
                    COMPREPLY=( $(compgen -W "--team --purge --json" -- "$cur") )
                elif [[ "$action" == "import-repo" ]]; then
                    COMPREPLY=( $(compgen -W "--team --json" -- "$cur") )
                else
                    COMPREPLY=()
                fi
            fi
            ;;
        show)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--offset" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --harness --offset --limit" -- "$cur") )
            fi
            ;;
        update)
            COMPREPLY=( $(compgen -W "--force --refresh-plugins" -- "$cur") )
            ;;
        log)
            COMPREPLY=( $(compgen -W "--last --json --jsonl" -- "$cur") )
            ;;
        how)
            if [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --all-projects --limit --json --scope" -- "$cur") )
            fi
            ;;
        fix)
            if [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--limit --json --scope" -- "$cur") )
            fi
            ;;
        init)
            if [[ "$prev" == "--auto-lock" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--encrypted --passphrase-stdin --auto-lock" -- "$cur") )
            fi
            ;;
        lock|unlock)
            COMPREPLY=( $(compgen -W "--passphrase-stdin" -- "$cur") )
            ;;
        mcp)
            if [[ "$prev" == "--http" || "$prev" == "--unix-socket" || "$prev" == "--connect" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--context-search --http --unix-socket --connect" -- "$cur") )
            fi
            ;;
        help)
            COMPREPLY=( $(compgen -W "$commands --all" -- "$cur") )
            ;;
        context|ctx)
            if [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            else
                COMPREPLY=( $(compgen -W "--scope" -- "$cur") )
            fi
            ;;
        embed|hook-antigravity|hook-codewhale|hook-embed|hook-goose|hook-goose-prompt|hook-mcp-call|hook-plan|hook-precompact|hook-refresh|hook-stop|hook-team-sync|reasonix-ext|statusline|sync-timer|version)
            COMPREPLY=()
            ;;
        *)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--role" ]]; then
                COMPREPLY=( $(compgen -W "%ROLES%" -- "$cur") )
            elif [[ "$prev" == "--sort" ]]; then
                COMPREPLY=( $(compgen -W "relevance date" -- "$cur") )
            elif [[ "$prev" == "--scope" ]]; then
                COMPREPLY=( $(compgen -W "all personal team" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" || "$prev" == "--session" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --re --all --no-embed --harness --project --since --role --session --rebuild --limit --sort --scope" -- "$cur") )
            fi
            ;;
    esac
}

complete -F _deja_completion deja
`

const zshCompletion = `#compdef deja

_deja() {
  local -a commands harnesses install_targets
  commands=(
    'blame:find sessions behind a file, line, or commit'
    'review:prior sessions and settled notes for a diff or commit'
    'completion:generate shell completion'
    'context:print a compact context digest'
    'ctx:print a compact context digest'
    'fix:what was run after this error before'
    'secrets:credentials your agent transcripts are carrying'
    'recall:the page the MCP recall tool gives an agent'
    'how:commands this machine actually ran for a thing'
    'delete:erase a session from its agent and from deja'
    'doctor:diagnose local stores, sources, secrets, and wiring'
    'rules:copy your rules file into every agent, or list your corrections'
    'embed:build the semantic sidecar'
    'forget:remove indexed sessions'
    'handoff:continue a session in another agent'
    'help:print the command reference'
    'index:build or refresh the index'
    'init:encrypt the memory store and personal notes at rest'
    'install:wire deja into an agent'
    'last:list recent sessions'
    'lock:seal the index archive and evict the encryption key'
    'log:show what deja served to agents'
    'mcp:serve the MCP protocol'
    'orient:projects on this machine, recent sessions and settled notes'
    'remember:store a durable note'
    'restore:hand back a span an agent replaced'
    'resume:reopen a session'
    'search:search your history explicitly'
    'show:print a session'
    'stats:print usage statistics'
    'statusline:print status bar data'
    'sync:move memory between machines'
    'team:share redacted team knowledge via git'
    'uninstall:remove deja agent wiring'
    'unlock:decrypt the index archive and load the key'
    'update:update a standalone install'
    'version:print the version'
  )
  harnesses=(%HARNESSES%)
  install_targets=(%INSTALL_TARGETS% --all --auto)

  if (( CURRENT == 2 )); then
    _arguments '--version[print the version]' '--json[print JSON]' '--re[interpret query as a regular expression]' '--all[include all results]' '--no-embed[skip semantic reranking]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)' '--session=[only one session]:id:' '--rebuild[force a full rebuild]' '--limit=[max sessions to return (1-100)]:count:' '--sort=[order of the results]:order:(relevance date)' '--scope=[source of results]:scope:(all personal team)'
    _describe -t commands 'deja command' commands
    return
  fi

  case "$words[2]" in
    blame)
      _arguments '--attribution[show line attribution]' '--all[include all matching sessions]' '--all-projects[include other projects]' '--json[print JSON]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--scope=[source of results]:scope:(all personal team)' '1:path:_files'
      ;;
    review)
      _arguments '--json[print JSON]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--limit=[maximum items]:count:' '--scope=[source of results]:scope:(all personal team)' '1:revision:'
      ;;
    orient)
      _arguments '--project=[project name]:project:' '--since=[filter by age]:duration:' '--limit=[maximum sessions]:count:' '--json[print JSON]' '--scope=[source of results]:scope:(all personal team)'
      ;;
    completion)
      _values 'shell' bash zsh fish powershell pwsh
      ;;
    doctor)
      _arguments '--json[print JSON]' '--offline[skip version check]' '--deep[verify index against sources]' '--all[list every store, missing ones included]' '--sources[list where deja looks for each agent history]' '--secrets[scan transcripts for unredacted credentials]' '--fail-on-secrets[exit non-zero when unredacted credentials are found]' '--verify[verify live MCP call-through]'
      ;;
    delete)
      _arguments '--dry-run[list the files, remove nothing]' '--yes[do not ask]' '*--session=[session ID prefix]:session:' '--sessions-from=[file or - for stdin]:file:_files' '--defer-rebuild[write tombstones and defer index rebuild]' '--json[JSON output]' '1:session ID prefix:'
      ;;
    forget)
      _arguments '--list[list tombstones]' '--dry-run[show changes without applying]' '*--session=[session ID prefix]:session:' '--sessions-from=[file or - for stdin]:file:_files' '--project=[project substring]:project:' '--before=[duration or date]:time:' '--unforget=[tombstone ID]:ID:' '--all-matches[act on every match]' '--defer-rebuild[write tombstones and defer index rebuild]' '--json[JSON output]'
      ;;
    handoff)
      _arguments '--to=[target agent]:agent:(%HANDOFF_TARGETS%)' '--project=[filter by project]:project:' '--harness=[filter by harness]:harness:($harnesses)' '--scope=[source of results]:scope:(all personal team)' '--exec[launch the target agent]' '--json[print JSON]' '1:session ID prefix:'
      ;;
    hook-context)
      _arguments '--plain[omit formatting]' '--once[one digest per session]' '--strict[skip low-confidence sessions]' '--copilot[answer in the Copilot CLI hook shape]' '--notes[only the notes meant for the person]' '--junie[answer in the Junie hook shape]' '--mcode[answer in the MCode hook shape]'
      ;;
    hook-prompt)
      _arguments '--plain[omit formatting]' '--copilot[answer in the Copilot CLI hook shape]' '--strict[skip low-confidence sessions]' '--junie[answer in the Junie hook shape]' '--mcode[answer in the MCode hook shape]'
      ;;
    hook-tool)
      _arguments '--plain[omit formatting]' '--copilot[answer in the Copilot CLI hook shape]' '--crush[answer in the Crush hook shape]' '--junie[answer in the Junie hook shape]' '--mcode[answer in the MCode hook shape]'
      ;;
    hook-tool-after)
      _arguments '--plain[omit formatting]' '--copilot[answer in the Copilot CLI hook shape]' '--mcode[answer in the MCode hook shape]'
      ;;
    hook-ext)
      _arguments '--host=[target extension host]:host:' '--op=[hook operation]:op:'
      ;;
    hook-session-end)
      _arguments '--json[print JSON]'
      ;;
    index)
      _arguments '--rebuild[force a full rebuild]' '-rebuild[force a full rebuild]' '--quiet[say nothing when it worked]' '-quiet[say nothing when it worked]' '--allow-partial[exit 0 after partial reads]' '-allow-partial[exit 0 after partial reads]'
      ;;
    install)
      _arguments '--no-guidance[skip guidance files]' '--no-index[skip indexing]' '--no-mcp[skip MCP server entry]' '*--no-hook=[skip a hook event]:event:(SessionStart UserPromptSubmit PreToolUse PostToolUse PostToolUseFailure PreCompact PostCompaction Stop SessionEnd BeforeAgent AfterAgent BeforeTool AfterTool beforeSubmitPrompt userPromptSubmitted agentSpawn)' '--force[replace edited guidance files]' '--dry-run[list the changes without writing]' '(1)--auto[wire every detected agent]' '(1)--all[wire every supported agent]' "1:target:($install_targets)"
      ;;
    uninstall)
      _arguments '--no-guidance[skip guidance files]' '(1)--auto[unwire every detected agent]' '(1)--all[unwire every agent]' "1:target:($install_targets)"
      ;;
    last)
      _arguments '--json[print JSON]' '--from=[which machine]:origin:(machine local)' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)' '1:count:'
      ;;
    recall)
      _arguments '--project=[project name]:project:' '--harness=[filter by harness]:harness:($harnesses)' '--scope=[source of results]:scope:(all personal team)' '--limit=[maximum sessions]:count:' '--offset=[sessions to skip]:count:' '*:query:'
      ;;
    remember)
      _arguments '--project=[note project]:project:' '*--tag=[tag the note, repeatable]:tag:' '--scope=[note destination]:scope:(personal team auto)' '--kind=[team card kind]:kind:(decision gotcha fix topic handoff)' '--topic=[topic key for evolving cards]:topic:' '--body=[detailed Markdown body or stdin]:body:' '--team=[team id]:team:' '1:text:'
      ;;
    rules)
      if (( CURRENT == 3 )); then
        _values 'rules action' sync status candidates promote
      elif [[ "$words[3]" == "candidates" ]]; then
        _arguments '--json[print JSON]' '--limit=[maximum candidates]:count:' '--since=[filter by age]:duration:' '--project=[filter by project]:project:'
      elif [[ "$words[3]" == "promote" ]]; then
        _arguments '--target=[destination target]:target:(AGENTS.md CODING_STANDARDS.md CLAUDE.md rules team)' '--project=[filter by project]:project:' '--text=[override rule line]:rule:' '--since=[filter by age]:duration:' '--dry-run[preview without writing]' '--json[print JSON]' '1:candidate index:'
      fi
      ;;
    resume)
      _arguments '--exec[launch the native harness]' '--write-back[write a deleted transcript back from the index]' '--app[open a Codex session in the ChatGPT app]' '1:session ID prefix:'
      ;;
    restore)
      _arguments '--span=[which recorded span to restore]:number:' '(--out)-o=[write the span to a file]:file:_files' '(-o)--out=[write the span to a file]:file:_files' '--force[overwrite an existing -o file]' '--all[list every recorded span]' '1:path:_files'
      ;;
    secrets)
      _arguments '--limit=[maximum findings]:count:' '--json[print JSON]' '--scrub[rewrite files to remove secrets]' '--dry-run[show what --scrub would change]'
      ;;
    stats)
      _arguments '--json[print JSON]' '--redaction[include redaction facts]' '--no-index[scan local stores without writing an index]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)'
      ;;
    sync)
      if (( CURRENT == 3 )); then
        _values 'sync action' export ack import ssh forget --full
      elif [[ "$words[3]" == "export" ]]; then
        _arguments '--full[export all records]' '--include-imported[include records received from other machines]' '--peer=[destination peer name]:peer:' '--defer-watermark[defer advancing the export watermark until sync ack]' '1:directory:_files -/'
      elif [[ "$words[3]" == "import" || "$words[3]" == "ack" ]]; then
        _arguments '1:directory:_files -/'
      elif [[ "$words[3]" == "forget" ]]; then
        _arguments '1:host:'
      elif [[ "$words[3]" == "ssh" ]]; then
        _arguments '--pull[pull from the remote]' '--full[transfer all records]' '--both[transfer in both directions]' '1:host:'
      fi
      ;;
    team)
      if (( CURRENT == 3 )); then
        _values 'team subcommand' init join sync status search show verify retract queue leave import-repo
      elif [[ "$words[3]" == "init" ]]; then
        _arguments '--remote=[git remote URL or path]:remote:_files' '--bare=[local bare repo path]:path:_files -/' '--team=[team id]:team:' '--name=[display title]:name:' '--mode=[capture mode]:mode:(autopilot manual)' '--member=[member handle]:member:' '--offline[create without pushing]' '--no-push[commit locally without pushing]' '--dry-run[preview changes]' '--json[print JSON]'
      elif [[ "$words[3]" == "join" ]]; then
        _arguments '--remote=[git remote URL or path]:remote:_files' '--team=[team id]:team:' '--mode=[capture mode]:mode:(autopilot manual)' '--member=[member handle]:member:' '--dry-run[preview changes]' '--json[print JSON]'
      elif [[ "$words[3]" == "sync" ]]; then
        _arguments '--team=[team id]:team:' '--all[sync all configured teams]' '--pull[pull only]' '--no-push[commit locally without pushing]' '--offline[skip network sync]' '--dry-run[preview changes]' '--json[print JSON]'
      elif [[ "$words[3]" == "status" || "$words[3]" == "show" ]]; then
        _arguments '--team=[team id]:team:' '--json[print JSON]' '--framed[frame output as reference data]' '*:card:'
      elif [[ "$words[3]" == "search" ]]; then
        _arguments '--team=[team id]:team:' '--project=[project filter]:project:' '--kind=[card kind]:kind:(decision gotcha fix topic handoff)' '--limit=[max results]:count:' '--include-unverified[include unverified cards]' '--verified-only[only verified cards]' '--re[regex query]' '--json[print JSON]' '--framed[frame output as reference data]' '*:query:'
      elif [[ "$words[3]" == "verify" ]]; then
        _arguments '--team=[team id]:team:' '--json[print JSON]' '1:card ID prefix:'
      elif [[ "$words[3]" == "retract" ]]; then
        _arguments '--team=[team id]:team:' '--reason=[retraction reason]:reason:' '--json[print JSON]' '1:card ID prefix:'
      elif [[ "$words[3]" == "queue" ]]; then
        _arguments '--team=[team id]:team:' '--all[show or act on all queued items]' '--summary=[updated card summary]:summary:' '--body=[updated Markdown body or stdin]:body:' '--topic=[updated topic key]:topic:' '--kind=[updated card kind]:kind:(decision gotcha fix topic handoff)' '--json[print JSON]' '--framed[frame output as reference data]' '1:action:(list approve drop edit)'
      elif [[ "$words[3]" == "leave" ]]; then
        _arguments '--team=[team id]:team:' '--purge[delete local clone]' '--json[print JSON]'
      elif [[ "$words[3]" == "import-repo" ]]; then
        _arguments '--team=[team id]:team:' '--json[print JSON]'
      fi
      ;;
    show)
      _arguments '--json[print JSON]' '--harness=[filter by harness]:harness:($harnesses)' '--offset=[skip leading messages]:count:' '--limit=[cap messages printed]:count:' '1:session ID prefix:'
      ;;
    update)
      _arguments '--force[write over a binary a package manager owns]' '--refresh-plugins[re-apply agent plugins using the updated binary]'
      ;;
    log)
      _arguments '--last[print the most recent injected digest]' '--json[print JSON]' '--jsonl[print newline-delimited JSON]' '1:count:'
      ;;
    how)
      _arguments '--project=[project name]:project:' '--all-projects[search every project, not just this one]' '--scope=[source of results]:scope:(all personal team)' '--limit=[maximum results]:count:' '--json[print JSON]' '*:topic:'
      ;;
    fix)
      _arguments '--scope=[source of results]:scope:(all personal team)' '--limit=[max results]:count:' '--json[print JSON]'
      ;;
    init)
      _arguments '--encrypted[encrypt memory store and personal notes at rest]' '--passphrase-stdin[read vault passphrase from stdin]' '--auto-lock=[idle auto-lock duration (for example 30m)]:duration:'
      ;;
    lock)
      _arguments '--passphrase-stdin[read vault passphrase from stdin]'
      ;;
    unlock)
      _arguments '--passphrase-stdin[read vault passphrase from stdin]'
      ;;
    mcp)
      _arguments '--context-search[serve only context_search]' '--http=[listen on Streamable HTTP address]:address:' '--unix-socket=[listen on Unix domain socket]:path:_files' '--connect=[connect to a shared Unix socket]:path:_files'
      ;;
    help)
      if [[ "$words[CURRENT]" == -* ]]; then
        _values 'help flag' '--all[show all commands and search flags]'
      else
        _describe -t commands 'deja command' commands
      fi
      ;;
    context|ctx)
      _arguments '--scope=[source of results]:scope:(all personal team)' '1:session or query:'
      ;;
    embed|hook-antigravity|hook-codewhale|hook-embed|hook-goose|hook-goose-prompt|hook-mcp-call|hook-plan|hook-precompact|hook-refresh|hook-stop|hook-team-sync|reasonix-ext|statusline|sync-timer|version)
      ;;
    *)
      _arguments '--json[print JSON]' '--re[interpret query as a regular expression]' '--all[include all results]' '--no-embed[skip semantic reranking]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)' '--session=[only one session]:id:' '--rebuild[force a full rebuild]' '--limit=[max sessions to return (1-100)]:count:' '--sort=[order of the results]:order:(relevance date)' '--scope=[source of results]:scope:(all personal team)'
      ;;
  esac
}

compdef _deja deja
`

const fishCompletion = `function __deja_needs_command
    test (count (commandline -opc)) -eq 1
end

complete -c deja -n '__deja_needs_command' -a '%COMMANDS%'
complete -c deja -n '__deja_needs_command' -l version -d 'Print the version'
complete -c deja -n '__deja_needs_command' -l json -d 'Print JSON'
complete -c deja -n '__fish_seen_subcommand_from search' -l json -d 'Print JSON'
complete -c deja -n '__deja_needs_command' -l re -d 'Interpret query as a regular expression'
complete -c deja -n '__fish_seen_subcommand_from search' -l re -d 'Interpret query as a regular expression'
complete -c deja -n '__deja_needs_command' -l all -d 'Include all results'
complete -c deja -n '__fish_seen_subcommand_from search' -l all -d 'Include all results'
complete -c deja -n '__deja_needs_command' -l no-embed -d 'Skip semantic reranking'
complete -c deja -n '__fish_seen_subcommand_from search' -l no-embed -d 'Skip semantic reranking'
complete -c deja -n '__deja_needs_command' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from search' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__deja_needs_command' -l project -r
complete -c deja -n '__fish_seen_subcommand_from search' -l project -r
complete -c deja -n '__deja_needs_command' -l since -r
complete -c deja -n '__fish_seen_subcommand_from search' -l since -r
complete -c deja -n '__deja_needs_command' -l role -r -a '%ROLES%'
complete -c deja -n '__fish_seen_subcommand_from search' -l role -r -a '%ROLES%'
complete -c deja -n '__deja_needs_command' -l session -r
complete -c deja -n '__fish_seen_subcommand_from search' -l session -r
complete -c deja -n '__deja_needs_command' -l rebuild
complete -c deja -n '__fish_seen_subcommand_from search' -l rebuild
complete -c deja -n '__deja_needs_command' -l limit -r -d 'Max sessions to return (1-100)'
complete -c deja -n '__fish_seen_subcommand_from search' -l limit -r -d 'Max sessions to return (1-100)'
complete -c deja -n '__deja_needs_command' -l sort -x -a 'relevance date' -d 'Order of the results'
complete -c deja -n '__fish_seen_subcommand_from search' -l sort -x -a 'relevance date' -d 'Order of the results'
complete -c deja -n '__deja_needs_command' -l scope -x -a 'all personal team' -d 'Source of results'
complete -c deja -n '__fish_seen_subcommand_from search' -l scope -x -a 'all personal team' -d 'Source of results'

complete -c deja -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish powershell pwsh'
complete -c deja -n '__fish_seen_subcommand_from blame' -l attribution -d 'Show line attribution'
complete -c deja -n '__fish_seen_subcommand_from blame' -l all
complete -c deja -n '__fish_seen_subcommand_from blame' -l all-projects
complete -c deja -n '__fish_seen_subcommand_from blame' -l json
complete -c deja -n '__fish_seen_subcommand_from blame' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from blame' -l project -r
complete -c deja -n '__fish_seen_subcommand_from blame' -l since -r
complete -c deja -n '__fish_seen_subcommand_from blame' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from blame' -F
complete -c deja -n '__fish_seen_subcommand_from context ctx' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from review' -l json
complete -c deja -n '__fish_seen_subcommand_from review' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from review' -l project -r
complete -c deja -n '__fish_seen_subcommand_from review' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from review' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from orient' -l project -r
complete -c deja -n '__fish_seen_subcommand_from orient' -l since -r
complete -c deja -n '__fish_seen_subcommand_from orient' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from orient' -l json
complete -c deja -n '__fish_seen_subcommand_from orient' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from doctor' -l json
complete -c deja -n '__fish_seen_subcommand_from doctor' -l offline
complete -c deja -n '__fish_seen_subcommand_from doctor' -l deep
complete -c deja -n '__fish_seen_subcommand_from doctor' -l all
complete -c deja -n '__fish_seen_subcommand_from doctor' -l sources -d 'List where deja looks for each agent history'
complete -c deja -n '__fish_seen_subcommand_from doctor' -l secrets -d 'Scan transcripts for unredacted credentials'
complete -c deja -n '__fish_seen_subcommand_from doctor' -l fail-on-secrets -d 'Exit non-zero when unredacted credentials are found'
complete -c deja -n '__fish_seen_subcommand_from doctor' -l verify -d 'Verify live MCP call-through'
complete -c deja -n '__fish_seen_subcommand_from delete' -l dry-run -d 'List the files, remove nothing'
complete -c deja -n '__fish_seen_subcommand_from delete' -l yes -d 'Do not ask'
complete -c deja -n '__fish_seen_subcommand_from delete' -l session -r -d 'Session ID prefix'
complete -c deja -n '__fish_seen_subcommand_from delete' -l sessions-from -r -d 'Read session IDs from file or -'
complete -c deja -n '__fish_seen_subcommand_from delete' -l defer-rebuild -d 'Write tombstones and defer index rebuild'
complete -c deja -n '__fish_seen_subcommand_from delete' -l json -d 'JSON output'
complete -c deja -n '__fish_seen_subcommand_from mcp' -l context-search -d 'Serve only context_search'
complete -c deja -n '__fish_seen_subcommand_from mcp' -l http -r -d 'Listen on Streamable HTTP address'
complete -c deja -n '__fish_seen_subcommand_from mcp' -l unix-socket -r -d 'Listen on Unix domain socket path'
complete -c deja -n '__fish_seen_subcommand_from mcp' -l connect -r -d 'Connect to a shared Unix socket'
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l list
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l dry-run
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l session -r
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l sessions-from -r
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l project -r
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l before -r
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l unforget -r
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l all-matches
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l defer-rebuild
complete -c deja -n '__fish_seen_subcommand_from forget; and not __fish_seen_subcommand_from sync' -l json
complete -c deja -n '__fish_seen_subcommand_from handoff' -l to -r -a '%HANDOFF_TARGETS%'
complete -c deja -n '__fish_seen_subcommand_from handoff' -l project -r
complete -c deja -n '__fish_seen_subcommand_from handoff' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from handoff' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from handoff' -l exec
complete -c deja -n '__fish_seen_subcommand_from handoff' -l json
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l plain
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l once
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l strict
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l copilot
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l notes
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l junie
complete -c deja -n '__fish_seen_subcommand_from hook-context' -l mcode
complete -c deja -n '__fish_seen_subcommand_from hook-prompt' -l plain
complete -c deja -n '__fish_seen_subcommand_from hook-prompt' -l copilot
complete -c deja -n '__fish_seen_subcommand_from hook-prompt' -l strict
complete -c deja -n '__fish_seen_subcommand_from hook-prompt' -l junie
complete -c deja -n '__fish_seen_subcommand_from hook-prompt' -l mcode
complete -c deja -n '__fish_seen_subcommand_from hook-tool' -l plain
complete -c deja -n '__fish_seen_subcommand_from hook-tool' -l copilot
complete -c deja -n '__fish_seen_subcommand_from hook-tool' -l crush
complete -c deja -n '__fish_seen_subcommand_from hook-tool' -l junie
complete -c deja -n '__fish_seen_subcommand_from hook-tool' -l mcode
complete -c deja -n '__fish_seen_subcommand_from hook-tool-after' -l plain
complete -c deja -n '__fish_seen_subcommand_from hook-tool-after' -l copilot
complete -c deja -n '__fish_seen_subcommand_from hook-tool-after' -l mcode
complete -c deja -n '__fish_seen_subcommand_from hook-ext' -l host -x
complete -c deja -n '__fish_seen_subcommand_from hook-ext' -l op -x
complete -c deja -n '__fish_seen_subcommand_from hook-session-end' -l json
complete -c deja -n '__fish_seen_subcommand_from help' -a '%COMMANDS%'
complete -c deja -n '__fish_seen_subcommand_from help' -l all -d 'Show all commands and search flags'
complete -c deja -n '__fish_seen_subcommand_from index' -l rebuild
complete -c deja -n '__fish_seen_subcommand_from index' -l quiet -d 'Say nothing when it worked'
complete -c deja -n '__fish_seen_subcommand_from index' -l allow-partial -d 'Exit 0 after partial reads'
complete -c deja -n '__fish_seen_subcommand_from install uninstall' -a '%INSTALL_TARGETS% --all --auto'
complete -c deja -n '__fish_seen_subcommand_from install uninstall' -l no-guidance
complete -c deja -n '__fish_seen_subcommand_from install' -l no-index -d 'Skip indexing'
complete -c deja -n '__fish_seen_subcommand_from install' -l no-mcp
complete -c deja -n '__fish_seen_subcommand_from install' -l no-hook -r -a 'SessionStart UserPromptSubmit PreToolUse PostToolUse PostToolUseFailure PreCompact PostCompaction Stop SessionEnd BeforeAgent AfterAgent BeforeTool AfterTool beforeSubmitPrompt userPromptSubmitted agentSpawn' -d 'Skip a hook event'
complete -c deja -n '__fish_seen_subcommand_from install' -l force -d 'Replace edited guidance files'
complete -c deja -n '__fish_seen_subcommand_from install' -l dry-run -d 'List the changes without writing'
complete -c deja -n '__fish_seen_subcommand_from show' -l json
complete -c deja -n '__fish_seen_subcommand_from show' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from show' -l offset -r
complete -c deja -n '__fish_seen_subcommand_from show' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from last' -l json
complete -c deja -n '__fish_seen_subcommand_from last' -l from -r
complete -c deja -n '__fish_seen_subcommand_from last' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from last' -l project -r
complete -c deja -n '__fish_seen_subcommand_from last' -l since -r
complete -c deja -n '__fish_seen_subcommand_from last' -l role -r -a '%ROLES%'
complete -c deja -n '__fish_seen_subcommand_from recall' -l project -r
complete -c deja -n '__fish_seen_subcommand_from recall' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from recall' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from recall' -l offset -r
complete -c deja -n '__fish_seen_subcommand_from recall' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from remember' -l project -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l tag -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l scope -x -a 'personal team auto'
complete -c deja -n '__fish_seen_subcommand_from remember' -l kind -x -a 'decision gotcha fix topic handoff'
complete -c deja -n '__fish_seen_subcommand_from remember' -l topic -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l body -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l team -r
complete -c deja -n '__fish_seen_subcommand_from rules; and not __fish_seen_subcommand_from sync status candidates promote' -f -a 'sync status candidates promote'
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l json
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l since -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l project -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from promote' -l target -x -a 'AGENTS.md CODING_STANDARDS.md CLAUDE.md rules team'
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from promote' -l project -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from promote' -l text -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from promote' -l since -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from promote' -l dry-run
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from promote' -l json
complete -c deja -n '__fish_seen_subcommand_from resume' -l exec
complete -c deja -n '__fish_seen_subcommand_from resume' -l write-back -d 'Write a deleted transcript back from the index'
complete -c deja -n '__fish_seen_subcommand_from resume' -l app -d 'Open a Codex session in the ChatGPT app'
complete -c deja -n '__fish_seen_subcommand_from restore' -l span -x -d 'Which recorded span to restore'
complete -c deja -n '__fish_seen_subcommand_from restore' -s o -l out -r -F -d 'Write the span to a file'
complete -c deja -n '__fish_seen_subcommand_from restore' -l force -d 'Overwrite an existing -o file'
complete -c deja -n '__fish_seen_subcommand_from restore' -l all -d 'List every recorded span'
complete -c deja -n '__fish_seen_subcommand_from restore' -F
complete -c deja -n '__fish_seen_subcommand_from secrets' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from secrets' -l json
complete -c deja -n '__fish_seen_subcommand_from secrets' -l scrub -d 'Rewrite files to remove secrets'
complete -c deja -n '__fish_seen_subcommand_from secrets' -l dry-run -d 'Show what --scrub would change'
complete -c deja -n '__fish_seen_subcommand_from stats' -l json
complete -c deja -n '__fish_seen_subcommand_from stats' -l redaction
complete -c deja -n '__fish_seen_subcommand_from stats' -l no-index -d 'Scan local stores without writing an index'
complete -c deja -n '__fish_seen_subcommand_from stats' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from stats' -l project -r
complete -c deja -n '__fish_seen_subcommand_from stats' -l since -r
complete -c deja -n '__fish_seen_subcommand_from stats' -l role -r -a '%ROLES%'
complete -c deja -n '__fish_seen_subcommand_from update' -l force -d 'Write over a binary a package manager owns'
complete -c deja -n '__fish_seen_subcommand_from update' -l refresh-plugins -d 'Re-apply agent plugins using the updated binary'
complete -c deja -n '__fish_seen_subcommand_from log' -l last -d 'Print the most recent injected digest'
complete -c deja -n '__fish_seen_subcommand_from log' -l json
complete -c deja -n '__fish_seen_subcommand_from log' -l jsonl -d 'Print newline-delimited JSON'
complete -c deja -n '__fish_seen_subcommand_from fix' -l limit -x -d 'Max results'
complete -c deja -n '__fish_seen_subcommand_from fix' -l json -d 'Print JSON'
complete -c deja -n '__fish_seen_subcommand_from fix' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from how' -l project -x
complete -c deja -n '__fish_seen_subcommand_from how' -l all-projects -d 'Search every project, not just this one'
complete -c deja -n '__fish_seen_subcommand_from how' -l limit -x
complete -c deja -n '__fish_seen_subcommand_from how' -l json
complete -c deja -n '__fish_seen_subcommand_from how' -l scope -x -a 'all personal team'
complete -c deja -n '__fish_seen_subcommand_from sync; and not __fish_seen_subcommand_from rules; and not __fish_seen_subcommand_from export ack import ssh forget' -a 'export ack import ssh forget'
complete -c deja -n '__fish_seen_subcommand_from sync; and not __fish_seen_subcommand_from rules; and not __fish_seen_subcommand_from export ack import ssh forget' -l full
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from export' -l include-imported
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from export' -l peer -r
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from export' -l full
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from export' -l defer-watermark
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from export' -F
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from ack' -F
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from import' -F
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from ssh' -l pull
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from ssh' -l full
complete -c deja -n '__fish_seen_subcommand_from sync; and __fish_seen_subcommand_from ssh' -l both
complete -c deja -n '__fish_seen_subcommand_from team; and not __fish_seen_subcommand_from init join sync status search show verify retract queue leave import-repo' -a 'init join sync status search show verify retract queue leave import-repo'
complete -c deja -n '__fish_seen_subcommand_from team' -l team -r -d 'Team id'
complete -c deja -n '__fish_seen_subcommand_from team' -l json -d 'Print JSON'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from status search show queue' -l framed -d 'Frame output as reference data'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init join' -l remote -r -F -d 'Git remote URL or path'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init' -l bare -r -F -d 'Local bare repo path'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init' -l name -r -d 'Team display title'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init join' -l mode -x -a 'autopilot manual' -d 'Team capture mode'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init join' -l member -r -d 'Member handle'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init sync' -l offline -d 'Skip network sync'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init sync' -l no-push -d 'Commit locally without pushing'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from init join sync' -l dry-run -d 'Preview without writing'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from sync queue' -l all -d 'Include all teams or items'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from sync' -l pull -d 'Pull only'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from search' -l project -r -d 'Filter by project'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from search' -l kind -x -a 'decision gotcha fix topic handoff' -d 'Filter by card kind'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from search' -l limit -x -d 'Max results'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from search' -l include-unverified -d 'Include unverified cards'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from search' -l verified-only -d 'Show only verified cards'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from search' -l re -d 'Interpret query as regex'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from retract' -l reason -r -d 'Retraction reason'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from queue' -l summary -r -d 'Updated card summary'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from queue' -l body -r -d 'Updated Markdown body or stdin'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from queue' -l topic -r -d 'Updated topic key'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from queue' -l kind -x -a 'decision gotcha fix topic handoff' -d 'Updated card kind'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from queue' -f -a 'list approve drop edit'
complete -c deja -n '__fish_seen_subcommand_from team; and __fish_seen_subcommand_from leave' -l purge -d 'Delete local team clone'
complete -c deja -n '__fish_seen_subcommand_from init' -l encrypted -d 'Encrypt memory store and personal notes at rest'
complete -c deja -n '__fish_seen_subcommand_from init' -l passphrase-stdin -d 'Read vault passphrase from stdin'
complete -c deja -n '__fish_seen_subcommand_from init' -l auto-lock -x -d 'Idle auto-lock duration'
complete -c deja -n '__fish_seen_subcommand_from lock' -l passphrase-stdin -d 'Read vault passphrase from stdin'
complete -c deja -n '__fish_seen_subcommand_from unlock' -l passphrase-stdin -d 'Read vault passphrase from stdin'
`

const powershellCompletion = `# PowerShell completion for deja
Register-ArgumentCompleter -Native -CommandName deja -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)

    $commands = @(%COMMANDS_QUOTED%)
    $harnesses = @('%HARNESSES%' -split ' ' | Where-Object { $_ })
    $roles = @('%ROLES%' -split ' ' | Where-Object { $_ })
    $installTargets = @('%INSTALL_TARGETS%' -split ' ' | Where-Object { $_ }) + @('--all', '--auto')
    $handoffTargets = @('%HANDOFF_TARGETS%' -split ' ' | Where-Object { $_ })
    $defaultOptions = @(
        '--json', '--re', '--all', '--no-embed', '--harness', '--project',
        '--since', '--role', '--session', '--rebuild', '--limit', '--sort', '--scope'
    )

    $elements = @($commandAst.CommandElements | ForEach-Object { $_.Extent.Text })
    $hasCurrentWord = -not [string]::IsNullOrEmpty($wordToComplete)
    $completingCommand = $elements.Count -le 1 -or ($elements.Count -eq 2 -and $hasCurrentWord)

    if ($completingCommand) {
        $candidates = $commands + @('--version', '-version') + $defaultOptions
    } else {
        $command = $elements[1]
        $action = if ($elements.Count -gt 2) { $elements[2] } else { '' }
        $argumentPosition = if ($hasCurrentWord) { $elements.Count - 2 } else { $elements.Count - 1 }
        $previous = if ($hasCurrentWord -and $elements.Count -gt 1) {
            $elements[$elements.Count - 2]
        } elseif ($elements.Count -gt 0) {
            $elements[$elements.Count - 1]
        } else {
            ''
        }

        $candidates = switch ($command) {
            'blame' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -in @('--project', '--since')) { @() }
                else { @('--all', '--all-projects', '--json', '--harness', '--project', '--since', '--attribution', '--scope') }
            }
            'review' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -in @('--project', '--limit')) { @() }
                else { @('--json', '--harness', '--project', '--limit', '--scope') }
            }
            'orient' {
                if ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -in @('--project', '--since', '--limit')) { @() }
                else { @('--project', '--since', '--limit', '--json', '--scope') }
            }
            'completion' { @('bash', 'zsh', 'fish', 'powershell', 'pwsh') }
            'doctor' { @('--json', '--offline', '--deep', '--all', '--sources', '--secrets', '--fail-on-secrets', '--verify') }
            'delete' {
                if ($previous -in @('--session', '--sessions-from')) { @() }
                else { @('--dry-run', '--yes', '--session', '--sessions-from', '--defer-rebuild', '--json') }
            }
            'forget' {
                if ($previous -in @('--session', '--sessions-from', '--project', '--before', '--unforget')) { @() }
                else { @('--list', '--dry-run', '--session', '--sessions-from', '--project', '--before', '--unforget', '--all-matches', '--defer-rebuild', '--json') }
            }
            'handoff' {
                if ($previous -eq '--to') { $handoffTargets }
                elseif ($previous -eq '--harness') { $harnesses }
                elseif ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -eq '--project') { @() }
                else { @('--to', '--project', '--harness', '--scope', '--exec', '--json') }
            }
            'hook-context' { @('--plain', '--once', '--strict', '--copilot', '--notes', '--junie', '--mcode') }
            'hook-prompt' { @('--plain', '--copilot', '--strict', '--junie', '--mcode') }
            'hook-tool' { @('--plain', '--copilot', '--crush', '--junie', '--mcode') }
            'hook-tool-after' { @('--plain', '--copilot', '--mcode') }
            'hook-ext' {
                if ($previous -in @('--host', '--op')) { @() }
                else { @('--host', '--op') }
            }
            'hook-session-end' { @('--json') }
            'index' { @('--rebuild', '-rebuild', '--quiet', '-quiet', '--allow-partial', '-allow-partial') }
            'install' {
                if ($previous -eq '--no-hook') { @('SessionStart', 'UserPromptSubmit', 'PreToolUse', 'PostToolUse', 'PostToolUseFailure', 'PreCompact', 'PostCompaction', 'Stop', 'SessionEnd', 'BeforeAgent', 'AfterAgent', 'BeforeTool', 'AfterTool', 'beforeSubmitPrompt', 'userPromptSubmitted', 'agentSpawn') }
                else { $installTargets + @('--no-guidance', '--no-index', '--no-mcp', '--no-hook', '--force', '--dry-run') }
            }
            'uninstall' { $installTargets + @('--no-guidance') }
            'last' {
                # This switch emits candidates; @() emits none for an option's value.
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -eq '--role') { $roles }
                elseif ($previous -in @('--project', '--since', '--from')) { @() }
                else { @('--json', '--from', '--harness', '--project', '--since', '--role') }
            }
            'recall' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -in @('--project', '--limit', '--offset')) { @() }
                else { @('--project', '--harness', '--scope', '--limit', '--offset') }
            }
            'remember' {
                if ($previous -eq '--scope') { @('personal', 'team', 'auto') }
                elseif ($previous -eq '--kind') { @('decision', 'gotcha', 'fix', 'topic', 'handoff') }
                elseif ($previous -in @('--project', '--tag', '--topic', '--body', '--team')) { @() }
                else { @('--project', '--tag', '--scope', '--kind', '--topic', '--body', '--team') }
            }
            'rules' {
                if ($argumentPosition -eq 1) { @('sync', 'status', 'candidates', 'promote') }
                elseif ($action -eq 'candidates' -and $previous -notin @('--limit', '--since', '--project')) { @('--json', '--limit', '--since', '--project') }
                elseif ($action -eq 'promote' -and $previous -eq '--target') { @('AGENTS.md', 'CODING_STANDARDS.md', 'CLAUDE.md', 'rules', 'team') }
                elseif ($action -eq 'promote' -and $previous -in @('--project', '--text', '--since')) { @() }
                elseif ($action -eq 'promote') { @('--target', '--project', '--text', '--since', '--dry-run', '--json') }
                else { @() }
            }
            'resume' { @('--exec', '--write-back', '--app') }
            'restore' {
                if ($previous -in @('-o', '--out', '--span') -or -not $wordToComplete.StartsWith('-')) { @() }
                else { @('--span', '-o', '--out', '--force', '--all') }
            }
            'secrets' {
                if ($previous -eq '--limit') { @() }
                else { @('--limit', '--json', '--scrub', '--dry-run') }
            }
            'stats' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -eq '--role') { $roles }
                elseif ($previous -in @('--project', '--since')) { @() }
                else { @('--json', '--redaction', '--no-index', '--harness', '--project', '--since', '--role') }
            }
            'sync' {
                if ($argumentPosition -eq 1) { @('export', 'ack', 'import', 'ssh', 'forget', '--full') }
                elseif ($action -eq 'export' -and $previous -ne '--peer') { @('--full', '--include-imported', '--peer', '--defer-watermark') }
                elseif ($action -eq 'ssh') { @('--pull', '--full', '--both') }
                else { @() }
            }
            'team' {
                if ($argumentPosition -eq 1) { @('init', 'join', 'sync', 'status', 'search', 'show', 'verify', 'retract', 'queue', 'leave', 'import-repo') }
                elseif ($previous -eq '--mode') { @('autopilot', 'manual') }
                elseif ($previous -eq '--kind') { @('decision', 'gotcha', 'fix', 'topic', 'handoff') }
                elseif ($previous -in @('--remote', '--bare', '--team', '--name', '--member', '--project', '--limit', '--reason', '--summary', '--body', '--topic')) { @() }
                elseif ($action -eq 'init') { @('--remote', '--bare', '--team', '--name', '--mode', '--member', '--offline', '--no-push', '--dry-run', '--json') }
                elseif ($action -eq 'join') { @('--remote', '--team', '--mode', '--member', '--dry-run', '--json') }
                elseif ($action -eq 'sync') { @('--team', '--all', '--pull', '--no-push', '--offline', '--dry-run', '--json') }
                elseif ($action -in @('status', 'show')) { @('--team', '--json', '--framed') }
                elseif ($action -eq 'search') { @('--team', '--project', '--kind', '--limit', '--include-unverified', '--verified-only', '--re', '--json', '--framed') }
                elseif ($action -eq 'verify') { @('--team', '--json') }
                elseif ($action -eq 'retract') { @('--team', '--reason', '--json') }
                elseif ($action -eq 'queue') { @('list', 'approve', 'drop', 'edit', '--team', '--all', '--summary', '--body', '--topic', '--kind', '--json', '--framed') }
                elseif ($action -eq 'leave') { @('--team', '--purge', '--json') }
                elseif ($action -eq 'import-repo') { @('--team', '--json') }
                else { @() }
            }
            'show' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -in @('--offset', '--limit')) { @() }
                else { @('--json', '--harness', '--offset', '--limit') }
            }
            'update' { @('--force', '--refresh-plugins') }
            'log' { @('--last', '--json', '--jsonl') }
            'how' {
                if ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -in @('--project', '--limit')) { @() }
                else { @('--project', '--all-projects', '--scope', '--limit', '--json') }
            }
            'fix' {
                if ($previous -eq '--scope') { @('all', 'personal', 'team') }
                elseif ($previous -eq '--limit') { @() }
                else { @('--limit', '--json', '--scope') }
            }
            'init' {
                if ($previous -eq '--auto-lock') { @() }
                else { @('--encrypted', '--passphrase-stdin', '--auto-lock') }
            }
            { $_ -in @('lock', 'unlock') } {
                @('--passphrase-stdin')
            }
            'mcp' {
                if ($previous -eq '--http' -or $previous -eq '--unix-socket' -or $previous -eq '--connect') { @() }
                else { @('--context-search', '--http', '--unix-socket', '--connect') }
            }
            'help' { $commands + @('--all') }
            { $_ -in @('context', 'ctx') } { if ($previous -eq '--scope') { @('all', 'personal', 'team') } else { @('--scope') } }
            { $_ -in @('embed', 'hook-antigravity', 'hook-codewhale', 'hook-embed', 'hook-goose', 'hook-goose-prompt', 'hook-mcp-call', 'hook-plan', 'hook-precompact', 'hook-refresh', 'hook-stop', 'hook-team-sync', 'reasonix-ext', 'statusline', 'sync-timer', 'version') } { @() }
            default { if ($previous -eq '--harness') { $harnesses } elseif ($previous -eq '--role') { $roles } elseif ($previous -eq '--sort') { @('relevance', 'date') } elseif ($previous -eq '--scope') { @('all', 'personal', 'team') } elseif ($previous -in @('--project', '--since', '--session', '--limit')) { @() } else { $defaultOptions } }
        }
    }

    $candidates |
        Where-Object {
            $_ -and $_.StartsWith($wordToComplete, [System.StringComparison]::OrdinalIgnoreCase)
        } |
        Sort-Object -Unique |
        ForEach-Object {
            [System.Management.Automation.CompletionResult]::new(
                $_, $_, [System.Management.Automation.CompletionResultType]::ParameterValue, $_
            )
        }
}
`

// completionCommands is what the shells offer, in one place instead of a copy
// per shell: `deja recap` and `deja tests` shipped in 0.21.0 and bash and fish
// had never heard of either, while the PowerShell array had grown three
// overlapping copies of itself from merges landing beside each other.
func completionCommands() []string {
	return registryCompletionCommands()
}
