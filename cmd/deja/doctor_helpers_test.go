package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/harness"
)

func installOpencodeShaped(dir, base, exe string, uninstall bool) (installResult, error) {
	return runJSONSpec(opencodeShapedMCPSpec(base, nil, dir, base, exe, nil), uninstall)
}

func updateOpencodeJSON(old []byte, path, exe string) ([]byte, error) {
	if path == "" {
		path = "opencode.json"
	}
	ops, _, lastOld := newCmdHarnessOps(false)
	next := append([]byte(nil), old...)
	ops.ReadFile = func(string) ([]byte, error) {
		*lastOld = old
		return old, nil
	}
	ops.WriteFile = func(_ string, _, b []byte) (string, error) {
		next = append([]byte(nil), b...)
		return "updated", nil
	}
	ops.RemoveFile = func(string) error { return nil }
	spec := opencodeShapedMCPSpec("opencode", nil, filepath.Dir(path), "opencode", exe, nil)
	spec.Path = path
	spec.WritePathFn = nil
	spec.Ops = ops
	if _, err := runJSONSpec(spec, false); err != nil {
		return nil, err
	}
	return next, nil
}

func installTOML(path, block string, uninstall bool) (installResult, error) {
	return runTOMLSpec(&harness.TOMLMCPSpec{
		Path:        path,
		BlockHeader: "[mcp_servers.deja]",
		Block:       block,
	}, uninstall)
}

func doctorKilocodeWired(path string) bool {
	return probeDoctorJSONSpecWired(kilocodeCLIMCPSpec(nil, ""), path)
}

func doctorZedWired(path string) bool {
	b, err := readConfig(path)
	if err != nil {
		return false
	}
	text := string(b)
	return zedLocate(text, zedServerID) != nil || zedLocate(text, zedLegacyServerID) != nil
}

func doctorFileWired(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func doctorOpenClawWired(path string) bool {
	return doctorJSONWiredIn(doctorMCPServersBlock)(path)
}

func doctorOpencodeServers(root map[string]any) map[string]any {
	m, _ := root["mcp"].(map[string]any)
	if m == nil {
		return nil
	}
	if nested, ok := opencodeNestedServers(m); ok {
		return nested
	}
	return m
}

func doctorGooseWired(path string) bool {
	b, err := readConfig(path)
	if err != nil {
		return false
	}
	return len(gooseDejaEntries(strings.Split(lfText(b), "\n"))) > 0
}

func doctorHermesWired(path string) bool {
	b, err := readConfig(path)
	if err != nil {
		return false
	}
	return len(hermesDejaEntries(strings.Split(lfText(b), "\n"))) > 0
}

func printSourcesTo(w io.Writer, dir string) {
	for _, r := range collectDoctorSources(dir) {
		_, _ = io.WriteString(w, r.tsvLine)
	}
}

func printSources(dir string) {
	printSourcesTo(os.Stdout, dir)
}
