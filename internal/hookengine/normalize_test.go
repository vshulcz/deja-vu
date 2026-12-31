package hookengine

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type heldPipeReader struct {
	head []byte
	pos  int
	stop chan struct{}
}

func (p *heldPipeReader) Read(dst []byte) (int, error) {
	if p.pos < len(p.head) {
		n := copy(dst, p.head[p.pos:])
		p.pos += n
		return n, nil
	}
	<-p.stop
	return 0, io.EOF
}

type splitChunkReader struct {
	parts [][]byte
	idx   int
	stop  chan struct{}
}

func (p *splitChunkReader) Read(dst []byte) (int, error) {
	if p.idx < len(p.parts) {
		n := copy(dst, p.parts[p.idx])
		p.idx++
		return n, nil
	}
	<-p.stop
	return 0, io.EOF
}

type blockingReader struct {
	prefix []byte
	sent   bool
	stop   chan struct{}
}

func (b *blockingReader) Read(dst []byte) (int, error) {
	if !b.sent && len(b.prefix) > 0 {
		b.sent = true
		n := copy(dst, b.prefix)
		return n, nil
	}
	<-b.stop
	return 0, io.EOF
}

func TestReadPayloadAndReadBounded(t *testing.T) {
	t.Run("held_pipe_returns_early_on_valid_json_and_strips_bom", func(t *testing.T) {
		stop := make(chan struct{})
		defer close(stop)
		raw := []byte(`{"prompt":"hello world"}`)
		in := append([]byte{0xEF, 0xBB, 0xBF}, raw...)
		start := time.Now()
		got := ReadPayload(&heldPipeReader{head: in, stop: stop}, 2*time.Second)
		elapsed := time.Since(start)
		if elapsed >= time.Second {
			t.Fatalf("ReadPayload waited for deadline (%v) despite valid JSON", elapsed)
		}
		if !bytes.Equal(got, raw) {
			t.Fatalf("got %q, want %q", got, raw)
		}
	})

	t.Run("split_chunks_accumulate_until_valid_json", func(t *testing.T) {
		stop := make(chan struct{})
		defer close(stop)
		r := &splitChunkReader{
			parts: [][]byte{[]byte(`{"session_id":`), []byte(`"s1","ok":true}`)},
			stop:  stop,
		}
		got := ReadPayload(r, time.Second)
		if string(got) != `{"session_id":"s1","ok":true}` {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("caps_at_one_mib", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), (1<<20)+4096)
		got := ReadBounded(bytes.NewReader(big), time.Second, false)
		if len(got) != 1<<20 {
			t.Fatalf("len = %d, want %d", len(got), 1<<20)
		}
	})

	t.Run("timeout_keeps_partial_bytes_and_stop_at_value_false_drains_all", func(t *testing.T) {
		stop := make(chan struct{})
		defer close(stop)
		got := ReadBounded(&blockingReader{prefix: []byte(`{"partial":`), stop: stop}, 25*time.Millisecond, true)
		if string(got) != `{"partial":` {
			t.Fatalf("timeout partial = %q, want %q", got, `{"partial":`)
		}

		two := `{"a":1}` + "\n" + `{"b":2}`
		drained := ReadBounded(strings.NewReader(two), time.Second, false)
		if string(drained) != two {
			t.Fatalf("drained = %q, want %q", drained, two)
		}
	})

	t.Run("strips_leading_bom_once_across_split_chunks", func(t *testing.T) {
		stop := make(chan struct{})
		defer close(stop)
		// Two BOMs at stream start: only the first leading BOM should be stripped,
		// even when 1-byte/2-byte reads split the prefix and payload boundary.
		parts := [][]byte{
			{0xEF},
			{0xBB, 0xBF},
			{0xEF, 0xBB},
			{0xBF},
			[]byte(`{"ok":true}`),
		}
		got := ReadBounded(&splitChunkReader{parts: parts, stop: stop}, time.Second, false)
		want := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"ok":true}`)...)
		if !bytes.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}

		// Valid JSON preceded by a 1-byte-split BOM should still stop early and keep interior BOM bytes.
		stopEarly := make(chan struct{})
		defer close(stopEarly)
		bomJSON := append([]byte(`{"bom":"`), 0xEF, 0xBB, 0xBF, '"', '}')
		partsValid := [][]byte{
			{0xEF},
			{0xBB},
			{0xBF},
			bomJSON,
		}
		gotEarly := ReadPayload(&splitChunkReader{parts: partsValid, stop: stopEarly}, 2*time.Second)
		if !bytes.Equal(gotEarly, bomJSON) {
			t.Fatalf("gotEarly = %q, want %q", gotEarly, bomJSON)
		}
	})

	t.Run("empty_input_returns_empty", func(t *testing.T) {
		if got := ReadPayload(bytes.NewReader(nil), time.Second); len(got) != 0 {
			t.Fatalf("ReadPayload empty = %q, want empty", got)
		}
		if got := ReadBounded(bytes.NewReader(nil), time.Second, false); len(got) != 0 {
			t.Fatalf("ReadBounded empty = %q, want empty", got)
		}
	})

	t.Run("exact_one_mib_and_plus_one_boundary", func(t *testing.T) {
		const maxPayload = 1 << 20
		prefix := []byte(`{"x":"`)
		suffix := []byte(`"}`)
		exact := make([]byte, maxPayload)
		copy(exact, prefix)
		copy(exact[len(prefix):maxPayload-len(suffix)], bytes.Repeat([]byte("a"), maxPayload-len(prefix)-len(suffix)))
		copy(exact[maxPayload-len(suffix):], suffix)
		if !json.Valid(exact) {
			t.Fatal("fixture exact 1 MiB payload is not valid JSON")
		}
		gotExact := ReadPayload(bytes.NewReader(exact), time.Second)
		if !bytes.Equal(gotExact, exact) {
			t.Fatalf("exact 1 MiB len = %d, want %d", len(gotExact), maxPayload)
		}

		over := append(append([]byte(nil), exact...), '!')
		gotOver := ReadPayload(bytes.NewReader(over), time.Second)
		if len(gotOver) != maxPayload {
			t.Fatalf("over 1 MiB ReadPayload len = %d, want %d", len(gotOver), maxPayload)
		}
		if !bytes.Equal(gotOver, exact) {
			t.Fatal("over 1 MiB ReadPayload altered bytes within the cap")
		}
		gotOverBounded := ReadBounded(bytes.NewReader(over), time.Second, false)
		if len(gotOverBounded) != maxPayload {
			t.Fatalf("over 1 MiB ReadBounded len = %d, want %d", len(gotOverBounded), maxPayload)
		}
	})

	t.Run("malformed_json_and_trailing_bytes", func(t *testing.T) {
		malformed := []byte(`{"prompt":unquoted`)
		if got := ReadPayload(bytes.NewReader(malformed), time.Second); !bytes.Equal(got, malformed) {
			t.Fatalf("malformed EOF = %q, want %q", got, malformed)
		}
		stop := make(chan struct{})
		defer close(stop)
		if got := ReadPayload(&blockingReader{prefix: malformed, stop: stop}, 25*time.Millisecond); !bytes.Equal(got, malformed) {
			t.Fatalf("malformed held pipe = %q, want %q", got, malformed)
		}

		trailing := []byte(`{"a":1} trailing`)
		if got := ReadPayload(bytes.NewReader(trailing), time.Second); !bytes.Equal(got, trailing) {
			t.Fatalf("trailing EOF = %q, want %q", got, trailing)
		}

		twoValues := []byte(`{"a":1}{"b":2}`)
		if got := ReadPayload(bytes.NewReader(twoValues), time.Second); !bytes.Equal(got, twoValues) {
			t.Fatalf("two JSON values EOF = %q, want %q", got, twoValues)
		}
	})
}

func TestDecodePromptTextAndNormalizePromptEvent(t *testing.T) {
	if got := DecodePromptText(json.RawMessage(`"hello <hook_context>secret</hook_context> world"`)); got != "hello  world" {
		t.Fatalf("string prompt = %q, want %q", got, "hello  world")
	}
	kimi := json.RawMessage(`[{"type":"text","text":"first <deja-recall>old</deja-recall>"},{"type":"image","text":""},{"type":"text","text":"second &lt;hook_context&gt;noise&lt;/hook_context&gt;"}]`)
	if got := DecodePromptText(kimi); got != "first \nsecond" {
		t.Fatalf("kimi prompt = %q, want %q", got, "first \nsecond")
	}
	if got := DecodePromptText(json.RawMessage(`12345`)); got != "" {
		t.Fatalf("unknown shape = %q, want empty", got)
	}

	if _, ok := NormalizePromptEvent([]byte(`{bad`)); ok {
		t.Fatal("expected ok=false for malformed prompt JSON")
	}

	grokPayload := []byte(`{
		"sessionId":"grok-sess",
		"conversationId":"conv-ignored",
		"transcriptPath":"/tmp/grok/transcript.jsonl",
		"workspaceRoot":"/tmp/grok-repo",
		"prompt":[{"type":"text","text":"<hook_context>prior</hook_context>\nfix flaky parser"}]
	}`)
	ev, ok := NormalizePromptEvent(grokPayload)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if ev.SessionID != "grok-sess" || ev.TranscriptPath != "/tmp/grok/transcript.jsonl" {
		t.Fatalf("grok adoption failed: %+v", ev)
	}
	if len(ev.WorkspaceRoots) != 1 || ev.WorkspaceRoots[0] != "/tmp/grok-repo" {
		t.Fatalf("grok workspace roots = %v, want [/tmp/grok-repo]", ev.WorkspaceRoots)
	}
	if ev.Prompt != "fix flaky parser" {
		t.Fatalf("prompt = %q, want %q", ev.Prompt, "fix flaky parser")
	}

	cursorPayload := []byte(`{
		"conversation_id":"cursor-conv",
		"workspace_roots":["/tmp/cursor-repo"],
		"prompt":"check build &lt;deja-recall&gt;stale&lt;/deja-recall&gt;"
	}`)
	cev, ok := NormalizePromptEvent(cursorPayload)
	if !ok || cev.SessionID != "cursor-conv" || len(cev.WorkspaceRoots) != 1 || cev.WorkspaceRoots[0] != "/tmp/cursor-repo" || cev.Prompt != "check build" {
		t.Fatalf("cursor normalization failed: ok=%v ev=%+v", ok, cev)
	}
}

func TestNormalizeToolEvent(t *testing.T) {
	if _, ok := NormalizeToolEvent([]byte(`not json`)); ok {
		t.Fatal("expected ok=false on invalid JSON")
	}

	grokTool := []byte(`{
		"sessionId":"s-grok",
		"transcriptPath":"/tmp/t.jsonl",
		"workspaceRoot":"/tmp/ws",
		"toolName":"shell_command",
		"toolInput":{"command":"go test","args":["./internal/hookengine","-count=1"]}
	}`)
	ev, ok := NormalizeToolEvent(grokTool)
	if !ok {
		t.Fatal("expected ok=true for grok tool")
	}
	if ev.ToolName != "shell_command" || ev.SessionID != "s-grok" || !strings.Contains(ev.ToolInput.Command, "go test ./internal/hookengine -count=1") {
		t.Fatalf("grok command normalization = %+v", ev)
	}

	traeTool := []byte(`{
		"llm_tool_name":"edit_file",
		"tool_input":{"path":"\"file:///tmp/my%20repo/app.go\"","Target":"oldA","Replacement":"newB"}
	}`)
	tev, ok := NormalizeToolEvent(traeTool)
	if !ok || tev.ToolName != "edit_file" || tev.ToolInput.FilePath != "/tmp/my repo/app.go" || tev.ToolInput.OldString != "oldA" || tev.ToolInput.NewString != "newB" {
		t.Fatalf("trae normalization failed: ok=%v ev=%+v", ok, tev)
	}

	copilotStringArgs := []byte(`{
		"tool_name":"apply_patch",
		"toolArgs":"{\"paths\":[\"/Users/alex/.claude/plans/x.md\",\"/tmp/real.go\"],\"edits\":[{\"oldText\":\"foo\",\"newText\":\"bar\"}]}"
	}`)
	cev, ok := NormalizeToolEvent(copilotStringArgs)
	if !ok || cev.ToolInput.FilePath != "/tmp/real.go" || cev.ToolInput.OldString != "foo" || cev.ToolInput.NewString != "bar" {
		t.Fatalf("copilot stringified toolArgs failed: ok=%v ev=%+v", ok, cev)
	}

	copilotObjectArgs := []byte(`{
		"tool_name":"edit",
		"toolArgs":{"Paths":["/tmp/scratchpad/ignored.md","/tmp/second.go"],"oldStr":"o1","newStr":"n1"}
	}`)
	oev, ok := NormalizeToolEvent(copilotObjectArgs)
	if !ok || oev.ToolInput.FilePath != "/tmp/second.go" || oev.ToolInput.OldString != "o1" || oev.ToolInput.NewString != "n1" {
		t.Fatalf("copilot object toolArgs failed: ok=%v ev=%+v", ok, oev)
	}

	dir := t.TempDir()
	literalColon := filepath.Join(dir, "keep:1")
	if err := os.WriteFile(literalColon, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	readStrip := []byte(`{"tool_name":"Read","cwd":"` + filepath.ToSlash(dir) + `","tool_input":{"file_path":"missing.go:10-20"}}`)
	rev, ok := NormalizeToolEvent(readStrip)
	if !ok || rev.ToolInput.FilePath != "missing.go" {
		t.Fatalf("omp selector strip failed: ok=%v path=%q", ok, rev.ToolInput.FilePath)
	}
	readRaw := []byte(`{"tool_name":"read_file","cwd":"` + filepath.ToSlash(dir) + `","tool_input":{"file_path":"raw.go:raw"}}`)
	rawEv, ok := NormalizeToolEvent(readRaw)
	if !ok || rawEv.ToolInput.FilePath != "raw.go" {
		t.Fatalf("omp :raw strip failed: ok=%v path=%q", ok, rawEv.ToolInput.FilePath)
	}
	readKeep := []byte(`{"tool_name":"Read","cwd":"` + filepath.ToSlash(dir) + `","tool_input":{"file_path":"keep:1"}}`)
	kev, ok := NormalizeToolEvent(readKeep)
	if !ok || kev.ToolInput.FilePath != "keep:1" {
		t.Fatalf("literal colon file on disk was stripped: ok=%v path=%q", ok, kev.ToolInput.FilePath)
	}

	editDialects := []byte(`{
		"tool_name":"replace_file_content",
		"tool_input":{
			"filePath":"/tmp/dialect.go",
			"TargetContent":"oldTC",
			"ReplacementContent":"newRC"
		}
	}`)
	dev, ok := NormalizeToolEvent(editDialects)
	if !ok || dev.ToolInput.OldString != "oldTC" || dev.ToolInput.NewString != "newRC" || dev.ToolInput.FilePath != "/tmp/dialect.go" {
		t.Fatalf("TargetContent dialect failed: ok=%v ev=%+v", ok, dev)
	}
}

func TestNormalizeAntigravityEvent(t *testing.T) {
	if _, ok := NormalizeAntigravityEvent(nil); ok {
		t.Fatal("empty payload should fail")
	}
	if _, ok := NormalizeAntigravityEvent([]byte(`{"invocationNum":`)); ok {
		t.Fatal("malformed payload should fail")
	}

	payload1510 := []byte(`{
		"invocationNum": 1,
		"conversationId": "conv-1510",
		"workspacePaths": [],
		"transcriptPath": "",
		"cwd": "/tmp/agy-repo",
		"lastUserInput": "<hook_context>prior</hook_context>\n<USER_REQUEST>\nwhy did tests hang\n</USER_REQUEST>"
	}`)
	ev, ok := NormalizeAntigravityEvent(payload1510)
	if !ok {
		t.Fatal("expected ok=true for 1.5.10 payload")
	}
	if got := ev.EffectiveWorkspace(""); got != "/tmp/agy-repo" {
		t.Fatalf("EffectiveWorkspace = %q, want /tmp/agy-repo", got)
	}
	if got := ev.PreferredPrompt("older transcript question"); got != "why did tests hang" {
		t.Fatalf("PreferredPrompt = %q, want %q", got, "why did tests hang")
	}

	ev.WorkspacePaths = []string{"/tmp/explicit-ws"}
	if got := ev.EffectiveWorkspace("/tmp/conv-fb"); got != "/tmp/explicit-ws" {
		t.Fatalf("workspacePaths must beat cwd and convFallback: got %q", got)
	}

	ev.LastUserInput = ""
	if got := ev.PreferredPrompt("fallback question"); got != "fallback question" {
		t.Fatalf("empty LastUserInput fallback = %q", got)
	}
	if got := CleanAntigravityUserInput("<hook_context>x</hook_context> plain question"); got != "plain question" {
		t.Fatalf("CleanAntigravityUserInput plain = %q", got)
	}
	ev.WorkspacePaths = nil
	if got := ev.EffectiveWorkspace("/tmp/conv-fallback"); got != "/tmp/conv-fallback" {
		t.Fatalf("EffectiveWorkspace convFallback = %q", got)
	}
}

func TestHelpersProjectPathMapStringAndToolPredicates(t *testing.T) {
	if got := ProjectPath("/tmp/cwd", []string{"/tmp/root"}); got != "/tmp/cwd" {
		t.Fatalf("ProjectPath cwd = %q", got)
	}
	if got := ProjectPath("  ", []string{"", "/tmp/root"}); got != "/tmp/root" {
		t.Fatalf("ProjectPath roots fallback = %q", got)
	}
	if got := ProjectPath("", []string{"   "}); got != "" {
		t.Fatalf("ProjectPath blank = %q, want empty", got)
	}

	if got := MapString(nil, "a"); got != "" {
		t.Fatalf("MapString nil = %q, want empty", got)
	}
	m := map[string]any{"blank": "   ", "num": 7, "ok": "val"}
	if got := MapString(m, "blank", "num", "ok"); got != "val" {
		t.Fatalf("MapString = %q, want val", got)
	}
	if got := MapString(m, "missing", "num"); got != "" {
		t.Fatalf("MapString missing = %q, want empty", got)
	}

	if got := CopilotToolArgs(nil); got != nil {
		t.Fatalf("CopilotToolArgs nil = %#v, want nil", got)
	}
	if got := CopilotToolArgs(json.RawMessage(`"{bad`)); got != nil {
		t.Fatalf("CopilotToolArgs bad = %#v, want nil", got)
	}

	if got := FirstNonScratchSliceFromAny([]string{"/Users/alex/.claude/plans/p.md", "/tmp/a.go"}); got != "/tmp/a.go" {
		t.Fatalf("FirstNonScratchSliceFromAny([]string) = %q", got)
	}
	if got := FirstNonScratchSliceFromAny(`["/tmp/b.go"]`); got != "/tmp/b.go" {
		t.Fatalf("FirstNonScratchSliceFromAny(json) = %q", got)
	}
	if got := FirstNonScratchSliceFromAny(42); got != "" {
		t.Fatalf("FirstNonScratchSliceFromAny(int) = %q, want empty", got)
	}

	if got := StripReadPathSelectors("", `C:\repo\main.go:10-20`); got != `C:\repo\main.go` {
		t.Fatalf("StripReadPathSelectors windows drive = %q", got)
	}
	if got := StripReadPathSelectors("", ""); got != "" {
		t.Fatalf("StripReadPathSelectors empty = %q", got)
	}

	if !IsDejaMCPToolCall("mcp__deja__recall") || !IsDejaMCPToolCall("mcp__plugin-deja_deja__deja") || !IsDejaMCPToolCall("mcp__plugin_deja-vu_deja__deja") || IsDejaMCPToolCall("mcp_fs_read") || IsDejaMCPToolCall("mcp__plugin-other_fs__read") {
		t.Fatalf("IsDejaMCPToolCall mismatch")
	}
	if !IsExternalMCPCommandTool("mcp_fs_cmd") || IsExternalMCPCommandTool("mcp__deja__cmd") || IsExternalMCPCommandTool("mcp__plugin-deja_deja__cmd") || IsExternalMCPCommandTool("Bash") {
		t.Fatalf("IsExternalMCPCommandTool mismatch")
	}
	if !IsExternalMCPEditTool("mcp_fs_edit") || IsExternalMCPEditTool("mcp_fs_read") {
		t.Fatalf("IsExternalMCPEditTool mismatch")
	}
	if !IsExternalMCPReadTool("mcp_fs_read") || IsExternalMCPReadTool("Read") {
		t.Fatalf("IsExternalMCPReadTool mismatch")
	}
	if !IsReadOnlyFileTool("mcp_fs_read") {
		t.Fatalf("IsReadOnlyFileTool(mcp_fs_read) = false, want true")
	}
	if !IsCommandTool("mcp_fs_exec") {
		t.Fatalf("IsCommandTool(mcp_fs_exec) = false, want true")
	}
}

func TestExternalMCPAndProjectPathAndToolInputCWD(t *testing.T) {
	for _, tool := range []string{"mcp_fs_replace", "mcp__srv__edit_file"} {
		if !IsExternalMCPSearchReplaceTool(tool) {
			t.Fatalf("IsExternalMCPSearchReplaceTool(%q) = false, want true", tool)
		}
	}
	for _, tool := range []string{"mcp_fs_patch", "mcp__deja__recall", "Edit"} {
		if IsExternalMCPSearchReplaceTool(tool) {
			t.Fatalf("IsExternalMCPSearchReplaceTool(%q) = true, want false", tool)
		}
	}
	if !IsExternalMCPCommandTool("mcp_runner_run") || !IsExternalMCPCommandTool("mcp__box__bash") {
		t.Fatalf("IsExternalMCPCommandTool missed _run/_bash suffixes")
	}
	if !IsExternalMCPEditTool("mcp_fs_patch") || !IsExternalMCPEditTool("mcp_fs_replace") {
		t.Fatalf("IsExternalMCPEditTool missed _patch/_replace suffixes")
	}
	if !IsExternalMCPReadTool("mcp_fs_open") || !IsExternalMCPReadTool("mcp_fs_cat") {
		t.Fatalf("IsExternalMCPReadTool missed _open/_cat suffixes")
	}
	for _, tool := range []string{
		"mcp_code_locate", "mcp_code_search", "mcp_code_grep", "mcp_code_find",
		"mcp_code_inspect", "mcp_code_list", "mcp_code_query", "mcp_code_analyze",
	} {
		if !IsExternalMCPReadTool(tool) {
			t.Fatalf("IsExternalMCPReadTool(%q) = false, want true", tool)
		}
	}

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repoDir := filepath.Join(tmp, "work", "app")
	plainDir := filepath.Join(tmp, "plain")
	for _, d := range []string{home, filepath.Join(repoDir, ".git"), plainDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	env := GrokEnvelope{
		ConversationIDCamel: "conv-1",
		WorkspacePaths:      []string{" ", home, repoDir},
	}
	sid, _, ws := env.AdoptCommon("", "", "", nil)
	if sid != "conv-1" || len(ws) != 2 || ws[0] != home || ws[1] != repoDir {
		t.Fatalf("AdoptCommon = (%q, %v), want conv-1 and workspacePaths", sid, ws)
	}

	if got := ProjectPath("", []string{plainDir, repoDir}); got != repoDir {
		t.Fatalf("ProjectPath(empty cwd, roots) = %q, want %q", got, repoDir)
	}
	if got := ProjectPath(home, []string{home, repoDir}); got != repoDir {
		t.Fatalf("ProjectPath(HOME cwd, roots) = %q, want %q", got, repoDir)
	}
	if got := ProjectPath(plainDir, []string{repoDir}); got != plainDir {
		t.Fatalf("ProjectPath(explicit non-home cwd) = %q, want %q", got, plainDir)
	}
	if got := ProjectPath("", []string{" ", plainDir}); got != plainDir {
		t.Fatalf("ProjectPath(empty cwd, non-git root) = %q, want %q", got, plainDir)
	}
	if got := ProjectPath("", nil); got != "" {
		t.Fatalf("ProjectPath(empty, nil) = %q, want empty", got)
	}

	ev, ok := NormalizeToolEvent([]byte(`{"tool_name":"mcp_runner_run","cwd":` + `"` + filepath.ToSlash(plainDir) + `"` + `,"tool_input":{"command":"go test ./...","cwd":` + `"` + filepath.ToSlash(repoDir) + `"` + `}}`))
	if !ok || filepath.ToSlash(ev.CWD) != filepath.ToSlash(repoDir) {
		t.Fatalf("NormalizeToolEvent tool_input.cwd ok=%v cwd=%q, want %q", ok, ev.CWD, repoDir)
	}

	evNested, ok := NormalizeToolEvent([]byte(`{"tool_name":"mcp_runner_run","cwd":` + `"` + filepath.ToSlash(plainDir) + `"` + `,"toolArgs":{"command":"go test ./...","working_directory":` + `"` + filepath.ToSlash(repoDir) + `"` + `}}`))
	if !ok || filepath.ToSlash(evNested.CWD) != filepath.ToSlash(repoDir) {
		t.Fatalf("NormalizeToolEvent toolArgs.working_directory ok=%v cwd=%q, want %q", ok, evNested.CWD, repoDir)
	}

	webEv, ok := NormalizeToolEvent([]byte(`{"tool_name":"WebSearch","tool_input":{"query":"bullmq backoff"}}`))
	if !ok || webEv.ToolInput.Query != "bullmq backoff" || !IsWebLookupTool(webEv.ToolName) {
		t.Fatalf("WebSearch normalize = (%+v, ok=%v)", webEv.ToolInput, ok)
	}
	fetchEv, ok := NormalizeToolEvent([]byte(`{"tool_name":"mcp__web__fetch","toolArgs":{"uri":"https://example.org/docs/pg-boss","q":"pg-boss"}}`))
	if !ok || fetchEv.ToolInput.URL != "https://example.org/docs/pg-boss" || fetchEv.ToolInput.Query != "pg-boss" || !IsWebLookupTool(fetchEv.ToolName) {
		t.Fatalf("WebFetch nested normalize = (%+v, ok=%v)", fetchEv.ToolInput, ok)
	}
}
