package index

import (
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// Every shell and runtime says a program is missing in its own words. Each
// of these names the program, and each is the line failing to start rather
// than a program running and failing.
func TestEnvRemedyMissingProgramDiagnostics(t *testing.T) {
	tests := []struct {
		name, line, want string
	}{
		{"zsh", "command not found: gh", "gh"},
		{"bash", "bash: gh: command not found", "gh"},
		{"bash_script_line", "bash: line 9: gh: command not found", "gh"},
		{"dash", "sh: 1: gh: not found", "gh"},
		{"dash_path", "/bin/sh: 1: gh: not found", "gh"},
		{"dash_named", "dash: 3: timeout: not found", "timeout"},
		{"busybox_ash", "sh: rg: not found", "rg"},
		{"sh_relative_script", "sh: 1: ./scripts/build.sh: not found", "build.sh"},
		{"windows_cmd", "'gh' is not recognized as an internal or external command,", "gh"},
		{"windows_cmd_full", "'gh.exe' is not recognized as an internal or external command, operable program or batch file.", "gh.exe"},
		{"windows_cmd_path", `'C:\tools\gh.exe' is not recognized as an internal or external command,`, "gh.exe"},
		{"powershell", "gh : The term 'gh' is not recognized as the name of a cmdlet, function, script file, or operable program.", "gh"},
		{"go_exec", `exec: "gh": executable file not found in $PATH`, "gh"},
		{"go_exec_wrapped", `Error: running hook: exec: "golangci-lint": executable file not found in $PATH`, "golangci-lint"},
		{"go_exec_windows", `exec: "gh": executable file not found in %PATH%`, "gh"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := missingProgram(tc.line); got != tc.want {
				t.Errorf("missingProgram(%q) = %q, want %q", tc.line, got, tc.want)
			}
			if !commandLevelFailure(tc.line, tc.line) {
				t.Errorf("commandLevelFailure(%q) = false, want the line to read as a command that could not start", tc.line)
			}
		})
	}
}

// "not found" alone is any program's complaint about its input, not the
// shell's about the program.
func TestEnvRemedyNotFoundFromAProgramIsNotMissing(t *testing.T) {
	for _, line := range []string{
		"Error: config.yaml: not found",
		"404 page not found",
		"fatal: remote origin not found",
		"pkg/a.go: not found",
		"open settings.json: The system cannot find the file specified.",
	} {
		if got := missingProgram(line); got != "" {
			t.Errorf("missingProgram(%q) = %q, want none", line, got)
		}
		if commandLevelFailure(line, line) {
			t.Errorf("commandLevelFailure(%q) = true, want false", line)
		}
	}
}

// The wrapper in front of a program is not part of what it does, and with
// its flags still on it was left in place: `stdbuf -oL make check` and `make
// check` read as two different commands.
func TestEnvRemedyUnwrapsFlagWrappers(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"timeout", "timeout 90 make check", "make check"},
		{"timeout_kill_after", "timeout -k 5 30 go test ./x", "go test ./x"},
		{"timeout_long_flags", "timeout --kill-after=5s --signal KILL 30s go test ./x", "go test ./x"},
		{"timeout_bool_flag", "gtimeout --preserve-status 1m go test ./x", "go test ./x"},
		{"stdbuf_attached", "stdbuf -oL make check", "make check"},
		{"stdbuf_separate", "stdbuf -o L -e 0 make check", "make check"},
		{"stdbuf_long", "stdbuf --output=L make check", "make check"},
		{"nice_n", "nice -n 10 make check", "make check"},
		{"nice_legacy", "nice -10 make check", "make check"},
		{"nice_long", "nice --adjustment=5 make check", "make check"},
		{"env_assignment", "env GOFLAGS=-mod=mod go test ./x", "go test ./x"},
		{"env_flags", "env -i -u HOME PATH=/usr/bin go test ./x", "go test ./x"},
		{"env_dash", "env - PATH=/usr/bin go test ./x", "go test ./x"},
		{"timeout_end_of_options", "timeout -s KILL -- 30 go test ./x", "go test ./x"},
		{"nice_flag_without_value", "nice -n", "nice -n"},
		{"not_an_assignment", "=x make check", "=x make check"},
		{"name_starts_with_digit", "1FOO=1 make check", "1FOO=1 make check"},
		{"bare_assignment", "CGO_ENABLED=0 GOOS=linux go build ./cmd/deja", "go build ./cmd/deja"},
		{"nested", "env FOO=1 timeout -k 5 30 nice -n 10 stdbuf -oL make check", "make check"},
		{"nohup_time", "nohup time make check", "make check"},
		{"prompt", "$ timeout -k 5 30 make check", "make check"},
		// What a wrapper with nothing after it runs is the wrapper.
		{"env_alone", "env", "env"},
		{"env_only_assignments", "env FOO=1", "env FOO=1"},
		{"timeout_no_duration", "timeout make check", "timeout make check"},
		{"timeout_no_command", "timeout -k 5 30", "timeout -k 5 30"},
		{"env_split_string", `env -S "make check"`, `env -S "make check"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := withoutWrappers([]string{tc.in}); got != tc.want {
				t.Errorf("withoutWrappers(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// The same command with the wrapper the shell could not find dropped is the
// command repaired, whatever flags the wrapper took.
func TestEnvRemedyRepairsAWrappedCommand(t *testing.T) {
	tests := []struct {
		name, line, failed, cmd string
		want                    bool
	}{
		{"timeout_kill_after", "command not found: timeout", "timeout -k 5 30 go test ./internal/x", "go test ./internal/x", true},
		{"stdbuf", "command not found: stdbuf", "stdbuf -oL make check", "make check", true},
		{"nice", "sh: 1: nice: not found", "nice -n 10 make check", "make check", true},
		{"env", "command not found: env", "env GOFLAGS=-mod=mod go test ./x", "go test ./x", true},
		{"after_cd", "command not found: gtimeout", "cd wt && gtimeout -k 5 90 make check", "cd wt && make check", true},
		{"other_command", "command not found: timeout", "timeout -k 5 30 go test ./x", "go vet ./y", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if repaired, _ := envRemedy(tc.line, tc.failed, tc.cmd); repaired != tc.want {
				t.Errorf("envRemedy(%q, %q) repaired = %v, want %v", tc.failed, tc.cmd, repaired, tc.want)
			}
		})
	}
}

// The command that ran the missing program is found whether it called it by
// its path or as a Windows .exe, and whichever of the two the diagnostic
// names.
func TestEnvRemedyFindsPathQualifiedAndExePrograms(t *testing.T) {
	tests := []struct {
		name, command, prog string
		want                bool
	}{
		{"unix_path", "/usr/local/bin/gh api repos/o/r/issues/131", "gh", true},
		{"windows_path", `C:\tools\gh.exe api repos/o/r/issues/131`, "gh", true},
		{"exe_upper", "GH.EXE api repos/o/r/issues/131", "GH", true},
		{"exe_mixed_case_suffix", "gh.Exe api repos/o/r/issues/131", "gh", true},
		{"diagnostic_names_exe", "gh api repos/o/r/issues/131", "gh.exe", true},
		{"wrapped", "nice -n 10 /opt/bin/gh api repos/o/r/issues/131", "gh", true},
		{"env_wrapped", "env GH_TOKEN=x gh.exe api repos/o/r/issues/131", "gh", true},
		{"other_program", "/usr/local/bin/ghq get o/r", "gh", false},
		{"exe_is_not_a_prefix", "ghexe api repos/o/r", "gh", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ms := []model.Message{
				{Role: "user", Text: "look at issue 131"},
				{Role: roleCommand, Text: "cd repo\n" + tc.command},
				{Role: roleToolOutput, Text: "gh: command not found"},
			}
			got := commandRunningBefore(ms, 2, tc.prog)
			if (got == tc.command) != tc.want {
				t.Errorf("commandRunningBefore(prog %q) = %q, want found = %v", tc.prog, got, tc.want)
			}
		})
	}
}

// A program the shell could not find, answered by another program on the
// same arguments, is a substitution whichever spelling of it either side used.
func TestEnvRemedySubstitutesForAWindowsProgram(t *testing.T) {
	tests := []struct {
		name, line, failed, cmd string
	}{
		{"windows_cmd", "'gh.exe' is not recognized as an internal or external command,",
			`gh.exe api repos/owner/deja/issues/131`, "curl -s https://api.github.com/repos/owner/deja/issues/131"},
		{"go_exec_path", `exec: "/usr/local/bin/gh": executable file not found in $PATH`,
			"/usr/local/bin/gh api repos/owner/deja/issues/131", "curl -s https://api.github.com/repos/owner/deja/issues/131"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, substituted := envRemedy(tc.line, tc.failed, tc.cmd); !substituted {
				t.Errorf("envRemedy(%q, %q, %q) substituted = false, want true", tc.line, tc.failed, tc.cmd)
			}
		})
	}
}

// FuzzEnvRemedy holds the matcher to what any shell output and command line
// can be: no panic, the same answer twice, a program name with no directory
// in it, and a named missing program always read as a command-level failure.
func FuzzEnvRemedy(f *testing.F) {
	f.Add("sh: 1: gh: not found", "nice -n 10 gh api repos/o/r/issues/1", "curl https://api.github.com/repos/o/r/issues/1")
	f.Add("'gh.exe' is not recognized as an internal or external command,", `C:\tools\gh.exe pr list`, "gh pr list")
	f.Add(`exec: "gh": executable file not found in $PATH`, "env FOO=1 timeout -k 5 30 gh pr list", "gh pr list")
	f.Add("command not found: timeout", "cd wt && timeout --signal=KILL 30s go test ./x", "cd wt && go test ./x")
	f.Add("bash: line 9: stdbuf: command not found", "stdbuf -oL -e 0 make check", "make check")
	f.Add("", "env -S", "timeout -k")
	f.Add("not found", "nice -n", "env -u")
	f.Fuzz(func(t *testing.T, line, failed, cmd string) {
		r1, s1 := envRemedy(line, failed, cmd)
		r2, s2 := envRemedy(line, failed, cmd)
		if r1 != r2 || s1 != s2 {
			t.Fatalf("envRemedy(%q, %q, %q) = %v,%v then %v,%v", line, failed, cmd, r1, s1, r2, s2)
		}
		prog := missingProgram(line)
		if prog != missingProgram(line) {
			t.Fatalf("missingProgram(%q) changed between calls", line)
		}
		if strings.ContainsAny(prog, `/\`) {
			t.Fatalf("missingProgram(%q) = %q, still a path", line, prog)
		}
		if prog != "" && !commandLevelFailure(line, line) {
			t.Fatalf("missingProgram(%q) = %q but the line is not a command-level failure", line, prog)
		}
		parts := commandParts(failed)
		if w := withoutWrappers(parts); w != withoutWrappers(parts) {
			t.Fatalf("withoutWrappers(%q) is not deterministic", parts)
		}
		ms := []model.Message{
			{Role: "user", Text: "q"},
			{Role: roleCommand, Text: failed},
			{Role: roleToolOutput, Text: line},
		}
		a, b := commandRunningBefore(ms, 2, prog), commandRunningBefore(ms, 2, prog)
		if a != b {
			t.Fatalf("commandRunningBefore differs between calls: %q, %q", a, b)
		}
		if a != "" && !strings.Contains(failed, a) {
			t.Fatalf("commandRunningBefore = %q, not a line of %q", a, failed)
		}
	})
}
