package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func renderViewFixtureHTML(t *testing.T) string {
	t.Helper()
	dir := viewFixtureIndex(t)
	out := filepath.Join(t.TempDir(), "view.html")
	path, _, err := writeViewHTML(dir, out)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestViewA11yTabSemantics(t *testing.T) {
	html := renderViewFixtureHTML(t)

	if !strings.Contains(html, `<div class="tabs" role="tablist"`) {
		t.Fatal("missing role=\"tablist\" on .tabs container")
	}

	tabs := []struct {
		name     string
		selected string
		tabindex string
	}{
		{"sessions", "true", "0"},
		{"map", "false", "-1"},
		{"recalls", "false", "-1"},
		{"notes", "false", "-1"},
	}

	for _, tab := range tabs {
		btnRe := regexp.MustCompile(`<button[^>]*role="tab"[^>]*id="tab-btn-` + tab.name + `"[^>]*aria-controls="tab-` + tab.name + `"[^>]*aria-selected="` + tab.selected + `"[^>]*tabindex="` + tab.tabindex + `"[^>]*data-tab="` + tab.name + `"`)
		if !btnRe.MatchString(html) {
			t.Fatalf("tab button %q missing expected ARIA tab attributes", tab.name)
		}
		panelRe := regexp.MustCompile(`<div id="tab-` + tab.name + `"[^>]*role="tabpanel"[^>]*aria-labelledby="tab-btn-` + tab.name + `"`)
		if !panelRe.MatchString(html) {
			t.Fatalf("tab panel %q missing role=\"tabpanel\" or aria-labelledby", tab.name)
		}
	}

	for _, want := range []string{
		`setAttribute('aria-selected'`,
		`x.tabIndex=on?0:-1`,
		`ArrowRight`,
		`ArrowLeft`,
		`Home`,
		`End`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing tab keyboard/ARIA sync fragment %q", want)
		}
	}
}

func TestViewA11yInteractiveElementsAndShortcuts(t *testing.T) {
	html := renderViewFixtureHTML(t)

	for _, fn := range []string{"function rowS(", "function rowR("} {
		idx := strings.Index(html, fn)
		if idx < 0 {
			t.Fatalf("missing %s", fn)
		}
		lineEnd := strings.IndexByte(html[idx:], '\n')
		if lineEnd < 0 {
			lineEnd = len(html) - idx
		}
		line := html[idx : idx+lineEnd]
		for _, attr := range []string{`role="button"`, `tabindex="0"`, `aria-expanded="false"`, `toggleRow(this)`} {
			if !strings.Contains(line, attr) {
				t.Fatalf("%s missing %q", fn, attr)
			}
		}
	}

	if !strings.Contains(html, `<div class="map-card" role="button" tabindex="0"`) {
		t.Fatal(".map-card missing role=\"button\" and tabindex=\"0\"")
	}

	for _, want := range []string{
		`function toggleRow(el)`,
		`aria-expanded`,
		`e.key==='Enter'||e.key===' '`,
		`e.preventDefault()`,
		`e.key==='/'`,
		`q.focus()`,
		`e.key==='Escape'`,
		`q.blur()`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing keyboard interaction fragment %q", want)
		}
	}
}

func TestViewA11yMediaQueriesAndThemes(t *testing.T) {
	html := renderViewFixtureHTML(t)

	for _, want := range []string{
		`@media (prefers-color-scheme: light)`,
		`@media (prefers-reduced-motion: reduce)`,
		`@media (max-width: 640px)`,
		`.map-grid{grid-template-columns:1fr}`,
		`:focus-visible`,
		`.row .t{color:var(--hi)}`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing CSS accessibility/responsive rule %q", want)
		}
	}
}
