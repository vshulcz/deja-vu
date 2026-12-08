package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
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
	// The promote states come from the map promote checks against, sorted
	// because a map has no order of its own (#5066).
	states := make([]string, 0, len(sources.NoteStates))
	for s := range sources.NoteStates {
		states = append(states, s)
	}
	sort.Strings(states)
	script = strings.ReplaceAll(script, "%NOTE_STATES%", strings.Join(states, " "))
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
        COMPREPLY=( $(compgen -W "$commands --version -version --json --re --all --no-embed --harness --project --since --role --session --rebuild --limit --sort" -- "$cur") )
        return
    fi

    case "$command" in
        blame)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" ]]; then
                COMPREPLY=()
            elif [[ "$cur" == -* ]]; then
                COMPREPLY=( $(compgen -W "--all --all-projects --json --harness --project --since --attribution --git-note" -- "$cur") )
            else
                COMPREPLY=( $(compgen -f -- "$cur") )
            fi
            ;;
        origin|review)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --harness --project --limit" -- "$cur") )
            fi
            ;;
        bench)
            if [[ "$prev" == "--seed" ]]; then
                COMPREPLY=()
            elif [[ "$action" == "live" ]]; then
                COMPREPLY=( $(compgen -W "--delivery --json" -- "$cur") )
            elif (( COMP_CWORD == 2 )) && [[ "$cur" != -* ]]; then
                COMPREPLY=( $(compgen -W "recall context prompt block ingest read live experience blame how fix" -- "$cur") )
            else
                # Bare bench, and a flag that led it: either way no mode word
                # sits in COMP_WORDS[2], so --json and --seed stay on offer
                # until one appears (a leading flag used to dead-end every
                # branch once COMP_CWORD passed 2).
                COMPREPLY=( $(compgen -W "--json --seed" -- "$cur") )
            fi
            ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish powershell pwsh" -- "$cur") )
            ;;
        shell)
            if [[ "$prev" == "-c" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "bash zsh fish -c --verify --json" -- "$cur") )
            fi
            ;;
        doctor)
            COMPREPLY=( $(compgen -W "--json --offline --deep --all" -- "$cur") )
            ;;
        audit)
            COMPREPLY=( $(compgen -W "--json --secrets --fail-on-secrets" -- "$cur") )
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
            elif [[ "$prev" == "--project" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--to --project --harness --exec" -- "$cur") )
            fi
            ;;
        status)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            else
                COMPREPLY=( $(compgen -W "--harness --json" -- "$cur") )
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
            COMPREPLY=( $(compgen -W "$install_targets --no-guidance --no-index --no-mcp --force" -- "$cur") )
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
            elif [[ "$prev" == "--project" || "$prev" == "--limit" || "$prev" == "--offset" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --harness --limit --offset" -- "$cur") )
            fi
            ;;
        remember)
            if [[ "$prev" == "--project" || "$prev" == "--tag" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --tag --repo" -- "$cur") )
            fi
            ;;
        repo)
            if (( COMP_CWORD == 2 )); then
                COMPREPLY=( $(compgen -W "candidates add rm init sync on off --json" -- "$cur") )
            elif [[ "$action" == "candidates" && "$prev" != "--limit" && "$prev" != "--since" ]]; then
                COMPREPLY=( $(compgen -W "--json --limit --since" -- "$cur") )
            elif [[ ( "$action" == "init" || "$action" == "sync" ) && "$prev" != "--limit" ]]; then
                COMPREPLY=( $(compgen -W "--limit" -- "$cur") )
            elif [[ "$action" == "add" && "$prev" == "--kind" ]]; then
                COMPREPLY=( $(compgen -W "decision rejected gotcha" -- "$cur") )
            elif [[ "$action" == "add" ]]; then
                COMPREPLY=( $(compgen -W "--kind" -- "$cur") )
            else
                COMPREPLY=()
            fi
            ;;
        rules)
            if (( COMP_CWORD == 2 )); then
                COMPREPLY=( $(compgen -W "sync status candidates" -- "$cur") )
            elif [[ "$action" == "candidates" && "$prev" != "--limit" && "$prev" != "--since" && "$prev" != "--project" ]]; then
                COMPREPLY=( $(compgen -W "--json --limit --since --project --repo" -- "$cur") )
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
            elif [[ "$prev" == "--html" || "$prev" == "--card" ]]; then
                COMPREPLY=( $(compgen -f -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --impact --year --html --redaction --card --no-index --harness --project --since --role" -- "$cur") )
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
        wip)
            COMPREPLY=( $(compgen -W "--json" -- "$cur") )
            ;;
        log)
            COMPREPLY=( $(compgen -W "--last --json --jsonl" -- "$cur") )
            ;;
        view)
            if [[ "$prev" == "--out" ]]; then
                COMPREPLY=( $(compgen -f -- "$cur") )
            else
                COMPREPLY=( $(compgen -W "--out --no-open" -- "$cur") )
            fi
            ;;
        recap)
            if [[ "$prev" == "--since" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--since --limit --json" -- "$cur") )
            fi
            ;;
        files|how)
            if [[ "$prev" == "--project" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--project --all-projects --limit --json" -- "$cur") )
            fi
            ;;
        trail)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            elif [[ "$cur" == -* ]]; then
                COMPREPLY=( $(compgen -W "--project --all-projects --harness --limit --json" -- "$cur") )
            else
                COMPREPLY=( $(compgen -f -- "$cur") )
            fi
            ;;
        promote)
            if [[ "$prev" == "--state" ]]; then
                COMPREPLY=( $(compgen -W "%NOTE_STATES%" -- "$cur") )
            elif [[ "$prev" == "--to" ]]; then
                COMPREPLY=( $(compgen -f -- "$cur") )
            elif [[ "$prev" == "--note" || "$prev" == "--tag" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--state --note --tag --to --repo" -- "$cur") )
            fi
            ;;
        friction)
            if [[ "$prev" == "--limit" || "$prev" == "--settle" || "$prev" == "--unsettle" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--limit --json --settle --unsettle" -- "$cur") )
            fi
            ;;
        fix|tests)
            if [[ "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--limit --json" -- "$cur") )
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
        aider|brief|check|ctx|embed|goose|hook-antigravity|hook-codewhale|hook-embed|hook-goose|hook-goose-prompt|hook-mcp-call|hook-plan|hook-precompact|hook-refresh|hook-stop|reasonix-ext|share|sources|statusline|version|warmup|warmup-status)
            COMPREPLY=()
            ;;
        *)
            if [[ "$prev" == "--harness" ]]; then
                COMPREPLY=( $(compgen -W "$harnesses" -- "$cur") )
            elif [[ "$prev" == "--role" ]]; then
                COMPREPLY=( $(compgen -W "%ROLES%" -- "$cur") )
            elif [[ "$prev" == "--sort" ]]; then
                COMPREPLY=( $(compgen -W "relevance date" -- "$cur") )
            elif [[ "$prev" == "--project" || "$prev" == "--since" || "$prev" == "--session" || "$prev" == "--limit" ]]; then
                COMPREPLY=()
            else
                COMPREPLY=( $(compgen -W "--json --re --all --no-embed --harness --project --since --role --session --rebuild --limit --sort" -- "$cur") )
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
    'blame:find sessions that discussed a file'
    'origin:which session and user turn produced a commit or range'
    'review:prior sessions and settled notes for a diff or commit'
    'bench:run benchmarks'
    'check:read a plan from stdin and print factual co-occurrences'
    'completion:generate shell completion'
    'ctx:print a compact context digest'
    'files:which files the work on a topic touched'
    'trail:chronological timeline of sessions that touched a file'
    'fix:what was run after this error before'
    'friction:errors this machine keeps hitting across sessions'
    'secrets:credentials your agent transcripts are carrying'
    'tests:your build and test runs, week by week'
    'recap:what the last week settled, with receipts'
    'recall:the page the MCP recall tool gives an agent'
    'how:commands this machine actually ran for a thing'
    'delete:erase a session from its agent and from deja'
    'doctor:diagnose local stores and wiring'
    'audit:check local stores, retention risk, and wiring'
    'status:report whether hooks or MCP are wired for this workspace'
    'promote:distill a session into a curated note'
    'rules:copy your rules file into every agent, or list your corrections'
    'repo:project memory committed in the repository'
    'embed:build the semantic sidecar'
    'forget:remove indexed sessions'
    'handoff:continue a session in another agent'
    'help:print the command reference'
    'index:build or refresh the index'
    'init:encrypt the memory store and personal notes at rest'
    'install:wire deja into an agent'
    'last:list recent sessions'
    'lock:seal the index archive and evict the encryption key'
    'brief:recent sessions and what deja served, as text'
    'log:show what deja served to agents'
    'mcp:serve the MCP protocol'
    'remember:store a durable note'
    'restore:hand back a span an agent replaced'
    'resume:reopen a session'
    'search:search your history explicitly'
    'share:print a sanitized session digest'
    'shell:recall at the shell layer, without a harness'
    'show:print a session'
    'sources:list discovered stores'
    'stats:print usage statistics'
    'view:browse your memory in one local HTML page'
    'wip:what the last session in this project was doing'
    'statusline:print status bar data'
    'sync:move memory between machines'
    'uninstall:remove deja agent wiring'
    'unlock:decrypt the index archive and load the key'
    'update:update a standalone install'
    'version:print the version'
    'warmup:build or refresh the index'
  )
  harnesses=(%HARNESSES%)
  install_targets=(%INSTALL_TARGETS% --all --auto)

  if (( CURRENT == 2 )); then
    _arguments '--version[print the version]' '--json[print JSON]' '--re[interpret query as a regular expression]' '--all[include all results]' '--no-embed[skip semantic reranking]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)' '--session=[only one session]:id:' '--rebuild[force a full rebuild]' '--limit=[max sessions to return (1-100)]:count:' '--sort=[order of the results]:order:(relevance date)'
    _describe -t commands 'deja command' commands
    return
  fi

  case "$words[2]" in
    blame)
      _arguments '--attribution[show line attribution]' '--git-note[write attribution as a git note; implies --attribution]' '--all[include all matching sessions]' '--all-projects[include other projects]' '--json[print JSON]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '1:path:_files'
      ;;
    origin|review)
      _arguments '--json[print JSON]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--limit=[maximum items]:count:' '1:revision:'
      ;;
    bench)
      if [[ "$words[CURRENT-1]" == "--seed" ]]; then
        :
      elif (( CURRENT == 3 )) && [[ "$words[CURRENT]" != -* ]]; then
        _values 'benchmark' recall context prompt block ingest read live experience blame how fix
      elif [[ "$words[3]" == "live" ]]; then
        _arguments '--delivery[audit harness delivery wiring and push/pull efficiency]' '--json[print JSON]'
      else
        _arguments '--json[print JSON]' '--seed=[benchmark seed]:seed:'
      fi
      ;;
    completion)
      _values 'shell' bash zsh fish powershell pwsh
      ;;
    shell)
      _arguments '-c[run a command with shell-layer recall]:command:' '--verify[verify live MCP call-through]' '--json[print JSON]' '1:shell:(bash zsh fish)'
      ;;
    doctor)
      _arguments '--json[print JSON]' '--offline[skip version check]' '--deep[verify index against sources]' '--all[list every store, missing ones included]'
      ;;
    audit)
      _arguments '--json[print JSON]' '--secrets[scan raw transcripts for unredacted credentials]' '--fail-on-secrets[exit non-zero when unredacted credentials are found]'
      ;;
    delete)
      _arguments '--dry-run[list the files, remove nothing]' '--yes[do not ask]' '*--session=[session ID prefix]:session:' '--sessions-from=[file or - for stdin]:file:_files' '--defer-rebuild[write tombstones and defer index rebuild]' '--json[JSON output]' '1:session ID prefix:'
      ;;
    forget)
      _arguments '--list[list tombstones]' '--dry-run[show changes without applying]' '*--session=[session ID prefix]:session:' '--sessions-from=[file or - for stdin]:file:_files' '--project=[project substring]:project:' '--before=[duration or date]:time:' '--unforget=[tombstone ID]:ID:' '--all-matches[act on every match]' '--defer-rebuild[write tombstones and defer index rebuild]' '--json[JSON output]'
      ;;
    handoff)
      _arguments '--to=[target agent]:agent:(%HANDOFF_TARGETS%)' '--project=[filter by project]:project:' '--harness=[filter by harness]:harness:($harnesses)' '--exec[launch the target agent]' '1:session ID prefix:'
      ;;
    status)
      _arguments '--harness=[scope wiring check to one harness]:harness:($harnesses)' '--json[print JSON]'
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
      _arguments '--no-guidance[skip guidance files]' '--no-index[skip indexing]' '--no-mcp[skip MCP server entry]' '--force[replace edited guidance files]' '(1)--auto[wire every detected agent]' '(1)--all[wire every supported agent]' "1:target:($install_targets)"
      ;;
    uninstall)
      _arguments '--no-guidance[skip guidance files]' '(1)--auto[unwire every detected agent]' '(1)--all[unwire every agent]' "1:target:($install_targets)"
      ;;
    last)
      _arguments '--json[print JSON]' '--from=[which machine]:origin:(machine local)' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)' '1:count:'
      ;;
    recall)
      _arguments '--project=[project name]:project:' '--harness=[filter by harness]:harness:($harnesses)' '--limit=[maximum sessions]:count:' '--offset=[sessions to skip]:count:' '*:query:'
      ;;
    remember)
      _arguments '--project=[note project]:project:' '*--tag=[tag the note, repeatable]:tag:' '--repo[write to .deja/notes.jsonl in the repository]' '1:text:'
      ;;
    repo)
      if (( CURRENT == 3 )); then
        _values 'repo action' candidates add rm init sync on off --json
      elif [[ "$words[3]" == "candidates" ]]; then
        _arguments '--json[print JSON]' '--limit=[maximum candidates]:count:' '--since=[filter by age]:duration:'
      elif [[ "$words[3]" == "init" || "$words[3]" == "sync" ]]; then
        _arguments '--limit=[maximum candidates]:count:'
      elif [[ "$words[3]" == "add" ]]; then
        _arguments '--kind=[write your own entry]:kind:(decision rejected gotcha)'
      fi
      ;;
    rules)
      if (( CURRENT == 3 )); then
        _values 'rules action' sync status candidates
      elif [[ "$words[3]" == "candidates" ]]; then
        _arguments '--json[print JSON]' '--limit=[maximum candidates]:count:' '--since=[filter by age]:duration:' '--project=[filter by project]:project:' '--repo[scope to the current repository]'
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
      _arguments '--json[print JSON]' '--impact[measured impact report]' '--year[your last twelve months in one screen]' '--html=[write HTML timeline]:path:_files' '--redaction[include redaction facts]' '--card=[write SVG card]:path:_files' '--no-index[scan local stores without writing an index]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)'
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
    show)
      _arguments '--json[print JSON]' '--harness=[filter by harness]:harness:($harnesses)' '--offset=[skip leading messages]:count:' '--limit=[cap messages printed]:count:' '1:session ID prefix:'
      ;;
    update)
      _arguments '--force[write over a binary a package manager owns]' '--refresh-plugins[re-apply agent plugins using the updated binary]'
      ;;
    wip)
      _arguments '--json[print JSON]'
      ;;
    log)
      _arguments '--last[print the most recent injected digest]' '--json[print JSON]' '--jsonl[print newline-delimited JSON]' '1:count:'
      ;;
    view)
      _arguments '--out=[write the page to a file]:file:_files' '--no-open[do not open the browser]'
      ;;
    recap)
      _arguments '--since=[how far back, a duration like 30d (default 7d)]:duration:' '--limit=[maximum sessions]:count:' '--json[print JSON]'
      ;;
    files|how)
      _arguments '--project=[project name]:project:' '--all-projects[search every project, not just this one]' '--limit=[maximum results]:count:' '--json[print JSON]' '*:topic:'
      ;;
    trail)
      _arguments '--project=[project name]:project:' '--all-projects[search every project, not just this one]' '--harness=[filter by harness]:harness:($harnesses)' '--limit=[maximum results]:count:' '--json[print JSON]' '1:path:_files'
      ;;
    promote)
      if [[ "$words[CURRENT-1]" == "--state" ]]; then
        _values 'state' %NOTE_STATES%
      else
        _arguments '--state=[mark the note]:state:(%NOTE_STATES%)' '--note=[the note text]:text:' '*--tag=[tag the note, repeatable]:tag:' '--to=[also append the note to a Markdown file]:file:_files' '--repo[write to .deja/notes.jsonl in the repository]' '1:session ID prefix:'
      fi
      ;;
    friction)
      _arguments '--limit=[max results]:count:' '--json[print JSON]' '--settle=[mark a wall fixed by the id its row prints]:wall id:' '--unsettle=[take a --settle back]:wall id:'
      ;;
    fix|tests)
      _arguments '--limit=[max results]:count:' '--json[print JSON]'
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
    aider|brief|check|ctx|embed|goose|hook-antigravity|hook-codewhale|hook-embed|hook-goose|hook-goose-prompt|hook-mcp-call|hook-plan|hook-precompact|hook-refresh|hook-stop|reasonix-ext|share|sources|statusline|version|warmup|warmup-status)
      ;;
    *)
      _arguments '--json[print JSON]' '--re[interpret query as a regular expression]' '--all[include all results]' '--no-embed[skip semantic reranking]' '--harness=[filter by harness]:harness:($harnesses)' '--project=[filter by project]:project:' '--since=[filter by age]:duration:' '--role=[filter by role]:role:(%ROLES%)' '--session=[only one session]:id:' '--rebuild[force a full rebuild]' '--limit=[max sessions to return (1-100)]:count:' '--sort=[order of the results]:order:(relevance date)'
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

complete -c deja -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish powershell pwsh'
complete -c deja -n '__fish_seen_subcommand_from shell' -a 'bash zsh fish'
complete -c deja -n '__fish_seen_subcommand_from shell' -s c -r -d 'Run a command with shell-layer recall'
complete -c deja -n '__fish_seen_subcommand_from shell' -l verify -d 'Verify live MCP call-through'
complete -c deja -n '__fish_seen_subcommand_from shell' -l json -d 'Print JSON'
complete -c deja -n '__fish_seen_subcommand_from blame' -l attribution -d 'Show line attribution'
complete -c deja -n '__fish_seen_subcommand_from blame' -l git-note -d 'Write attribution as a git note; implies --attribution'
complete -c deja -n '__fish_seen_subcommand_from blame' -l all
complete -c deja -n '__fish_seen_subcommand_from blame' -l all-projects
complete -c deja -n '__fish_seen_subcommand_from blame' -l json
complete -c deja -n '__fish_seen_subcommand_from blame' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from blame' -l project -r
complete -c deja -n '__fish_seen_subcommand_from blame' -l since -r
complete -c deja -n '__fish_seen_subcommand_from blame' -F
complete -c deja -n '__fish_seen_subcommand_from origin review' -l json
complete -c deja -n '__fish_seen_subcommand_from origin review' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from origin review' -l project -r
complete -c deja -n '__fish_seen_subcommand_from origin review' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from bench; and not __fish_seen_subcommand_from recall context prompt block ingest read live experience blame how fix' -a 'recall context prompt block ingest read live experience blame how fix'
complete -c deja -n '__fish_seen_subcommand_from bench; and not __fish_seen_subcommand_from recall context prompt block ingest read live experience blame how fix' -l json
complete -c deja -n '__fish_seen_subcommand_from bench; and not __fish_seen_subcommand_from recall context prompt block ingest read live experience blame how fix' -l seed -r
complete -c deja -n '__fish_seen_subcommand_from bench; and __fish_seen_subcommand_from recall context prompt block ingest read live experience blame how fix' -l json
complete -c deja -n '__fish_seen_subcommand_from bench; and __fish_seen_subcommand_from live' -l delivery -d 'Audit harness delivery wiring and push/pull efficiency'
complete -c deja -n '__fish_seen_subcommand_from bench; and __fish_seen_subcommand_from recall context prompt block ingest read experience blame how fix' -l seed -r
complete -c deja -n '__fish_seen_subcommand_from doctor' -l json
complete -c deja -n '__fish_seen_subcommand_from doctor' -l offline
complete -c deja -n '__fish_seen_subcommand_from doctor' -l deep
complete -c deja -n '__fish_seen_subcommand_from doctor' -l all
complete -c deja -n '__fish_seen_subcommand_from audit' -l json
complete -c deja -n '__fish_seen_subcommand_from audit' -l secrets -d 'Scan raw transcripts for unredacted credentials'
complete -c deja -n '__fish_seen_subcommand_from audit' -l fail-on-secrets -d 'Exit non-zero when unredacted credentials are found'
complete -c deja -n '__fish_seen_subcommand_from status' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from status' -l json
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
complete -c deja -n '__fish_seen_subcommand_from handoff' -l exec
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
complete -c deja -n '__fish_seen_subcommand_from install' -l force -d 'Replace edited guidance files'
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
complete -c deja -n '__fish_seen_subcommand_from recall; and not __fish_seen_subcommand_from bench' -l project -r
complete -c deja -n '__fish_seen_subcommand_from recall; and not __fish_seen_subcommand_from bench' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from recall; and not __fish_seen_subcommand_from bench' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from recall; and not __fish_seen_subcommand_from bench' -l offset -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l project -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l tag -r
complete -c deja -n '__fish_seen_subcommand_from remember' -l repo -d 'Write to .deja/notes.jsonl in the repository'
complete -c deja -n '__fish_seen_subcommand_from repo; and not __fish_seen_subcommand_from candidates add rm init sync on off' -f -a 'candidates add rm init sync on off'
complete -c deja -n '__fish_seen_subcommand_from repo; and not __fish_seen_subcommand_from candidates add rm init sync on off' -l json
complete -c deja -n '__fish_seen_subcommand_from repo; and __fish_seen_subcommand_from candidates' -l json
complete -c deja -n '__fish_seen_subcommand_from repo; and __fish_seen_subcommand_from candidates' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from repo; and __fish_seen_subcommand_from candidates' -l since -r
complete -c deja -n '__fish_seen_subcommand_from repo; and __fish_seen_subcommand_from init sync' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from repo; and __fish_seen_subcommand_from add' -l kind -r -a 'decision rejected gotcha'
complete -c deja -n '__fish_seen_subcommand_from rules; and not __fish_seen_subcommand_from sync status candidates' -f -a 'sync status candidates'
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l json
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l since -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l project -r
complete -c deja -n '__fish_seen_subcommand_from rules; and __fish_seen_subcommand_from candidates' -l repo -d 'Scope to the current repository'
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
complete -c deja -n '__fish_seen_subcommand_from stats' -l impact
complete -c deja -n '__fish_seen_subcommand_from stats' -l year
complete -c deja -n '__fish_seen_subcommand_from stats' -l html -r
complete -c deja -n '__fish_seen_subcommand_from stats' -l redaction
complete -c deja -n '__fish_seen_subcommand_from stats' -l card -r
complete -c deja -n '__fish_seen_subcommand_from stats' -l no-index -d 'Scan local stores without writing an index'
complete -c deja -n '__fish_seen_subcommand_from stats' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from stats' -l project -r
complete -c deja -n '__fish_seen_subcommand_from stats' -l since -r
complete -c deja -n '__fish_seen_subcommand_from stats' -l role -r -a '%ROLES%'
complete -c deja -n '__fish_seen_subcommand_from update' -l force -d 'Write over a binary a package manager owns'
complete -c deja -n '__fish_seen_subcommand_from update' -l refresh-plugins -d 'Re-apply agent plugins using the updated binary'
complete -c deja -n '__fish_seen_subcommand_from wip' -l json
complete -c deja -n '__fish_seen_subcommand_from log' -l last -d 'Print the most recent injected digest'
complete -c deja -n '__fish_seen_subcommand_from log' -l json
complete -c deja -n '__fish_seen_subcommand_from log' -l jsonl -d 'Print newline-delimited JSON'
complete -c deja -n '__fish_seen_subcommand_from view' -l out -r -F -d 'Write the page to a file'
complete -c deja -n '__fish_seen_subcommand_from view' -l no-open -d 'Do not open the browser'
complete -c deja -n '__fish_seen_subcommand_from fix tests' -l limit -x -d 'Max results'
complete -c deja -n '__fish_seen_subcommand_from fix tests' -l json -d 'Print JSON'
complete -c deja -n '__fish_seen_subcommand_from friction' -l limit -x -d 'Max results'
complete -c deja -n '__fish_seen_subcommand_from friction' -l json -d 'Print JSON'
complete -c deja -n '__fish_seen_subcommand_from friction' -l settle -x -d 'Mark a wall fixed by the id its row prints'
complete -c deja -n '__fish_seen_subcommand_from friction' -l unsettle -x -d 'Take a --settle back'
complete -c deja -n '__fish_seen_subcommand_from recap' -l since -x -d 'How far back, a duration like 30d (default 7d)'
complete -c deja -n '__fish_seen_subcommand_from recap' -l limit -x -d 'Maximum sessions'
complete -c deja -n '__fish_seen_subcommand_from recap' -l json
complete -c deja -n '__fish_seen_subcommand_from files how' -l project -x
complete -c deja -n '__fish_seen_subcommand_from files how' -l all-projects -d 'Search every project, not just this one'
complete -c deja -n '__fish_seen_subcommand_from files how' -l limit -x
complete -c deja -n '__fish_seen_subcommand_from files how' -l json
complete -c deja -n '__fish_seen_subcommand_from trail' -l project -r
complete -c deja -n '__fish_seen_subcommand_from trail' -l all-projects -d 'Search every project, not just this one'
complete -c deja -n '__fish_seen_subcommand_from trail' -l harness -r -a '%HARNESSES%'
complete -c deja -n '__fish_seen_subcommand_from trail' -l limit -r
complete -c deja -n '__fish_seen_subcommand_from trail' -l json
complete -c deja -n '__fish_seen_subcommand_from trail' -F
complete -c deja -n '__fish_seen_subcommand_from promote' -l state -x -a '%NOTE_STATES%' -d 'Mark the note'
complete -c deja -n '__fish_seen_subcommand_from promote' -l note -x -d 'The note text'
complete -c deja -n '__fish_seen_subcommand_from promote' -l tag -x -d 'Tag the note, repeatable'
complete -c deja -n '__fish_seen_subcommand_from promote' -l to -r -F -d 'Also append the note to a Markdown file'
complete -c deja -n '__fish_seen_subcommand_from promote' -l repo -d 'Write to .deja/notes.jsonl in the repository'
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
    $noteStates = @('%NOTE_STATES%' -split ' ' | Where-Object { $_ })
    $installTargets = @('%INSTALL_TARGETS%' -split ' ' | Where-Object { $_ }) + @('--all', '--auto')
    $handoffTargets = @('%HANDOFF_TARGETS%' -split ' ' | Where-Object { $_ })
    $defaultOptions = @(
        '--json', '--re', '--all', '--no-embed', '--harness', '--project',
        '--since', '--role', '--session', '--rebuild', '--limit', '--sort'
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
                elseif ($previous -in @('--project', '--since')) { @() }
                else { @('--all', '--all-projects', '--json', '--harness', '--project', '--since', '--attribution', '--git-note') }
            }
            { $_ -in @('origin', 'review') } {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -in @('--project', '--limit')) { @() }
                else { @('--json', '--harness', '--project', '--limit') }
            }
            'bench' {
                if ($previous -eq '--seed') { @() }
                elseif ($argumentPosition -eq 1 -and $wordToComplete -notlike '-*') { @('recall', 'context', 'prompt', 'block', 'ingest', 'read', 'live', 'experience', 'blame', 'how', 'fix') }
                elseif ($action -eq 'live') { @('--delivery', '--json') }
                else { @('--json', '--seed') }
            }
            'completion' { @('bash', 'zsh', 'fish', 'powershell', 'pwsh') }
            'shell' {
                if ($previous -eq '-c') { @() }
                else { @('bash', 'zsh', 'fish', '-c', '--verify', '--json') }
            }
            'doctor' { @('--json', '--offline', '--deep', '--all') }
            'audit' { @('--json', '--secrets', '--fail-on-secrets') }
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
                elseif ($previous -eq '--project') { @() }
                else { @('--to', '--project', '--harness', '--exec') }
            }
            'status' {
                if ($previous -eq '--harness') { $harnesses }
                else { @('--harness', '--json') }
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
            'install' { $installTargets + @('--no-guidance', '--no-index', '--no-mcp', '--force') }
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
                elseif ($previous -in @('--project', '--limit', '--offset')) { @() }
                else { @('--project', '--harness', '--limit', '--offset') }
            }
            'remember' {
                if ($previous -in @('--project', '--tag')) { @() }
                else { @('--project', '--tag', '--repo') }
            }
            'repo' {
                if ($argumentPosition -eq 1) { @('candidates', 'add', 'rm', 'init', 'sync', 'on', 'off', '--json') }
                elseif ($action -eq 'candidates' -and $previous -notin @('--limit', '--since')) { @('--json', '--limit', '--since') }
                elseif ($action -in @('init', 'sync') -and $previous -ne '--limit') { @('--limit') }
                elseif ($action -eq 'add' -and $previous -eq '--kind') { @('decision', 'rejected', 'gotcha') }
                elseif ($action -eq 'add') { @('--kind') }
                else { @() }
            }
            'rules' {
                if ($argumentPosition -eq 1) { @('sync', 'status', 'candidates') }
                elseif ($action -eq 'candidates' -and $previous -notin @('--limit', '--since', '--project')) { @('--json', '--limit', '--since', '--project', '--repo') }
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
                elseif ($previous -in @('--project', '--since', '--html', '--card')) { @() }
                else { @('--json', '--impact', '--year', '--html', '--redaction', '--card', '--no-index', '--harness', '--project', '--since', '--role') }
            }
            'sync' {
                if ($argumentPosition -eq 1) { @('export', 'ack', 'import', 'ssh', 'forget', '--full') }
                elseif ($action -eq 'export' -and $previous -ne '--peer') { @('--full', '--include-imported', '--peer', '--defer-watermark') }
                elseif ($action -eq 'ssh') { @('--pull', '--full', '--both') }
                else { @() }
            }
            'show' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -in @('--offset', '--limit')) { @() }
                else { @('--json', '--harness', '--offset', '--limit') }
            }
            'update' { @('--force', '--refresh-plugins') }
            'wip' { @('--json') }
            'log' { @('--last', '--json', '--jsonl') }
            'view' {
                if ($previous -eq '--out') { @() }
                else { @('--out', '--no-open') }
            }
            'recap' {
                if ($previous -in @('--since', '--limit')) { @() }
                else { @('--since', '--limit', '--json') }
            }
            { $_ -in @('files', 'how') } {
                if ($previous -in @('--project', '--limit')) { @() }
                else { @('--project', '--all-projects', '--limit', '--json') }
            }
            'trail' {
                if ($previous -eq '--harness') { $harnesses }
                elseif ($previous -in @('--project', '--limit')) { @() }
                else { @('--project', '--all-projects', '--harness', '--limit', '--json') }
            }
            'promote' {
                if ($previous -eq '--state') { $noteStates }
                elseif ($previous -in @('--note', '--tag', '--to')) { @() }
                else { @('--state', '--note', '--tag', '--to', '--repo') }
            }
            'friction' {
                if ($previous -in @('--limit', '--settle', '--unsettle')) { @() }
                else { @('--limit', '--json', '--settle', '--unsettle') }
            }
            { $_ -in @('fix', 'tests') } {
                if ($previous -eq '--limit') { @() }
                else { @('--limit', '--json') }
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
            { $_ -in @('aider', 'brief', 'check', 'ctx', 'embed', 'goose', 'hook-antigravity', 'hook-codewhale', 'hook-embed', 'hook-goose', 'hook-goose-prompt', 'hook-mcp-call', 'hook-plan', 'hook-precompact', 'hook-refresh', 'hook-stop', 'reasonix-ext', 'share', 'sources', 'statusline', 'version', 'warmup', 'warmup-status') } { @() }
            default { if ($previous -eq '--harness') { $harnesses } elseif ($previous -eq '--role') { $roles } elseif ($previous -eq '--sort') { @('relevance', 'date') } elseif ($previous -in @('--project', '--since', '--session', '--limit')) { @() } else { $defaultOptions } }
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
