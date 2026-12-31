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

func TestConfigIOTracksOnlyPublishedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	var created []string
	stale := errors.New("stale")
	io := &wiring.ConfigIO{
		TrackCreatedFile: func(p string) { created = append(created, p) },
		ChangedSinceRead: func(string, []byte) error { return stale },
	}
	if _, err := io.WriteIfChanged(path, nil, []byte("{}")); !errors.Is(err, stale) {
		t.Fatalf("first write: got %v, want stale", err)
	}
	if len(created) != 0 {
		t.Fatalf("failed write claimed %v", created)
	}
	io.ChangedSinceRead = nil
	if _, err := io.WriteIfChanged(path, nil, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(created, []string{path}) {
		t.Fatalf("created = %v, want only %q", created, path)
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

func TestWriteIfChangedSymlinkBackupOwnership(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	linkDir := filepath.Join(dir, "link")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	realCfg := filepath.Join(realDir, "mcp.json")
	linkCfg := filepath.Join(linkDir, "mcp.json")

	// Existing user .bak mentioning deja must not be remembered or dropped.
	old := []byte(`{"mcpServers":{"deja":{"command":"/bin/deja","args":["mcp"]}}}` + "\n")
	next := []byte(`{"mcpServers":{}}` + "\n")
	if err := os.WriteFile(realCfg, old, 0o600); err != nil {
		t.Fatal(err)
	}
	resolvedCfg, err := filepath.EvalSymlinks(linkCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realCfg+".bak", old, 0o600); err != nil {
		t.Fatal(err)
	}
	snaps := map[string]bool{}
	io := &wiring.ConfigIO{
		Removing:         true,
		RememberSnapshot: func(bak string) { snaps[bak] = true },
		SnapshotTaken:    func(p string) bool { return snaps[p+".bak"] },
		MentionsDeja:     func(b []byte) bool { return bytes.Contains(b, []byte("deja")) },
	}
	if _, err := io.WriteIfChanged(linkCfg, old, next); err != nil {
		t.Fatalf("WriteIfChanged existing bak: %v", err)
	}
	if snaps[linkCfg+".bak"] {
		t.Fatalf("claimed pre-existing symlink backup: %v", snaps)
	}
	if _, err := os.Stat(realCfg + ".bak"); err != nil {
		t.Fatalf("pre-existing user backup was dropped: %v", err)
	}

	// Fresh backup through symlink: remembered under given+".bak", kept on
	// ChangedSinceRead failure, dropped after Publish succeeds.
	if err := os.Remove(realCfg + ".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realCfg, old, 0o600); err != nil {
		t.Fatal(err)
	}
	snaps = map[string]bool{}
	io.ChangedSinceRead = func(string, []byte) error { return errors.New("stale") }
	if _, err := io.WriteIfChanged(linkCfg, old, next); err == nil {
		t.Fatal("expected stale read error")
	}
	if !snaps[linkCfg+".bak"] || !snaps[resolvedCfg+".bak"] {
		t.Fatalf("expected both symlink and resolved backups remembered, got %v", snaps)
	}
	if _, err := os.Stat(realCfg + ".bak"); err != nil {
		t.Fatalf("backup dropped even though publish did not run: %v", err)
	}
	io.ChangedSinceRead = nil
	if _, err := io.WriteIfChanged(linkCfg, old, next); err != nil {
		t.Fatalf("WriteIfChanged publish: %v", err)
	}
	if _, err := os.Stat(realCfg + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("expected deja-owned backup to be dropped after publish, err=%v", err)
	}

	// DropRetiredSkillFile must route removal through io.RemoveFile.
	retired := filepath.Join(dir, "skills", "old-deja", "SKILL.md")
	curSkill := filepath.Join(dir, "skills", "deja-history", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(retired), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(retired, []byte("---\nname: deja-history\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed := ""
	hookIO := &wiring.ConfigIO{RemoveFile: func(p string) error { removed = p; return nil }}
	if err := wiring.DropRetiredSkillFile(curSkill, "old-deja", hookIO); err != nil {
		t.Fatalf("DropRetiredSkillFile: %v", err)
	}
	if removed != retired {
		t.Fatalf("RemoveFile got %q, want %q", removed, retired)
	}

	// RunJSONSpec passes wres.Entry to ReplacedNote when present.
	specPath := filepath.Join(dir, "spec.json")
	var gotEntry any
	ops := &harness.Ops{
		ReadFile:  io.ReadConfig,
		WriteFile: func(p string, o, n []byte) (string, error) { return (&wiring.ConfigIO{}).WriteIfChanged(p, o, n) },
	}
	spec := &harness.JSONMCPSpec{
		HarnessName: "test",
		Path:        specPath,
		BlockKey:    "mcpServers",
		Entry:       map[string]any{"command": "/bin/deja", "args": []string{"mcp"}},
		Ops:         ops,
	}
	if _, err := wiring.RunJSONSpec(spec, false, false, wiring.JSONMCPRunnerHooks{
		ReplacedNote: func(_, entry any) string { gotEntry = entry; return "" },
	}); err != nil {
		t.Fatalf("RunJSONSpec: %v", err)
	}
	if gotEntry == nil {
		t.Fatal("expected ReplacedNote to receive entry")
	}
}

func TestConfigIOAndJSONMCPEdgeCoverage(t *testing.T) {
	// Line endings, BOM, and structurally empty helpers.
	mixed := []byte("a\r\nb\nc")
	if got := wiring.MatchLineEndings(mixed, []byte("x\ny")); string(got) != "x\ny" {
		t.Fatalf("mixed MatchLineEndings=%q", got)
	}
	if got := wiring.MatchByteOrderMark([]byte("plain"), []byte("x")); string(got) != "x" {
		t.Fatalf("plain MatchByteOrderMark=%q", got)
	}
	if got := wiring.MatchByteOrderMark(wiring.UTF8BOM, append([]byte(nil), wiring.UTF8BOM...)); !bytes.Equal(got, wiring.UTF8BOM) {
		t.Fatalf("idempotent MatchByteOrderMark=%q", got)
	}
	if wiring.StructurallyEmptyConfig([]byte(`{"mcpServers":{"x":{}}}`)) {
		t.Fatal("non-empty config should not be structurally empty")
	}
	if m, ok, err := wiring.MCPBlock(map[string]any{"mcp": nil}, "mcp", ""); err != nil || ok || m != nil {
		t.Fatalf("nil MCPBlock=(%v,%v,%v)", m, ok, err)
	}
	if _, ok, err := wiring.MCPBlock(map[string]any{"mcp": map[string]any{"a": 1}}, "mcp", "p.json"); err != nil || !ok {
		t.Fatalf("valid MCPBlock=(%v,%v)", ok, err)
	}

	dir := t.TempDir()
	missingDeep := filepath.Join(dir, "a", "b", "c")
	if got := wiring.FirstDirThatTakesAWrite(missingDeep); got != dir {
		t.Fatalf("FirstDirThatTakesAWrite=%q, want %q", got, dir)
	}
	if err := wiring.ConfigCreatableFor(filepath.Join(missingDeep, "cfg.json"), true); err != nil {
		t.Fatalf("dryRun ConfigCreatableFor=%v", err)
	}
	existing := filepath.Join(dir, "ok.json")
	if err := os.WriteFile(existing, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := wiring.ConfigWritable(existing); err != nil {
		t.Fatalf("ConfigWritable existing=%v", err)
	}
	if err := wiring.ConfigCreatableFor(filepath.Join(existing, "child.json"), false); err == nil {
		t.Fatal("expected ENOTDIR for file parent")
	}
	ro := filepath.Join(dir, "ro.json")
	if err := os.WriteFile(ro, []byte("{}"), 0o400); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := wiring.ConfigWritable(ro); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("ConfigWritable ro=%v, want ErrPermission", err)
		}
	}

	// ReadConfig error path and BackupOnceUnlessCreated symlink match.
	readErrIO := &wiring.ConfigIO{ReadFileBytes: func(string) ([]byte, error) { return nil, errors.New("boom") }}
	if _, err := readErrIO.ReadConfig(existing); err == nil {
		t.Fatal("expected ReadConfig error")
	}
	symTarget := filepath.Join(dir, "target.json")
	symLink := filepath.Join(dir, "sub", "target.json")
	if err := os.MkdirAll(filepath.Dir(symLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(symTarget, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(symTarget, symLink); err != nil {
		t.Fatal(err)
	}
	resolvedTarget, evalErr := filepath.EvalSymlinks(symTarget)
	if evalErr != nil {
		t.Fatal(evalErr)
	}
	symIO := &wiring.ConfigIO{CreatedFiles: func() []string { return []string{symLink} }}
	if took, err := symIO.BackupOnceUnlessCreated(resolvedTarget); err != nil || took {
		t.Fatalf("BackupOnceUnlessCreated symlink=(%v,%v)", took, err)
	}
	customIO := &wiring.ConfigIO{
		CreatedFiles: func() []string { return []string{symLink} },
		EvalSymlinks: func(string) (string, error) { return symTarget, nil },
	}
	if took, err := customIO.BackupOnceUnlessCreated(symTarget); err != nil || took {
		t.Fatalf("BackupOnceUnlessCreated custom=(%v,%v)", took, err)
	}

	// PruneGuidanceDirs on non-deja-history dir and DryRun/YAMLWriteBreaks in WriteIfChanged.
	plain := filepath.Join(dir, "plain", "cfg.json")
	if err := os.MkdirAll(filepath.Dir(plain), 0o755); err != nil {
		t.Fatal(err)
	}
	created := map[string]bool{filepath.Dir(plain): true}
	pruneIO := &wiring.ConfigIO{DirWiringCreated: func(d string) bool { return created[d] }}
	pruneIO.PruneGuidanceDirs(plain)
	if _, err := os.Stat(filepath.Dir(plain)); !os.IsNotExist(err) {
		t.Fatalf("expected plain dir pruned, err=%v", err)
	}
	var recorded string
	dryIO := &wiring.ConfigIO{DryRun: true, RecordStep: func(a, _ string) { recorded = a }}
	if act, err := dryIO.WriteIfChanged(existing, []byte("{}"), []byte("{}")); err != nil || act != "unchanged" || recorded != "unchanged" {
		t.Fatalf("dryRun unchanged=(%q,%v,%q)", act, err, recorded)
	}
	yamlIO := &wiring.ConfigIO{YAMLWriteBreaks: func(string, []byte, []byte) error { return errors.New("bad yaml") }}
	if _, err := yamlIO.WriteIfChanged(existing, []byte("{}"), []byte("[]")); err == nil {
		t.Fatal("expected YAMLWriteBreaks error")
	}

	// WriteIfChanged BOM preservation and removal of non-existent file.
	bomPath := filepath.Join(dir, "bom.json")
	bomOld := append(append([]byte(nil), wiring.UTF8BOM...), []byte(`{"a":1}`)...)
	if err := os.WriteFile(bomPath, bomOld, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&wiring.ConfigIO{}).WriteIfChanged(bomPath, []byte(`{"a":1}`), []byte(`{"a":2}`)); err != nil {
		t.Fatalf("bom WriteIfChanged=%v", err)
	}
	if b, _ := os.ReadFile(bomPath); !bytes.HasPrefix(b, wiring.UTF8BOM) {
		t.Fatalf("expected UTF-8 BOM preserved, got %q", b)
	}
	if act, err := (&wiring.ConfigIO{Removing: true}).WriteIfChanged(filepath.Join(dir, "nope.json"), []byte(`{"a":1}`), nil); err != nil || act != "unchanged" {
		t.Fatalf("remove nonexistent=(%q,%v)", act, err)
	}

	// JSON MCP helpers edge cases.
	isDeja := func(s string) bool { return filepath.Base(s) == "deja" }
	if k := wiring.DejaEntryKey(map[string]any{"custom": map[string]any{"command": "deja", "args": []any{"mcp"}}}, isDeja); k != "custom" {
		t.Fatalf("DejaEntryKey=%q", k)
	}
	if q := wiring.QuotedList([]string{"a", "b", "c", "d"}, 2); q != `"a", "b", and 2 more` {
		t.Fatalf("QuotedList=%q", q)
	}
	if wiring.QuotedList(nil, 2) != "" {
		t.Fatal("QuotedList nil should be empty")
	}
	if note := wiring.WithOtherDejaNames("", []string{"alt"}); !strings.Contains(note, "alt") {
		t.Fatalf("WithOtherDejaNames empty base=%q", note)
	}
	if note := wiring.WithOtherDejaNames("base", []string{"alt"}); !strings.HasPrefix(note, "base; ") {
		t.Fatalf("WithOtherDejaNames joined=%q", note)
	}
	if note := wiring.WithOtherDejaNames("base", nil); note != "base" {
		t.Fatalf("WithOtherDejaNames no others=%q", note)
	}
	if note := wiring.WithOtherDejaEntries("base", map[string]any{"deja": map[string]any{}, "alt": map[string]any{"command": "deja", "args": []any{"mcp"}}}, "deja", isDeja); !strings.Contains(note, "alt") {
		t.Fatalf("WithOtherDejaEntries=%q", note)
	}
	if got := wiring.EntryCommandName(map[string]any{"command": "deja"}); got != "deja" {
		t.Fatalf("EntryCommandName string=%q", got)
	}
	if got := wiring.EntryCommandName(map[string]any{"command": []any{"/bin/deja"}}); got != "/bin/deja" {
		t.Fatalf("EntryCommandName slice=%q", got)
	}
	if wiring.EntryCommandName(nil) != "" {
		t.Fatal("EntryCommandName nil should be empty")
	}
	if wiring.NaturalList([]string{"a", "b", "c"}) != "a, b, and c" {
		t.Fatal("NaturalList 3 items failed")
	}
	if !wiring.EntrySwitchedOff(map[string]any{"disabled": true}) {
		t.Fatal("EntrySwitchedOff disabled=true failed")
	}
	if _, err := wiring.ParseConfigRoot("bad.json", []byte("{"), nil, nil); err == nil {
		t.Fatal("ParseConfigRoot should fail on invalid JSON")
	}
	if _, err := wiring.ParseConfigRoot("null.json", []byte("null"), nil, nil); err == nil {
		t.Fatal("ParseConfigRoot should fail on null JSON")
	}

	// SameEntry, ReplacedEntryNote, DejaEntryKey, LeftNamedDejaEntriesNote, PortablePathCommand, EntrySwitchedOffFor.
	if wiring.SameEntry(make(chan int), map[string]any{}) || wiring.SameEntry(map[string]any{}, make(chan int)) {
		t.Fatal("SameEntry should return false on unmarshalable values")
	}
	if wiring.ReplacedEntryNote(nil, map[string]any{"command": "deja"}, nil, nil) != "" {
		t.Fatal("ReplacedEntryNote nil prev should be empty")
	}
	if got := wiring.ReplacedEntryNote(map[string]any{}, map[string]any{"command": "deja"}, nil, nil); !strings.Contains(got, "already here") {
		t.Fatalf("ReplacedEntryNote empty prev=%q", got)
	}
	if got := wiring.ReplacedEntryNote(
		map[string]any{"command": "/old/deja"},
		map[string]any{"command": "/new/deja"},
		func(_, _ string) bool { return true },
		nil,
	); got != "" {
		t.Fatalf("ReplacedEntryNote sameDeja=%q", got)
	}
	if got := wiring.ReplacedEntryNote(
		map[string]any{"command": "/old/deja"},
		map[string]any{"command": "/new/deja"},
		nil,
		func(s string, _ int) string { return "safe:" + s },
	); !strings.Contains(got, "safe:/old/deja") {
		t.Fatalf("ReplacedEntryNote safe=%q", got)
	}
	if k := wiring.DejaEntryKey(map[string]any{"deja": map[string]any{}}, isDeja); k != "deja" {
		t.Fatalf("DejaEntryKey existing=%q", k)
	}
	if k := wiring.DejaEntryKey(map[string]any{"other": map[string]any{"command": "node"}}, isDeja); k != "deja" {
		t.Fatalf("DejaEntryKey fallback=%q", k)
	}
	if note := wiring.LeftNamedDejaEntriesNote([]string{"alt"}); !strings.Contains(note, "also runs deja") {
		t.Fatalf("LeftNamedDejaEntriesNote single=%q", note)
	}
	if wiring.PortablePathCommand(nil) || wiring.PortablePathCommand(map[string]any{"command": "node"}) {
		t.Fatal("PortablePathCommand should reject nil and non-deja")
	}
	if !wiring.EntrySwitchedOffFor("claude", map[string]any{"disabled": true}) {
		t.Fatal("EntrySwitchedOffFor disabled=true failed")
	}
	if wiring.EntrySwitchedOffFor("claude", map[string]any{"enabled": true}) {
		t.Fatal("EntrySwitchedOffFor enabled=true should be false")
	}

	// ConfigIO SnapshotIfSameJSON, DryRun prune, ReadConfig RememberRead, BackupOnceUnlessCreated non-matching base.
	var remembered bool
	remIO := &wiring.ConfigIO{RememberRead: func(string, []byte, bool) { remembered = true }}
	if _, err := remIO.ReadConfig(existing); err != nil || !remembered {
		t.Fatalf("ReadConfig RememberRead err=%v remembered=%v", err, remembered)
	}
	baseIO := &wiring.ConfigIO{CreatedFiles: func() []string { return []string{filepath.Join(dir, "other.json")} }}
	if took, err := baseIO.BackupOnceUnlessCreated(filepath.Join(dir, "missing.json")); err != nil || took {
		t.Fatalf("BackupOnceUnlessCreated missing=(%v,%v)", took, err)
	}
	(&wiring.ConfigIO{DryRun: true}).PruneCreatedDir(dir)
	(&wiring.ConfigIO{DryRun: true}).PruneGuidanceDirs(filepath.Join(dir, "deja-history", "SKILL.md"))
	if got := (&wiring.ConfigIO{}).SnapshotIfSameJSON(existing, []byte("{}"), []byte("{}")); string(got) != "{}" {
		t.Fatalf("SnapshotIfSameJSON equal=%q", got)
	}
	snapIO := &wiring.ConfigIO{
		DecodeJSONCExact: wiring.DecodeJSONExact,
		SnapshotTaken:    func(string) bool { return true },
		JSONCommentText:  func(string) string { return "" },
	}
	if got := snapIO.SnapshotIfSameJSON(existing, []byte(`{"a":1}`), []byte(`{bad`)); string(got) != `{bad` {
		t.Fatalf("SnapshotIfSameJSON invalid next=%q", got)
	}
	if got := snapIO.SnapshotIfSameJSON(existing, []byte(`{"a":1}`), []byte(`{"a": 1}`)); string(got) != `{"a": 1}` {
		t.Fatalf("SnapshotIfSameJSON same semantic=%q", got)
	}
	snapPath := filepath.Join(dir, "snap.json")
	if err := os.WriteFile(snapPath+".bak", []byte(`{"a":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := snapIO.SnapshotIfSameJSON(snapPath, []byte(`{"a":1}`), []byte(`{"a":3}`)); string(got) != `{"a":3}` {
		t.Fatalf("SnapshotIfSameJSON differing bak=%q", got)
	}
	if err := os.WriteFile(snapPath+".bak", []byte(`{"a": 3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := snapIO.SnapshotIfSameJSON(snapPath, []byte(`{"a":1}`), []byte(`{"a":3}`)); string(got) != `{"a": 3}` {
		t.Fatalf("SnapshotIfSameJSON matching bak=%q", got)
	}

	// DropRetiredSkillFile guard branches.
	if err := wiring.DropRetiredSkillFile(filepath.Join(dir, "other", "SKILL.md"), "old", nil); err != nil {
		t.Fatalf("DropRetiredSkillFile non-deja-history=%v", err)
	}
	if err := wiring.DropRetiredSkillFile(filepath.Join(dir, "skills", "deja-history", "SKILL.md"), "absent", nil); err != nil {
		t.Fatalf("DropRetiredSkillFile absent=%v", err)
	}
	mismatch := filepath.Join(dir, "skills", "other-name", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(mismatch), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mismatch, []byte("name: something-else\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := wiring.DropRetiredSkillFile(filepath.Join(dir, "skills", "deja-history", "SKILL.md"), "other-name", nil); err != nil {
		t.Fatalf("DropRetiredSkillFile mismatch=%v", err)
	}
	failSkill := filepath.Join(dir, "skills", "fail-name", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(failSkill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failSkill, []byte("---\nname: deja-history\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := wiring.DropRetiredSkillFile(filepath.Join(dir, "skills", "deja-history", "SKILL.md"), "fail-name", &wiring.ConfigIO{
		RemoveFile: func(string) error { return errors.New("rm fail") },
	}); err == nil {
		t.Fatal("DropRetiredSkillFile should propagate RemoveFile error")
	}

	// RunJSONSpec with pre-disabled entry covers PreservedDisabled + ReplacedNote branch.
	disPath := filepath.Join(dir, "disabled.json")
	if err := os.WriteFile(disPath, []byte(`{"mcpServers":{"deja":{"command":"/old/deja","args":["mcp"],"disabled":true}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	disOps := &harness.Ops{
		ReadFile:  (&wiring.ConfigIO{}).ReadConfig,
		WriteFile: func(p string, o, n []byte) (string, error) { return (&wiring.ConfigIO{}).WriteIfChanged(p, o, n) },
	}
	disRes, err := wiring.RunJSONSpec(&harness.JSONMCPSpec{
		HarnessName: "test",
		Path:        disPath,
		BlockKey:    "mcpServers",
		Entry:       map[string]any{"command": "/new/deja", "args": []string{"mcp"}},
		Ops:         disOps,
	}, false, false, wiring.JSONMCPRunnerHooks{
		ReplacedNote: func(_, _ any) string { return "replaced" },
	})
	if err != nil || !strings.Contains(disRes.Note, "replaced") {
		t.Fatalf("RunJSONSpec disabled res=%+v err=%v", disRes, err)
	}

	// JSONC, TOML, and WireRegisteredJSONMCP error/edge branches.
	if out, ok := wiring.OpenInlineBlock([]string{`{"mcp": {"a": 1}`}, "mcp"); !ok || len(out) != 2 {
		t.Fatalf("OpenInlineBlock open-ended=%v, %v", out, ok)
	}

	if out, ok := wiring.OpenInlineBlock([]string{`"mcp": {`}, "mcp"); !ok || len(out) != 1 {
		t.Fatalf("OpenInlineBlock bare open=%v, %v", out, ok)
	}
	if got := wiring.MatchingBrace(`{"a":"\\\""}`, 0); got != 11 {
		t.Fatalf("MatchingBrace escaped=%d", got)
	}
	if got := wiring.BraceOutsideString(`"\\{}"{`, '{'); got != 6 {
		t.Fatalf("BraceOutsideString=%d", got)
	}
	if got := wiring.JSONCBraceDelta(`"\\{}"{}`); got != 0 {
		t.Fatalf("JSONCBraceDelta=%d", got)
	}
	if p := wiring.TOMLKeyPath(`"a\"b".c`); len(p) != 2 || p[1] != "c" {
		t.Fatalf("TOMLKeyPath escaped=%v", p)
	}
	if wiring.TOMLPathHasPrefix([]string{"a", "b"}, []string{"a", "c"}) {
		t.Fatal("TOMLPathHasPrefix mismatch should be false")
	}
	codeLines := func(s string) []string { return strings.Split(s, "\n") }
	stripComment := func(s string) string {
		before, _, _ := strings.Cut(s, "#")
		return strings.TrimSpace(before)
	}
	if err := wiring.TOMLInlineKey("[other]\nk = 1\n", "[mcp_servers.deja]", codeLines, stripComment); err != nil {
		t.Fatalf("TOMLInlineKey unrelated=%v", err)
	}
	if _, ok := wiring.TOMLMCPHeader("[other.deja]", stripComment); ok {
		t.Fatal("TOMLMCPHeader non-mcp_servers should be false")
	}
	if _, ok := wiring.TOMLMCPHeader("[mcp_servers.]", stripComment); ok {
		t.Fatal("TOMLMCPHeader empty segment should be false")
	}
	if q := wiring.QuoteTOMLMCPKey(`"a.b"`); q != `"a.b"` {
		t.Fatalf("QuoteTOMLMCPKey already quoted=%q", q)
	}
	if _, err := wiring.WireRegisteredJSONMCP(nil, "x", "", false, false, wiring.JSONMCPRunnerHooks{}); err == nil {
		t.Fatal("expected error for nil registry")
	}
	emptyReg := harness.MustRegistry(harness.Descriptor{Name: "empty"})
	if _, err := wiring.WireRegisteredJSONMCP(emptyReg, "missing", "", false, false, wiring.JSONMCPRunnerHooks{}); err == nil {
		t.Fatal("expected error for unknown harness")
	}
	if _, err := wiring.WireRegisteredJSONMCP(emptyReg, "empty", "", false, false, wiring.JSONMCPRunnerHooks{}); err == nil {
		t.Fatal("expected error for empty MCP specs")
	}
}
