package team

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExtractAutopilotFixesEquivalenceCases(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	msgs := make([]model.Message, 0, 38)
	msgs = append(msgs,
		// 1. Resolved error that never recurs.
		model.Message{Role: model.RoleCommand, Time: t0, Text: "go test ./pkg/alpha"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(time.Second), Text: "FAIL: alpha broken timeout"},
		model.Message{Role: model.RoleCommand, Time: t0.Add(2 * time.Second), Text: "go test ./pkg/alpha -race"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(3 * time.Second), Text: "PASS\nok pkg/alpha 0.1s"},
		// 2. Error resolved locally, then recurs after i+15 and is followed by a later pass (stays resolved).
		model.Message{Role: model.RoleCommand, Time: t0.Add(4 * time.Second), Text: "go test ./pkg/beta"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(5 * time.Second), Text: "FAIL: beta flaky assertion"},
		model.Message{Role: model.RoleCommand, Time: t0.Add(6 * time.Second), Text: "go test ./pkg/beta -count=1"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(7 * time.Second), Text: "PASS\nok pkg/beta 0.1s"},
		// 3. Error resolved locally, then recurs after i+15 with NO later pass (must flip unresolved).
		model.Message{Role: model.RoleCommand, Time: t0.Add(8 * time.Second), Text: "go test ./pkg/gamma"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(9 * time.Second), Text: "FAIL: gamma crash nil deref"},
		// Command immediately followed by tool error within cmdIdx+2 is NOT a pass.
		model.Message{Role: model.RoleCommand, Time: t0.Add(10 * time.Second), Text: "go test ./pkg/gamma -v"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(11 * time.Second), Text: "FAIL: gamma crash nil deref"},
		model.Message{Role: model.RoleCommand, Time: t0.Add(12 * time.Second), Text: "go test ./pkg/gamma -run TestSafe"},
		model.Message{Role: model.RoleToolOutput, Time: t0.Add(13 * time.Second), Text: "PASS\nok pkg/gamma 0.1s"},
	)
	for range 20 {
		msgs = append(msgs, model.Message{Role: model.RoleAssistant, Text: "Working through remaining checks."})
	}
	// Beta recurs then gets a clean pass; gamma recurs at the very tail with no later pass.
	msgs = append(msgs,
		model.Message{Role: model.RoleToolOutput, Text: "FAIL: beta flaky assertion"},
		model.Message{Role: model.RoleCommand, Text: "go test ./pkg/beta -count=2"},
		model.Message{Role: model.RoleToolOutput, Text: "PASS\nok pkg/beta 0.1s"},
		model.Message{Role: model.RoleToolOutput, Text: "FAIL: gamma crash nil deref"},
	)

	sess := model.Session{
		ID:       "sess-eq-1",
		Harness:  "codex",
		Started:  t0,
		Updated:  t0.Add(time.Minute),
		Messages: msgs,
	}
	fixes, unresolvedErr, _, _ := extractAutopilotFixes(sess, "", nil, nil)
	var sawAlpha, sawBeta, sawGamma bool
	for _, ev := range fixes {
		body := strings.ToLower(ev.Body)
		switch {
		case strings.Contains(body, "alpha broken timeout"):
			sawAlpha = true
		case strings.Contains(body, "beta flaky assertion"):
			sawBeta = true
		case strings.Contains(body, "gamma crash nil deref"):
			sawGamma = true
		}
	}
	if !sawAlpha || !sawBeta || sawGamma {
		t.Fatalf("unexpected resolved fixes: alpha=%v beta=%v gamma=%v (fixes=%+v)", sawAlpha, sawBeta, sawGamma, fixes)
	}
	if !strings.Contains(strings.ToLower(unresolvedErr), "gamma crash nil deref") {
		t.Fatalf("unresolvedErr = %q, want gamma crash nil deref", unresolvedErr)
	}
}

func TestExtractAutopilotEventsLinearOnLongSession(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	msgs := make([]model.Message, 0, 6004)
	for i := range 1500 {
		base := t0.Add(time.Duration(i) * time.Second)
		msgs = append(msgs,
			model.Message{Role: model.RoleCommand, Time: base, Text: "go test ./pkg/worker"},
			model.Message{Role: model.RoleToolOutput, Time: base, Text: "FAIL: expected 200 got 500"},
			model.Message{Role: model.RoleCommand, Time: base, Text: "go test ./pkg/worker"},
			model.Message{Role: model.RoleToolOutput, Time: base, Text: "PASS\nok pkg/worker 0.1s"},
		)
	}
	msgs = append(msgs, model.Message{
		Role: model.RoleToolOutput,
		Time: t0.Add(time.Hour),
		Text: "panic: fatal database corruption",
	})
	sess := model.Session{
		ID:       "sess-long-1",
		Harness:  "codex",
		Started:  t0,
		Updated:  t0.Add(time.Hour),
		Messages: msgs,
	}

	start := time.Now()
	events := ExtractAutopilotEvents(sess, "", nil)
	elapsed := time.Since(start)
	if len(events) == 0 {
		t.Fatal("expected autopilot events from long session")
	}
	if elapsed > 6*time.Second {
		t.Fatalf("ExtractAutopilotEvents on %d messages took %v, want <= 6s", len(msgs), elapsed)
	}
}

func TestExtractAutopilotEventsLinearWithManyFilesAndGotchas(t *testing.T) {
	repoDir := t.TempDir()
	pkgDir := filepath.Join(repoDir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	touched := make([]string, 0, 3506)
	for i := range 6 {
		rel := fmt.Sprintf("pkg/f%d.go", i)
		if err := os.WriteFile(filepath.Join(repoDir, filepath.FromSlash(rel)), []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		touched = append(touched, rel)
	}
	for i := range 3000 {
		touched = append(touched, fmt.Sprintf("pkg/gen/file_%04d.go", i))
	}
	for i := range 500 {
		touched = append(touched, fmt.Sprintf("/Users/alex/other/ext_%03d.go", i))
	}

	t0 := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	msgs := make([]model.Message, 0, 4500)
	for i := range 1000 {
		msgs = append(msgs, model.Message{
			Role: model.RoleFiles,
			Time: t0,
			Text: fmt.Sprintf("edited pkg/f%d.go\n/Users/alex/other/ext_%03d.go", i%6, i%500),
		})
	}
	for i := range 2000 {
		msgs = append(msgs, model.Message{
			Role: model.RoleCommand,
			Time: t0,
			Text: fmt.Sprintf("go test ./pkg/gen/sub_%04d", i),
		})
	}
	for range 1500 {
		msgs = append(msgs, model.Message{
			Role: model.RoleToolOutput,
			Time: t0,
			Text: "Warning: watch out for stale cursor state in pkg/f0.go",
		})
	}

	sess := model.Session{
		ID:       "sess-gotcha-files-1",
		Harness:  "codex",
		Project:  repoDir,
		Started:  t0,
		Updated:  t0.Add(time.Minute),
		Touched:  touched,
		Messages: msgs,
	}

	start := time.Now()
	events := ExtractAutopilotEvents(sess, repoDir, nil)
	elapsed := time.Since(start)
	if len(events) == 0 {
		t.Fatal("expected gotcha events from session with many files")
	}
	if elapsed > 6*time.Second {
		t.Fatalf("ExtractAutopilotEvents with %d touched files and 1500 gotchas took %v, want <= 6s", len(touched), elapsed)
	}

	// Second case: 3,000 touched files, zero fixes/decisions/gotchas, one unresolved tail failure + handoff.
	handoffMsgs := []model.Message{
		{Role: model.RoleToolOutput, Time: t0, Text: "FAIL: pkg/f0.go:12: broken"},
		{Role: model.RoleAssistant, Time: t0.Add(time.Second), Text: "Next step: rerun suite"},
	}
	handoffSess := model.Session{
		ID:       "sess-handoff-files-1",
		Harness:  "codex",
		Project:  repoDir,
		Started:  t0,
		Updated:  t0.Add(time.Minute),
		Touched:  touched,
		Messages: handoffMsgs,
	}
	hEvents := ExtractAutopilotEvents(handoffSess, repoDir, nil)
	if len(hEvents) != 1 || hEvents[0].Kind != KindHandoff {
		t.Fatalf("expected 1 handoff event, got %+v", hEvents)
	}
	if len(hEvents[0].Files) != 5 || hEvents[0].Files[0].Path != "pkg/f0.go" {
		t.Fatalf("unexpected handoff files: %+v", hEvents[0].Files)
	}

	// Direct mergePreferredFiles equivalence check: preserves primary order, dedupes, caps at 5.
	primary := []FileRef{{Path: "pkg/p1.go"}, {Path: "pkg/f1.go"}, {Path: "pkg/p1.go"}, {Path: ""}}
	fallback := make([]FileRef, 0, 3000)
	for i := range 3000 {
		fallback = append(fallback, FileRef{Path: fmt.Sprintf("pkg/f%d.go", i)})
	}
	merged := mergePreferredFiles(primary, fallback, 5)
	want := []string{"pkg/p1.go", "pkg/f1.go", "pkg/f0.go", "pkg/f2.go", "pkg/f3.go"}
	if len(merged) != len(want) {
		t.Fatalf("mergePreferredFiles len = %d, want %d (%+v)", len(merged), len(want), merged)
	}
	for i, p := range want {
		if merged[i].Path != p {
			t.Fatalf("mergePreferredFiles[%d] = %q, want %q", i, merged[i].Path, p)
		}
	}
}
