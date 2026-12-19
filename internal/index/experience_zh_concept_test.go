package index

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// zhConceptSubjects writes the sentence as the reply of n sessions of one
// project and returns the concept subjects that project's experience promotes.
func zhConceptSubjects(t *testing.T, project, sentence string, n int) []string {
	t.Helper()
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ss := make([]model.Session, 0, n)
	for i := range n {
		st := t0.Add(time.Duration(i) * time.Hour)
		ss = append(ss, model.Session{
			Harness: "claude",
			ID:      fmt.Sprintf("%s-%02d", project, i),
			Project: project,
			Started: st,
			Updated: st.Add(5 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: fmt.Sprintf("open thread number %d for this case", i), Time: st},
				{Role: "assistant", Text: sentence, Time: st.Add(time.Minute)},
			},
		})
	}
	writeTestStore(t, dir, ss...)
	items, _, err := ProjectExperienceBounded(dir, []string{project}, false, 0)
	if err != nil {
		t.Fatalf("ProjectExperienceBounded(%q): %v", project, err)
	}
	var subs []string
	for _, it := range items {
		if it.Kind == ExperienceConcept {
			subs = append(subs, it.Subject)
		}
	}
	return subs
}

// A Chinese sentence repeated across sessions promoted its phrases: on a
// 33-session corpus 24 of 26 Chinese concepts were phrases like 会直接用 and
// 只告诉, while bare English such as "session log" never qualifies. A Han
// term now needs what a Latin one does: quotes, a definition, or the curated
// technical list. Japanese keeps bare runs.
func TestZHConceptNeedsEvidence(t *testing.T) {
	setHome(t, t.TempDir())
	for i, tc := range []struct {
		name     string
		sentence string
		sessions int
		want     []string // every promoted subject in an unspaced script
	}{
		// From the corpus: each recurred, and every Chinese phrase in it
		// but the two technical terms was promoted.
		{"recall_prompt", "我会直接用 Deja MCP 的 recall 模式查询。", 2, nil},
		{"search_prompt", `用 deja 这个 MCP 工具（mode=recall）搜索 "lint 崩溃"，只告诉我搜到了几个会话、第一个会话的 id 前 8 位。`, 2, nil},
		{"doctor_line", "我在 Linux 上跑 deja doctor，codex 那一行显示：", 2, nil},
		{"typecheck_fix", "帮我查一下原因并修好，修完确认 npm run type-check 能通过（如果有真实的类型错误也一起修掉）。", 2, []string{"类型错误"}},
		{"incompatible", "vue-tsc@1.8.27 与项目实际安装的 TypeScript@5.8.3 不兼容。", 2, nil},
		{"repro_plan", "我会先复现报错，检查 vue-tsc 和 TypeScript 的版本及调用链，再修复并运行完整的类型检查。", 2, []string{"类型检查"}},
		{"locate_prompt", "帮我在代码里找到这一行是哪里生成的，判断这算不算 bug、影响有多大（只是显示问题，还是也会去扫描这个目录），给出结论和建议的修法。", 2, nil},
		{"regex_crash", "vue-tsc 启动时会匹配 TypeScript 的内部源码，部分 TypeScript 版本修改了源码结构，导致正则匹配失败，类型检查还没开始就崩溃了。", 2, []string{"类型检查"}},
		{"report_prompt", "改完告诉我改了什么、为什么。", 2, nil},
		{"no_commit", "未执行 git commit。", 2, nil},
		{"exit_error", "npm run type-check 直接报错退出了：", 2, nil},

		// They end like a technical word, and are still phrases.
		{"ends_like_check", "配置加载完之后，紧接着检查了所有上游节点的状态。", 2, nil},
		{"ends_like_timer", "服务重启之后，会记录触发定时器，再恢复任务队列。", 2, nil},
		{"ends_like_code", "这次只做了日志排查，未修改任何代码，直接回退了配置。", 2, nil},
		{"ends_like_stdlib", "这个命令行工具为了减少依赖，只用标准库，不引入第三方包。", 2, nil},

		// A Latin word glued to Han is no term either.
		{"glued_latin", "升级到 v2版本 之后，recall 明显变慢了。", 2, nil},

		// One term, bare, quoted and defined.
		{"bare", "这次把分片锁的粒度调小了，热点键不再互相阻塞。", 2, nil},
		{"quoted", "这次把「分片锁」的粒度调小了，热点键不再互相阻塞。", 2, []string{"分片锁"}},
		{"defined", "分片锁用来保护热点键，按键的哈希把一把锁拆成多份。", 1, []string{"分片锁"}},

		// A curated term needs nothing more, in either script.
		{"curated", "这个服务的连接池在高并发下经常耗尽，需要调大上限。", 2, []string{"连接池"}},
		{"curated_added", "系统把过期的会话记录都归档到冷存储里。", 2, []string{"会话记录"}},
		{"curated_traditional", "這個模組的讀寫鎖很容易在高併發下產生競爭。", 2, []string{"读写锁"}},

		// Hiragana particles end a Japanese run at a word edge.
		{"japanese", "世代番号を更新してからシャードマップを書き直します。", 2, []string{"シャードマップ", "世代番号"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, sub := range zhConceptSubjects(t, fmt.Sprintf("zh-evidence-%02d", i), tc.sentence, tc.sessions) {
				if hasUnspacedScript(sub) {
					got = append(got, sub)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("promoted %q, want %q", got, tc.want)
			}
		})
	}
}
