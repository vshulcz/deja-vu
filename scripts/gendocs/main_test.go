package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceHashIgnoresGeneratedBlocksAndDetectsProseEdits(t *testing.T) {
	base := "# deja\n\n<!-- badges:start -->\nold badge\n<!-- badges:end -->\n\n## Overview\nOriginal prose.\n"
	changedBlock := "# deja\n\n<!-- badges:start -->\nnew badge\n<!-- badges:end -->\n\n## Overview\nOriginal prose.\n"
	changedProse := "# deja\n\n<!-- badges:start -->\nnew badge\n<!-- badges:end -->\n\n## Overview\nUpdated prose.\n"

	h1 := sourceHash(base)
	h2 := sourceHash(changedBlock)
	h3 := sourceHash(changedProse)

	if h1 != h2 {
		t.Fatalf("generated-block edit moved hash: %s != %s", h1, h2)
	}
	if h1 == h3 {
		t.Fatalf("prose edit did not move hash: %s", h1)
	}
}

func TestCountTopLevelH2IgnoresFencedCodeAndH3(t *testing.T) {
	doc := "## One\n\n### Sub\n\n```md\n## Inside Fence\n```\n\n## Two\n"
	if got := countTopLevelH2(doc); got != 2 {
		t.Fatalf("countTopLevelH2() = %d, want 2", got)
	}
}

func TestSwitchersMatchRootAndExtensionPaths(t *testing.T) {
	locales := []rootLocale{
		{Code: "en", File: "README.md", Name: "English"},
		{Code: "zh", File: "docs/readme/README.zh.md", Name: "简体中文"},
		{Code: "ru", File: "docs/readme/README.ru.md", Name: "Русский"},
	}
	root := renderRootSwitcher("README.md", locales)
	wantRoot := `<p align="center">English | <a href="docs/readme/README.zh.md">简体中文</a> | <a href="docs/readme/README.ru.md">Русский</a></p>` + "\n"
	if root != wantRoot {
		t.Fatalf("root switcher:\ngot:  %q\nwant: %q", root, wantRoot)
	}
	zh := renderRootSwitcher("docs/readme/README.zh.md", locales)
	wantZh := `<p align="center"><a href="../../README.md">English</a> | 简体中文 | <a href="README.ru.md">Русский</a></p>` + "\n"
	if zh != wantZh {
		t.Fatalf("zh switcher:\ngot:  %q\nwant: %q", zh, wantZh)
	}

	extLocales := []extLocale{
		{Code: "zh", Name: "简体中文"},
		{Code: "ru", Name: "Русский"},
	}
	if got := renderExtReadmeSwitcher("kimi", extLocales); !strings.Contains(got, "extensions/kimi/docs/ru.md") {
		t.Fatalf("unexpected ext README switcher: %q", got)
	}
	wantExtDoc := "[English](../README.md) | 简体中文 | [Русский](ru.md)\n"
	if got := renderExtDocSwitcher("zh", extLocales); got != wantExtDoc {
		t.Fatalf("ext doc switcher:\ngot:  %q\nwant: %q", got, wantExtDoc)
	}
}

func TestCheckDocContentCatchesMetricsForbiddenHeadersAndImages(t *testing.T) {
	bad := "## ## Broken\n99.8% stale\n<img src=\"assets/demo.gif\">\n"
	errs := checkDocContent("docs/readme/README.zh.md", bad, []string{"97.2%"}, []string{"99.8%"}, true)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{"97.2%", "99.8%", "double heading", "non-absolute image URL"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error mentioning %q, got:\n%s", want, joined)
		}
	}
}

func TestRunCheckCatchesStaleStampAndStrayExtLocale(t *testing.T) {
	tmp := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("docs/registry/registry.json", `{"harnesses":[{"id":"claude","display_name":"Claude Code","capabilities":{"mcp":true,"auto":true,"skill":true,"command":true,"resume":true,"handoff":"exec"}}]}`)
	mustWrite("docs/readme/i18n.json", `{
  "root_locales": [
    {"code":"en","file":"README.md","name":"English"},
    {"code":"zh","file":"docs/readme/README.zh.md","name":"简体中文"}
  ],
  "ext_locales": [{"code":"zh","name":"简体中文"}],
  "required_metrics": ["97.2%"],
  "forbidden_tokens": ["99.8%"],
  "strings": {
    "en": {
      "badges":{"website":"W","live_demo":"D","docs":"Doc","docs_url":"https://example.com","benchmarks":"B","compare":"C","architecture":"A"},
      "install_hero":{"comment":"install","caption":"more"},
      "metrics":{"recall_title":"R","recall_value":"97.2%","recall_sub":"500","token_title":"T","token_value":"58%","token_sub":"s","speed_title":"S","speed_value":"13.6 s","speed_sub":"0.7"},
      "compare":{"heading":"H","headers":["T","E","N","M","B","R"],"deja":["{{harnesses}}","b","c","d","e"],"claude_mem":["a","b","c","d","e"],"mempalace":["a","b","c","d","e"],"agentmemory":["a","b","c","d","e"],"mem0":["a","b","c","d","e"],"footnote":"f"},
      "matrix":{"summary":"S","headers":["H","M","A","S","C","R","H","N"],"paste":"paste","legend":"L"},
      "packages":{"headers":["H","P","I"]}
    },
    "zh": {
      "badges":{"website":"官网","live_demo":"演示","docs":"文档","docs_url":"https://example.com","benchmarks":"评测","compare":"对比","architecture":"架构"},
      "install_hero":{"comment":"安装","caption":"更多"},
      "metrics":{"recall_title":"召回","recall_value":"97.2%","recall_sub":"500","token_title":"成本","token_value":"58%","token_sub":"s","speed_title":"速度","speed_value":"13.6 s","speed_sub":"0.7"},
      "compare":{"heading":"对比","headers":["T","E","N","M","B","R"],"deja":["{{harnesses}}","b","c","d","e"],"claude_mem":["a","b","c","d","e"],"mempalace":["a","b","c","d","e"],"agentmemory":["a","b","c","d","e"],"mem0":["a","b","c","d","e"],"footnote":"f"},
      "matrix":{"summary":"支持","headers":["H","M","A","S","C","R","H","N"],"paste":"粘贴","legend":"L"},
      "packages":{"headers":["H","P","I"]}
    }
  }
}`)

	template := `97.2%
<!-- lang-switcher:start -->
<!-- lang-switcher:end -->
<!-- badges:start -->
<!-- badges:end -->
<!-- install-hero:start -->
<!-- install-hero:end -->
<!-- metrics:start -->
<!-- metrics:end -->
<!-- compare:start -->
<!-- compare:end -->
## Section One
<!-- matrix:start -->
<!-- matrix:end -->
<!-- packages:start -->
<!-- packages:end -->
`
	mustWrite("README.md", template)
	mustWrite("docs/readme/README.zh.md", template)
	mustWrite("extensions/demo/README.md", "# demo\n<!-- ext-lang-switcher:start -->\n<!-- ext-lang-switcher:end -->\n")
	mustWrite("extensions/demo/docs/zh.md", "# demo\n<!-- ext-lang-switcher:start -->\n<!-- ext-lang-switcher:end -->\n")

	if err := run(tmp, false, true); err != nil {
		t.Fatalf("stamp run failed: %v", err)
	}
	if err := run(tmp, true, false); err != nil {
		t.Fatalf("expected check to pass right after stamp: %v", err)
	}
	stampedZh, err := os.ReadFile(filepath.Join(tmp, "docs", "readme", "README.zh.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stampedZh), "| **deja-vu** | 1 | b | c | d | e |") {
		t.Fatalf("expected rendered compare harness count in README.zh.md, got:\n%s", string(stampedZh))
	}

	// Add a stray extension locale file and mutate README.md prose to stale the stamp.
	mustWrite("extensions/demo/docs/fr.md", "# stray\n")
	b, _ := os.ReadFile(filepath.Join(tmp, "README.md"))
	mustWrite("README.md", string(b)+"\nextra prose\n")

	err = run(tmp, true, false)
	if err == nil {
		t.Fatal("expected check to fail on stale stamp and stray extension locale")
	}
	msg := err.Error()
	if !strings.Contains(msg, "source-sha256") || !strings.Contains(msg, "fr.md") {
		t.Fatalf("expected stamp and stray-locale errors, got:\n%s", msg)
	}
}

func TestCheckNpmHarnessCountAndLandingHreflang(t *testing.T) {
	reg := registry{Harnesses: make([]registryEntry, 5)}
	tmp := t.TempDir()

	writeFile := func(rel, content string) {
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Absent files are skipped gracefully (synthetic workspace support).
	var errs []string
	checkNpmHarnessCount(tmp, reg, &errs)
	checkLandingHreflang(tmp, &errs)
	if len(errs) != 0 {
		t.Fatalf("expected empty errors when optional repo files are absent, got: %v", errs)
	}

	// Mismatched npm count and incomplete landing pages fail.
	writeFile("npm/package.json", `{"description":"Memory for Claude Code, Codex, and 2 more agents."}`)
	validHreflangs := `<link rel="alternate" hreflang="en" href="https://vshulcz.github.io/deja-vu/">
<link rel="alternate" hreflang="ru" href="https://vshulcz.github.io/deja-vu/ru/">
<link rel="alternate" hreflang="zh-Hans" href="https://vshulcz.github.io/deja-vu/zh/">
<link rel="alternate" hreflang="x-default" href="https://vshulcz.github.io/deja-vu/">`
	writeFile("docs/index.html", validHreflangs)
	writeFile("docs/ru/index.html", `<link rel="alternate" hreflang="en" href="https://vshulcz.github.io/deja-vu/">`)

	checkNpmHarnessCount(tmp, reg, &errs)
	checkLandingHreflang(tmp, &errs)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{"advertises 4 harnesses", "docs/zh/index.html", `hreflang="zh-Hans"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected error containing %q, got:\n%s", want, joined)
		}
	}

	// Both "for ..." and "across ..." formats pass when counts match and all landing pages are symmetric.
	writeFile("docs/ru/index.html", validHreflangs)
	writeFile("docs/zh/index.html", validHreflangs)
	for _, desc := range []string{
		"Local memory for Claude Code, Codex, Cursor, and 2 more coding agents.",
		"Session history across Claude Code, Codex, and 3 more agents.",
	} {
		writeFile("npm/package.json", `{"description":"`+desc+`"}`)
		errs = nil
		checkNpmHarnessCount(tmp, reg, &errs)
		checkLandingHreflang(tmp, &errs)
		if len(errs) != 0 {
			t.Fatalf("expected %q and symmetric hreflangs to pass, got: %v", desc, errs)
		}
	}
}
