package scripts_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// tmuxScriptExecMu guards stub script writes against concurrent cmd.Start forks
// across parallel tests so Linux children do not inherit writable fds and fail
// with ETXTBSY when executing stubs.
var tmuxScriptExecMu sync.RWMutex

// The tmux plugin (deja.tmux) runs scripts/tmux-popup.sh in a popup and
// scripts/tmux-status.sh in the status line. These tests run both against stub
// deja, fzf, tmux and less commands on a PATH that holds nothing else but the
// few real tools the scripts use, so a real fzf or less on the machine cannot
// change the result.

const (
	stubSID     = "0123456789abcdef"
	stubHarness = "claude"
	// One session, as `deja last --json` and `deja search --json` return it.
	stubLastJSON   = `{"sessions":[{"id":"0123456789abcdef","harness":"claude","project":"demo-api","updated":"2026-12-01T09:30:00Z","title":"fix the\nflaky test"}]}`
	stubSearchJSON = `{"hits":[{"session":{"id":"fedcba9876543210","harness":"codex","project":"web","updated":"2026-12-02T10:00:00Z","snippet":"retry\tloop"}}]}`
	stubTranscript = "transcript of 0123456789abcdef (claude)"
	stubStatusline = "\x1b[1;32mdeja\x1b[0m · \x1b[2m12 sessions\x1b[0m · 3 agents · \x1b[38;5;244mlast 2m ago\x1b[0m\nsecond line\n"
)

// The stub deja answers the calls the scripts make and logs every one. Like
// the real one, its resume refuses a flag it does not take.
const stubDeja = `#!/bin/sh
printf 'deja %s\n' "$*" >>"$STUB_LOG"
case "$1" in
  last)
    case "$*" in
      *--json*) printf '%s\n' "$STUB_LAST_JSON" ;;
      *) printf 'plain list of %s sessions\n' "$2" ;;
    esac ;;
  search) printf '%s\n' "$STUB_SEARCH_JSON" ;;
  show) printf 'transcript of %s (%s)\n' "$2" "$4" ;;
  resume)
    for a in "$@"; do
      case "$a" in
        --exec|--write-back|--app) ;;
        -*) printf 'resume: unknown flag %s\n' "$a" >&2; exit 1 ;;
      esac
    done
    printf '# resume %s\n\nclaude --resume %s\n' "$2" "${2#*:}" ;;
  statusline) printf '%b' "$STUB_STATUSLINE" ;;
esac
`

// The stub fzf reads the rows it is given and answers as if the user pressed
// $FZF_KEY (Enter when empty) on the first one.
const stubFzf = `#!/bin/sh
printf 'fzf %s\n' "$*" >>"$STUB_LOG"
IFS= read -r row || exit 1
cat >/dev/null
printf '%s\n%s\n' "${FZF_KEY:-}" "$row"
`

const stubTmux = `#!/bin/sh
printf 'tmux %s\n' "$*" >>"$STUB_LOG"
case "$1" in
  load-buffer) cat >>"$STUB_CLIP" ;;
esac
`

const stubLess = `#!/bin/sh
printf 'less %s\n' "$*" >>"$STUB_LOG"
cat
`

type tmuxSandbox struct {
	dir, log, clip string
	env            []string
}

// newTmuxSandbox builds a PATH of stubs plus wrappers for the real tools the
// scripts call. formatter is the JSON tool `--list` may use: "python3", "jq"
// or "" for neither. withFzf decides whether the picker exists at all.
func newTmuxSandbox(t *testing.T, formatter string, withFzf bool) *tmuxSandbox {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the tmux scripts are bash")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		tmuxScriptExecMu.Lock()
		defer tmuxScriptExecMu.Unlock()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools := []string{"bash", "sed", "cut", "grep", "head", "cat", "awk"}
	if formatter != "" {
		tools = append(tools, formatter)
	}
	for _, tool := range tools {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not installed", tool)
		}
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	write("deja", stubDeja)
	write("tmux", stubTmux)
	write("less", stubLess)
	if withFzf {
		write("fzf", stubFzf)
	}
	s := &tmuxSandbox{dir: dir, log: filepath.Join(dir, "calls.log"), clip: filepath.Join(dir, "clipboard")}
	s.env = []string{
		"PATH=" + bin,
		"HOME=" + dir,
		"DEJA_BIN=" + filepath.Join(bin, "deja"),
		"STUB_LOG=" + s.log,
		"STUB_CLIP=" + s.clip,
		"STUB_LAST_JSON=" + stubLastJSON,
		"STUB_SEARCH_JSON=" + stubSearchJSON,
		"STUB_STATUSLINE=" + strings.ReplaceAll(stubStatusline, "\x1b", `\0033`),
	}
	return s
}

// run runs a script from this directory with the sandbox environment plus
// extra, from inside the sandbox so a stray file would land there.
func (s *tmuxSandbox) run(t *testing.T, script string, extra []string, args ...string) (string, error) {
	t.Helper()
	abs, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(s.dir, "bin", "bash"), append([]string{abs}, args...)...)
	cmd.Dir = s.dir
	cmd.Env = append(append([]string{}, s.env...), extra...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	tmuxScriptExecMu.RLock()
	err = cmd.Start()
	tmuxScriptExecMu.RUnlock()
	if err != nil {
		return "", err
	}
	err = cmd.Wait()
	return out.String(), err
}

// calls is the stub log with a newline in front, so "\n<call>\n" matches a
// whole line wherever it is: the two ends of a pipe log in either order.
func (s *tmuxSandbox) calls(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(s.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return "\n" + string(b)
}

// The rows fzf shows: id and harness for the bindings, then the label, from
// either JSON tool the script falls back between.
func TestTmuxPopupListFormatsSessions(t *testing.T) {
	t.Parallel()
	for _, formatter := range []string{"python3", "jq"} {
		t.Run(formatter, func(t *testing.T) {
			t.Parallel()
			s := newTmuxSandbox(t, formatter, false)
			tests := []struct {
				query string
				want  string
				call  string
			}{
				{"", "0123456789abcdef\tclaude\t[claude] 01234567 · demo-api [2026-12-01 09:30] — fix the flaky test\n", "deja last 50 --json"},
				{"retry", "fedcba9876543210\tcodex\t[codex] fedcba98 · web [2026-12-02 10:00] — retry loop\n", "deja search --limit 50 --json -- retry"},
			}
			for _, tt := range tests {
				out, err := s.run(t, "tmux-popup.sh", nil, "--list", tt.query)
				if err != nil {
					t.Fatalf("--list %q: %v\n%s", tt.query, err, out)
				}
				if out != tt.want {
					t.Errorf("--list %q:\n got  %q\n want %q", tt.query, out, tt.want)
				}
				if !strings.Contains(s.calls(t), "\n"+tt.call+"\n") {
					t.Errorf("--list %q did not call %q:\n%s", tt.query, tt.call, s.calls(t))
				}
			}
		})
	}
}

// Enter shows the session through $PAGER. A PAGER with flags, and the
// `less -R` default, run as a command and its arguments (#6460), and nothing
// in PAGER is evaluated as shell.
func TestTmuxPopupEnterPagesTheSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		pager    []string
		wantLess string // the less call, "" when less must not run
	}{
		{name: "unset uses less -R", wantLess: "less -R"},
		{name: "blank uses less -R", pager: []string{"PAGER=   "}, wantLess: "less -R"},
		{name: "less with a flag", pager: []string{"PAGER=less -R"}, wantLess: "less -R"},
		{name: "cat", pager: []string{"PAGER=cat"}},
		{name: "shell syntax stays literal", pager: []string{"PAGER=less -R;touch injected $(touch injected2)"}, wantLess: "less -R;touch injected $(touch injected2)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newTmuxSandbox(t, "python3", true)
			out, err := s.run(t, "tmux-popup.sh", tt.pager)
			if err != nil {
				t.Fatalf("popup: %v\n%s", err, out)
			}
			if out != stubTranscript+"\n" {
				t.Errorf("output = %q, want the transcript", out)
			}
			calls := s.calls(t)
			if !strings.Contains(calls, "\ndeja show "+stubSID+" --harness "+stubHarness+"\n") {
				t.Errorf("no show call:\n%s", calls)
			}
			gotLess := strings.Contains(calls, "\nless ")
			if tt.wantLess == "" && gotLess {
				t.Errorf("less ran with PAGER=%q:\n%s", tt.pager, calls)
			}
			if tt.wantLess != "" && !strings.Contains(calls, "\n"+tt.wantLess+"\n") {
				t.Errorf("want %q in calls:\n%s", tt.wantLess, calls)
			}
			for _, f := range []string{"injected", "injected2"} {
				if _, err := os.Stat(filepath.Join(s.dir, f)); err == nil {
					t.Errorf("PAGER was evaluated: %s exists", f)
				}
			}
		})
	}
}

// Without fzf the popup pages the plain recent list instead, through the same
// pager handling.
func TestTmuxPopupWithoutFzfPagesTheRecentList(t *testing.T) {
	t.Parallel()
	s := newTmuxSandbox(t, "python3", false)
	out, err := s.run(t, "tmux-popup.sh", nil)
	if err != nil {
		t.Fatalf("popup: %v\n%s", err, out)
	}
	if out != "plain list of 30 sessions\n" {
		t.Errorf("output = %q", out)
	}
	if calls := s.calls(t); !strings.Contains(calls, "\ndeja last 30\n") || !strings.Contains(calls, "\nless -R\n") {
		t.Errorf("want `deja last 30` paged by less -R:\n%s", calls)
	}
}

// Ctrl-R opens the session's resume command in a split, only inside tmux.
func TestTmuxPopupCtrlRResumesInASplit(t *testing.T) {
	t.Parallel()
	const split = "\ntmux split-window -v -c #{pane_current_path} claude --resume " + stubSID + "\n"
	tests := []struct {
		name      string
		tmux      string
		wantSplit bool
	}{
		{name: "inside tmux", tmux: "TMUX=/tmp/tmux-1000/default,1,0", wantSplit: true},
		{name: "outside tmux", tmux: "TMUX="},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newTmuxSandbox(t, "python3", true)
			out, err := s.run(t, "tmux-popup.sh", []string{"FZF_KEY=ctrl-r", tt.tmux})
			if err != nil {
				t.Fatalf("popup: %v\n%s", err, out)
			}
			calls := s.calls(t)
			if !strings.Contains(calls, "\ndeja resume "+stubHarness+":"+stubSID+"\n") {
				t.Errorf("no resume call:\n%s", calls)
			}
			if got := strings.Contains(calls, split); got != tt.wantSplit {
				t.Errorf("split-window = %v, want %v:\n%s", got, tt.wantSplit, calls)
			}
			if strings.Contains(calls, "\ndeja show ") || strings.Contains(calls, "\nless ") {
				t.Errorf("ctrl-r also paged the session:\n%s", calls)
			}
		})
	}
}

// Ctrl-Y copies the session ID; with no other clipboard tool on PATH that is
// the tmux buffer.
func TestTmuxPopupYankCopiesTheID(t *testing.T) {
	t.Parallel()
	s := newTmuxSandbox(t, "", false)
	out, err := s.run(t, "tmux-popup.sh", []string{"TMUX=/tmp/tmux-1000/default,1,0"}, "--yank", stubSID)
	if err != nil {
		t.Fatalf("yank: %v\n%s", err, out)
	}
	clip, err := os.ReadFile(s.clip)
	if err != nil {
		t.Fatal(err)
	}
	if string(clip) != stubSID {
		t.Errorf("clipboard = %q", clip)
	}
	if calls := s.calls(t); !strings.Contains(calls, "\ntmux display-message deja: copied session ID 01234567\n") {
		t.Errorf("no confirmation:\n%s", calls)
	}
}

// The status line strips colour codes with the system sed (GNU on Linux, BSD
// on macOS), keeps the first line, and keeps the first three fields.
func TestTmuxStatusStripsANSI(t *testing.T) {
	t.Parallel()
	for _, locale := range []string{"", "C"} {
		t.Run("LC_ALL="+locale, func(t *testing.T) {
			t.Parallel()
			s := newTmuxSandbox(t, "", false)
			out, err := s.run(t, "tmux-status.sh", []string{"LC_ALL=" + locale})
			if err != nil {
				t.Fatalf("status: %v\n%s", err, out)
			}
			if want := "deja · 12 sessions · 3 agents\n"; out != want {
				t.Errorf("status = %q, want %q", out, want)
			}
		})
	}
}

// A line of fewer than three fields is printed whole.
func TestTmuxStatusKeepsAShortLine(t *testing.T) {
	t.Parallel()
	s := newTmuxSandbox(t, "", false)
	out, err := s.run(t, "tmux-status.sh", []string{"STUB_STATUSLINE=\\0033[33mdeja\\0033[0m · indexing"})
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if out != "deja · indexing\n" {
		t.Errorf("status = %q", out)
	}
}

// With no deja to run, the status line prints nothing rather than an error.
func TestTmuxStatusWithoutDejaIsSilent(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"/opt/homebrew/bin/deja", "/usr/local/bin/deja"} {
		if _, err := os.Stat(p); err == nil {
			t.Skipf("%s is installed, so the script would find it", p)
		}
	}
	s := newTmuxSandbox(t, "", false)
	if err := os.Remove(filepath.Join(s.dir, "bin", "deja")); err != nil {
		t.Fatal(err)
	}
	out, err := s.run(t, "tmux-status.sh", nil)
	if err != nil || out != "" {
		t.Errorf("without deja: out=%q err=%v, want silence", out, err)
	}
}
