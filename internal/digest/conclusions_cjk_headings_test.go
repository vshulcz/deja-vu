package digest

import (
	"strings"
	"testing"
)

// Chinese headings were unknown, so a reply laid out under them was summed up
// by its opening line and a bare heading: "…不再崩溃。 原因." with the cause left
// out. A numbered heading hid even an English label ("1. Root cause.").
func TestConclusionsChineseAndNumberedHeadings(t *testing.T) {
	const (
		opening = "已定位并修复，`npm run lint` 现在可以正常跑完，不再崩溃。\n\n"
		cause   = "eslint-plugin 5.0.0-beta.3 把文件 URL 当成路径传给 ESLint，entryFilter 在每个文件上都会抛错。\n\n"
		change  = "在 package.json 里把插件固定到 4.4.1。"
		hotKeys = "已完成热点键统计，保留原有全局 sync.Mutex，未执行 git commit。\n\n### 改动内容\n\n- 新增 HotKeys()，返回当前秒的热点键列表。\n\n"
	)
	for _, tc := range []struct {
		name   string
		msg    string
		want   []string
		forbid []string
	}{
		{"pure_chinese",
			"问题已修复。所有测试现在都能正常跑完。\n\n### 原因\n\n" +
				"并发刷新时分片锁未在异常分支释放，导致后续请求全部死锁。\n\n### 修改内容\n\n改为读写锁并统一在函数退出时释放锁。",
			[]string{"并发刷新时分片锁未在异常分支释放，导致后续请求全部死锁。", "改为读写锁并统一在函数退出时释放锁。"},
			[]string{"问题已修复。", "所有测试现在都能正常跑完。", "原因.", "修改内容."}},
		{"real_reply", opening + "### 原因\n\n" + cause + "### 改动\n\n" + change,
			[]string{"entryFilter", "4.4.1"}, []string{"原因.", "改动."}},
		{"changes_and_verification", hotKeys + "### 验证结果\n\ngo test ./... 全部通过。",
			[]string{"HotKeys"}, []string{"改动内容.", "验证结果."}},
		{"traditional",
			"已定位並修復，`npm run lint` 現在可以正常跑完，不再崩潰。\n\n### 問題原因\n\n" +
				"eslint-plugin 5.0.0-beta.3 把檔案 URL 當成路徑傳給 ESLint，entryFilter 在每個檔案上都會拋錯。\n\n" +
				"### 修改內容\n\n在 package.json 裡把外掛固定到 4.4.1。",
			[]string{"entryFilter", "4.4.1"}, []string{"問題原因.", "修改內容."}},
		{"fullwidth_colon_heading", opening + "### 原因：\n\n" + cause + "### 改动：\n\n" + change,
			[]string{"entryFilter", "4.4.1"}, []string{"原因：", "改动："}},
		{"fullwidth_colon_bold_heading", opening + "**原因：**\n\n" + cause + "**改动：**\n\n" + change,
			[]string{"entryFilter", "4.4.1"}, []string{"原因：", "改动："}},
		{"fullwidth_colon_bold_label", opening + "**原因**：" + cause + "**改动**：" + change,
			[]string{"entryFilter", "4.4.1"}, []string{"已定位并修复"}},
		{"numbered", opening + "### 1. 根本原因\n\n" + cause + "### 2. 改动\n\n" + change,
			[]string{"entryFilter", "4.4.1"}, []string{"根本原因.", "改动."}},
		{"chinese_numerals", opening + "## 一、原因\n\n" + cause + "### 2、改动\n\n" + change,
			[]string{"entryFilter", "4.4.1"}, []string{"一、原因", "2、改动"}},
		{"parenthesized_numeral", hotKeys + "### （二）验证结果\n\ngo test ./... 全部通过。",
			[]string{"HotKeys"}, []string{"改动内容.", "验证结果"}},
		{"numbered_english",
			"Fixed the lint crash so `npm run lint` completes cleanly.\n\n### 1. Root cause\n\n" +
				"eslint-plugin 5.0.0-beta.3 passed file URLs as paths to ESLint, so entryFilter threw on every file.\n\n" +
				"### 2. Changes\n\nPinned the plugin to 4.4.1 in package.json.",
			[]string{"entryFilter", "4.4.1"}, []string{"Root cause.", "Changes."}},

		// Guards: what already worked.
		{"english",
			"Fixed the lint crash so `npm run lint` completes cleanly.\n\n### Root cause\n\n" +
				"eslint-plugin 5.0.0-beta.3 passed file URLs as paths to ESLint, so entryFilter threw on every file.\n\n" +
				"### Changes\n\nPinned the plugin to 4.4.1 in package.json.",
			[]string{"entryFilter", "4.4.1"}, []string{"Root cause.", "Changes."}},
		{"russian",
			"Проблема локализована и исправлена, `npm run lint` теперь завершается без падений.\n\n### Причина\n\n" +
				"Плагин eslint-plugin 5.0.0-beta.3 передавал URL файла вместо пути в ESLint, из-за чего entryFilter падал на каждом файле.\n\n" +
				"### Изменения\n\nЗафиксировали плагин на версии 4.4.1 в package.json.",
			[]string{"entryFilter", "4.4.1"}, []string{"Причина.", "Изменения."}},
		{"chinese_without_headings", strings.TrimSpace(cause) + "已" + change,
			[]string{"entryFilter", "4.4.1"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := conclusionSession(tc.msg)
			for fn, got := range map[string][]string{
				"SubstantialConclusions": SubstantialConclusions(s, 400, 1),
				"Conclusions":            Conclusions(s, 400, 1),
			} {
				if len(got) != 1 {
					t.Fatalf("%s = %#v, want one line", fn, got)
				}
				for _, w := range tc.want {
					if !strings.Contains(got[0], w) {
						t.Errorf("%s = %q, missing %q", fn, got[0], w)
					}
				}
				for _, bad := range tc.forbid {
					if strings.Contains(got[0], bad) {
						t.Errorf("%s = %q, holds %q", fn, got[0], bad)
					}
				}
			}
		})
	}
}

// A Chinese heading that only frames a reply goes, as "Summary" does; one that
// names the content stays.
func TestStripAssistantBoilerplateChineseHeadings(t *testing.T) {
	if got := StripAssistantBoilerplate("### 总结\n\n改完了。"); strings.Contains(got, "总结") || !strings.Contains(got, "改完了。") {
		t.Errorf("framing heading kept: %q", got)
	}
	if got := StripAssistantBoilerplate("### 2. 分片锁\n\n按键哈希分成 16 个分片。"); !strings.Contains(got, "分片锁") {
		t.Errorf("content heading lost: %q", got)
	}
}

func TestOutcomeCJK(t *testing.T) {
	for _, tc := range []struct {
		name, heading, body string
		want                bool
	}{
		{"boundary/six", "原因", "缓存已修复了。", true},
		{"boundary/five", "原因", "缓存已修复。", false},
		{"boundary/thin", "原因", "见上。", false},
		{"boundary/question", "原因", "缓存已修复了吗？", false},
		{"Japanese", "Root cause", "キャッシュが古かった。", true},
		{"Korean", "Root cause", "잠금이 해제되지 않았습니다.", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tail := "### " + tc.heading + "\n\n" + tc.body
			got, ok := preferOutcomeMarkdownSection("问题已修复。\n\n"+tail, false)
			if ok != tc.want || (ok && got != tail) {
				t.Errorf("selected = %t, want %t, got %q", ok, tc.want, got)
			}
		})
	}
}

func TestFullwidthHeadingColon(t *testing.T) {
	for name, clean := range map[string]func(string) string{
		"StripAssistantBoilerplate": StripAssistantBoilerplate,
		"stripMarkdownHeadings":     stripMarkdownHeadings,
	} {
		t.Run(name, func(t *testing.T) {
			if got := clean("### 注意事项："); got != "注意事项：" {
				t.Errorf("got %q, want %q", got, "注意事项：")
			}
		})
	}
}
