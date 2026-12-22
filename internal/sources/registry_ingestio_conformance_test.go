package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

type ingestioKindSpec struct {
	setup            func(t *testing.T, tmp string) (root, rel, upperRel string)
	dsnOnly          bool
	dsnValue         string
	rootlessByDesign bool
}

// knownSiblingPrefixGaps records FileKinds whose Match predicate currently
// accepts a sibling directory sharing the root prefix (e.g. <root>-alt/).
// Self-pruning: if a reader is migrated to ingestio.UnderRoot and stops
// matching the sibling path, TestRegistryIngestioConformance fails until its
// entry is removed here (#6842).
var knownSiblingPrefixGaps = map[string]bool{
	"claude/claude-mem": true,
	"deepseek/deepseek": true,
	"prime/prime":       true,
	"zcode/zcode":       true,
}

// knownCaseExtGaps records wildcard-extension FileKinds whose Match predicate
// currently rejects an uppercase extension variant (e.g. .JSONL instead of
// .jsonl). Self-pruning: remove each entry as the reader moves to
// ingestio.HasExt (#6842).
var knownCaseExtGaps = map[string]bool{
	"codebuddy/codebuddy":       true,
	"codewhale/codewhale":       true,
	"codex/codex":               true,
	"commandcode/commandcode":   true,
	"copilot-chat/copilot-chat": true,
	"jetbrains/jetbrains":       true,
	"kiro/kiro-cli":             true,
	"openclaw/openclaw":         true,
	"prime/prime":               true,
	"reasonix/reasonix":         true,
	"trae/trae":                 true,
	"windsurf/windsurf":         true,
	"zcode/zcode":               true,
}

func ingestioKindKey(h Harness, k FileKind) string {
	dup := 0
	for _, other := range h.Kinds {
		if other.Name == k.Name {
			dup++
		}
	}
	if dup > 1 && k.IsDBBacked() {
		return h.Name + "/" + k.Name + "#db"
	}
	return h.Name + "/" + k.Name
}

func isolateIngestioConformanceEnv(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(tmp, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg-data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "xdg-state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "xdg-cache"))
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(name, "DEJA_") {
			t.Setenv(name, "")
		}
	}
	for _, name := range []string{
		"ANTE_HOME",
		"CLAUDE_CONFIG_DIR",
		"CLAW_CONFIG_HOME",
		"CODEARTS_HOME",
		"CODEX_HOME",
		"DSH_HOME",
		"FREEHAND_HOME",
		"GOOSE_PATH_ROOT",
		"GROK_HOME",
		"HERMES_HOME",
		"KIMCHI_CODING_AGENT_DIR",
		"KIRO_HOME",
		"MIMOCODE_DB",
		"MIMOCODE_HOME",
		"OMNIGENT_DATA_DIR",
		"OPENCODE_DB",
		"PRIME_AGENT_CODING_AGENT_DIR",
		"PRIME_AGENT_CODING_AGENT_SESSION_DIR",
		"PRIME_AGENT_SESSION_DIR",
		"ZCODE_HOME",
	} {
		t.Setenv(name, "")
	}
	return tmp
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func ingestioConformanceSpecs() map[string]ingestioKindSpec {
	return map[string]ingestioKindSpec{
		"claude/claude-history": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "claude-hist")
				rel := "history.jsonl"
				t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude-projects"))
				t.Setenv("DEJA_CLAUDE_HISTORY_FILE", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"claude/claude-mem": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "claude-mem")
				rel := "claude-mem.db"
				t.Setenv("DEJA_CLAUDE_MEM_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"claude/claude-memory": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "claude-projects")
				t.Setenv("DEJA_CLAUDE_ROOT", root)
				return root, filepath.Join("proj", "memory", "notes.md"), filepath.Join("proj", "memory", "notes.MD")
			},
		},
		"claude/claude": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "claude-projects")
				t.Setenv("DEJA_CLAUDE_ROOT", root)
				return root, filepath.Join("proj", "s.jsonl"), filepath.Join("proj", "s.JSONL")
			},
		},
		"codearts/codearts": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "codearts")
				t.Setenv("DEJA_CODEARTS_ROOT", root)
				return root, filepath.Join("bucket", "sess", "history.jsonl"), ""
			},
		},
		"doubao/doubao": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "doubao")
				t.Setenv("DEJA_DOUBAO_ROOT", root)
				dbDir := "chrome_doubao-chat_0.indexeddb.leveldb"
				return root, filepath.Join(dbDir, "000003.log"), filepath.Join(dbDir, "000003.LOG")
			},
		},
		"codex/codex-history": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "codex")
				t.Setenv("DEJA_CODEX_ROOT", root)
				t.Setenv("DEJA_XCODE_CODEX_ROOT", filepath.Join(tmp, "xcode-codex"))
				return root, "history.jsonl", ""
			},
		},
		"codex/codex": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "codex")
				t.Setenv("DEJA_CODEX_ROOT", root)
				t.Setenv("DEJA_XCODE_CODEX_ROOT", filepath.Join(tmp, "xcode-codex"))
				return root,
					filepath.Join("sessions", "rollout-2026-01-01T00-00-00-demo.jsonl"),
					filepath.Join("sessions", "rollout-2026-01-01T00-00-00-demo.JSONL")
			},
		},
		"trae/trae-history": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "trae")
				t.Setenv("DEJA_TRAE_ROOT", root)
				return root, "history.jsonl", ""
			},
		},
		"trae/trae": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "trae")
				t.Setenv("DEJA_TRAE_ROOT", root)
				return root,
					filepath.Join("sessions", "rollout-2026-01-01T00-00-00-demo.jsonl"),
					filepath.Join("sessions", "rollout-2026-01-01T00-00-00-demo.JSONL")
			},
		},
		"opencode/opencode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "opencode")
				rel := "opencode.db"
				t.Setenv("DEJA_OPENCODE_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"opencode/opencode-diff": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "opencode-diffs")
				t.Setenv("DEJA_OPENCODE_DIFFS", root)
				return root, "ses_1.json", "ses_1.JSON"
			},
		},
		"mcode/mcode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "mcode")
				t.Setenv("DEJA_MCODE_ROOT", root)
				return root, filepath.Join("2026", "01", "01", "sess1", "messages.jsonl"), ""
			},
		},
		"aider/aider": {
			rootlessByDesign: true,
		},
		"amp/amp": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "amp")
				t.Setenv("DEJA_AMP_ROOT", root)
				return root, filepath.Join("threads", "t1.json"), filepath.Join("threads", "t1.JSON")
			},
		},
		"gemini/gemini": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "gemini")
				t.Setenv("DEJA_GEMINI_ROOT", root)
				return filepath.Join(root, "tmp"),
					filepath.Join("proj", "chats", "s1.json"),
					filepath.Join("proj", "chats", "s1.JSONL")
			},
		},
		"cursor/cursor-db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "cursor-user")
				t.Setenv("DEJA_CURSOR_ROOT", root)
				return root, filepath.Join("globalStorage", "state.vscdb"), ""
			},
		},
		"cursor/cursor": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "cursor-cli")
				t.Setenv("DEJA_CURSOR_CLI_ROOT", root)
				return filepath.Join(root, "projects"),
					filepath.Join("proj", "agent-transcripts", "s1.jsonl"),
					filepath.Join("proj", "agent-transcripts", "s1.JSONL")
			},
		},
		"antigravity/antigravity": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "antigravity")
				t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)
				return root, filepath.Join("conv", "transcript.jsonl"), ""
			},
		},
		"grok/grok": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "grok")
				t.Setenv("DEJA_GROK_ROOT", root)
				return filepath.Join(root, "sessions"), filepath.Join("s1", "updates.jsonl"), ""
			},
		},
		"grok/grok#db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "grok-db")
				rel := "grok.db"
				t.Setenv("DEJA_GROK_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"hermes/hermes": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "hermes")
				t.Setenv("DEJA_HERMES_HOME", root)
				t.Setenv("HERMES_HOME", root)
				return filepath.Join(root, "profiles"), filepath.Join("work", "state.db"), ""
			},
		},
		"hermes/hermes-pg": {
			dsnOnly:  true,
			dsnValue: "hermes-pg:env",
		},
		"goose/goose-jsonl": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "goose")
				t.Setenv("DEJA_GOOSE_ROOT", root)
				return filepath.Join(root, "sessions"), "s1.jsonl", "s1.JSONL"
			},
		},
		"goose/goose-db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "goose-db")
				rel := "sessions.db"
				t.Setenv("DEJA_GOOSE_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"qwen/qwen": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "qwen")
				t.Setenv("DEJA_QWEN_ROOT", root)
				return filepath.Join(root, "projects"),
					filepath.Join("proj", "chats", "s1.jsonl"),
					filepath.Join("proj", "chats", "s1.JSONL")
			},
		},
		"gigacode/gigacode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "gigacode")
				t.Setenv("DEJA_GIGACODE_ROOT", root)
				return filepath.Join(root, "projects"),
					filepath.Join("proj", "chats", "s1.jsonl"),
					filepath.Join("proj", "chats", "s1.JSONL")
			},
		},
		"qoder/qoder": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "qoder")
				t.Setenv("DEJA_QODER_ROOT", root)
				return filepath.Join(root, "projects"),
					filepath.Join("proj", "s1.jsonl"),
					filepath.Join("proj", "s1.JSONL")
			},
		},
		"kimi/kimi": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kimi")
				t.Setenv("DEJA_KIMI_ROOT", root)
				return filepath.Join(root, "sessions"), filepath.Join("s1", "wire.jsonl"), ""
			},
		},
		"cline/cline-sdk": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "cline-sdk")
				t.Setenv("DEJA_CLINE_ROOT", root)
				return ClineSessionsDir(), "t1.messages.json", "t1.MESSAGES.JSON"
			},
		},
		"cline/cline-vscode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "cline-vscode")
				t.Setenv("DEJA_CLINE_ROOTS", root)
				return root, filepath.Join("tasks", "t1", "api_conversation_history.json"), ""
			},
		},
		"cherrystudio/cherrystudio": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "cherrystudio")
				t.Setenv("DEJA_CHERRYSTUDIO_ROOTS", root)
				return root, filepath.Join("projects", "p1", "s1.jsonl"), filepath.Join("projects", "p1", "s1.JSONL")
			},
		},
		"cherrystudio/cherrystudio-pi": {
			setup: func(t *testing.T, _ string) (string, string, string) {
				t.Helper()
				root := filepath.Join(cherryStudioDefaultDir(), "Data", "Agents", ".pi", "sessions")
				mustMkdir(t, root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"cherrystudio/cherrystudio-dsh": {
			setup: func(t *testing.T, _ string) (string, string, string) {
				t.Helper()
				root := filepath.Join(cherryStudioDefaultDir(), "Data", "Agents", ".dsh", "sessions")
				mustMkdir(t, root)
				return root, filepath.Join("s1", "session.jsonl"), ""
			},
		},
		"senpi/senpi": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "senpi")
				t.Setenv("DEJA_SENPI_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"gjc/gjc": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "gjc")
				t.Setenv("DEJA_GJC_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"kimchi/kimchi": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kimchi")
				t.Setenv("DEJA_KIMCHI_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"clawcode/clawcode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "clawcode")
				t.Setenv("DEJA_CLAWCODE_ROOT", root)
				return root, "s1.jsonl", "s1.JSONL"
			},
		},
		"commandcode/commandcode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "commandcode")
				t.Setenv("DEJA_COMMANDCODE_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"zcode/zcode": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "zcode")
				t.Setenv("DEJA_ZCODE_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"zcode/zcode-db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "zcode-db")
				rel := "db.sqlite"
				t.Setenv("DEJA_ZCODE_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"zcode/zcode-legacy": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "zcode-legacy")
				t.Setenv("DEJA_ZCODE_LEGACY_ROOT", root)
				return root, filepath.Join("ws1", "task1.json"), filepath.Join("ws1", "task1.JSON")
			},
		},
		"kiro/kiro-cli": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kiro")
				t.Setenv("DEJA_KIRO_ROOT", root)
				return filepath.Join(root, "cli"), "s1.jsonl", "s1.JSONL"
			},
		},
		"kiro/kiro-ide": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kiro")
				t.Setenv("DEJA_KIRO_ROOT", root)
				return root, filepath.Join("ws1", "sess_0001", "messages.jsonl"), ""
			},
		},
		"kiro/kiro-db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kiro-db")
				rel := "data.sqlite3"
				t.Setenv("DEJA_KIRO_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"kilocode/kilocode-task": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kilo")
				t.Setenv("DEJA_KILO_ROOTS", root)
				return root, filepath.Join("tasks", "t1", "api_conversation_history.json"), ""
			},
		},
		"kilocode/kilocode-db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "kilo-db")
				rel := "kilo.db"
				t.Setenv("DEJA_KILO_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"roo/roo": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "roo")
				t.Setenv("DEJA_ROO_ROOTS", root)
				return root, filepath.Join("tasks", "t1", "api_conversation_history.json"), ""
			},
		},
		"crush/crush": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				cfgRoot := filepath.Join(tmp, "crush")
				dataRoot := filepath.Join(tmp, "crush-data")
				t.Setenv("DEJA_CRUSH_ROOT", cfgRoot)
				mustWriteFile(t, filepath.Join(dataRoot, "crush.db"), []byte("sqlite-stub"))
				reg, err := json.Marshal(map[string]any{
					"projects": []map[string]string{{"data_dir": dataRoot}},
				})
				if err != nil {
					t.Fatal(err)
				}
				mustWriteFile(t, filepath.Join(cfgRoot, "projects.json"), reg)
				return dataRoot, "crush.db", ""
			},
		},
		"continue/continue": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "continue")
				t.Setenv("DEJA_CONTINUE_ROOT", root)
				return filepath.Join(root, "sessions"), "s1.json", "s1.JSON"
			},
		},
		"pi/pi": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "pi")
				t.Setenv("DEJA_PI_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"prime/prime": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "prime")
				t.Setenv("DEJA_PRIME_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"omp/omp": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "omp")
				t.Setenv("DEJA_OMP_ROOT", root)
				return root, filepath.Join("p1", "s1.jsonl"), filepath.Join("p1", "s1.JSONL")
			},
		},
		"openclaw/openclaw": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "openclaw")
				t.Setenv("DEJA_OPENCLAW_ROOT", root)
				return root, filepath.Join("main", "sessions", "s1.jsonl"), filepath.Join("main", "sessions", "s1.JSONL")
			},
		},
		"openclaw/openclaw-db": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "openclaw")
				t.Setenv("DEJA_OPENCLAW_ROOT", root)
				return root, filepath.Join("agents", "main", "openclaw-agent.sqlite"), ""
			},
		},
		"copilot/copilot": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "copilot")
				t.Setenv("DEJA_COPILOT_ROOT", root)
				return root, filepath.Join("session-state", "s1", "events.jsonl"), ""
			},
		},
		"copilot-chat/copilot-chat": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "copilot-chat")
				t.Setenv("DEJA_COPILOT_CHAT_ROOTS", root)
				return root, filepath.Join("chatSessions", "s1.json"), filepath.Join("chatSessions", "s1.JSON")
			},
		},
		"codewhale/codewhale": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "codewhale")
				t.Setenv("DEJA_CODEWHALE_ROOT", root)
				return root, "s1.json", "s1.JSON"
			},
		},
		"codebuddy/codebuddy": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "codebuddy")
				t.Setenv("DEJA_CODEBUDDY_ROOTS", root)
				return root, filepath.Join("proj", "s1.jsonl"), filepath.Join("proj", "s1.JSONL")
			},
		},
		"codebuddy/codebuddy-ide4": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "codebuddy-ide4", "history")
				t.Setenv("DEJA_CODEBUDDY_LEGACY_ROOTS", root)
				return root, filepath.Join("ws1", "conv1", "index.json"), ""
			},
		},
		"reasonix/reasonix": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "reasonix")
				t.Setenv("DEJA_REASONIX_ROOT", root)
				mustMkdir(t, filepath.Join(root, "sessions"))
				return filepath.Join(root, "sessions"), "s1.jsonl", "s1.JSONL"
			},
		},
		"muse/muse": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "muse")
				t.Setenv("DEJA_MUSE_ROOTS", root)
				return root, filepath.Join("s1", museLogName), ""
			},
		},
		"deepseek/deepseek": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "deepseek")
				t.Setenv("DEJA_DEEPSEEK_ROOT", root)
				return root, filepath.Join("s1", "session.jsonl"), ""
			},
		},
		"zed/zed": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "zed")
				rel := "threads.db"
				t.Setenv("DEJA_ZED_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"devin/devin": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "devin")
				rel := "sessions.db"
				t.Setenv("DEJA_DEVIN_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"junie/junie": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "junie")
				t.Setenv("DEJA_JUNIE_ROOT", root)
				return root, filepath.Join("s1", "events.jsonl"), ""
			},
		},
		"jetbrains/jetbrains": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "jetbrains")
				t.Setenv("DEJA_JETBRAINS_ROOT", root)
				return root, filepath.Join("GoLand2026.1", "workspace", "demo.xml"), filepath.Join("GoLand2026.1", "workspace", "demo.XML")
			},
		},
		"windsurf/windsurf": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "windsurf")
				t.Setenv("DEJA_WINDSURF_ROOT", root)
				return filepath.Join(root, "cascade"), "conv1.pb", "conv1.PB"
			},
		},
		"mimo/mimo": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "mimo")
				rel := "mimocode.db"
				t.Setenv("DEJA_MIMO_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"teleagent/teleagent": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "teleagent")
				t.Setenv("DEJA_TELEAGENT_ROOT", root)
				return TeleAgentUsersDir(), filepath.Join("acct", "teleagent.db"), ""
			},
		},
		"omnigent/omnigent": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "omnigent")
				rel := "chat.db"
				t.Setenv("DEJA_OMNIGENT_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"orca/orca": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "orca")
				rel := "agent-session-journal.db"
				t.Setenv("DEJA_ORCA_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"zenflow/zenflow": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "zenflow")
				rel := "db.sqlite"
				t.Setenv("DEJA_ZENFLOW_DB", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
		"ante/ante": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "ante")
				t.Setenv("DEJA_ANTE_ROOT", root)
				return root, filepath.Join("s1", "events.jsonl"), ""
			},
		},
		"freehand/freehand": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "freehand")
				t.Setenv("DEJA_FREEHAND_ROOT", root)
				return root, filepath.Join("s1", "transcript.json"), ""
			},
		},
		"deja/deja": {
			setup: func(t *testing.T, tmp string) (string, string, string) {
				t.Helper()
				root := filepath.Join(tmp, "deja")
				rel := "notes.jsonl"
				t.Setenv("DEJA_NOTES_FILE", filepath.Join(root, rel))
				return root, rel, ""
			},
		},
	}
}

func TestRegistryIngestioConformance(t *testing.T) {
	harnesses := allHarnesses()
	specs := ingestioConformanceSpecs()

	type kindEntry struct {
		key  string
		kind FileKind
	}
	var allKinds []kindEntry
	registered := make(map[string]bool)
	for _, h := range harnesses {
		for _, k := range h.Kinds {
			key := ingestioKindKey(h, k)
			allKinds = append(allKinds, kindEntry{key: key, kind: k})
			registered[key] = true
		}
	}

	t.Run("all_55_harnesses_and_every_filekind_covered", func(t *testing.T) {
		if len(harnesses) < 55 {
			t.Fatalf("expected at least 55 registered harnesses, got %d", len(harnesses))
		}
		for _, entry := range allKinds {
			if _, ok := specs[entry.key]; !ok {
				t.Errorf("missing ingestio conformance spec for %q", entry.key)
			}
			if entry.kind.Match == nil {
				t.Errorf("FileKind %q has nil Match predicate", entry.key)
			}
		}
		for key := range specs {
			if !registered[key] {
				t.Errorf("extra ingestio conformance spec %q not present in allHarnesses()", key)
			}
		}
		for key := range knownSiblingPrefixGaps {
			if !registered[key] {
				t.Errorf("stale knownSiblingPrefixGaps entry %q not present in allHarnesses()", key)
			}
		}
		for key := range knownCaseExtGaps {
			if !registered[key] {
				t.Errorf("stale knownCaseExtGaps entry %q not present in allHarnesses()", key)
			}
		}
	})

	t.Run("match_sibling_prefix_and_extension_case", func(t *testing.T) {
		var siblingFails []string
		var caseExtFails []string
		for _, entry := range allKinds {
			spec, ok := specs[entry.key]
			if !ok || entry.kind.Match == nil {
				continue
			}
			t.Run(entry.key, func(t *testing.T) {
				tmp := isolateIngestioConformanceEnv(t)
				k := entry.kind
				if spec.dsnOnly {
					if !k.Match(spec.dsnValue) {
						t.Errorf("%s: Match(%q) = false, want true", entry.key, spec.dsnValue)
					}
					nonDSN := filepath.Join(tmp, "hermes-pg", "state.db")
					if k.Match(nonDSN) {
						t.Errorf("%s: Match(%q) = true, want false", entry.key, nonDSN)
					}
					return
				}
				if spec.rootlessByDesign {
					valid := filepath.Join(tmp, "repo", ".aider.chat.history.md")
					other := filepath.Join(tmp, "repo", "other.md")
					if !k.Match(valid) {
						t.Errorf("%s: Match(%q) = false, want true", entry.key, valid)
					}
					if k.Match(other) {
						t.Errorf("%s: Match(%q) = true, want false", entry.key, other)
					}
					return
				}
				root, rel, upperRel := spec.setup(t, tmp)
				if root == "" {
					t.Fatalf("%s: setup returned empty root", entry.key)
				}
				valid := filepath.Join(root, rel)
				if !k.Match(valid) {
					t.Fatalf("%s: Match(%q) = false, want true", entry.key, valid)
				}

				sibling := filepath.Join(filepath.Clean(root)+"-alt", rel)
				gotSibling := k.Match(sibling)
				if gotSibling {
					siblingFails = append(siblingFails, entry.key)
				}
				if gotSibling && !knownSiblingPrefixGaps[entry.key] {
					t.Errorf("%s: Match(sibling %q) = true, want false", entry.key, sibling)
				}
				if !gotSibling && knownSiblingPrefixGaps[entry.key] {
					t.Errorf("%s: sibling-prefix check now passes; remove from knownSiblingPrefixGaps", entry.key)
				}

				if upperRel != "" {
					upper := filepath.Join(root, upperRel)
					gotUpper := k.Match(upper)
					if !gotUpper {
						caseExtFails = append(caseExtFails, entry.key)
					}
					if !gotUpper && !knownCaseExtGaps[entry.key] {
						t.Errorf("%s: Match(uppercase ext %q) = false, want true", entry.key, upper)
					}
					if gotUpper && knownCaseExtGaps[entry.key] {
						t.Errorf("%s: uppercase-extension check now passes; remove from knownCaseExtGaps", entry.key)
					}
				}
			})
		}
		sort.Strings(siblingFails)
		sort.Strings(caseExtFails)
		t.Logf("sibling-prefix failures (%d): %s", len(siblingFails), strings.Join(siblingFails, ", "))
		t.Logf("uppercase-extension failures (%d): %s", len(caseExtFails), strings.Join(caseExtFails, ", "))
	})

	t.Run("utf8_bom_offset_alignment_and_workspace_uri_cleaning", func(t *testing.T) {
		tmp := isolateIngestioConformanceEnv(t)
		root := filepath.Join(tmp, "pi")
		t.Setenv("DEJA_PI_ROOT", root)
		target := filepath.Join(root, "proj", "session.jsonl")
		lines := []string{
			`{"type":"session","version":3,"id":"bom-pi-1","timestamp":"2026-07-17T10:00:00Z","cwd":"/home/alex/work/repo"}`,
			`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-07-17T10:00:01Z","message":{"role":"user","content":[{"type":"text","text":"first bom turn"}],"timestamp":1784386801000}}`,
			`{"type":"message","id":"u2","parentId":"u1","timestamp":"2026-07-17T10:00:05Z","message":{"role":"user","content":[{"type":"text","text":"second bom turn"}],"timestamp":1784386805000}}`,
		}
		rawLF := []byte(strings.Join(lines, "\n") + "\n")
		rawBOM := append([]byte{0xEF, 0xBB, 0xBF}, rawLF...)
		mustWriteFile(t, target, rawBOM)

		body, removed := ingestio.StripUTF8BOM(rawBOM)
		if removed != 3 {
			t.Fatalf("StripUTF8BOM removed = %d, want 3", removed)
		}
		firstNL := bytes.IndexByte(body, '\n')
		secondNL := bytes.IndexByte(body[firstNL+1:], '\n')
		if firstNL < 0 || secondNL < 0 {
			t.Fatalf("expected at least two lines in BOM fixture")
		}
		prefixLen := firstNL + 1 + secondNL + 1
		cut := int64(removed + prefixLen)

		k := findKind(t, harnesses, "pi")
		full, err := k.Parse(target, 0)
		if err != nil {
			t.Fatalf("pi Parse(0) failed: %v", err)
		}
		mustWriteFile(t, target, rawBOM[:cut])
		prefix, err := k.Parse(target, 0)
		if err != nil {
			t.Fatalf("pi Parse(prefix) failed: %v", err)
		}
		mustWriteFile(t, target, rawBOM)
		tail, err := k.ParseFrom(target, cut, 0)
		if err != nil {
			t.Fatalf("pi ParseFrom(%d) failed: %v", cut, err)
		}
		folded := foldOffsetSessions(prefix, tail)
		assertOffsetSessionsEqual(t, "pi[BOM-StripUTF8BOM]", full, folded)

		uriCases := []struct {
			raw  string
			want string
			ok   bool
		}{
			{"file:///home/alex/work/repo", "/home/alex/work/repo", true},
			{"FILE://localhost/home/alex/my%20repo", "/home/alex/my repo", true},
			{"file:///C:/work/repo", "C:/work/repo", true},
			{"file://server/share/repo", "//server/share/repo", true},
			{"file:///home/alex/100% done%2%ZZ", "/home/alex/100% done%2%ZZ", true},
			{"/home/alex/work/repo", "", false},
		}
		for _, tc := range uriCases {
			got, ok := ingestio.DecodeFileURI(tc.raw)
			if got != tc.want || ok != tc.ok {
				t.Errorf("DecodeFileURI(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
			}
		}

		cleanCases := []struct {
			raw  string
			want string
		}{
			{"  /C:/work/repo  ", "C:/work/repo"},
			{"  file:///C:/work/my%20repo  ", "C:/work/my repo"},
			{`  \C:\work\repo  `, `C:\work\repo`},
			{"file:///home/alex/100% done", "/home/alex/100% done"},
		}
		for _, tc := range cleanCases {
			if got := ingestio.CleanWorkspacePath(tc.raw); got != tc.want {
				t.Errorf("CleanWorkspacePath(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		}

		if !ingestio.UnderRoot(target, root, ".jsonl") {
			t.Errorf("UnderRoot(%q, %q, .jsonl) = false, want true", target, root)
		}
		if ingestio.UnderRoot(filepath.Join(root+"-alt", "proj", "session.jsonl"), root, ".jsonl") {
			t.Errorf("UnderRoot accepted sibling prefix %q", root+"-alt")
		}
		if !slices.Contains(HarnessNames(), "pi") {
			t.Fatalf("HarnessNames missing pi")
		}
	})
}
