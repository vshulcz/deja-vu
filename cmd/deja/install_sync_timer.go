package main

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/vshulcz/deja-vu/internal/proc"
)

// A sync nobody runs is a memory that stops at whichever machine it was made
// on. `deja sync` is one command now, but it is still a command — and the
// machine that most needs to send is the one nobody is sitting at.
//
// So this installs a timer. Not a hook: hooks fire only while someone is
// working, which is exactly when the server is not. The unit runs `deja sync`,
// which exchanges with every machine deja already knows and does nothing
// at all when there are none.
const syncAutoLabel = "com.deja-vu.sync"

// syncAutoInterval is how often the timer fires. Half an hour is chosen
// against what a sync costs when there is nothing to send: watermarks make
// that case a manifest read and one ssh round trip.
const syncAutoInterval = 1800

const syncAutoWindowsTaskName = `\deja-sync`

func installSyncTimer(exe string, uninstall bool) (installResult, error) {
	return installSyncTimerFor(runtime.GOOS, exe, uninstall)
}

// installSyncTimerFor takes the platform as an argument so the decision itself
// can be tested from any machine. A refusal that only ever runs on the one
// platform deja cannot schedule is a refusal nobody checks.
func installSyncTimerFor(goos, exe string, uninstall bool) (installResult, error) {
	switch goos {
	case "darwin":
		return installSyncTimerLaunchd(exe, uninstall)
	case "linux":
		return installSyncTimerSystemd(exe, uninstall)
	case "windows":
		return installSyncTimerWindows(exe, uninstall)
	default:
		return installResult{}, fmt.Errorf("sync-timer has no timer for %s yet — run `deja sync` from whatever this machine already uses to schedule work", goos)
	}
}

func syncAutoPlistPath() string {
	return filepath.Join(homeDir(), "Library", "LaunchAgents", syncAutoLabel+".plist")
}

func installSyncTimerLaunchd(exe string, uninstall bool) (installResult, error) {
	path := syncAutoPlistPath()
	if uninstall {
		// Removal never reads the unit: it unloads the job and deletes the
		// file by path, so a plist deja cannot read is still one it can take
		// out — and refusing here left a launchd job loaded against a binary
		// the user was removing (#2751).
		if _, err := os.Stat(path); err == nil {
			_, _ = runLaunchctl("unload", path)
		}

		return installResult{Path: path, Action: removeOurUnit(path)}, nil
	}
	old, err := readConfig(path)
	if err != nil {
		return installResult{}, err
	}
	noteCreatedDirs(filepath.Dir(path))
	if merr := installMkdirAll(filepath.Dir(path)); merr != nil {
		return installResult{}, merr
	}
	next := []byte(syncAutoPlist(exe))
	action, err := writeIfChanged(path, old, next)
	if err != nil {
		return installResult{}, err
	}
	if action != "unchanged" {
		if len(old) > 0 {
			_, _ = runLaunchctl("unload", path)
		}
		// Reloaded rather than loaded: launchd keeps the old copy running
		// until it is told otherwise, so an edited plist would sit on disk
		// looking installed while the previous one is what actually runs.
		if out, err := runLaunchctl("load", path); err != nil {
			return installResult{}, fmt.Errorf("wrote %s but launchctl refused it: %w: %s", path, err, out)
		}
	}
	return installResult{Path: path, Action: action}, nil
}

func syncAutoPlist(exe string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>sync</string>
  </array>
  <key>StartInterval</key><integer>%d</integer>
  <key>RunAtLoad</key><false/>
  <key>ProcessType</key><string>Background</string>
%s</dict>
</plist>
`, syncAutoLabel, xmlEscape(exe), syncAutoInterval, syncAutoPlistEnv())
}

// syncTimerEnv is what the timer carries from the shell that installed it:
// the same set the hook launcher bakes in (launcherEnv). launchd and systemd
// start the unit with their own environment, so without it a timer run synced
// into another index, under other switches, than `deja sync` typed by hand
// (#5436). A value holding a control character, or a name that is not a plain
// variable name, cannot be written into either format safely and is left out.
func syncTimerEnv() [][2]string {
	var out [][2]string
	for _, kv := range launcherEnv(os.Environ()) {
		if !strings.ContainsFunc(kv[1], unicode.IsControl) && !strings.ContainsFunc(kv[0], notEnvNameRune) {
			out = append(out, kv)
		}
	}
	return out
}

// notEnvNameRune is a rune a portable variable name does not hold. A name is
// written bare into an Environment= line, where a space or quote would split it.
func notEnvNameRune(r rune) bool {
	return r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9')
}

func syncAutoPlistEnv() string {
	env := syncTimerEnv()
	if len(env) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
	for _, kv := range env {
		fmt.Fprintf(&b, "    <key>%s</key><string>%s</string>\n", xmlEscape(kv[0]), xmlEscape(kv[1]))
	}
	b.WriteString("  </dict>\n")
	return b.String()
}

// syncAutoServiceEnv writes Environment= lines. Specifiers are expanded there
// and C escapes read inside quotes, but $ is not substituted, so it is the
// one character systemdEscape doubles that must stay single here.
func syncAutoServiceEnv() string {
	var b strings.Builder
	r := strings.NewReplacer("\\", "\\\\", "%", "%%", `"`, `\"`)
	for _, kv := range syncTimerEnv() {
		fmt.Fprintf(&b, "Environment=\"%s=%s\"\n", kv[0], r.Replace(kv[1]))
	}
	return b.String()
}

func syncAutoUnitDir() string {
	// deja's own unit file, so the spec's rule applies: a relative
	// XDG_CONFIG_HOME is ignored rather than followed into the working
	// directory, where systemd would never look for it (#1693).
	return filepath.Join(xdgConfigHome(), "systemd", "user")
}

func installSyncTimerSystemd(exe string, uninstall bool) (installResult, error) {
	dir := syncAutoUnitDir()
	service := filepath.Join(dir, "deja-sync.service")
	timer := filepath.Join(dir, "deja-sync.timer")
	if uninstall {
		// As above: the units come out by path, so an unreadable one is no
		// reason to leave a timer running (#2751).
		if _, err := os.Stat(timer); err == nil {
			_, _ = runSystemctl("--user", "disable", "--now", "deja-sync.timer")
		}
		removeOurUnit(service)
		return installResult{Path: timer, Action: removeOurUnit(timer)}, nil
	}
	oldService, err := readConfig(service)
	if err != nil {
		return installResult{}, err
	}
	oldTimer, err := readConfig(timer)
	if err != nil {
		return installResult{}, err
	}
	noteCreatedDirs(dir)
	if merr := installMkdirAll(dir); merr != nil {
		return installResult{}, merr
	}
	if _, werr := writeIfChanged(service, oldService, []byte(syncAutoService(exe))); werr != nil {
		return installResult{}, werr
	}
	action, err := writeIfChanged(timer, oldTimer, []byte(syncAutoTimer()))
	if err != nil {
		return installResult{}, err
	}
	if action != "unchanged" {
		_, _ = runSystemctl("--user", "daemon-reload")
		if out, err := runSystemctl("--user", "enable", "--now", "deja-sync.timer"); err != nil {
			return installResult{}, fmt.Errorf("wrote %s but systemctl refused it: %w: %s", timer, err, out)
		}
	}
	return installResult{Path: timer, Action: action}, nil
}

func syncAutoService(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=deja: exchange memory with the machines this one syncs with

[Service]
Type=oneshot
%sExecStart="%s" sync
`, syncAutoServiceEnv(), systemdEscape(exe))
}

func syncAutoTimer() string {
	return fmt.Sprintf(`[Unit]
Description=deja sync every %d minutes

[Timer]
OnBootSec=5min
OnUnitActiveSec=%dmin
Persistent=true

[Install]
WantedBy=timers.target
`, syncAutoInterval/60, syncAutoInterval/60)
}

func syncAutoWindowsTaskPath() string {
	return filepath.Join(xdgConfigHome(), "deja", "deja-sync.xml")
}

var runSchtasks = func(args ...string) (string, error) {
	return runServiceManager("schtasks.exe", args...)
}

func installSyncTimerWindows(exe string, uninstall bool) (installResult, error) {
	path := syncAutoWindowsTaskPath()

	if uninstall {
		if _, statErr := os.Stat(path); statErr == nil {
			out, commandErr := runSchtasks("/Delete", "/TN", syncAutoWindowsTaskName, "/F")
			if commandErr != nil && !windowsTaskMissing(out) {
				return installResult{}, fmt.Errorf(
					"could not delete scheduled task: %w: %s", commandErr, out,
				)
			}
		} else if !os.IsNotExist(statErr) {
			return installResult{}, statErr
		}

		return installResult{Path: path, Action: removeOurUnit(path)}, nil
	}

	old, err := readConfig(path)
	if err != nil {
		return installResult{}, err
	}

	noteCreatedDirs(filepath.Dir(path))
	if mkdirErr := installMkdirAll(filepath.Dir(path)); mkdirErr != nil {
		return installResult{}, mkdirErr
	}

	units := utf16.Encode([]rune(syncAutoWindowsXML(exe)))
	nextBytes := make([]byte, 2+len(units)*2)
	nextBytes[0] = 0xFF
	nextBytes[1] = 0xFE

	for i, unit := range units {
		binary.LittleEndian.PutUint16(nextBytes[2+i*2:], unit)
	}

	action, err := writeIfChanged(path, old, nextBytes)
	if err != nil {
		return installResult{}, err
	}

	if action != "unchanged" {
		out, commandErr := runSchtasks("/Create", "/TN", syncAutoWindowsTaskName, "/XML", path, "/F")
		if commandErr != nil {
			return installResult{}, fmt.Errorf(
				"wrote %s but schtasks refused it: %w: %s", path, commandErr, out,
			)
		}
	}

	return installResult{Path: path, Action: action}, nil
}

func windowsTaskMissing(output string) bool {
	output = strings.ToLower(output)

	return strings.Contains(output, "cannot find the file specified") ||
		strings.Contains(output, "cannot find the path specified") ||
		strings.Contains(output, "does not exist") ||
		strings.Contains(output, "cannot find the task")
}

func syncAutoWindowsXML(exe string) string {
	const start = "2000-01-01T00:00:00"

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>deja sync every %d minutes</Description>
  </RegistrationInfo>
  <Triggers>
    <CalendarTrigger>
      <Repetition>
        <Interval>PT%dM</Interval>
        <Duration>P1D</Duration>
        <StopAtDurationEnd>false</StopAtDurationEnd>
      </Repetition>
      <StartBoundary>%s</StartBoundary>
      <Enabled>true</Enabled>
      <ScheduleByDay>
        <DaysInterval>1</DaysInterval>
      </ScheduleByDay>
    </CalendarTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <StartWhenAvailable>true</StartWhenAvailable>
    <Enabled>true</Enabled>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>sync</Arguments>
    </Exec>
  </Actions>
</Task>
`, syncAutoInterval/60, syncAutoInterval/60, start, xmlEscape(exe))
}

// runLaunchctl and runSystemctl are variables so tests can drive install
// without a service manager. A missing one is not an error on its own: the
// file is written either way, and the report says where it went.
var runLaunchctl = func(args ...string) (string, error) {
	return runServiceManager("launchctl", args...)
}

var runSystemctl = func(args ...string) (string, error) {
	return runServiceManager("systemctl", args...)
}

// runServiceManager registers or drops the unit — unless this is a test.
//
// Every install target is driven by the suite's own invariants (every target
// writes readable files, every target quotes a path with a space in it), and
// those run installTarget for real against a temp home. Without this guard
// that loaded a live launch agent into the developer's own launchd, pointing
// at a plist in a directory the test then deleted. Measured, not imagined:
// `launchctl list` showed com.deja-vu.sync after one run of the suite.
func runServiceManager(name string, args ...string) (string, error) {
	if installDryRun {
		recordInstallStep("run", strings.Join(append([]string{name}, args...), " "))
		return "", nil
	}
	if underTestBinary() {
		return "", nil
	}
	cmd := proc.CommandContext(context.Background(), name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// underTestBinary reports whether this process is a `go test` binary, the same
// check the hook refresher uses before spawning itself.
func underTestBinary() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimSuffix(exe, ".exe"), ".test")
}

// removeOurUnit deletes a unit file. Unlike every other install target, these
// files are deja's alone — nothing else writes to them and there is no block
// inside someone else's config to cut out — so uninstall removes them rather
// than rewriting them empty. A machine that never installed keeps its answer:
// nothing was there, nothing changed.
func removeOurUnit(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "unchanged"
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return "unchanged"
	}
	return "removed"
}

func decodeWindowsTaskXML(b []byte) ([]byte, error) {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE {
		return nil, errors.New("windows task XML is missing UTF-16 LE BOM")
	}

	if (len(b)-2)%2 != 0 {
		return nil, errors.New("windows task XML has invalid UTF-16 length")
	}

	units := make([]uint16, (len(b)-2)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[2+i*2:])
	}

	decoded := string(utf16.Decode(units))
	decoded = strings.Replace(decoded, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)

	return []byte(decoded), nil
}

// syncTimerBinary returns the binary the scheduled timer names, and whether a
// timer is scheduled at all.
//
// Read back out of the file rather than remembered: the file is what the
// service manager runs, and the failure worth catching is that it disagrees
// with where deja is now — an upgrade or a move leaves the old path behind and
// the hourly sync stops without a word (#2636). The same staleness
// refreshWiringAfterUpgrade handles on the harness side.
func syncTimerBinary(goos string) (exe string, scheduled bool) {
	switch goos {
	case "darwin":
		b, err := os.ReadFile(syncAutoPlistPath())
		if err != nil {
			return "", false
		}
		body := string(b)

		// Anchored on the key, not on the first <array>: a hand-edited plist
		// can carry another array above this one, and reading the wrong
		// element would have doctor call a healthy timer broken. install
		// writes the path XML-escaped, so it comes back unescaped here.
		k := strings.Index(body, "<key>ProgramArguments</key>")
		if k < 0 {
			return "", true
		}
		i := strings.Index(body[k:], "<array>")
		if i < 0 {
			return "", true
		}
		i += k
		rest := body[i:]
		start := strings.Index(rest, "<string>")
		end := strings.Index(rest, "</string>")
		if start < 0 || end < start {
			return "", true
		}
		return xmlUnescape(rest[start+len("<string>") : end]), true
	case "linux":
		b, err := os.ReadFile(filepath.Join(syncAutoUnitDir(), "deja-sync.service"))
		if err != nil {
			return "", false
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			if !strings.HasPrefix(line, "ExecStart=") {
				continue
			}
			v := strings.TrimPrefix(line, "ExecStart=")
			if !strings.HasPrefix(v, `"`) {
				return "", true
			}
			v = v[1:]
			if j := strings.LastIndex(v, `" `); j >= 0 {
				v = v[:j]
			}
			return systemdUnescape(v), true
		}
		return "", true
	case "windows":
		b, err := os.ReadFile(syncAutoWindowsTaskPath())
		if err != nil {
			return "", false
		}

		decoded, err := decodeWindowsTaskXML(b)
		if err != nil {
			return "", true
		}

		var task struct {
			Actions struct {
				Exec struct {
					Command string `xml:"Command"`
				} `xml:"Exec"`
			} `xml:"Actions"`
		}

		if err := xml.Unmarshal(decoded, &task); err != nil {
			return "", true
		}

		return task.Actions.Exec.Command, true
	}
	return "", false
}

// xmlUnescape and systemdUnescape undo what the two writers escape, so the path
// read back out of a file is the path that was put in.
func xmlUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&").Replace(s)
}

func systemdUnescape(s string) string {
	return strings.NewReplacer(`\"`, `"`, "$$", "$", "%%", "%", `\\`, `\`).Replace(s)
}

// systemdEscape keeps a path from being read as anything but a path. The same
// reason as xmlEscape below, for the other format: a unit file resolves %-
// specifiers, substitutes $variables and reads C escapes in its values, so
// /Users/50%off/bin/deja ran /Users/50<os-id>ff/bin/deja and a path holding a
// quote did not parse at all (#2621).
func systemdEscape(s string) string {
	r := strings.NewReplacer("\\", "\\\\", "%", "%%", "$", "$$", `"`, `\"`)
	return r.Replace(s)
}

// xmlEscape keeps a path with an ampersand or a quote in it from producing a
// plist launchd refuses to parse. A home directory is a user-chosen string.
func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}
