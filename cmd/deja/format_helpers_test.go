package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/termwidth"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func TestTrimBriefTitleToBoundsColumns(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		max  int
	}{
		{"latin", "the retry queue stalls on staging and all the workers wake together", 44},
		{"chinese", "重试队列在预发环境卡住了工作进程同时醒来需要加抖动才能错开彼此的唤醒时间", 44},
		{"mixed", "重试队列 stalls on staging 工作进程同时醒来 needs jitter to spread them", 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := trimBriefTitleTo(tc.in, tc.max)
			if w := termwidth.Columns(strings.TrimSuffix(got, "…")); w > tc.max {
				t.Errorf("trimBriefTitleTo(%q, %d) prints %d columns: %q", tc.in, tc.max, w, got)
			}
			if !strings.HasPrefix(tc.in, strings.TrimSuffix(got, "…")) {
				t.Errorf("the cut is not a prefix of the title: %q", got)
			}
		})
	}
	short := "重试队列卡住了"
	if got := trimBriefTitleTo(short, 44); got != short {
		t.Errorf("a title inside the budget was cut: %q", got)
	}
}

func writePolicy(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", p)
}

func seedBriefIndex(t *testing.T) string {
	t.Helper()
	tmp := hermeticEnv(t)
	root := filepath.Join(tmp, "claude", "proj-a")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	body := `{"type":"user","sessionId":"b1","cwd":"/w/a","timestamp":"2026-07-20T10:00:00Z","message":{"role":"user","content":"jwks rotation cache stale problem"}}` + "\n"
	if err := os.WriteFile(filepath.Join(root, "b1.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDejaVuCountersFlow(t *testing.T) {
	hermeticEnv(t)
	dir := index.DefaultDir()
	usage.RecordDigest(dir, usage.KindDejaVu, "digest", 2, 1024)
	usage.RecordDigest(dir, usage.KindHook, "start digest", 1, 512)
	if got := usage.DejaVuWeek(dir); got != 1 {
		t.Fatalf("DejaVuWeek = %d, want 1", got)
	}
	tot := usage.Totals(dir)
	if tot.DejaVuMoments != 1 || tot.Injections != 2 {
		t.Fatalf("totals = %+v", tot)
	}
}

func TestDejaVuLineShape(t *testing.T) {
	s := model.Session{Title: "jwks cache rotation broke login on the gateway and it hurt", Updated: time.Now().AddDate(0, 0, -21)}
	line := dejaVuLine(s)
	if !strings.Contains(line, "deja-vu — ") || !strings.Contains(line, "jwks") {
		t.Fatalf("dejaVuLine = %q", line)
	}
}

// visibleWidth returns the rendered column width after stripping ANSI codes.
func visibleWidth(line string) int { return termwidth.Columns(visibleText(line)) }

func TestVisibleWidthCountsColumnsNotRunes(t *testing.T) {
	for _, tc := range []struct {
		line string
		want int
	}{
		{"recent     [claude] tmp/projc · today · a title", 47},
		{"\x1b[2m[claude]\x1b[0m tmp/projc", 18},
		{"消费者重平衡", 12},
		{"recent     [claude] …者重平衡 · today", 37},
	} {
		if got := visibleWidth(tc.line); got != tc.want {
			t.Errorf("visibleWidth(%q) = %d, want %d columns", tc.line, got, tc.want)
		}
	}
}
