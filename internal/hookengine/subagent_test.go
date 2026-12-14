package hookengine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestIsSubagentTranscriptPath(t *testing.T) {
	tmp := t.TempDir()
	agRoot := filepath.Join(tmp, "antigravity")
	parentSubDir := filepath.Join(agRoot, "brain", "parent-1", ".system_generated", "subagents")
	childLogsDir := filepath.Join(agRoot, "brain", "child-1", ".system_generated", "logs")
	if err := os.MkdirAll(parentSubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(childLogsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentSubDir, "child-1.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	agChildPath := filepath.Join(childLogsDir, "transcript.jsonl")
	if err := os.WriteFile(agChildPath, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}

	primeChildPath := filepath.Join(sources.PrimeArtifactsRoot(), "sess-1", "sub-1", "run.jsonl")

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "empty", path: "", want: false},
		{name: "whitespace", path: "   \t\n ", want: false},
		{name: "normal_claude_parent", path: "/Users/alex/.claude/projects/repo/main.jsonl", want: false},
		{name: "claude_subagents_dir", path: "/Users/alex/.claude/projects/repo/subagents/agent-1.jsonl", want: true},
		{name: "nested_subagents_segment", path: "/Users/alex/work/subagents/worker.json", want: true},
		{name: "uppercase_subagents_segment", path: "/Users/alex/work/SUBAGENTS/run.log", want: true},
		{name: "agent_prefix_jsonl", path: "/tmp/agent-123.jsonl", want: true},
		{name: "kimi_subagent", path: "/Users/alex/.kimi/sessions/repo/agents/researcher/wire.jsonl", want: true},
		{name: "muse_subagent", path: "/Users/alex/.muse/sessions/s1/subagent/child-1/session.jsonl", want: true},
		{name: "prime_child", path: primeChildPath, want: true},
		{name: "antigravity_subagent", path: agChildPath, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSubagentTranscriptPath(tc.path); got != tc.want {
				t.Errorf("IsSubagentTranscriptPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}

	if !IsSpawnedReaderSessionID("task:abc") {
		t.Errorf("IsSpawnedReaderSessionID(\"task:abc\") = false, want true")
	}
	if IsSpawnedReaderSessionID("parent-1") {
		t.Errorf("IsSpawnedReaderSessionID(\"parent-1\") = true, want false")
	}
}

func TestIsSubagentPromptSession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	cs := NewCoordStore(dir)
	tx, release := cs.Lock()
	st := tx.Load()
	child := st.EnsureSession("child-coord", 1700000000)
	child.ParentID = "parent-1"
	parent := st.EnsureSession("parent-1", 1700000000)
	parent.ParentID = ""
	tx.Save(st)
	release()

	cases := []struct {
		name string
		dir  string
		q    SubagentSessionQuery
		want bool
	}{
		{
			name: "parent_session_id",
			dir:  dir,
			q:    SubagentSessionQuery{SessionID: "s-1", ParentSessionID: "parent-1"},
			want: true,
		},
		{
			name: "task_reader_prefix",
			dir:  dir,
			q:    SubagentSessionQuery{SessionID: "task:xyz"},
			want: true,
		},
		{
			name: "subagent_transcript_path",
			dir:  dir,
			q:    SubagentSessionQuery{SessionID: "s-2", TranscriptPath: "/Users/alex/.claude/projects/repo/subagents/agent-1.jsonl"},
			want: true,
		},
		{
			name: "coord_parent_id",
			dir:  dir,
			q:    SubagentSessionQuery{SessionID: "child-coord"},
			want: true,
		},
		{
			name: "normal_parent_session",
			dir:  dir,
			q:    SubagentSessionQuery{SessionID: "parent-1", TranscriptPath: "/Users/alex/.claude/projects/repo/main.jsonl", Harness: "claude"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSubagentPromptSession(tc.dir, tc.q); got != tc.want {
				t.Errorf("IsSubagentPromptSession(%+v) = %v, want %v", tc.q, got, tc.want)
			}
		})
	}
}

func TestIsSubagentOrProbePrompt(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{name: "empty", text: "", want: true},
		{name: "whitespace", text: "   \n\t ", want: true},
		{name: "system_message_tag", text: "<system_message>internal ping</system_message>", want: true},
		{name: "deja_recall_tag", text: "<deja-recall>prior context</deja-recall>", want: true},
		{name: "task_notification_tag", text: "<task-notification>child finished</task-notification>", want: true},
		{name: "plan_review_due", text: "[plan review due] report status", want: true},
		{name: "cron_marker", text: "[cron:daily] check build", want: true},
		{name: "role_prefix_you_are", text: "You are a code reviewer auditing this patch.", want: true},
		{name: "task_prefix_your_task", text: "Your task is to inspect internal/store.", want: true},
		{name: "subagent_brief_prefix", text: "Subagent brief: verify WAL checkpointing", want: true},
		{name: "probe_prefix", text: "Probe: echo readiness", want: true},
		{name: "return_only_json", text: "Check tests and return only JSON with exit codes.", want: true},
		{name: "do_not_edit_files", text: "Inspect auth.go and do not edit any files.", want: true},
		{name: "read_only_audit", text: "Perform a read-only audit of the migration.", want: true},
		{name: "human_rule_test", text: "always run go test ./... before finishing", want: false},
		{name: "human_rule_retry", text: "never add retry loops to auth client", want: false},
		{name: "human_question", text: "Why did WAL checkpoint stall on Linux?", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSubagentOrProbePrompt(tc.text); got != tc.want {
				t.Errorf("IsSubagentOrProbePrompt(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestIsSubagentPromptSessionIndexAndTranscriptHead(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(tmp, "policy.json"))

	claudeProj := filepath.Join(tmp, ".claude", "projects", "-Users-alex-proj")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, ".claude", "projects"))

	writeLine := func(path, sid string, sidechain bool) {
		t.Helper()
		flag := "false"
		idFields := `"sessionId":"` + sid + `"`
		if sidechain {
			flag = "true"
			idFields = `"sessionId":"parent-sess","agentId":"` + sid + `"`
		}
		data := `{"type":"user",` + idFields + `,"cwd":"/Users/alex/proj","isSidechain":` + flag + `,"timestamp":"2026-11-10T10:00:00Z","message":{"role":"user","content":"inspect module"}}` + "\n" +
			`{"type":"assistant",` + idFields + `,"cwd":"/Users/alex/proj","isSidechain":` + flag + `,"timestamp":"2026-11-10T10:01:00Z","message":{"role":"assistant","content":"checked module"}}` + "\n"
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sidechainPath := filepath.Join(claudeProj, "sidechain-meta.jsonl")
	writeLine(sidechainPath, "sidechain-meta", true)
	diskPath := filepath.Join(claudeProj, "disk-spawn.jsonl")
	writeLine(diskPath, "disk-spawn", false)

	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "claude", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	// Overwrite disk-spawn on disk after indexing so TranscriptHead observes isSidechain=true.
	writeLine(diskPath, "disk-spawn", true)

	if IsSubagentPromptSession(dir, SubagentSessionQuery{SessionID: "   "}) {
		t.Fatal("blank SessionID unexpectedly reported as subagent")
	}
	if !IsSubagentPromptSession(dir, SubagentSessionQuery{Harness: "claude", SessionID: "sidechain-meta"}) {
		t.Fatal("expected indexed spawned session metadata to report true")
	}
	if !IsSubagentPromptSession(dir, SubagentSessionQuery{Harness: "claude", SessionID: "disk-spawn"}) {
		t.Fatal("expected TranscriptHead fallback via resolved meta.Path to report true")
	}
}
