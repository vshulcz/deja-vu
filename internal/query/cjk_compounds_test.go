package query

import (
	"slices"
	"testing"
)

func TestCJKTechnicalCompoundsSimplifiedAndTraditional(t *testing.T) {
	simp := CJKTechnicalCompounds("排查连接池在高并发下的内存泄漏和竞态条件")
	for _, want := range []string{"连接池", "内存泄漏", "竞态条件"} {
		if !slices.Contains(simp, want) {
			t.Errorf("CJKTechnicalCompounds(simp) = %v, missing %q", simp, want)
		}
	}

	trad := CJKTechnicalCompounds("排查連接池在高並發下的內存泄漏和競態條件")
	for _, want := range []string{"連接池", "內存泄漏", "競態條件"} {
		if !slices.Contains(trad, want) {
			t.Errorf("CJKTechnicalCompounds(trad) = %v, missing %q", trad, want)
		}
	}

	if got := CJKTechnicalCompounds("pure ascii query"); got != nil {
		t.Errorf("CJKTechnicalCompounds(ascii) = %v, want nil", got)
	}

	terms := RelevanceTerms("为什么连接池会出现内存泄漏？")
	for _, want := range []string{"连接池", "内存泄漏", "连接", "内存", "泄漏"} {
		if !slices.Contains(terms, want) {
			t.Errorf("RelevanceTerms = %v, missing %q", terms, want)
		}
	}
}

// A bare Chinese term becomes an experience concept only from this list, so
// each added word must match, in either script, and stay whole in a question.
func TestCJKTechnicalCompoundsAddedTerms(t *testing.T) {
	for text, want := range map[string][]string{
		"先跑类型检查，修掉编译错误、类型错误和语法错误":          {"类型检查", "编译错误", "类型错误", "语法错误"},
		"再补令牌桶、熔断器和过滤器":                    {"令牌桶", "熔断器", "过滤器"},
		"用互斥锁、读写锁和分布式锁保证线程安全，并保存会话记录和对话记录": {"互斥锁", "读写锁", "分布式锁", "线程安全", "会话记录", "对话记录"},
		"排查類型檢查失敗和讀寫鎖死鎖":                   {"類型檢查", "讀寫鎖"},
	} {
		got := CJKTechnicalCompounds(text)
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("CJKTechnicalCompounds(%q) = %v, missing %q", text, got, w)
			}
		}
	}
	if terms := RelevanceTerms("为什么类型检查会失败？"); !slices.Contains(terms, "类型检查") {
		t.Errorf("RelevanceTerms = %v, missing 类型检查", terms)
	}
}
