package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// README.md is where a reader copies their first commands from, and every
// example in it is written by hand. Nothing checked the long flags those
// examples pass: a flag renamed in a parser reads fine on the page and is
// refused at the terminal. This test reads the English README as text, picks
// out the `deja` examples in fenced blocks and inline code spans, and checks
// every --flag before `--` against the flags of the command the example
// invokes — Flags and SubcommandFlags in commandSpecs. It never runs a snippet
// or the installer.
//
// Everything after `--` is left alone on purpose: that is the operand, often
// another program's command line (`deja how -- git commit --amend`,
// `deja search -- "--force-with-lease"`), and none of it reaches deja's flag
// parser.

// readmeFlagProblem is one long flag in a README example that the command it
// follows does not take, with the line it sits on.
type readmeFlagProblem struct {
	Line    int
	Command string
	Flag    string
}

var readmeCodeSpanRE = regexp.MustCompile("`([^`\n]+)`")

func TestReadmeDejaExamplesUseOnlyFlagsTheirCommandTakes(t *testing.T) {
	root := filepath.Join("..", "..")
	body, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	problems, checked := readmeExampleFlagProblems(string(body))
	// The floor keeps a broken scanner from passing by finding nothing: the
	// README carries 24 long flags in its deja examples today.
	if checked < 15 {
		t.Fatalf("only %d long flags were checked in README.md — the walk is wrong", checked)
	}
	for _, p := range problems {
		t.Errorf("README.md:%d: deja %s: unknown flag %q", p.Line, p.Command, p.Flag)
	}
}

// The fixture with a misspelled flag is the positive control: a scanner that
// silently finds nothing would pass the README test above. It also pins the
// two facts the report owes the reader — the offending command and its line —
// while the valid line above the typo stays unreported.
func TestReadmeFlagCheckReportsMisspelledFlagWithCommandAndLine(t *testing.T) {
	const fixture = "# Fixture\n\n```sh\n$ deja install --auto\n$ deja install --autp\n```\n"
	problems, checked := readmeExampleFlagProblems(fixture)
	if checked != 2 {
		t.Fatalf("checked %d long flags, want 2", checked)
	}
	want := []readmeFlagProblem{{Line: 5, Command: "install", Flag: "--autp"}}
	if !slices.Equal(problems, want) {
		t.Fatalf("problems = %+v, want %+v", problems, want)
	}
}

func TestReadmeFlagCheckStopsAtDashDashAndUsesTheExamplesCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		markdown string
		want     []readmeFlagProblem
		checked  int
	}{
		{
			name:     "arguments after -- belong to another program",
			markdown: "```sh\n$ deja how --json -- git commit --amend\n$ deja search -- \"--force-with-lease\"\n```\n",
			checked:  1,
		},
		{
			name:     "a flag from another command is still refused",
			markdown: "Run `deja install --sort date`.\n",
			want:     []readmeFlagProblem{{Line: 1, Command: "install", Flag: "--sort"}},
			checked:  1,
		},
		{
			name: "bracketed alternatives and a subcommand flag",
			markdown: "- `deja secrets [--scrub]`\n" +
				"- `deja doctor [--sources\\|--secrets\\|--deep\\|--json]`\n" +
				"- `deja team init --remote git@example.com:acme/memory.git`\n",
			checked: 6,
		},
		{
			name:     "a bare query is search, whose flags count",
			markdown: "`deja \"jwt refresh token\" --sort date`\n",
			checked:  1,
		},
		{
			name:     "--framed ahead of the command and --help are globals",
			markdown: "`deja --framed search --json` and `deja install --help`\n",
			checked:  2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, checked := readmeExampleFlagProblems(tc.markdown)
			if !slices.Equal(got, tc.want) {
				t.Errorf("problems = %+v, want %+v", got, tc.want)
			}
			if checked != tc.checked {
				t.Errorf("checked %d long flags, want %d", checked, tc.checked)
			}
		})
	}
}

// readmeExampleFlagProblems walks the English README and returns every long
// flag its `deja` examples pass to a command that does not take it, plus the
// number of flags it looked at.
func readmeExampleFlagProblems(readme string) ([]readmeFlagProblem, int) {
	var problems []readmeFlagProblem
	checked := 0
	inFence, fenceMark := false, ""
	for i, raw := range strings.Split(readme, "\n") {
		lineNo := i + 1
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if mark := readmeFenceMark(trimmed); mark != "" {
			switch {
			case !inFence:
				inFence, fenceMark = true, mark
			case mark == fenceMark:
				inFence, fenceMark = false, ""
			}
			continue
		}
		if inFence {
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			p, c := readmeExampleProblems(trimmed, lineNo)
			problems, checked = append(problems, p...), checked+c
			continue
		}
		for _, span := range readmeCodeSpanRE.FindAllStringSubmatch(line, -1) {
			p, c := readmeExampleProblems(strings.TrimSpace(span[1]), lineNo)
			problems, checked = append(problems, p...), checked+c
		}
	}
	return problems, checked
}

// readmeExampleProblems checks the `deja` invocations in one example line.
// A line that does not invoke deja produces nothing, so a fenced block's
// output or another tool's command is skipped without special casing.
func readmeExampleProblems(text string, lineNo int) ([]readmeFlagProblem, int) {
	var problems []readmeFlagProblem
	checked := 0
	tokens := readmeShellTokens(text)
	for i := 0; i < len(tokens); i++ {
		if tokens[i] != "deja" {
			continue
		}
		end := i + 1
		for end < len(tokens) && !readmeShellSeparator(tokens[end]) && !strings.HasPrefix(tokens[end], "#") {
			end++
		}
		args := tokens[i+1 : end]
		i = end - 1
		if len(args) == 0 {
			continue
		}
		// Everything after `--` is an operand for another program's parser,
		// not a deja flag.
		beforeDash := args
		for k, a := range args {
			if a == "--" {
				beforeDash = args[:k]
				break
			}
		}
		// `deja --framed <command>` strips the flag before dispatch, so a
		// leading --framed is not the command word.
		if len(beforeDash) > 0 && beforeDash[0] == framedFlag {
			beforeDash = beforeDash[1:]
		}
		// The first word after `deja` is a command when the dispatcher knows
		// it; anything else is a bare query, which runs the search parser.
		command := "search"
		if len(beforeDash) > 0 {
			if _, ok := commandSpecFor(beforeDash[0]); ok {
				command = beforeDash[0]
			}
		}
		known := readmeKnownLongFlags(command)
		for _, a := range beforeDash {
			for _, word := range readmeFlagWords(a) {
				if !strings.HasPrefix(word, "--") || word == "--" {
					continue
				}
				flag := flagName(word)
				checked++
				if !known[flag] {
					problems = append(problems, readmeFlagProblem{Line: lineNo, Command: command, Flag: flag})
				}
			}
		}
	}
	return problems, checked
}

// readmeKnownLongFlags is every long flag the command's parser takes, plus
// --help, which wantsHelp answers for every command before its parser runs.
func readmeKnownLongFlags(command string) map[string]bool {
	known := map[string]bool{"--help": true}
	spec, ok := commandSpecFor(command)
	if !ok {
		return known
	}
	for _, f := range slices.Concat(spec.Flags, spec.SubcommandFlags) {
		if strings.HasPrefix(f.Name, "--") {
			known[f.Name] = true
		}
	}
	return known
}

// readmeFenceMark is the code fence a line opens or closes, or "" for a line
// that is not a fence. A closing fence has to be the one that was opened.
func readmeFenceMark(trimmed string) string {
	for _, mark := range []string{"```", "~~~"} {
		if strings.HasPrefix(trimmed, mark) {
			return mark
		}
	}
	return ""
}

// readmeShellSeparator reports whether a token starts whatever runs after the
// deja command (a pipe, list operator or redirection), so its flags are not
// deja's.
func readmeShellSeparator(tok string) bool {
	switch tok {
	case "|", "||", "&&", ";", "&", ">", ">>", "<", "<<", "2>&1", "&>":
		return true
	}
	return false
}

// readmeShellTokens splits one example into shell-like words without running
// anything: quotes group their content into a single word, a backslash escapes
// the next byte, and whitespace ends a word. A markdown table's escaped `\|`
// inside an inline code span arrives here as a literal `|` in the word.
func readmeShellTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	escaped, started := false, false
	flush := func() {
		if started {
			tokens = append(tokens, cur.String())
			cur.Reset()
			started = false
		}
	}
	for i := range len(s) {
		ch := s[i]
		switch {
		case escaped:
			cur.WriteByte(ch)
			escaped = false
			started = true
		case quote != 0:
			switch {
			case ch == '\\' && quote == '"':
				escaped = true
			case ch == quote:
				quote = 0
			default:
				cur.WriteByte(ch)
			}
			started = true
		case ch == '\\':
			escaped = true
			started = true
		case ch == '\'' || ch == '"':
			quote = ch
			started = true
		case ch == ' ' || ch == '\t':
			flush()
		default:
			cur.WriteByte(ch)
			started = true
		}
	}
	flush()
	return tokens
}

// readmeFlagWords splits the bracketed documentation forms into plain flag
// words: `[--scrub]` and `[--sources|--secrets]` list alternatives, not one
// flag. A token that is already a single flag comes back unchanged.
func readmeFlagWords(arg string) []string {
	if !strings.ContainsAny(arg, "[]|") {
		return []string{arg}
	}
	return strings.FieldsFunc(arg, func(r rune) bool {
		return r == '[' || r == ']' || r == '|'
	})
}
