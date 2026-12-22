package wiring_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/harness"
	"github.com/vshulcz/deja-vu/internal/wiring"
)

func TestConfigIOIdempotencyCRLFAndBOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")

	// Seed a CRLF + UTF-8 BOM file without a trailing newline.
	initial := append([]byte(nil), wiring.UTF8BOM...)
	initial = append(initial, []byte("{\r\n  \"mcpServers\": {}\r\n}")...)
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	io := &wiring.ConfigIO{}
	old, err := io.ReadConfig(path)
	if err != nil {
		t.Fatalf("ReadConfig: %v", err)
	}
	if bytes.HasPrefix(old, wiring.UTF8BOM) {
		t.Fatal("ReadConfig should strip UTF-8 BOM")
	}

	next := []byte("{\n  \"mcpServers\": {}\n}\n")
	action, err := io.WriteIfChanged(path, old, next)
	if err != nil {
		t.Fatalf("WriteIfChanged: %v", err)
	}
	if action != "unchanged" {
		t.Fatalf("expected unchanged, got %q", action)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, initial) {
		t.Fatalf("file bytes changed:\ngot:  %q\nwant: %q", got, initial)
	}
}

func TestConfigIOWriteBackupAndPrune(t *testing.T) {
	dir := t.TempDir()
	createdDirs := []string{}
	createdFiles := []string{}
	snapshots := map[string]bool{}

	target := filepath.Join(dir, "sub", "skills", "deja-history", "SKILL.md")
	io := &wiring.ConfigIO{
		TrackCreatedDir:  func(d string) { createdDirs = append(createdDirs, d) },
		HasCreatedDir:    func(d string) bool { return slices.Contains(createdDirs, d) },
		DirWiringCreated: func(d string) bool { return slices.Contains(createdDirs, d) },
		TrackCreatedFile: func(p string) { createdFiles = append(createdFiles, p) },
		WiringCreated:    func(p string) bool { return slices.Contains(createdFiles, p) },
		CreatedFiles:     func() []string { return createdFiles },
		RememberSnapshot: func(bak string) { snapshots[bak] = true },
		SnapshotTaken: func(p string) bool {
			return snapshots[p+".bak"]
		},
	}

	old, err := io.ReadConfig(target)
	if err != nil {
		t.Fatal(err)
	}
	act, err := io.WriteIfChanged(target, old, []byte("hello\n"))
	if err != nil {
		t.Fatal(err)
	}
	if act != "created" {
		t.Fatalf("expected created, got %q", act)
	}

	// Uninstall removes the file and prunes the created directories.
	io.Removing = true
	old, err = io.ReadConfig(target)
	if err != nil {
		t.Fatal(err)
	}
	act, err = io.WriteIfChanged(target, old, nil)
	if err != nil {
		t.Fatal(err)
	}
	if act != "removed" {
		t.Fatalf("expected removed, got %q", act)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub")); !os.IsNotExist(err) {
		t.Fatalf("expected created parent directory to be pruned, stat err=%v", err)
	}
}

func TestReadOnlyConfigErrorIsPermission(t *testing.T) {
	err := wiring.ReadOnlyConfigError{Path: "/tmp/x"}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatal("ReadOnlyConfigError must match fs.ErrPermission")
	}
	if !strings.Contains(err.Error(), "/tmp/x") {
		t.Fatalf("unexpected error string: %q", err.Error())
	}
}

func TestWireRegisteredJSONMCPRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mcp.json")

	reg := harness.MustRegistry(harness.Descriptor{
		Name: "demo",
		MCPSpec: func(exe string) harness.Spec {
			return &harness.JSONMCPSpec{
				HarnessName: "demo",
				Path:        cfgPath,
				BlockKey:    "mcpServers",
				EntryKey:    "deja",
				Entry:       map[string]any{"command": exe, "args": []string{"mcp"}},
			}
		},
	})

	io := &wiring.ConfigIO{}
	ops := &harness.Ops{
		ReadFile:  io.ReadConfig,
		WriteFile: io.WriteIfChanged,
	}

	res, err := wiring.WireRegisteredJSONMCP(reg, "demo", "/usr/local/bin/deja", false, false, wiring.JSONMCPRunnerHooks{Ops: ops})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if res.Action != "created" && res.Action != "wrote" {
		t.Fatalf("unexpected wire action: %q", res.Action)
	}

	firstBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Second install must be byte-for-byte idempotent.
	res2, err := wiring.WireRegisteredJSONMCP(reg, "demo", "/usr/local/bin/deja", false, false, wiring.JSONMCPRunnerHooks{Ops: ops})
	if err != nil {
		t.Fatalf("re-wire: %v", err)
	}
	if res2.Action != "unchanged" {
		t.Fatalf("expected unchanged on re-wire, got %q", res2.Action)
	}
	secondBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatalf("re-wire changed bytes:\n%s\nvs\n%s", firstBytes, secondBytes)
	}

	// Uninstall removes the entry.
	io.Removing = true
	res3, err := wiring.WireRegisteredJSONMCP(reg, "demo", "/usr/local/bin/deja", true, false, wiring.JSONMCPRunnerHooks{Ops: ops})
	if err != nil {
		t.Fatalf("unwire: %v", err)
	}
	if res3.Action != "updated" && res3.Action != "removed" {
		t.Fatalf("unexpected unwire action: %q", res3.Action)
	}
}

func TestJSONCHelpers(t *testing.T) {
	lines := []string{`{`, `  "mcp": { "a": { "command": ["x"] } }`, `}`}
	expanded, ok := wiring.OpenInlineBlock(lines, "mcp")
	if !ok {
		t.Fatal("OpenInlineBlock failed")
	}
	if len(expanded) <= len(lines) {
		t.Fatalf("expected inline block to expand, got %v", expanded)
	}
	if got := wiring.JSONCBraceDelta(`{"a": "{not a brace}"`); got != 1 {
		t.Fatalf("JSONCBraceDelta=%d, want 1", got)
	}
}

func TestTOMLHelpers(t *testing.T) {
	if got := wiring.TOMLStringArray([]string{"/c", "deja", "mcp"}); got != `["/c", "deja", "mcp"]` {
		t.Fatalf("TOMLStringArray=%q", got)
	}
	if got := wiring.TOMLKeyPath(` mcp_servers . "deja.old" `); !slices.Equal(got, []string{"mcp_servers", "deja.old"}) {
		t.Fatalf("TOMLKeyPath=%v", got)
	}
	if q := wiring.QuoteTOMLMCPKey("deja.old"); q != `"deja.old"` {
		t.Fatalf("QuoteTOMLMCPKey=%q", q)
	}
	if u := wiring.UnquoteTOMLKey(`"deja.old"`); u != "deja.old" {
		t.Fatalf("UnquoteTOMLKey=%q", u)
	}
}

func TestCommandFilesAndDropRetiredSkillFile(t *testing.T) {
	q := func(s string) string { return `"` + s + `"` }
	md := wiring.MarkdownCommand("/tmp/my deja/deja", q)
	if !wiring.IsOurCommandFile([]byte(md), nil) {
		t.Fatal("MarkdownCommand should be recognized by IsOurCommandFile")
	}
	if !strings.Contains(md, `"/tmp/my deja/deja"`) {
		t.Fatalf("expected quoted exe path in %q", md)
	}

	dir := t.TempDir()
	skillsRoot := filepath.Join(dir, "skills")
	retiredDir := filepath.Join(skillsRoot, "deja-search")
	if err := os.MkdirAll(retiredDir, 0o755); err != nil {
		t.Fatal(err)
	}
	retiredFile := filepath.Join(retiredDir, "SKILL.md")
	if err := os.WriteFile(retiredFile, []byte("---\nname: deja-history\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	activeFile := filepath.Join(skillsRoot, "deja-history", "SKILL.md")
	io := &wiring.ConfigIO{
		DirWiringCreated: func(d string) bool { return d == retiredDir },
	}
	if err := wiring.DropRetiredSkillFile(activeFile, "deja-search", io); err != nil {
		t.Fatalf("DropRetiredSkillFile: %v", err)
	}
	if _, err := os.Stat(retiredFile); !os.IsNotExist(err) {
		t.Fatalf("expected retired skill file to be removed, err=%v", err)
	}
}

func TestConfigIOHelpersCoverage(t *testing.T) {
	if got := wiring.LFText([]byte("a\r\nb\r\n")); got != "a\nb\n" {
		t.Fatalf("LFText=%q", got)
	}
	bommed := wiring.MatchByteOrderMark(wiring.UTF8BOM, []byte("{}"))
	if !bytes.HasPrefix(bommed, wiring.UTF8BOM) {
		t.Fatal("MatchByteOrderMark did not prepend BOM")
	}
	if _, ok := wiring.DecodeJSONExact([]byte(`{"n": 123}`)); !ok {
		t.Fatal("DecodeJSONExact valid failed")
	}
	if _, ok := wiring.DecodeJSONExact([]byte(`{"n": 1}{"m": 2}`)); ok {
		t.Fatal("DecodeJSONExact trailing token should fail")
	}
	if err := wiring.ConfigParseError("/tmp/a.json", errors.New("bad")); !strings.Contains(err.Error(), "/tmp/a.json: bad") {
		t.Fatalf("ConfigParseError=%v", err)
	}
	if _, _, err := wiring.MCPBlock(map[string]any{"mcpServers": "not-obj"}, "mcpServers", "/tmp/a.json"); err == nil {
		t.Fatal("expected error for non-object mcpServers")
	}
	if _, _, err := wiring.MCPBlock(map[string]any{"mcpServers": "not-obj"}, "mcpServers", ""); err == nil {
		t.Fatal("expected error for non-object mcpServers without path")
	}

	dir := t.TempDir()
	if got := wiring.FirstDirThatTakesAWrite(filepath.Join(dir, "a", "b", "c")); got != dir {
		t.Fatalf("FirstDirThatTakesAWrite=%q, want %q", got, dir)
	}
	if err := wiring.ConfigWritable(filepath.Join(dir, "new.json")); err != nil {
		t.Fatalf("ConfigWritable missing: %v", err)
	}

	cleaned := wiring.WithoutDejaListNames(map[string]any{
		"name":  "deja",
		"slot":  "deja",
		"items": []any{"deja", "other"},
	})
	m, ok := cleaned.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", cleaned)
	}
	if m["name"] != "deja" {
		t.Fatalf("expected name=deja to be kept, got %v", m["name"])
	}
	if _, exists := m["slot"]; exists {
		t.Fatal("expected slot=deja to be stripped")
	}
	if items, ok := m["items"].([]any); !ok || len(items) != 1 || items[0] != "other" {
		t.Fatalf("unexpected items: %v", m["items"])
	}

	isDeja := func(s string) bool { return strings.Contains(s, "deja") }
	runs := func(e map[string]any) bool { return wiring.EntryRunsDeja(e, isDeja) }
	if !wiring.ForeignEntry(map[string]any{"url": "https://example.com"}, runs, wiring.EntryCommandName, wiring.CommandListRunsMCP) {
		t.Fatal("remote url entry should be foreign")
	}
	if wiring.ForeignEntry(map[string]any{"command": "deja", "args": []any{"mcp"}}, runs, wiring.EntryCommandName, wiring.CommandListRunsMCP) {
		t.Fatal("deja mcp entry should not be foreign")
	}
	if !wiring.ForeignEntry(map[string]any{"command": "python", "args": []any{"srv.py"}}, runs, wiring.EntryCommandName, wiring.CommandListRunsMCP) {
		t.Fatal("python srv.py should be foreign")
	}

	if !wiring.LinesRunDeja([]byte("/usr/bin/deja mcp\n"), map[string]bool{"mcp": true}, isDeja) {
		t.Fatal("LinesRunDeja should match deja mcp")
	}
	if wiring.LinesRunDeja([]byte("echo hello\n"), map[string]bool{"mcp": true}, isDeja) {
		t.Fatal("LinesRunDeja should not match echo hello")
	}

	skillPath := filepath.Join(dir, "skills", "deja-history", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	io := &wiring.ConfigIO{
		DirWiringCreated: func(d string) bool { return d == filepath.Join(dir, "skills") },
	}
	io.PruneGuidanceDirs(skillPath)
	if _, err := os.Stat(filepath.Dir(skillPath)); !os.IsNotExist(err) {
		t.Fatalf("expected deja-history dir to be pruned, err=%v", err)
	}
}

func TestJSONMCPHelpersAndDescriptors(t *testing.T) {
	isDeja := func(s string) bool { return filepath.Base(s) == "deja" || filepath.Base(s) == "deja-vu" }
	cmd, args := wiring.MCPCommandArgs("/usr/bin/deja")
	if cmd == "" || len(args) == 0 {
		t.Fatal("MCPCommandArgs returned empty")
	}
	entry := wiring.MCPServerEntry("/usr/bin/deja")
	if entry["type"] != "stdio" {
		t.Fatalf("unexpected entry: %v", entry)
	}

	servers := map[string]any{
		"deja-vu": map[string]any{"command": "/usr/bin/deja-vu", "args": []any{"mcp"}},
		"fs":      map[string]any{"command": "npx", "args": []any{"/code/deja"}},
	}
	if k := wiring.DejaEntryKey(servers, isDeja); k != "deja-vu" {
		t.Fatalf("DejaEntryKey=%q, want deja-vu", k)
	}
	if note := wiring.LeftDejaEntriesNote(servers, func(v any) bool {
		m, _ := v.(map[string]any)
		return m != nil && wiring.EntryRunsDeja(m, isDeja)
	}); !strings.Contains(note, `"deja-vu"`) {
		t.Fatalf("LeftDejaEntriesNote=%q", note)
	}
	if note := wiring.WithOtherDejaEntries("", servers, "deja", isDeja); !strings.Contains(note, `"deja-vu"`) || strings.Contains(note, `"fs"`) {
		t.Fatalf("WithOtherDejaEntries=%q", note)
	}
	if got := wiring.QuotedList([]string{"a", "b", "c", "d"}, 3); !strings.Contains(got, "and 1 more") {
		t.Fatalf("QuotedList=%q", got)
	}

	merged, note := wiring.MergeDejaEntry(
		map[string]any{"command": "/old/deja", "args": []any{"mcp"}, "disabled": true, "env": map[string]any{"X": "1"}},
		map[string]any{"command": "/new/deja", "args": []any{"mcp"}},
		isDeja,
		func(was, now string) bool { return was == now },
		func(s string, _ int) string { return s },
	)
	if merged["disabled"] != true || merged["env"] == nil {
		t.Fatalf("MergeDejaEntry lost user fields: %v", merged)
	}
	if !strings.Contains(note, wiring.SwitchedOffNote) {
		t.Fatalf("expected SwitchedOffNote in %q", note)
	}
	if got := wiring.DropNotePart(note, wiring.SwitchedOffNote); strings.Contains(got, wiring.SwitchedOffNote) {
		t.Fatalf("DropNotePart failed: %q", got)
	}

	if !wiring.EntrySwitchHonored("kimi") || wiring.EntrySwitchHonored("cursor") {
		t.Fatal("unexpected EntrySwitchHonored results")
	}
	if !wiring.EntrySwitchedOffFor("kimi", map[string]any{"enabled": false}) {
		t.Fatal("EntrySwitchedOffFor kimi should detect enabled=false")
	}
	if wiring.EntrySwitchedOffFor("kimi", map[string]any{"disabled": true}) {
		t.Fatal("EntrySwitchedOffFor kimi should ignore disabled=true")
	}

	kept := map[string]any{}
	if n := wiring.KeepSwitch(map[string]any{"disabled": true}, kept); n != wiring.SwitchedOffNote || kept["disabled"] != true {
		t.Fatalf("KeepSwitch=%q, %v", n, kept)
	}

	root, err := wiring.ParseConfigRoot("x.jsonc", []byte(`// c\n{"mcpServers":{}}`), func([]byte) bool { return true }, func(string) string { return `{"mcpServers":{}}` })
	if err != nil || root["mcpServers"] == nil {
		t.Fatalf("ParseConfigRoot failed: %v %v", root, err)
	}

	added := map[string]bool{"x.json:mcpServers.deja-vu": true}
	wiring.RemoveAdoptedDejaEntries("x.json", "mcpServers", servers,
		func(v any) bool { m, _ := v.(map[string]any); return m != nil && wiring.EntryRunsDeja(m, isDeja) },
		func(p, k string) bool { return added[p+":"+k] },
		func(p, k string) { delete(added, p+":"+k) },
	)
	if _, ok := servers["deja-vu"]; ok {
		t.Fatal("RemoveAdoptedDejaEntries should have removed deja-vu")
	}

	r := wiring.Result{Path: "/a", Also: []string{"/b"}}
	if !slices.Equal(r.Touched(), []string{"/a", "/b"}) {
		t.Fatalf("Touched=%v", r.Touched())
	}
	if got := wiring.JoinNotesWith("; ", "", "a", "", "b"); got != "a; b" {
		t.Fatalf("JoinNotesWith=%q", got)
	}
	desc := wiring.TargetDescriptor{Name: "d", MCPSpec: func(string) harness.Spec { return &harness.JSONMCPSpec{HarnessName: "d"} }}
	if len(desc.AllMCPSpecs("deja")) != 1 {
		t.Fatal("AllMCPSpecs should return 1 spec")
	}
}

func TestJSONCTOMLAndCommandExtraCoverage(t *testing.T) {
	body := []string{
		`/* block`,
		`   comment */`,
		`// above`,
		`"deja": { "command": ["deja", "mcp"] },`,
	}
	if idx := wiring.JSONCFirstCodeLine(body); idx != 3 {
		t.Fatalf("JSONCFirstCodeLine=%d, want 3", idx)
	}
	if !wiring.JSONCLineOpensInBlock(body, 1) {
		t.Fatal("line 1 should open in block comment")
	}
	if start := wiring.JSONCBlockCommentStart(body, 1); start != 0 {
		t.Fatalf("JSONCBlockCommentStart=%d, want 0", start)
	}
	if above := wiring.JSONCCommentAbove(body, 3); above != 2 {
		t.Fatalf("JSONCCommentAbove=%d, want 2", above)
	}
	if last, _, _ := wiring.JSONCLastCodeLine(body); last != 3 {
		t.Fatalf("JSONCLastCodeLine=%d, want 3", last)
	}

	codeLines := func(s string) []string { return strings.Split(s, "\n") }
	stripComment := func(s string) string {
		if before, _, ok := strings.Cut(s, "#"); ok {
			return strings.TrimSpace(before)
		}
		return strings.TrimSpace(s)
	}
	if err := wiring.TOMLHeadersClose("[mcp_servers.deja]\n", codeLines, stripComment); err != nil {
		t.Fatalf("TOMLHeadersClose valid: %v", err)
	}
	if err := wiring.TOMLHeadersClose("[mcp_servers.deja\n", codeLines, stripComment); err == nil {
		t.Fatal("TOMLHeadersClose should fail on unclosed header")
	}
	if err := wiring.TOMLInlineKey("mcp_servers = {}\n", "[mcp_servers.deja]", codeLines, stripComment); err == nil {
		t.Fatal("TOMLInlineKey should fail on inline table")
	}
	if k, ok := wiring.TOMLMCPHeader(`[mcp_servers."deja.old"] # c`, stripComment); !ok || k != `"deja.old"` {
		t.Fatalf("TOMLMCPHeader=%q, %v", k, ok)
	}
	if !wiring.TOMLBlockOwnedBy("deja.env", "deja") {
		t.Fatal("TOMLBlockOwnedBy should match subtable")
	}
	if names := wiring.TOMLRecordedNames("deja.old"); len(names) != 2 {
		t.Fatalf("TOMLRecordedNames=%v", names)
	}

	q := func(s string) string { return `"` + s + `"` }
	if cur := wiring.CursorCommand("/bin/deja", q); !strings.HasPrefix(cur, "Search this machine's past AI coding sessions") {
		t.Fatalf("CursorCommand=%q", cur)
	}
}

func TestCoverageBoostConfigIOAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "mcp.json")
	bak := cfg + ".bak"

	// SnapshotIfSameJSON restores exact .bak bytes when JSON and comments match.
	orig := []byte("{\n  \"mcpServers\": {}\n}\n")
	if err := os.WriteFile(bak, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"mcpServers":{"deja":{}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	io := &wiring.ConfigIO{
		Removing:         true,
		SnapshotTaken:    func(string) bool { return true },
		DecodeJSONCExact: wiring.DecodeJSONExact,
		JSONCommentText:  func(string) string { return "c" },
	}
	gotSnap := io.SnapshotIfSameJSON(cfg, []byte(`{"mcpServers":{"deja":{}}}`), []byte(`{"mcpServers":{}}`))
	if !bytes.Equal(gotSnap, orig) {
		t.Fatalf("SnapshotIfSameJSON=%q, want %q", gotSnap, orig)
	}

	// DryRun PreviewWrite and RecordStep.
	var recorded []string
	dryIO := &wiring.ConfigIO{
		DryRun:       true,
		RecordStep:   func(a, p string) { recorded = append(recorded, a+":"+p) },
		PreviewWrite: func(string, []byte, bool) string { return "preview" },
	}
	act, err := dryIO.WriteIfChanged(filepath.Join(dir, "missing", "cfg.json"), nil, []byte("{}"))
	if err != nil || act != "preview" {
		t.Fatalf("DryRun preview=%q, err=%v", act, err)
	}
	act, err = dryIO.WriteIfChanged(cfg, []byte("same"), []byte("same"))
	if err != nil || act != "unchanged" || len(recorded) != 1 {
		t.Fatalf("DryRun unchanged=%q, recorded=%v, err=%v", act, recorded, err)
	}

	// DropOwnBackup removes .bak when MentionsDeja is true and HoldsForeignDejaEntry is false.
	dropIO := &wiring.ConfigIO{
		MentionsDeja:          func([]byte) bool { return true },
		HoldsForeignDejaEntry: func([]byte) bool { return false },
	}
	dropIO.DropOwnBackup(cfg)
	if _, statErr := os.Stat(bak); !os.IsNotExist(statErr) {
		t.Fatalf("expected DropOwnBackup to remove %s, err=%v", bak, statErr)
	}

	// BackupOnce creates .bak once and skips on second call.
	created, err := dropIO.BackupOnce(cfg)
	if err != nil || !created {
		t.Fatalf("BackupOnce first: created=%v err=%v", created, err)
	}
	created, err = dropIO.BackupOnce(cfg)
	if err != nil || created {
		t.Fatalf("BackupOnce second should skip: created=%v err=%v", created, err)
	}

	// StructurallyEmptyConfig + OwnSnapshot keeps empty user config on uninstall.
	emptyCfg := filepath.Join(dir, "empty.json")
	if werr := os.WriteFile(emptyCfg, []byte(`{"mcpServers":{"deja":{}}}`), 0o600); werr != nil {
		t.Fatal(werr)
	}
	emptyIO := &wiring.ConfigIO{
		Removing:    true,
		OwnSnapshot: func(string) ([]byte, bool) { return []byte(""), true },
	}
	act, err = emptyIO.WriteIfChanged(emptyCfg, []byte(`{"mcpServers":{"deja":{}}}`), []byte(`{"mcpServers":{}}`))
	if err != nil || act != "updated" {
		t.Fatalf("WriteIfChanged empty snapshot=%q, err=%v", act, err)
	}

	// StructurallyEmptyConfig + WiringCreated removes file on uninstall.
	createdCfg := filepath.Join(dir, "created.json")
	if werr := os.WriteFile(createdCfg, []byte(`{"mcpServers":{"deja":{}}}`), 0o600); werr != nil {
		t.Fatal(werr)
	}
	createdIO := &wiring.ConfigIO{
		Removing:      true,
		WiringCreated: func(string) bool { return true },
	}
	act, err = createdIO.WriteIfChanged(createdCfg, []byte(`{"mcpServers":{"deja":{}}}`), []byte(`{"mcpServers":{}}`))
	if err != nil || act != "removed" {
		t.Fatalf("WriteIfChanged created removal=%q, err=%v", act, err)
	}

	// BackupOnceUnlessCreated skips files created in this run.
	skipIO := &wiring.ConfigIO{
		CreatedFiles: func() []string { return []string{cfg} },
	}
	if ok, err := skipIO.BackupOnceUnlessCreated(cfg); err != nil || ok {
		t.Fatalf("BackupOnceUnlessCreated=%v, %v", ok, err)
	}

	// ConfigCreatableFor fails if parent is a regular file.
	if err := wiring.ConfigCreatableFor(filepath.Join(cfg, "child.json"), true); err == nil {
		t.Fatal("expected ENOTDIR error when parent is a file")
	}
}

func TestCoverageBoostJSONMCPAndDescriptors(t *testing.T) {
	if _, err := wiring.RunJSONSpec(nil, false, false, wiring.JSONMCPRunnerHooks{}); err == nil {
		t.Fatal("expected error for nil spec")
	}
	if _, err := wiring.WireRegisteredJSONMCP(nil, "x", "deja", false, false, wiring.JSONMCPRunnerHooks{}); err == nil {
		t.Fatal("expected error for nil registry")
	}
	emptyReg := harness.MustRegistry()
	if _, err := wiring.WireRegisteredJSONMCP(emptyReg, "missing", "deja", false, false, wiring.JSONMCPRunnerHooks{}); err == nil {
		t.Fatal("expected error for missing harness")
	}

	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.json")
	p2 := filepath.Join(dir, "b.json")
	multiReg := harness.MustRegistry(harness.Descriptor{
		Name: "multi",
		MCPSpecs: func(exe string) []harness.Spec {
			return []harness.Spec{
				&harness.JSONMCPSpec{HarnessName: "multi", Path: p1, BlockKey: "mcpServers", Entry: map[string]any{"command": exe, "args": []string{"mcp"}}},
				&harness.JSONMCPSpec{HarnessName: "multi", Path: p2, BlockKey: "mcpServers", Entry: map[string]any{"command": exe, "args": []string{"mcp"}}},
			}
		},
	})
	io := &wiring.ConfigIO{}
	ops := &harness.Ops{ReadFile: io.ReadConfig, WriteFile: io.WriteIfChanged}
	res, err := wiring.WireRegisteredJSONMCP(multiReg, "multi", "/bin/deja", false, false, wiring.JSONMCPRunnerHooks{
		Ops:          ops,
		ReplacedNote: func(_, _ any) string { return "" },
	})
	if err != nil || len(res.Also) != 1 {
		t.Fatalf("multi WireRegisteredJSONMCP res=%+v err=%v", res, err)
	}
	// skippingMCP=true on unwired/unchanged returns empty Result.
	skipRes, err := wiring.RunJSONSpec(&harness.JSONMCPSpec{
		HarnessName: "s",
		Path:        filepath.Join(dir, "nonexistent.json"),
		BlockKey:    "mcpServers",
		Ops:         ops,
	}, false, true, wiring.JSONMCPRunnerHooks{})
	if err != nil || skipRes.Action != "" {
		t.Fatalf("skippingMCP unchanged res=%+v err=%v", skipRes, err)
	}

	isDeja := func(s string) bool { return filepath.Base(s) == "deja" }
	if !wiring.PortablePathCommand(map[string]any{"command": "deja"}) {
		t.Fatal("bare deja should be portable")
	}
	if !wiring.PortablePathCommand(map[string]any{"command": "cmd", "args": []any{"/c", "deja.exe", "mcp"}}) {
		t.Fatal("cmd /c deja.exe should be portable")
	}
	if wiring.PortablePathCommand(map[string]any{"command": "/usr/local/bin/deja"}) {
		t.Fatal("absolute path should not be portable")
	}
	if !wiring.EntryIsDejaServer(map[string]any{"transport": map[string]any{"command": []any{"cmd", "/c", "deja", "mcp"}}}, isDeja) {
		t.Fatal("nested transport cmd /c deja mcp should match EntryIsDejaServer")
	}
	if !wiring.EntryIsDejaServer(map[string]any{"command": []any{"deja", "mcp"}}, isDeja) {
		t.Fatal("slice command deja mcp should match EntryIsDejaServer")
	}
	if wiring.EntryCommandName(map[string]any{"command": []any{"/bin/deja"}}) != "/bin/deja" {
		t.Fatal("EntryCommandName should read first element of []any")
	}
	if !wiring.EntrySwitchedOff(map[string]any{"enabled": false}) {
		t.Fatal("EntrySwitchedOff should detect enabled=false")
	}
	if wiring.NaturalList(nil) != "" || wiring.NaturalList([]string{"a"}) != "a" || wiring.NaturalList([]string{"a", "b"}) != "a and b" {
		t.Fatal("NaturalList edge cases failed")
	}
	if note := wiring.OtherDejaNamesNote([]string{"a", "b"}); !strings.Contains(note, "also run deja") {
		t.Fatalf("OtherDejaNamesNote plural=%q", note)
	}
	if note := wiring.LeftNamedDejaEntriesNote([]string{"a", "b"}); !strings.Contains(note, "also run deja") {
		t.Fatalf("LeftNamedDejaEntriesNote plural=%q", note)
	}
}

func TestCoverageBoostJSONCAndTOML(t *testing.T) {
	// OpenInlineBlock single-line empty and commented cases.
	if out, ok := wiring.OpenInlineBlock([]string{`{"mcp": {}}`}, "mcp"); !ok || len(out) != 3 {
		t.Fatalf("OpenInlineBlock empty=%v, %v", out, ok)
	}
	if _, ok := wiring.OpenInlineBlock([]string{`{"mcp": {} // comment`}, "mcp"); ok {
		t.Fatal("OpenInlineBlock with comment on inline block should return false")
	}
	if got := wiring.MatchingBrace(`{"a": "{}"}`, 0); got != 10 {
		t.Fatalf("MatchingBrace=%d, want 10", got)
	}
	if got := wiring.MatchingBrace(`no-brace`, 0); got != -1 {
		t.Fatalf("MatchingBrace invalid=%d, want -1", got)
	}

	codeLines := func(s string) []string { return strings.Split(s, "\n") }
	stripComment := func(s string) string {
		if before, _, ok := strings.Cut(s, "#"); ok {
			return strings.TrimSpace(before)
		}
		return strings.TrimSpace(s)
	}
	if err := wiring.TOMLInlineKey("[[mcp_servers.deja]]\n", "[mcp_servers.deja]", codeLines, stripComment); err == nil {
		t.Fatal("expected error for array-of-tables conflict")
	}
	if _, ok := wiring.TOMLMCPHeader("[[mcp_servers.deja]]", stripComment); ok {
		t.Fatal("double-bracket header should not match TOMLMCPHeader")
	}
	if u := wiring.UnquoteTOMLKey("'deja.old'"); u != "deja.old" {
		t.Fatalf("UnquoteTOMLKey single=%q", u)
	}
	if u := wiring.UnquoteTOMLKey("deja"); u != "deja" {
		t.Fatalf("UnquoteTOMLKey bare=%q", u)
	}
}
