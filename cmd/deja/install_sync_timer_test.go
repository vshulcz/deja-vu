package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func useFakeSchtasks(t *testing.T, fn func(...string) (string, error)) {
	t.Helper()

	old := runSchtasks
	runSchtasks = fn
	t.Cleanup(func() {
		runSchtasks = old
	})
}

func useWindowsSyncConfig(t *testing.T) string {
	t.Helper()

	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("HOME", config)
	t.Setenv("USERPROFILE", config)

	return config
}

func windowsTaskXMLBytes(exe string) []byte {
	units := utf16.Encode([]rune(syncAutoWindowsXML(exe)))
	data := make([]byte, 2+len(units)*2)
	data[0] = 0xFF
	data[1] = 0xFE

	for i, unit := range units {
		binary.LittleEndian.PutUint16(data[2+i*2:], unit)
	}

	return data
}

func TestInstallSyncTimerWindows(t *testing.T) {
	useWindowsSyncConfig(t)

	exe := `C:\Users\Some User\deja\deja.exe`
	var gotArgs []string

	useFakeSchtasks(t, func(args ...string) (string, error) {
		gotArgs = append([]string(nil), args...)
		return "", nil
	})

	result, err := installSyncTimerWindows(exe, false)
	if err != nil {
		t.Fatal(err)
	}

	wantPath := syncAutoWindowsTaskPath()
	if result.Path != wantPath {
		t.Errorf("Path = %q, want %q", result.Path, wantPath)
	}
	if result.Action != "created" {
		t.Errorf("Action = %q, want created", result.Action)
	}

	wantArgs := []string{
		"/Create",
		"/TN", syncAutoWindowsTaskName,
		"/XML", wantPath,
		"/F",
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("schtasks args = %#v, want %#v", gotArgs, wantArgs)
	}

	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}

	decoded, err := decodeWindowsTaskXML(data)
	if err != nil {
		t.Fatal(err)
	}
	xml := string(decoded)
	for _, want := range []string{
		"<Interval>PT30M</Interval>",
		"<Command>" + xmlEscape(exe) + "</Command>",
		"<Arguments>sync</Arguments>",
		"<LogonType>InteractiveToken</LogonType>",
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task XML does not contain %q:\n%s", want, xml)
		}
	}

	gotExe, scheduled := syncTimerBinary("windows")
	if !scheduled {
		t.Fatal("syncTimerBinary reported no scheduled timer")
	}
	if gotExe != exe {
		t.Errorf("syncTimerBinary = %q, want %q", gotExe, exe)
	}
}

func TestInstallSyncTimerWindowsIsIdempotent(t *testing.T) {
	useWindowsSyncConfig(t)

	exe := `C:\Program Files\deja\deja.exe`
	calls := 0

	useFakeSchtasks(t, func(args ...string) (string, error) {
		calls++
		return "", nil
	})

	first, err := installSyncTimerWindows(exe, false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != "created" {
		t.Fatalf("first Action = %q, want created", first.Action)
	}

	second, err := installSyncTimerWindows(exe, false)
	if err != nil {
		t.Fatal(err)
	}
	if second.Action != "unchanged" {
		t.Errorf("second Action = %q, want unchanged", second.Action)
	}
	if calls != 1 {
		t.Errorf("schtasks called %d times, want 1", calls)
	}
}

func TestSyncAutoWindowsXMLIsDeterministic(t *testing.T) {
	exe := `C:\deja\deja.exe`

	first := syncAutoWindowsXML(exe)
	second := syncAutoWindowsXML(exe)

	if first != second {
		t.Fatal("syncAutoWindowsXML produced different output for the same input")
	}

	if !strings.Contains(first, "<StartBoundary>2000-01-01T00:00:00</StartBoundary>") {
		t.Error("task XML has an unexpected StartBoundary")
	}
}

func TestUninstallSyncTimerWindows(t *testing.T) {
	useWindowsSyncConfig(t)

	path := syncAutoWindowsTaskPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, windowsTaskXMLBytes(`C:\deja.exe`), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	useFakeSchtasks(t, func(args ...string) (string, error) {
		gotArgs = append([]string(nil), args...)
		return "", nil
	})

	result, err := installSyncTimerWindows("", true)
	if err != nil {
		t.Fatal(err)
	}

	wantArgs := []string{
		"/Delete",
		"/TN", syncAutoWindowsTaskName,
		"/F",
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("schtasks args = %#v, want %#v", gotArgs, wantArgs)
	}
	if result.Action != "removed" {
		t.Errorf("Action = %q, want removed", result.Action)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("task XML still exists, stat error = %v", err)
	}
}

func TestUninstallSyncTimerWindowsReportsSchtasksError(t *testing.T) {
	useWindowsSyncConfig(t)

	path := syncAutoWindowsTaskPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, windowsTaskXMLBytes(`C:\deja.exe`), 0o644); err != nil {
		t.Fatal(err)
	}

	useFakeSchtasks(t, func(args ...string) (string, error) {
		return "Access is denied", fmt.Errorf("exit status 1")
	})

	_, err := installSyncTimerWindows("", true)
	if err == nil {
		t.Fatal("expected schtasks deletion error")
	}
	if !strings.Contains(err.Error(), "Access is denied") {
		t.Errorf("error = %q, want command output", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Errorf("task XML should remain after failed deletion: %v", err)
	}
}

func TestUninstallSyncTimerWindowsWhenTaskIsMissing(t *testing.T) {
	useWindowsSyncConfig(t)

	path := syncAutoWindowsTaskPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, windowsTaskXMLBytes(`C:\deja.exe`), 0o644); err != nil {
		t.Fatal(err)
	}

	useFakeSchtasks(t, func(args ...string) (string, error) {
		return "ERROR: The system cannot find the file specified.", fmt.Errorf("exit status 1")
	})

	result, err := installSyncTimerWindows("", true)
	if err != nil {
		t.Fatal(err)
	}

	if result.Action != "removed" {
		t.Errorf("Action = %q, want removed", result.Action)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("task XML still exists, stat error = %v", err)
	}
}

func TestInstallSyncTimerWindowsReportsSchtasksError(t *testing.T) {
	useWindowsSyncConfig(t)

	useFakeSchtasks(t, func(args ...string) (string, error) {
		return "Access is denied", fmt.Errorf("exit status 1")
	})

	_, err := installSyncTimerWindows(`C:\deja.exe`, false)
	if err == nil {
		t.Fatal("expected schtasks error")
	}
	if !strings.Contains(err.Error(), "Access is denied") {
		t.Errorf("error = %q, want command output", err)
	}
}

func TestSyncTimerBinaryWindowsMissingAndMalformed(t *testing.T) {
	useWindowsSyncConfig(t)

	if exe, scheduled := syncTimerBinary("windows"); scheduled || exe != "" {
		t.Fatalf("missing XML: got (%q, %v), want empty and unscheduled", exe, scheduled)
	}

	path := syncAutoWindowsTaskPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<not-valid-xml"), 0o644); err != nil {
		t.Fatal(err)
	}

	if exe, scheduled := syncTimerBinary("windows"); !scheduled || exe != "" {
		t.Errorf("malformed XML: got (%q, %v), want empty and scheduled", exe, scheduled)
	}
}
