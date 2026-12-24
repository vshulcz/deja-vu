package sources

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

type offsetKindFixtureSpec struct {
	kindName  string
	setup     func(t *testing.T, work string) (targetPath string)
	synthetic []byte
}

// TestRegistryOffsetParseEquivalence verifies byte-offset incremental parsing
// across every non-DB offset-resuming FileKind in the registry:
//   - all 33 non-DB offset FileKinds are discovered from allHarnesses()
//   - Match agrees with the FileKind's expected target path
//   - Parse(p, 0) equals ParseFrom(p, 0, 0)
//   - LF, CRLF, and UTF-8 BOM+LF variants produce identical sessions
//   - at least one mid-file newline cut resumes cleanly and fold(prefix, tail) equals full
//   - torn trailing partial lines produce valid UTF-8 without panicking
func TestRegistryOffsetParseEquivalence(t *testing.T) {
	offsetKinds := collectNonDBOffsetFileKinds()
	if got, want := len(offsetKinds), 33; got != want {
		names := make([]string, 0, len(offsetKinds))
		for _, k := range offsetKinds {
			names = append(names, k.Name)
		}
		t.Fatalf("expected %d non-DB offset FileKinds, got %d: %v", want, got, names)
	}

	specs := offsetFixtureSpecs()
	if len(specs) != len(offsetKinds) {
		t.Fatalf("spec table count = %d, want %d matching allHarnesses()", len(specs), len(offsetKinds))
	}

	seenSpecs := make(map[string]bool, len(specs))
	for _, k := range offsetKinds {
		spec, ok := specs[k.Name]
		if !ok {
			t.Fatalf("missing test spec for offset FileKind %q", k.Name)
		}
		seenSpecs[k.Name] = true
		t.Run(k.Name, func(t *testing.T) {
			verifyOffsetFileKind(t, k, spec)
		})
	}
	for name := range specs {
		if !seenSpecs[name] {
			t.Errorf("extra test spec %q not in non-DB offset FileKinds", name)
		}
	}
}

func collectNonDBOffsetFileKinds() []FileKind {
	var out []FileKind
	for _, h := range allHarnesses() {
		for _, k := range h.Kinds {
			if k.ParseFrom == nil || k.IsDBBacked() || k.Name == "hermes-pg" || k.Name == "doubao" {
				continue
			}
			out = append(out, k)
		}
	}
	return out
}

func offsetFixtureSpecs() map[string]offsetKindFixtureSpec {
	copyFrom := func(relDir string) func(t *testing.T, root string) {
		srcDir := filepath.Join("..", "..", relDir)
		return func(t *testing.T, root string) {
			t.Helper()
			copyTree(t, srcDir, root)
		}
	}
	copyFileFrom := func(relFile, dstRel string) func(t *testing.T, root string) {
		src := filepath.Join("..", "..", relFile)
		return func(t *testing.T, root string) {
			t.Helper()
			data, err := os.ReadFile(src)
			if err != nil {
				t.Fatalf("read fixture %s: %v", src, err)
			}
			dst := filepath.Join(root, filepath.FromSlash(dstRel))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	return map[string]offsetKindFixtureSpec{
		"claude-history": {
			kindName: "claude-history",
			synthetic: []byte(
				`{"display":"check build cache","timestamp":1760000000000,"project":"/work/app","sessionId":"cl-hist-1"}` + "\n" +
					`{"display":"run unit tests","timestamp":1760000005000,"project":"/work/app","sessionId":"cl-hist-1"}` + "\n" +
					`{"display":"inspect logs","timestamp":1760000010000,"project":"/work/other","sessionId":"cl-hist-2"}` + "\n",
			),
			setup: func(t *testing.T, work string) string {
				t.Helper()
				t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(work, "claude-projects"))
				target := filepath.Join(work, "claude", "history.jsonl")
				t.Setenv("DEJA_CLAUDE_HISTORY_FILE", target)
				return target
			},
		},
		"claude": {
			kindName: "claude",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "claude-projects")
				t.Setenv("DEJA_CLAUDE_ROOT", root)
				targetRel := "-workspace-registry-demo/session.jsonl"
				copyFileFrom("fixtures/registry/claude-code/session.jsonl", targetRel)(t, root)
				return filepath.Join(root, filepath.FromSlash(targetRel))
			},
		},
		"codearts": {
			kindName: "codearts",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "codearts")
				t.Setenv("DEJA_CODEARTS_ROOT", root)
				copyFrom("fixtures/registry/codearts")(t, root)
				return filepath.Join(root, "2026-10-30-05-47-28-a198caeba310ddb3", "ff119714-beda-42a7-b9c2-06ee66fb0927", "history.jsonl")
			},
		},
		"codex-history": {
			kindName: "codex-history",
			synthetic: []byte(
				`{"session_id":"cx-hist-1","ts":1760000000,"text":"first codex prompt"}` + "\n" +
					`{"session_id":"cx-hist-1","ts":1760000005,"text":"second codex prompt"}` + "\n" +
					`{"session_id":"cx-hist-2","ts":1760000010,"text":"other session prompt"}` + "\n",
			),
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "codex")
				t.Setenv("DEJA_CODEX_ROOT", root)
				t.Setenv("DEJA_XCODE_CODEX_ROOT", filepath.Join(work, "xcode-codex"))
				return filepath.Join(root, "history.jsonl")
			},
		},
		"codex": {
			kindName: "codex",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "codex")
				t.Setenv("DEJA_CODEX_ROOT", root)
				t.Setenv("DEJA_XCODE_CODEX_ROOT", filepath.Join(work, "xcode-codex"))
				targetRel := "sessions/rollout-2026-07-17T09-00-00-registry-codex.jsonl"
				copyFileFrom("fixtures/registry/codex/rollout-2026-07-17T09-00-00-registry-codex.jsonl", targetRel)(t, root)
				return filepath.Join(root, filepath.FromSlash(targetRel))
			},
		},
		"trae-history": {
			kindName: "trae-history",
			synthetic: []byte(
				`{"session_id":"tr-hist-1","ts":1760000000,"text":"first trae prompt"}` + "\n" +
					`{"session_id":"tr-hist-1","ts":1760000005,"text":"second trae prompt"}` + "\n" +
					`{"session_id":"tr-hist-2","ts":1760000010,"text":"other trae prompt"}` + "\n",
			),
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "trae")
				t.Setenv("DEJA_TRAE_ROOT", root)
				return filepath.Join(root, "history.jsonl")
			},
		},
		"trae": {
			kindName: "trae",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "trae")
				t.Setenv("DEJA_TRAE_ROOT", root)
				targetRel := "sessions/rollout-2026-10-01T09-00-00-019fbcca-0000-7000-8000-00000000trae.jsonl"
				copyFileFrom("fixtures/registry/trae/rollout-2026-10-01T09-00-00-019fbcca-0000-7000-8000-00000000trae.jsonl", targetRel)(t, root)
				return filepath.Join(root, filepath.FromSlash(targetRel))
			},
		},
		"mcode": {
			kindName: "mcode",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				base := filepath.Join(work, "mcode")
				copyFrom("fixtures/registry/mcode")(t, base)
				root := filepath.Join(base, "v2", "sessions")
				t.Setenv("DEJA_MCODE_ROOT", root)
				return filepath.Join(root, "2026", "10", "20", "02-57-27-477-session_bXZzXzBmMWUyZDNjNGI1YTY5Nzg4Nzk2YTViNGMzZDJlMWYw", "messages.jsonl")
			},
		},
		"cursor": {
			kindName: "cursor",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "cursor")
				t.Setenv("DEJA_CURSOR_CLI_ROOT", root)
				copyFrom("fixtures/registry/cursor")(t, root)
				return filepath.Join(root, "projects", "registry-demo", "agent-transcripts", "registry-cursor.jsonl")
			},
		},
		"antigravity": {
			kindName: "antigravity",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "antigravity")
				t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)
				copyFrom("fixtures/registry/antigravity")(t, root)
				return filepath.Join(root, "brain", "registry-antigravity", ".system_generated", "logs", "transcript.jsonl")
			},
		},
		"grok": {
			kindName: "grok",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "grok")
				t.Setenv("DEJA_GROK_ROOT", root)
				copyFrom("fixtures/registry/grok")(t, root)
				return filepath.Join(root, "sessions", "workspace%2Fregistry-demo", "registry-grok", "updates.jsonl")
			},
		},
		"goose-jsonl": {
			kindName: "goose-jsonl",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "goose")
				t.Setenv("DEJA_GOOSE_ROOT", root)
				copyFrom("fixtures/registry/goose")(t, root)
				return filepath.Join(root, "sessions", "20250724_1.jsonl")
			},
		},
		"qwen": {
			kindName: "qwen",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "qwen")
				t.Setenv("DEJA_QWEN_ROOT", root)
				copyFrom("fixtures/registry/qwen")(t, root)
				return filepath.Join(root, "projects", "-workspace-registry-demo", "chats", "registry-qwen.jsonl")
			},
		},
		"gigacode": {
			kindName: "gigacode",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "gigacode")
				t.Setenv("DEJA_GIGACODE_ROOT", root)
				copyFrom("fixtures/registry/gigacode")(t, root)
				return filepath.Join(root, "projects", "-workspace-registry-demo", "chats", "registry-gigacode.jsonl")
			},
		},
		"qoder": {
			kindName: "qoder",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "qoder")
				t.Setenv("DEJA_QODER_ROOT", root)
				copyFrom("fixtures/registry/qoder")(t, root)
				return filepath.Join(root, "projects", "-workspace-registry-demo", "registry-qoder.jsonl")
			},
		},
		"kimi": {
			kindName: "kimi",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "kimi")
				t.Setenv("DEJA_KIMI_ROOT", root)
				copyFrom("fixtures/registry/kimi")(t, root)
				return filepath.Join(root, "sessions", "wd_demo_0123456789ab", "session_fixture01", "agents", "main", "wire.jsonl")
			},
		},
		"cherrystudio": {
			kindName: "cherrystudio",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "cherrystudio")
				t.Setenv("DEJA_CHERRYSTUDIO_ROOTS", root)
				copyFrom("fixtures/registry/cherrystudio")(t, root)
				return filepath.Join(root, "projects", "-workspace-registry-demo", "registry-cherrystudio.jsonl")
			},
		},
		"cherrystudio-pi": {
			kindName: "cherrystudio-pi",
			setup: func(t *testing.T, _ string) string {
				t.Helper()
				t.Setenv("DEJA_CHERRYSTUDIO_ROOTS", "")
				data, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "pi", "session.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(cherryStudioDefaultDir(), "Data", "Agents", ".pi", "sessions", "-workspace-demo", "session.jsonl")
				if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
					t.Fatal(mkErr)
				}
				if wrErr := os.WriteFile(target, data, 0o600); wrErr != nil {
					t.Fatal(wrErr)
				}
				return target
			},
		},
		"senpi": {
			kindName: "senpi",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "senpi")
				t.Setenv("DEJA_SENPI_ROOT", root)
				copyFrom("fixtures/registry/senpi")(t, root)
				return filepath.Join(root, "-workspace-senpi-demo", "session.jsonl")
			},
		},
		"gjc": {
			kindName: "gjc",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "gjc")
				t.Setenv("DEJA_GJC_ROOT", root)
				copyFrom("fixtures/registry/gjc")(t, root)
				return filepath.Join(root, "-workspace-gjc-demo", "session.jsonl")
			},
		},
		"kimchi": {
			kindName: "kimchi",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "kimchi")
				t.Setenv("DEJA_KIMCHI_ROOT", root)
				copyFrom("fixtures/registry/kimchi")(t, root)
				return filepath.Join(root, "--workspace-kimchi-demo--", "session.jsonl")
			},
		},
		"clawcode": {
			kindName: "clawcode",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "clawcode")
				t.Setenv("DEJA_CLAWCODE_ROOT", root)
				t.Setenv("DEJA_CLAWCODE_ROOTS", "")
				targetRel := "session.jsonl"
				copyFileFrom("fixtures/registry/clawcode/session.jsonl", targetRel)(t, root)
				return filepath.Join(root, targetRel)
			},
		},
		"commandcode": {
			kindName: "commandcode",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "commandcode")
				t.Setenv("DEJA_COMMANDCODE_ROOT", root)
				copyFrom("fixtures/registry/commandcode")(t, root)
				return filepath.Join(root, "-workspace-commandcode-demo", "registry-commandcode.jsonl")
			},
		},
		"zcode": {
			kindName: "zcode",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "zcode")
				t.Setenv("DEJA_ZCODE_ROOT", root)
				copyFrom("fixtures/registry/zcode")(t, root)
				return filepath.Join(root, "-workspace-zcode-demo", "registry-zcode.jsonl")
			},
		},
		"kiro-cli": {
			kindName: "kiro-cli",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "kiro")
				t.Setenv("DEJA_KIRO_ROOT", root)
				copyFrom("fixtures/registry/kiro")(t, root)
				return filepath.Join(root, "cli", "registry-kiro.jsonl")
			},
		},
		"kiro-ide": {
			kindName: "kiro-ide",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "kiro")
				t.Setenv("DEJA_KIRO_ROOT", root)
				copyFrom("fixtures/registry/kiro")(t, root)
				return filepath.Join(root, "w-api", "sess_00000000-0000-4000-8000-000000000000", "messages.jsonl")
			},
		},
		"pi": {
			kindName: "pi",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "pi")
				t.Setenv("DEJA_PI_ROOT", root)
				copyFrom("fixtures/registry/pi")(t, root)
				return filepath.Join(root, "session.jsonl")
			},
		},
		"prime": {
			kindName: "prime",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "prime")
				t.Setenv("DEJA_PRIME_ROOT", root)
				copyFrom("fixtures/registry/prime")(t, root)
				return filepath.Join(root, "session.jsonl")
			},
		},
		"omp": {
			kindName: "omp",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "omp")
				t.Setenv("DEJA_OMP_ROOT", root)
				copyFileFrom("fixtures/registry/omp/session.jsonl", "-workspace-demo/session.jsonl")(t, root)
				return filepath.Join(root, "-workspace-demo", "session.jsonl")
			},
		},
		"openclaw": {
			kindName: "openclaw",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				base := filepath.Join(work, "openclaw")
				copyFrom("fixtures/registry/openclaw")(t, base)
				t.Setenv("DEJA_OPENCLAW_ROOT", filepath.Join(base, "agents"))
				return filepath.Join(base, "agents", "main", "sessions", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d.jsonl")
			},
		},
		"copilot": {
			kindName: "copilot",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				root := filepath.Join(work, "copilot")
				t.Setenv("DEJA_COPILOT_ROOT", root)
				copyFrom("fixtures/registry/copilot")(t, root)
				return filepath.Join(root, "7cf44517-55ca-435c-893a-3fde1973a44e", "events.jsonl")
			},
		},
		"ante": {
			kindName: "ante",
			setup: func(t *testing.T, work string) string {
				t.Helper()
				base := filepath.Join(work, "ante")
				copyFrom("fixtures/registry/ante")(t, base)
				t.Setenv("DEJA_ANTE_ROOT", filepath.Join(base, "sessions"))
				return filepath.Join(base, "sessions", "ses_01M7WQZKYBJ61WM9H6TR6FP4CY", "events.jsonl")
			},
		},
		"deja": {
			kindName: "deja",
			synthetic: []byte(
				`{"ts":"2026-10-01T08:00:00Z","project":"app","text":"prefer table-driven tests"}` + "\n" +
					`{"ts":"2026-10-01T08:01:00Z","project":"app","text":"always close response bodies"}` + "\n" +
					`{"ts":"2026-10-01T08:02:00Z","project":"other","text":"check windows paths"}` + "\n",
			),
			setup: func(t *testing.T, work string) string {
				t.Helper()
				target := filepath.Join(work, "deja", "notes.jsonl")
				t.Setenv("DEJA_NOTES_FILE", target)
				return target
			},
		},
	}
}

func isolateRegistryOffsetEnv(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	for _, k := range []string{
		"DEJA_HOME_ROOTS",
		"DEJA_CLAUDE_ROOT",
		"DEJA_CLAUDE_HISTORY_FILE",
		"DEJA_CC_MIRROR_ROOT",
		"DEJA_XCODE_CLAUDE_ROOT",
		"DEJA_CODEARTS_ROOT",
		"DEJA_CODEX_ROOT",
		"DEJA_XCODE_CODEX_ROOT",
		"DEJA_TRAE_ROOT",
		"DEJA_MCODE_ROOT",
		"DEJA_CURSOR_CLI_ROOT",
		"DEJA_ANTIGRAVITY_ROOT",
		"DEJA_GROK_ROOT",
		"DEJA_GOOSE_ROOT",
		"DEJA_QWEN_ROOT",
		"DEJA_GIGACODE_ROOT",
		"DEJA_QODER_ROOT",
		"DEJA_KIMI_ROOT",
		"DEJA_CHERRYSTUDIO_ROOTS",
		"DEJA_SENPI_ROOT",
		"DEJA_GJC_ROOT",
		"DEJA_KIMCHI_ROOT",
		"DEJA_CLAWCODE_ROOT",
		"DEJA_CLAWCODE_ROOTS",
		"DEJA_COMMANDCODE_ROOT",
		"DEJA_ZCODE_ROOT",
		"DEJA_KIRO_ROOT",
		"DEJA_PI_ROOT",
		"DEJA_PRIME_ROOT",
		"DEJA_OMP_ROOT",
		"DEJA_OPENCLAW_ROOT",
		"DEJA_COPILOT_ROOT",
		"DEJA_ANTE_ROOT",
		"DEJA_ANTE_ROOTS",
		"DEJA_NOTES_FILE",
		"DEJA_INCLUDE_SUBAGENTS",
		"DEJA_INCLUDE_HEADLESS",
	} {
		t.Setenv(k, "")
	}
}

func verifyOffsetFileKind(t *testing.T, k FileKind, spec offsetKindFixtureSpec) {
	t.Helper()
	home := t.TempDir()
	isolateRegistryOffsetEnv(t, home)

	work := filepath.Join(home, "store")
	target := spec.setup(t, work)
	if len(spec.synthetic) > 0 {
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, spec.synthetic, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if k.Match != nil && !k.Match(target) {
		t.Fatalf("%s: Match(%q) = false, want true", k.Name, target)
	}

	rawLF, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read %s: %v", target, err)
	}
	rawLF = bytes.ReplaceAll(rawLF, []byte("\r\n"), []byte("\n"))
	rawLF = bytes.TrimPrefix(rawLF, []byte{0xef, 0xbb, 0xbf})
	fixedMtime := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	writeTarget := func(data []byte) {
		t.Helper()
		if wErr := os.WriteFile(target, data, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		if cErr := os.Chtimes(target, fixedMtime, fixedMtime); cErr != nil {
			t.Fatal(cErr)
		}
	}
	writeTarget(rawLF)

	baseFull, err := k.Parse(target, 0)
	if err != nil {
		t.Fatalf("%s: Parse(0) failed: %v", k.Name, err)
	}
	if len(baseFull) == 0 {
		t.Fatalf("%s: Parse(0) returned 0 sessions for %s", k.Name, target)
	}
	for i, s := range baseFull {
		assertValidSessionUTF8(t, k.Name+"-base", s)
		if len(s.Messages) == 0 {
			t.Fatalf("%s: session %d (%s) has 0 messages", k.Name, i, s.ID)
		}
	}

	fromZero, err := k.ParseFrom(target, 0, 0)
	if err != nil {
		t.Fatalf("%s: ParseFrom(0) failed: %v", k.Name, err)
	}
	assertOffsetSessionsEqual(t, k.Name+"-ParseFrom(0)", baseFull, fromZero)

	variants := []struct {
		name string
		data []byte
	}{
		{name: "LF", data: rawLF},
		{name: "CRLF", data: bytes.ReplaceAll(rawLF, []byte("\n"), []byte("\r\n"))},
		{name: "BOM+LF", data: append([]byte{0xef, 0xbb, 0xbf}, rawLF...)},
	}

	for _, v := range variants {
		writeTarget(v.data)
		full, err := k.Parse(target, 0)
		if err != nil {
			t.Fatalf("%s [%s]: Parse(0) failed: %v", k.Name, v.name, err)
		}
		assertOffsetSessionsEqual(t, k.Name+"["+v.name+"]-Parse(0)", baseFull, full)

		from0, err := k.ParseFrom(target, 0, 0)
		if err != nil {
			t.Fatalf("%s [%s]: ParseFrom(0) failed: %v", k.Name, v.name, err)
		}
		assertOffsetSessionsEqual(t, k.Name+"["+v.name+"]-ParseFrom(0)", baseFull, from0)

		cuts := newlineCuts(v.data)
		if len(cuts) == 0 {
			t.Fatalf("%s [%s]: expected at least 1 mid-file newline cut", k.Name, v.name)
		}

		resumedCount := 0
		for _, cut := range cuts {
			if k.Resumes != nil && !k.Resumes(target, int64(cut)) {
				continue
			}
			resumedCount++
			writeTarget(v.data[:cut])
			prefix, err := k.Parse(target, 0)
			if err != nil {
				t.Fatalf("%s [%s] cut=%d: Parse(prefix) failed: %v", k.Name, v.name, cut, err)
			}
			writeTarget(v.data)
			tail, err := k.ParseFrom(target, int64(cut), 0)
			if err != nil {
				t.Fatalf("%s [%s] cut=%d: ParseFrom(tail) failed: %v", k.Name, v.name, cut, err)
			}
			folded := foldOffsetSessions(prefix, tail)
			assertOffsetSessionsEqual(t, k.Name+"["+v.name+"]-fold@"+strconv.Itoa(cut), full, folded)

			// Verify torn partial trailing JSON line after the resumed cut never
			// produces invalid UTF-8 and fails or recovers cleanly.
			torn := append(append([]byte{}, v.data[:cut]...), []byte(`{"type":"user","partial":"\xff`)...)
			writeTarget(torn)
			tornFull, _ := k.Parse(target, 0)
			for _, s := range tornFull {
				assertValidSessionUTF8(t, k.Name+"-torn-full", s)
			}
			tornTail, _ := k.ParseFrom(target, int64(cut), 0)
			for _, s := range tornTail {
				assertValidSessionUTF8(t, k.Name+"-torn-tail", s)
			}
			writeTarget(v.data)
		}
		if resumedCount == 0 {
			t.Fatalf("%s [%s]: Resumes returned false at every mid-file newline cut (%v)", k.Name, v.name, cuts)
		}
	}
}

func newlineCuts(raw []byte) []int {
	if len(raw) <= 1 {
		return nil
	}
	var cuts []int
	for i := range len(raw) - 1 {
		if raw[i] == '\n' {
			cuts = append(cuts, i+1)
		}
	}
	return cuts
}

func foldOffsetSessions(prefix, tail []model.Session) []model.Session {
	out := make([]model.Session, 0, len(prefix)+len(tail))
	byKey := make(map[string]int, len(prefix)+len(tail))
	cloneSession := func(s model.Session) model.Session {
		cp := s
		cp.Messages = slices.Clone(s.Messages)
		cp.Model = s.Model.Clone()
		cp.Tokens = s.Tokens.Clone()
		if s.ToolCalls != nil {
			cp.ToolCalls = maps.Clone(s.ToolCalls)
		}
		return cp
	}
	for _, s := range prefix {
		key := s.Key()
		if _, exists := byKey[key]; !exists {
			byKey[key] = len(out)
			out = append(out, cloneSession(s))
		} else {
			out[byKey[key]] = mergeOffsetSession(out[byKey[key]], s)
		}
	}
	for _, s := range tail {
		key := s.Key()
		if idx, exists := byKey[key]; exists {
			out[idx] = mergeOffsetSession(out[idx], s)
		} else {
			byKey[key] = len(out)
			out = append(out, cloneSession(s))
		}
	}
	return out
}

func mergeOffsetSession(base, tail model.Session) model.Session {
	base.Messages = append(base.Messages, tail.Messages...)
	base.Touch(tail.Started)
	base.Touch(tail.Updated)
	if tail.Title != "" && (base.Title == "" || (base.AgentTitle && !tail.AgentTitle)) {
		base.Title = tail.Title
		base.AgentTitle = tail.AgentTitle
	}
	if tail.Project != "" && tail.Project != "-" {
		if (IsHomeOrEmptyProject(base.Project) && !IsHomeOrEmptyProject(tail.Project)) ||
			(!tail.ProjectFromDir && tail.Project != base.Project && !IsHomeOrEmptyProject(tail.Project)) {
			base.Project = tail.Project
			base.ProjectFromDir = tail.ProjectFromDir
		}
	}
	base.Model = base.Model.Merge(tail.Model)
	base.Tokens = base.Tokens.Add(tail.Tokens)
	if len(tail.ToolCalls) > 0 {
		if base.ToolCalls == nil {
			base.ToolCalls = map[string]int{}
		}
		for name, n := range tail.ToolCalls {
			base.ToolCalls[name] += n
		}
	}
	base.ToolErrors += tail.ToolErrors
	if base.Kind == "" {
		base.Kind = tail.Kind
	}
	if base.Parent == "" {
		base.Parent = tail.Parent
	}
	if base.Agent == "" {
		base.Agent = tail.Agent
	}
	if base.RemoteID == "" {
		base.RemoteID = tail.RemoteID
	}
	return base
}

func assertOffsetSessionsEqual(t *testing.T, ctx string, want, got []model.Session) {
	t.Helper()
	norm := func(ss []model.Session) []model.Session {
		out := make([]model.Session, len(ss))
		for i, s := range ss {
			cp := s
			cp.Path = ""
			if cp.Tokens != nil && *cp.Tokens == (model.Tokens{}) {
				cp.Tokens = nil
			}
			if len(cp.ToolCalls) == 0 {
				cp.ToolCalls = nil
			}
			// Compare timestamps in UTC to ignore local zone pointer identity differences.
			cp.Started = cp.Started.UTC()
			cp.Updated = cp.Updated.UTC()
			msgs := make([]model.Message, len(s.Messages))
			for j, m := range s.Messages {
				m.Time = m.Time.UTC()
				msgs[j] = m
			}
			cp.Messages = msgs
			out[i] = cp
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Key() < out[j].Key()
		})
		return out
	}

	nw := norm(want)
	ng := norm(got)
	if len(nw) != len(ng) {
		t.Fatalf("%s: session count mismatch: want %d, got %d\nwant: %+v\ngot:  %+v", ctx, len(nw), len(ng), nw, ng)
	}
	for i := range nw {
		a, b := nw[i], ng[i]
		if a.ID != b.ID || a.Harness != b.Harness || a.Project != b.Project ||
			a.Title != b.Title || a.AgentTitle != b.AgentTitle ||
			a.Kind != b.Kind || a.Parent != b.Parent || a.Agent != b.Agent || a.RemoteID != b.RemoteID ||
			!sameOffsetTime(a.Started, b.Started) || !sameOffsetTime(a.Updated, b.Updated) ||
			!reflect.DeepEqual(a.Model, b.Model) ||
			!reflect.DeepEqual(a.Tokens, b.Tokens) ||
			!reflect.DeepEqual(a.ToolCalls, b.ToolCalls) ||
			a.ToolErrors != b.ToolErrors {
			t.Fatalf("%s: session[%d] metadata differs:\nwant: %+v\ngot:  %+v", ctx, i, a, b)
		}
		if len(a.Messages) != len(b.Messages) {
			t.Fatalf("%s: session[%d] (%s) message count differs: want %d, got %d\nwant: %+v\ngot:  %+v",
				ctx, i, a.ID, len(a.Messages), len(b.Messages), a.Messages, b.Messages)
		}
		for j := range a.Messages {
			mx, my := a.Messages[j], b.Messages[j]
			if mx.Role != my.Role || mx.Text != my.Text || !sameOffsetTime(mx.Time, my.Time) {
				t.Fatalf("%s: session[%d] (%s) msg[%d] differs:\nwant: %+v\ngot:  %+v",
					ctx, i, a.ID, j, mx, my)
			}
		}
	}
}

func sameOffsetTime(a, b time.Time) bool {
	if a.IsZero() && b.IsZero() {
		return true
	}
	return a.Equal(b)
}
