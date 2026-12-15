package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/stats"
)

func renderTestStatsHTMLPage(t *testing.T) string {
	t.Helper()
	report := stats.Report{
		TotalSessions: 2,
		TotalMessages: 14,
		Harnesses:     []stats.HarnessStats{{Harness: "claude", Sessions: 1}, {Harness: "codex", Sessions: 1}},
		DateRange:     stats.DateRangeStats{Start: "2026-01-01", End: "2026-06-01"},
		BusiestDay:    stats.DayStat{Date: "2026-05-15", Messages: 9},
		Heatmap: stats.HeatmapStats{
			Max:    9,
			Months: []stats.HeatMonth{{Col: 0, Label: "01"}, {Col: 4, Label: "02"}},
			Weeks:  make([][7]int, 53),
		},
	}
	report.Heatmap.Weeks[0][0] = 3
	report.Heatmap.Weeks[52][6] = 9
	sessions := []model.Session{
		{ID: "s1", Harness: "claude", Project: "deja-vu", Title: "fix layout", Updated: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC), Messages: make([]model.Message, 8)},
		{ID: "s2", Harness: "codex", Project: "api", Title: "add tests", Updated: time.Date(2026, 5, 15, 9, 0, 0, 0, time.UTC), Messages: make([]model.Message, 6)},
	}
	out := filepath.Join(t.TempDir(), "stats.html")
	if _, err := writeStatsHTML(out, report, sessions); err != nil {
		t.Fatalf("writeStatsHTML: %v", err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read rendered html: %v", err)
	}
	return string(b)
}

func TestStatsHTMLLightThemeSupport(t *testing.T) {
	html := renderTestStatsHTMLPage(t)

	if strings.Contains(html, ":root{color-scheme:dark;") {
		t.Error(":root still locks color-scheme to dark only")
	}
	if !strings.Contains(html, ":root{color-scheme:light dark;") {
		t.Error(":root should declare color-scheme:light dark")
	}

	styleStart := strings.Index(html, "<style>")
	styleEnd := strings.Index(html, "</style>")
	if styleStart < 0 || styleEnd <= styleStart {
		t.Fatal("missing <style> block")
	}
	style := html[styleStart:styleEnd]

	const baseBadge = ".badge{color:var(--hc,var(--green));cursor:pointer}"
	baseIdx := strings.Index(style, baseBadge)
	if baseIdx < 0 {
		t.Fatalf("missing base badge rule %q", baseBadge)
	}

	const lightMedia = "@media (prefers-color-scheme:light){"
	idx := strings.Index(style, lightMedia)
	if idx < 0 {
		t.Fatal("missing @media (prefers-color-scheme:light) block")
	}
	if idx <= baseIdx {
		t.Errorf("%s (index %d) must appear after %s (index %d) in <style> so light-mode .badge wins the cascade", lightMedia, idx, baseBadge, baseIdx)
	}
	block := style[idx:]
	for _, prop := range []string{"--bg:", "--panel:", "--line:", "--text:", "--muted:", "--blue:", "--green:", "--orange:", ".badge{color:color-mix("} {
		if !strings.Contains(block, prop) {
			t.Errorf("light theme block missing %q", prop)
		}
	}
	if !strings.Contains(html, `style="--hc:`) {
		t.Error("badge should set --hc custom property instead of inline color")
	}
}

func TestStatsHTMLPrintStylesheet(t *testing.T) {
	html := renderTestStatsHTMLPage(t)

	const printMedia = "@media print{"
	idx := strings.Index(html, printMedia)
	if idx < 0 {
		t.Fatal("missing @media print block")
	}
	block := html[idx:]
	for _, want := range []string{
		"color-scheme:light",
		"background:#fff",
		"color:#111",
		".controls{display:none!important}",
		"break-inside:avoid",
		"page-break-inside:avoid",
		"print-color-adjust:exact",
		".table-wrap{overflow:visible}",
		".chart{overflow:visible}",
		".heat{min-width:0}",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("@media print missing %q", want)
		}
	}
	if !strings.Contains(html, `<i style="--a:0.06"></i>`) {
		t.Error("empty heatmap cells should drive alpha via --a custom property, not element opacity")
	}
}

func TestStatsHTMLMobileLayoutAndShortcuts(t *testing.T) {
	html := renderTestStatsHTMLPage(t)

	if !strings.Contains(html, ".chart{padding:18px 18px 14px;overflow-x:auto;") {
		t.Error(".chart should enable overflow-x:auto for narrow viewports")
	}
	const mobileMedia = "@media screen and (max-width:650px){"
	idx := strings.Index(html, mobileMedia)
	if idx < 0 {
		t.Fatal("missing @media screen and (max-width:650px) block")
	}
	mobile := html[idx:]
	for _, want := range []string{
		"overflow-x:hidden",
		".totals{grid-template-columns:1fr",
		".heat{min-width:560px}",
		".cat{width:64px;height:auto}",
	} {
		if !strings.Contains(mobile, want) {
			t.Errorf("mobile layout missing %q", want)
		}
	}

	for _, want := range []string{
		`addEventListener('keydown'`,
		`e.key==='/'`,
		`input.focus()`,
		`e.key==='Escape'&&(a===input||input.value)`,
		`e.preventDefault()`,
		`input.blur()`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("keyboard shortcut script missing %q", want)
		}
	}
}
