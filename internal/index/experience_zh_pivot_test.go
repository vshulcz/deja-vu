package index

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func zhExperience(t *testing.T, project, sentence string) []ExperienceItem {
	t.Helper()
	setHome(t, t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	dir := t.TempDir()
	t.Setenv("DEJA_INDEX_DIR", dir)
	st := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	writeTestStore(t, dir, model.Session{
		Harness: "claude",
		ID:      project + "-01",
		Project: project,
		Started: st,
		Updated: st.Add(5 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "continue with the cleanup in this project", Time: st},
			{Role: "assistant", Text: sentence, Time: st.Add(time.Minute)},
		},
	})
	items, _, err := ProjectExperienceBounded(dir, []string{project}, false, 0)
	if err != nil {
		t.Fatalf("ProjectExperienceBounded(%q): %v", project, err)
	}
	return items
}

func TestZHPivotRecall(t *testing.T) {
	for _, tc := range []struct{ sentence, subject, replacement string }{
		{"放弃 Codex CUA，改用 Playwright，因为它能直接录制。", "Codex CUA", "Playwright"},
		{"放弃 TPCard + PageShell，改用 FormCard。", "TPCard + PageShell", "FormCard"},
		{"把 Popover + Command 替换成 NativeMenu。", "Popover + Command", "NativeMenu"},
		{"放弃 git commit --amend，改用 git commit --fixup。", "git commit --amend", "git commit --fixup"},
		{"放弃 Naïve Bayes，改用 LogisticRegression。", "Naïve Bayes", "LogisticRegression"},
	} {
		t.Run(tc.subject, func(t *testing.T) {
			items := zhExperience(t, "zh-decision", tc.sentence)
			wantSubject := strings.ToLower(tc.subject)
			for _, q := range []ExperienceQuery{{Text: tc.subject}, {AddedText: tc.subject}} {
				got := MatchExperience(items, q)
				if len(got) != 1 || got[0].Kind != ExperienceAbandoned || got[0].Subject != wantSubject || got[0].Replacement != tc.replacement {
					t.Errorf("Text=%q AddedText=%q: got %+v, want abandoned %s -> %s", q.Text, q.AddedText, got, wantSubject, tc.replacement)
				}
			}
		})
	}
}

// zhAbandoned writes the sentence as the reply of one session and returns
// what that project's experience promotes as abandoned, each item as
// "subject -> replacement", or the subject alone when there is none.
func zhAbandoned(t *testing.T, project, sentence string) []string {
	t.Helper()
	items := zhExperience(t, project, sentence)
	var got []string
	for _, it := range items {
		if it.Kind != ExperienceAbandoned {
			continue
		}
		if it.Replacement == "" {
			got = append(got, it.Subject)
		} else {
			got = append(got, it.Subject+" -> "+it.Replacement)
		}
	}
	slices.Sort(got)
	return got
}

type zhAbandonedCase struct {
	sentence string
	want     []string
}

func runZHAbandonedCases(t *testing.T, prefix string, cases []zhAbandonedCase) {
	t.Helper()
	for i, tc := range cases {
		t.Run(tc.sentence, func(t *testing.T) {
			if got := zhAbandoned(t, fmt.Sprintf("%s-%02d", prefix, i), tc.sentence); !slices.Equal(got, tc.want) {
				t.Errorf("abandoned %q, want %q", got, tc.want)
			}
		})
	}
}

// 删除, 移除 and 停用 say what was done to a thing: a file deleted, a test
// account disabled, a property taken off a table. Each was an abandoned
// approach, shown to the next session as one to avoid.
func TestZHDeleteIsNotAnAbandonedApproach(t *testing.T) {
	runZHAbandonedCases(t, "zh-delete", []zhAbandonedCase{
		{"已删除旧英文版本，现在写入中文版本。", nil},
		{"停用成员会退出这个人的全部登录。", nil},
		{"现在移除表格的分页属性，并重新添加底部的分页组件：", nil},
		{"收尾：停用了服务器上的测试账号，再更新文档。", nil},
		{"已经移除了初始的手动渲染代码。", nil},
		{"現在刪除舊的測試帳號和臨時目錄。", nil},
		// A choice in the same sentence still counts.
		{"删除了旧的缓存目录，以后不再用 Redis。", []string{"redis"}},
		{"不再用深色星空背景，改成和工作台一样的暖白色。", []string{"深色星空背景 -> 暖白色"}},
	})
}

// The Chinese patterns took any 2–20 runes up to a space, so the old term ran
// past a colon (手写词表：真词前后能接很多不同的字), stopped inside a mixed
// phrase (固定 for 固定 timeout) or kept half a verb (两个图标按钮替), and
// 使用 Y，不要用 X or 从 X 改为 Y found nothing at all.
func TestZHPivotFrames(t *testing.T) {
	runZHAbandonedCases(t, "zh-frame", []zhAbandonedCase{
		// Stop using X, with Y before or after it.
		{"用户气泡：浅灰背景加轻边框，不再用主色块。", []string{"主色块"}},
		{"你自己编排流程，不要用画布了。", []string{"画布"}},
		{"帮我配置然后启动吧，不要用官方构建镜像。", []string{"官方构建镜像"}},
		{"以后不要用全局锁。", []string{"全局锁"}},
		{"不过以后不要用全局锁。", []string{"全局锁"}},
		{"不要用系统自带 Python 装全局依赖。", []string{"系统自带 python"}},
		{"登录页改成单列居中表单，不再用旧的 TPCard + PageShell 风格。", []string{"旧的 tpcard + pageshell 风格"}},
		{"要我继续吗？我们不再用 Redis 做会话存储。", []string{"redis"}},
		{"列的 width 不要用固定像素，改用百分比，让所有列宽加起来正好 100%。", []string{"固定像素 -> 百分比"}},
		{"放弃国内直连，改走代理 + Tailscale 后，出站流量可以用免费额度。", []string{"国内直连 -> 代理 + Tailscale"}},
		{"给这个服务单独建一个代理组，使用稳定节点，不要用负载均衡。", []string{"负载均衡 -> 稳定节点"}},
		{"应该使用 Value.Check，不要使用 TypeCompiler.Compile。", []string{"typecompiler.compile -> Value.Check"}},
		// Use Y instead of X.
		{"使用嵌套选择器而不是后代选择器。", []string{"后代选择器 -> 嵌套选择器"}},
		{"在小屏幕上使用卡片布局替代表格：", []string{"表格 -> 卡片布局"}},
		{"现在更新 createItem 方法，使用行内样式而不是 className：", []string{"classname -> 行内样式"}},
		{"用 S256 而不是 plain：看到 challenge 也推不出 verifier。", []string{"plain -> S256"}},
		{"使用 **Grid 布局** 替代 **Flexbox**：将 display: flex 改为 display: grid。", []string{"flexbox -> Grid 布局"}},
		{"用统计代替手写词表：真词前后能接很多不同的字。", []string{"手写词表 -> 统计"}},
		{"用“前端负责人”代替“owner”：中文招呼里更自然。", []string{"owner -> 前端负责人"}},
		{"修正测试里用 effectiveTimeout 而非固定 timeout 推进模拟时钟的问题。", []string{"固定 timeout -> effectiveTimeout"}},
		// Replace X with Y: 替换为 / 替换成 on its own, the other verbs with a reason.
		{"更新了以下组件文件，将硬编码颜色替换为 CSS 变量：", []string{"硬编码颜色 -> CSS 变量"}},
		{"现在需要将 render 函数中的 img 标签替换为 NImage 组件：", []string{"img 标签 -> NImage 组件"}},
		{"然后把当前手写组件替换为 CLI 产物。", []string{"当前手写组件 -> CLI 产物"}},
		{"我会将原来复杂的 dom3 使用方式替换为简化版本：", []string{"原来复杂的 dom3 使用方式 -> 简化版本"}},
		{"把手写下拉彻底替换成 Popover + Command 组合，这一块是差异最大的根源。", []string{"手写下拉 -> Popover + Command 组合"}},
		{"放弃 Redis，改用 Valkey 替代 Redis。", []string{"redis -> Valkey"}},
		{"放弃 Redis，改用 Valkey 代替 Redis。", []string{"redis -> Valkey"}},
		{"放弃 Redis，改用 Valkey 取代 Redis。", []string{"redis -> Valkey"}},
		{"放弃 Redis，改用 Valkey 而非 Redis。", []string{"redis -> Valkey"}},
		{"放弃 Redis，改用 Valkey 而不是 Redis。", []string{"redis -> Valkey"}},
		{"以后不要用 Redis，改用 Valkey。", []string{"redis -> Valkey"}},
		{"以后不再用 Redis。", []string{"redis"}},
		{"现在放弃 Redis，以后可以考虑把老模块也替换成 Valkey。", []string{"redis"}},
		{"确认把 Redis 替换成 Valkey。", []string{"redis -> Valkey"}},
		{"可以把 Codex CUA 替换成 Playwright。", []string{"codex cua -> Playwright"}},
		{"我们会把 Codex CUA 替换成 Playwright。", []string{"codex cua -> Playwright"}},
		{"将 pg_advisory_lock 改为行级租约锁 + 心跳续期，因为会话断开时锁不会释放。", []string{"pg_advisory_lock -> 行级租约锁 + 心跳续期"}},
		{"已经修改了 redis.go，把 KEYS 换成了 SCAN，避免阻塞主线程。", []string{"keys -> SCAN"}},
		{"您希望将 JSON 字符串格式改为直接的对象格式，因为模板里要直接取字段。", []string{"json 字符串格式 -> 直接的对象格式"}},
		{"让我修改滚动体.js，将所有 class 样式改为行内样式，因为宿主页面会覆盖类名。", []string{"所有 class 样式 -> 行内样式"}},
		{"清掉租户兜底，并把飞书应用改为单例，因为一个部署只服务一个租户。", []string{"飞书应用 -> 单例"}},
		{"为了避免死锁，把全局锁换成分片锁。", []string{"全局锁 -> 分片锁"}},
		{"从 HS256 改为非对称签名，因为资源服务要用公钥验签。", []string{"hs256 -> 非对称签名"}},
	})
}

// The same verbs also ask, refuse, describe, quote, sit inside other words
// and report edits. Each sentence here became an abandoned approach.
func TestZHPivotVerbsThatGiveNothingUp(t *testing.T) {
	runZHAbandonedCases(t, "zh-not", []zhAbandonedCase{
		// Negated.
		{"不使用 Redisson 替代现有 Redis 原子语义。", nil},
		{"不能用代理服务器的连接地址代替出口地址。", nil},
		{"别直接把文件或数据库里的字串全局替换成 openai。", nil},
		{"我推荐你向后端倾斜，不是立即放弃前端、从零转成纯 Java 后端。", nil},
		{"不要用 MapStruct 替代所有边界判断：有领域语义时还是应该显式写 mapping。", nil},
		{"不用一上来就弃用 Hysteria2。", nil},
		{"弃用 Redis 而不是 Valkey。", nil},
		{"放弃使用 Redis 而不是 Valkey。", nil},
		{"禁用 Redis 而不是 Valkey。", nil},
		{"停用 Redis 而不是 Valkey。", nil},
		{"将来我们可以把 Codex CUA 替换成 Playwright。", nil},
		{"将来可以直接把 Codex CUA 替换成 Playwright。", nil},
		{"以后也可以把 Codex CUA 替换成 Playwright。", nil},
		{"以后，可以把 Codex CUA 替换成 Playwright。", nil},
		{"后续可以把 Codex CUA 替换成 Playwright。", nil},
		{"如果性能不够，可以把 Codex CUA 替换成 Playwright。", nil},
		{"可以考虑先放弃 Codex CUA，改用 Playwright。", nil},
		// Possibilities leave the choice open.
		{"将来可以把 Codex CUA 替换成 Playwright。", nil},
		{"以后可以 把 Codex CUA 替换成 Playwright。", nil},
		{"可以考虑把 Codex CUA 替换成 Playwright。", nil},
		// Asked or offered.
		{"要我现在把 webEvent 改成直接调用 events.Emit 吗？", nil},
		{"会话结束后前端需要把 live 替换成新的吗", nil},
		{"这里要不要把轮询换成 WebSocket？", nil},
		{"那个会话在等你决定：要不要用新构建替换测试服务器上的旧构建。", nil},
		{"是不是应该用 SCAN 替代 KEYS。", nil},
		// Quoted.
		{"我前面说“用 token 而不是 cookie”不够准确。", nil},
		// Part of another word.
		{"接下来补单元测试，并清理不再用的文案。", nil},
		{"删掉不再用到的 status.waiting 文案。", nil},
		{"术语表：每个概念一个中文名，以及不要使用的近义词。", nil},
		{"分别用修复前、修复后的 deja 跑 handoff，对比结果。", nil},
		{"这个字段的用途是记录 ISP 而不是 DCH。", nil},
		{"用国内可用替代品。", nil},
		{"把主题变量转换成 UnoCSS 需要的格式。", nil},
		{"封装层把错误响应转换成正常返回值。", nil},
		// Describing what code or a tool does.
		{"在 updateLegend 函数中，使用的是全局变量 index 而不是传入的 currentIndex 参数。", nil},
		{"改完后用一个故意写错的配置验证会报错而不是跳过。", nil},
		{"Uno 的 regex 会把整段注释替换成生成的 CSS。", nil},
		{"Repository 不应捕获数据库异常，否则会把基础设施故障错误地转换成业务 404。", nil},
		{"万一某个请求卡死了，10 秒后 Shutdown 就放弃等待并返回错误。", nil},
		// Edits with no reason given.
		{"我再做一轮小打磨：把界面文案从“技术说明”换成正常产品语气。", nil},
		{"和现在逻辑一样，只是把 !message 换成了更明确的 message === null。", nil},
		{"把用户附件小标签也一起换成配套的淡灰层。", nil},
		{"后台可以把默认换成别的智能体。", nil},
		{"我会把顶部的 Logo 换成一块像素风小铭牌，并检查手机端是否清晰。", nil},
		{"第二条规则将选中复选框里的勾号颜色修改为白色。", nil},
		{"我把用户消息换成淡灰底了，现在跑一遍检查。", nil},
		{"我已经按照您的要求将表格的列名修改为原图中的列名：", nil},
		{"已将仓库改为公开，公开前扫描了全部 git 历史。", nil},
		{"- **把“&”换成逗号**：原句里“前端”出现了三次，拆开后读起来更顺。", nil},
		// Values, not approaches.
		{"把超时从 30s 改为 60s，因为接口变慢了。", nil},
		{"把配置文件从 ./config/app.yaml 换成 ./config/prod.yaml，因为线上读的是它。", nil},
		{"接下来你只需要在客户端里把原来的地址换成 https://example.test/mcp 就可以用了。", nil},
		{"git commit --amend 把原来的 64e7b5e 替换成了新的 22bd9f9。", nil},
		{"把输出里的真实用户名替换成 /home/alex 再贴上来。", nil},
		{"出了问题，revert 一个 commit 就等于撤销一整个任务。", nil},
	})
}
