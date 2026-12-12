package main

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
)

var completionShellPrompts = []string{"deja in", "deja install --", "deja bench ", "deja sync "}

type completionShell struct {
	name      string
	binary    string
	extension string
	driver    string
	args      func(driverPath, scriptPath, line string) []string
	parse     func(output string) []string
}

func TestCompletionShells(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("ZDOTDIR", home)

	shells := []completionShell{
		{name: "bash", binary: "bash", extension: ".bash", driver: bashCompletionDriver, args: func(driverPath, scriptPath, line string) []string {
			return []string{"--noprofile", "--norc", driverPath, scriptPath, line}
		}, parse: plainCandidates},
		{name: "zsh", binary: "zsh", extension: ".zsh", driver: zshCompletionDriver, args: func(driverPath, scriptPath, line string) []string {
			return []string{"-f", driverPath, scriptPath, line}
		}, parse: markedCandidates},
		{name: "fish", binary: "fish", extension: ".fish", driver: fishCompletionDriver, args: func(driverPath, scriptPath, line string) []string {
			return []string{"--no-config", driverPath, scriptPath, line}
		}, parse: plainCandidates},
		{name: "powershell", binary: "pwsh", extension: ".ps1", driver: powershellCompletionDriver, args: func(driverPath, scriptPath, line string) []string {
			return []string{"-NoProfile", "-NonInteractive", "-File", driverPath, scriptPath, line}
		}, parse: plainCandidates},
	}

	candidatesByPrompt := map[string]map[string][]string{}
	for _, shell := range shells {
		t.Run(shell.name, func(t *testing.T) {
			binary, err := exec.LookPath(shell.binary)
			if err != nil {
				t.Skipf("%s is not installed", shell.binary)
			}
			directory := t.TempDir()
			scriptPath := filepath.Join(directory, "deja-completion"+shell.extension)
			driverPath := filepath.Join(directory, "driver"+shell.extension)
			writeTestFile(t, scriptPath, emittedCompletion(t, shell.name))
			writeTestFile(t, driverPath, shell.driver)
			workDirectory := t.TempDir()
			for _, prompt := range completionShellPrompts {
				output := runCompletionShell(t, workDirectory, binary, shell.args(driverPath, scriptPath, prompt))
				candidates := shell.parse(output)
				if len(candidates) == 0 {
					t.Errorf("%s offered no candidates for %q; output:\n%s", shell.name, prompt, output)
					continue
				}
				for _, candidate := range candidates {
					if !syntaxCleanCandidate(candidate) {
						t.Errorf("%s offered %q for %q, which a shell would not insert as one word", shell.name, candidate, prompt)
					}
				}
				if candidatesByPrompt[prompt] == nil {
					candidatesByPrompt[prompt] = map[string][]string{}
				}
				candidatesByPrompt[prompt][shell.name] = candidates
				t.Logf("%q -> %v", prompt, candidates)
			}
		})
	}

	for _, prompt := range completionShellPrompts {
		byShell := candidatesByPrompt[prompt]
		if len(byShell) < 2 {
			continue
		}
		names := make([]string, 0, len(byShell))
		for name := range byShell {
			names = append(names, name)
		}
		sort.Strings(names)
		reference := names[0]
		for _, name := range names[1:] {
			referenceCandidates, otherCandidates := byShell[reference], byShell[name]
			if strings.HasSuffix(prompt, " ") && (reference == "fish" || name == "fish") {
				referenceCandidates, otherCandidates = withoutOptions(referenceCandidates), withoutOptions(otherCandidates)
			}
			missing, extra := candidateDifference(referenceCandidates, otherCandidates)
			if len(missing) > 0 || len(extra) > 0 {
				t.Errorf("%q: %s and %s disagree; only %s offers %v, only %s offers %v",
					prompt, reference, name, reference, missing, name, extra)
			}
		}
	}
}

func runCompletionShell(t *testing.T, directory, binary string, args []string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, args...)
	command.Dir = directory
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("%s %s: %v\nstdout:\n%s\nstderr:\n%s", binary, strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	if stderr.Len() > 0 {
		t.Errorf("%s wrote to stderr while completing %q:\n%s", binary, args[len(args)-1], stderr.String())
	}
	return stdout.String()
}

func plainCandidates(output string) []string {
	var candidates []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if candidate, _, _ := strings.Cut(line, "\t"); candidate != "" {
			candidates = append(candidates, candidate)
		}
	}
	return uniqueSorted(candidates)
}

func markedCandidates(output string) []string {
	const marker = "DEJA-CANDIDATE:"
	var candidates []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if index := strings.Index(line, marker); index >= 0 {
			if candidate := line[index+len(marker):]; candidate != "" {
				candidates = append(candidates, candidate)
			}
		}
	}
	return uniqueSorted(candidates)
}

func uniqueSorted(values []string) []string {
	seen := map[string]bool{}
	var unique []string
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	sort.Strings(unique)
	return unique
}

func syntaxCleanCandidate(candidate string) bool {
	for _, character := range candidate {
		if unicode.IsSpace(character) || unicode.IsControl(character) || strings.ContainsRune("'\"`\\$;|&<>()", character) {
			return false
		}
	}
	return candidate != ""
}

func withoutOptions(candidates []string) []string {
	var words []string
	for _, candidate := range candidates {
		if !strings.HasPrefix(candidate, "-") {
			words = append(words, candidate)
		}
	}
	return words
}

func candidateDifference(reference, other []string) (missing, extra []string) {
	inReference := map[string]bool{}
	for _, candidate := range reference {
		inReference[candidate] = true
	}
	inOther := map[string]bool{}
	for _, candidate := range other {
		inOther[candidate] = true
		if !inReference[candidate] {
			extra = append(extra, candidate)
		}
	}
	for _, candidate := range reference {
		if !inOther[candidate] {
			missing = append(missing, candidate)
		}
	}
	return missing, extra
}

const bashCompletionDriver = `set -u
source "$1"
line=$2
read -ra COMP_WORDS <<< "$line"
if [[ $line == *" " ]]; then
    COMP_WORDS+=("")
fi
COMP_CWORD=$(( ${#COMP_WORDS[@]} - 1 ))
COMP_LINE=$line
COMP_POINT=${#line}
spec=$(complete -p deja)
function_name=${spec##*-F }
function_name=${function_name%% *}
COMPREPLY=()
"$function_name" deja "${COMP_WORDS[COMP_CWORD]}" "${COMP_WORDS[COMP_CWORD-1]}"
printf '%s\n' "${COMPREPLY[@]}"
`

const zshCompletionDriver = `zmodload zsh/zpty || exit 3
setup=${0:A:h}/setup.zsh
cat > $setup <<'SETUP'
PROMPT=''
RPROMPT=''
unsetopt zle_bracketed_paste 2>/dev/null
autoload -Uz compinit
compinit -u -D
source "$DEJA_COMPLETION_SCRIPT"
zstyle ':completion:*' insert-tab false
zstyle ':completion:*' list-grouped false
compadd() {
  if (( ${@[(I)-[OAD]]} )); then
    builtin compadd "$@"
    return
  fi
  local -a deja_found
  builtin compadd -O deja_found "$@"
  local deja_match
  for deja_match in $deja_found; do
    print -r -- "DEJA-CANDIDATE:$deja_match"
  done
  builtin compadd "$@"
}
deja-capture-done() {
  print -r -- "DEJA-CAPTURE-END"
  exit
}
comppostfuncs=(deja-capture-done)
bindkey '^I' complete-word
print -r -- "DEJA-CAPTURE-READY"
SETUP
export DEJA_COMPLETION_SCRIPT=$1
zpty capture zsh -f -i
zpty -w capture "source ${(q)setup}"
local line
while zpty -r capture line; do
  [[ $line == *DEJA-CAPTURE-READY* ]] && break
done
zpty -w -n capture "$2"$'\t'
while zpty -r capture line; do
  [[ $line == *DEJA-CAPTURE-END* ]] && break
  [[ $line == *DEJA-CANDIDATE:* ]] && print -r -- "$line"
done
zpty -d capture
rm -f $setup
`

const fishCompletionDriver = `source $argv[1]
complete --do-complete=$argv[2]
`

const powershellCompletionDriver = `param([string]$ScriptPath, [string]$Line)
$ErrorActionPreference = 'Stop'
. $ScriptPath
$result = TabExpansion2 -inputScript $Line -cursorColumn $Line.Length
$result.CompletionMatches | ForEach-Object { $_.CompletionText }
`
