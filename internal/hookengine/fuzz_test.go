package hookengine

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

type chunkedReader struct {
	data  []byte
	pos   int
	sizes []byte
	idx   int
	stop  chan struct{}
}

func (r *chunkedReader) Read(dst []byte) (int, error) {
	if r.pos >= len(r.data) {
		if r.stop != nil {
			<-r.stop
		}
		return 0, io.EOF
	}
	size := 1
	if len(r.sizes) > 0 {
		size = int(r.sizes[r.idx%len(r.sizes)]%64) + 1
		r.idx++
	}
	if size > len(dst) {
		size = len(dst)
	}
	rem := len(r.data) - r.pos
	if size > rem {
		size = rem
	}
	n := copy(dst[:size], r.data[r.pos:r.pos+size])
	r.pos += n
	return n, nil
}

func expectedBounded(input []byte) []byte {
	if len(input) > 1<<20 {
		input = input[:1<<20]
	}
	return bytes.TrimPrefix(input, utf8BOM)
}

func assertHeldPayloadMatches(t *testing.T, stream, want []byte, sizes []byte) {
	t.Helper()
	stop := make(chan struct{})
	defer close(stop)
	got := ReadPayload(&chunkedReader{data: stream, sizes: sizes, stop: stop}, 2*time.Second)
	if !bytes.Equal(got, want) {
		t.Fatalf("ReadPayload held pipe mismatch (sizes=%v): got %q, want %q", sizes, got, want)
	}
}

func FuzzReadBoundedChunking(f *testing.F) {
	f.Add([]byte(`{"prompt":"hello"}`), []byte{0})
	f.Add(append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"prompt":"hello"}`)...), []byte{0})
	f.Add(append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"prompt":"hello"}`)...), []byte{1})
	f.Add(append([]byte{0xEF, 0xBB, 0xBF, 0xEF, 0xBB, 0xBF}, []byte(`{"prompt":"double-bom"}`)...), []byte{0})
	f.Add(append([]byte{0xEF, 0xBB, 0xBF, 0xEF, 0xBB, 0xBF}, []byte(`{"prompt":"double-bom"}`)...), []byte{1, 2})
	f.Add(append([]byte{0xEF, 0xBB, 0xBF}, append([]byte(`{"text":"`), 0xEF, 0xBB, 0xBF, '"', '}')...), []byte{0, 1, 3})
	f.Add([]byte{0xEF, 0xBB, '{', '}'}, []byte{0})
	f.Add([]byte{0xEF, 0xBB}, []byte{0})
	f.Add([]byte{0xEF, 0xBB, 0xBF}, []byte{1})
	f.Add([]byte{}, []byte{})
	f.Add(append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"big":"`+strings.Repeat("a", 33<<10)+`"}`)...), []byte{0, 63})

	f.Fuzz(func(t *testing.T, payload, chunkPlan []byte) {
		if len(payload) > 64<<10 {
			return
		}

		checkChunked := func(input []byte) {
			want := expectedBounded(input)
			whole := ReadBounded(bytes.NewReader(input), 2*time.Second, false)
			if !bytes.Equal(whole, want) {
				t.Fatalf("whole ReadBounded mismatch: got %q, want %q", whole, want)
			}

			chunked := ReadBounded(&chunkedReader{data: input, sizes: chunkPlan}, 2*time.Second, false)
			if !bytes.Equal(chunked, whole) {
				t.Fatalf("chunked ReadBounded mismatch: got %q, want %q", chunked, whole)
			}

			if len(input) <= 4096 {
				oneByte := ReadBounded(&chunkedReader{data: input, sizes: []byte{0}}, 2*time.Second, false)
				if !bytes.Equal(oneByte, whole) {
					t.Fatalf("1-byte chunked ReadBounded mismatch: got %q, want %q", oneByte, whole)
				}
				twoByte := ReadBounded(&chunkedReader{data: input, sizes: []byte{1}}, 2*time.Second, false)
				if !bytes.Equal(twoByte, whole) {
					t.Fatalf("2-byte chunked ReadBounded mismatch: got %q, want %q", twoByte, whole)
				}
			}

			early := ReadPayload(&chunkedReader{data: input, sizes: chunkPlan}, 2*time.Second)
			if !bytes.HasPrefix(want, early) {
				t.Fatalf("ReadPayload returned non-prefix of expected output: got %q, want prefix of %q", early, want)
			}
		}

		checkChunked(payload)
		withBOM := make([]byte, len(utf8BOM)+len(payload))
		copy(withBOM, utf8BOM)
		copy(withBOM[len(utf8BOM):], payload)
		checkChunked(withBOM)

		if len(payload) <= 4096 {
			wrapped, err := json.Marshal(struct {
				P string `json:"p"`
			}{P: string(payload)})
			if err != nil {
				t.Fatal(err)
			}
			assertHeldPayloadMatches(t, wrapped, wrapped, chunkPlan)
			wrappedWithBOM := make([]byte, len(utf8BOM)+len(wrapped))
			copy(wrappedWithBOM, utf8BOM)
			copy(wrappedWithBOM[len(utf8BOM):], wrapped)
			assertHeldPayloadMatches(t, wrappedWithBOM, wrapped, []byte{0})
			assertHeldPayloadMatches(t, wrappedWithBOM, wrapped, []byte{1})
		}
	})
}

func FuzzNormalizeHookEvents(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("   \t\r\n "))
	f.Add([]byte(`{bad json`))
	f.Add([]byte("\xef\xbb\xbf{}"))
	f.Add([]byte(`null`))
	f.Add([]byte(`12345`))
	f.Add([]byte(`"hello <hook_context>secret</hook_context> world"`))
	f.Add([]byte(`[{"type":"text","text":"first <deja-recall>old</deja-recall>"},{"type":"image","text":""},{"type":"text","text":"second &lt;hook_context&gt;noise&lt;/hook_context&gt;"},{"type":"text","text":"<deja-recall>unclosed"}]`))
	f.Add([]byte(`{"session_id":"s1","conversation_id":"c1","workspace_roots":["/tmp/repo"],"prompt":"check &lt;deja-recall&gt;stale&lt;/deja-recall&gt; builds"}`))
	f.Add([]byte(`{"sessionId":"grok-s","conversationId":"conv-2","transcriptPath":"/tmp/t.jsonl","workspaceRoot":"","workspacePaths":["  ","/tmp/ws"],"prompt":[{"type":"text","text":"<hook_context>p</hook_context>\nfix bug"}]}`))
	f.Add([]byte(`{"sessionId":"s-grok","toolName":"shell_command","toolInput":{"command":"go test","args":["./internal/hookengine","-count=1"]}}`))
	f.Add([]byte(`{"llm_tool_name":"edit_file","tool_input":{"path":"\"file:///tmp/my%20repo/app.go\"","Target":"oldA","Replacement":"newB"}}`))
	f.Add([]byte(`{"tool_name":"apply_patch","toolArgs":"{\"paths\":[\"/Users/alex/.claude/plans/x.md\",\"/tmp/real.go\"],\"edits\":[{\"oldText\":\"foo\",\"newText\":\"bar\"}],\"cwd\":\"/tmp/ws\"}"}`))
	f.Add([]byte(`{"tool_name":"read_file","tool_input":{"path":"internal/hookengine/payload.go:1-20:raw"}}`))
	f.Add([]byte(`{"file_path":"/tmp/b.go","edits":[{"oldText":"x","newText":"y"}]}`))
	f.Add([]byte(`"{\"command\":\"go vet ./...\",\"paths\":[\"/tmp/a.go\"]}"`))

	f.Fuzz(func(t *testing.T, payload []byte) {
		if len(payload) > 128<<10 {
			return
		}

		orig := bytes.Clone(payload)

		pe1, pok1 := NormalizePromptEvent(payload)
		pe2, pok2 := NormalizePromptEvent(orig)
		if pok1 != pok2 || !reflect.DeepEqual(pe1, pe2) {
			t.Fatalf("NormalizePromptEvent nondeterministic: (%v, %+v) vs (%v, %+v)", pok1, pe1, pok2, pe2)
		}
		if len(bytes.TrimSpace(payload)) == 0 && pok1 {
			t.Fatalf("NormalizePromptEvent accepted blank payload %q", payload)
		}

		te1, tok1 := NormalizeToolEvent(payload)
		te2, tok2 := NormalizeToolEvent(orig)
		if tok1 != tok2 || !reflect.DeepEqual(te1, te2) {
			t.Fatalf("NormalizeToolEvent nondeterministic: (%v, %+v) vs (%v, %+v)", tok1, te1, tok2, te2)
		}
		if len(bytes.TrimSpace(payload)) == 0 && tok1 {
			t.Fatalf("NormalizeToolEvent accepted blank payload %q", payload)
		}

		args1 := CopilotToolArgs(json.RawMessage(payload))
		args2 := CopilotToolArgs(json.RawMessage(orig))
		if !reflect.DeepEqual(args1, args2) {
			t.Fatalf("CopilotToolArgs nondeterministic: %#v vs %#v", args1, args2)
		}

		dp1 := DecodePromptText(json.RawMessage(payload))
		dp2 := DecodePromptText(json.RawMessage(orig))
		if dp1 != dp2 {
			t.Fatalf("DecodePromptText nondeterministic: %q vs %q", dp1, dp2)
		}

		if !bytes.Equal(payload, orig) {
			t.Fatalf("fuzz target mutated input payload")
		}
	})
}
