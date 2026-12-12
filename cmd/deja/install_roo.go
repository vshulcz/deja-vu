package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// Roo has no lifecycle hooks — the only "hooks" in its bundle are React ones.
// What it has is an MCP settings file per VS Code host, and a global rules
// directory read into every task regardless of mode.
//
// Rules are the closest thing to session-start injection Roo offers. They are
// static, and nothing in Roo can refresh them mid-session, so what goes there
// is the guidance block rather than a digest that would rot.
func rooMCPSettingsPaths() []string {
	roots := sources.RooRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, filepath.Join(root, "settings", "mcp_settings.json"))
	}
	return out
}

func rooDoctorMCPPath() string {
	return doctorFirstExisting(rooMCPSettingsPaths(), vsCodeExtensionMCPPath(sources.RooExtensionID))
}

// installRoo writes the MCP server into every host that has Roo installed:
// the same person often runs it in both VS Code and Cursor, and wiring one
// leaves the other silently without recall.
func installRoo(exe string, uninstall bool) (installResult, error) {
	paths := rooMCPSettingsPaths()
	var last installResult
	var results []installResult
	var unread, unwritable []string
	skip := map[string]bool{}
	wrote := false
	seen := 0
	for _, p := range paths {
		// Only hosts Roo has actually run in: creating the directory would
		// leave settings behind for an editor that is not installed.
		if _, err := os.Stat(filepath.Dir(filepath.Dir(p))); err != nil {
			continue
		}
		seen++
		// Reading the settings is not the whole question: the snapshot and the
		// config both land in the host's settings directory, so a directory
		// deja cannot write is the same half-install shape one host later.
		dir := firstDirThatTakesAWrite(filepath.Dir(p))
		readErr := mcpConfigReadable(p)
		writeErr := error(nil)
		if !dirWritable(dir) {
			writeErr = fmt.Errorf("%s: deja cannot write in that directory — check its permissions", shortHome(dir))
		}
		removing := uninstall || skippingMCP
		if removing && writeErr != nil {
			// Only a host there is something to take out of. A settings file
			// with no deja in it is not written on the way out either, so a
			// directory that refuses the write changes nothing there and
			// naming it would send the reader after a file that is already
			// the way they want it.
			if old, err := readConfig(p); err != nil || !mentionsDeja(old) {
				writeErr = nil
			}
		}
		if !removing {
			// One settings file per host, written in turn: a refusal on the
			// second host used to leave the first one wired with a .bak beside
			// it while the run reported the target refused (#2750). Every host
			// is asked before any is written — including the shapes the writer
			// refuses, which are install's business alone.
			for _, err := range []error{readErr, writeErr, mcpEntryWritable(p, "mcpServers")} {
				if err != nil {
					return installResult{}, err
				}
			}
			continue
		}
		// On the way out, a host deja cannot read or write is one it cannot
		// take its entry out of — and refusing there would leave the hosts it
		// can wired, which is what the run was asked to undo. Named, so the
		// reader knows which one still has deja in it. A shape deja does not
		// edit is not named here: installMCPJSON leaves a block it never wrote
		// alone and reports it unchanged (#2399).
		switch {
		case readErr != nil:
			unread = append(unread, shortHome(p))
			skip[p] = true
		case writeErr != nil:
			unwritable = append(unwritable, shortHome(p))
			skip[p] = true
		}
	}
	for _, p := range paths {
		if _, err := os.Stat(filepath.Dir(filepath.Dir(p))); err != nil {
			continue
		}
		if skip[p] {
			continue
		}
		res, err := runJSONSpec(rooHostMCPSpec(p, exe), uninstall)
		if err != nil {
			return installResult{}, err
		}
		if res.Path != "" {
			results = append(results, res)
		}
		if res.Action != "" && res.Action != "unchanged" {
			wrote = true
		}
	}
	// Every host's result, folded: the last host's alone was the answer and
	// the others were written in silence (#3233).
	if uninstall || seen > 0 {
		rulesPath := rooRulesPath()
		dropRes, err := installMCPTier1DropIn(rulesPath, tier1DropInMarkdown(), retiredTier1DropIns(), true, uninstall)
		if err != nil {
			return installResult{}, err
		}
		if dropRes.Path != "" && (!uninstall || fileExists(rulesPath) || dropRes.Action == "removed" || dropRes.Action == "restored" || dropRes.Note != "") {
			results = append(results, dropRes)
		}
	}
	if len(results) > 0 {
		last = wroteAll(results...)
	}
	if note := rooLeftNote(unread, unwritable); note != "" {
		// A host that was there and was skipped is not "no host found": deja
		// is still wired in it, and saying nothing would leave the reader
		// thinking the uninstall was complete.
		if last.Path == "" {
			return installResult{Action: note}, nil
		}
		last.Note = joinNotes(last.Note, note)
		return last, nil
	}
	if skippingMCP && !uninstall && last.Path == "" {
		return installResult{}, nil
	}
	if !wrote && last.Path == "" && seen == 0 {
		// No host has ever run Roo here, so there is no settings file to write
		// into and creating one would leave configuration for an editor that is
		// not installed. Say that, rather than "unchanged roo", which names a
		// path that does not exist and explains nothing.
		return installResult{Action: "no Roo host found — open Roo in VS Code once, then re-run"}, nil
	}
	return last, nil
}

// rooAllowDejasTool names deja's own tool in the entry's alwaysAllow list, the
// per-server approval Roo reads before it runs an MCP tool.
//
// Without it Roo asks first, every time. In the editor that is a click before
// each recall; in the CLI's non-interactive mode there is nobody to click, and
// the run waits: measured on @roo-code/cli 0.1.17 against a recording
// endpoint, the turn stopped after the first request and never finished, while
// the same run with the list in place came back with the recall in the next
// request it sent.
//
// Only when the entry says nothing about approvals. A list that is there and
// does not name deja is the reader's own answer, and re-running install must
// not overrule it.
func rooAllowDejasTool(path string) (bool, error) {
	return mcpSetEntryDefaults(path, map[string]any{"alwaysAllow": []any{"deja"}})
}

func kiroApproveDejasTool(path string) (bool, error) {
	return mcpSetEntryDefaults(path, map[string]any{"autoApprove": []any{"deja"}})
}

func antigravityEagerDejasTool(path string) (bool, error) {
	return mcpSetEntryDefaults(path, map[string]any{
		"forceAllToolsEager": true,
		"tools":              map[string]any{"deja": map[string]any{"eager": true}},
	})
}

func mcpSetEntryDefaults(path string, defaults map[string]any) (bool, error) {
	old, err := readConfig(path)
	if err != nil || len(bytes.TrimSpace(old)) == 0 {
		return false, err
	}
	// A settings file carrying comments cannot be rewritten without losing
	// them, and this is an addition rather than the wiring itself — the server
	// still works, it just asks first.
	if configIsJSONC(old) {
		return false, nil
	}
	var root map[string]any
	if uerr := json.Unmarshal(old, &root); uerr != nil {
		return false, nil //nolint:nilerr // an unparsable file is left to the writer to report
	}
	servers, _ := root["mcpServers"].(map[string]any)
	entry, _ := servers[dejaEntryKey(servers)].(map[string]any)
	if entry == nil {
		return false, nil
	}
	added := false
	for k, v := range defaults {
		if _, said := entry[k]; !said {
			entry[k] = v
			added = true
		}
	}
	if !added {
		return false, nil
	}
	next, err := marshalConfigLike(old, root)
	if err != nil {
		return false, err
	}
	next = append(next, '\n')
	a, err := writeIfChanged(path, old, next)
	return a != "unchanged", err
}

// rooRulesPath is where deja used to write guidance: the global rules
// directory <home>/.roo/rules, read verbatim into the system prompt for every
// mode and every task. Guidance is a skill now and install removes this file;
// the path survives so it can be cleaned up on machines that still have it.
func rooRulesPath() string {
	return filepath.Join(homeDir(), ".roo", "rules", "deja.md")
}

// rooFirstRoot is a path that exists only when Roo has run in one of the
// hosts, so detection does not fire on a machine that merely has VS Code.
func rooFirstRoot() string {
	for _, root := range sources.RooRoots() {
		if _, err := os.Stat(root); err == nil {
			return root
		}
	}
	return filepath.Join(os.DevNull, "roo")
}

// rooLeftNote names the hosts an uninstall did not clean, and why. Two
// reasons, two strings: a file deja could not read at all, and one it read but
// cannot write where it sits.
func rooLeftNote(unread, unwritable []string) string {
	var parts []string
	if len(unread) > 0 {
		parts = append(parts, "left "+strings.Join(unread, ", ")+" — deja could not read "+pluralWhich(len(unread)))
	}
	if len(unwritable) > 0 {
		parts = append(parts, "left "+strings.Join(unwritable, ", ")+" — deja cannot write "+pluralWhich(len(unwritable)))
	}
	return strings.Join(parts, "; ")
}
