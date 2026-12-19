package digest

import (
	"strings"
	"testing"
)

// Technical Chinese glues paths and English terms to the sentence. Such a line
// is what a session ends on, and the prose gate used to drop it: the handoff's
// "Where it stopped" lost exactly the message that said what was left.
func TestMixedChineseTechnicalLineIsProse(t *testing.T) {
	for _, line := range []string{
		"已经修改了internal/cache/redis.go，把KEYS换成了SCAN。运行go test ./internal/cache/...全部通过。还剩下：压测验证新的连接池参数。",
		"把vite.config.ts里的server.hmr改回true之后，热更新恢复正常，webpack的配置已经删掉了。",
	} {
		if got := MessageText(line); got == "" {
			t.Errorf("MessageText dropped a mixed Chinese line: %q", line)
		}
	}
	for _, dump := range []string{
		`{"name":"张三","city":"北京","addr":"上海市浦东新区","id":"a1b2c3d4e5f6a7b8c9d0e1f2"}`,
	} {
		if looksLikeProse(dump) {
			t.Errorf("a JSON blob with Chinese values read as prose: %q", dump)
		}
	}
}

// A Chinese paragraph has no spaces, and two hundred characters of it read as
// one unbroken token: a pasted blob.
func TestLongChineseParagraphIsNotADataDump(t *testing.T) {
	para := strings.Repeat("我们排查了连接池配置，发现最大空闲连接数设置得太小，导致高峰期频繁建立新连接。", 6)
	if looksLikeDataDump(para) {
		t.Fatalf("a %d-rune Chinese paragraph read as a data dump", len([]rune(para)))
	}
	if !looksLikeDataDump(strings.Repeat("a1B2c3D4", 40)) {
		t.Fatal("a 320-rune unbroken token no longer reads as a dump")
	}
}

func TestChineseDecisionMarkers(t *testing.T) {
	for _, line := range []string{
		"我检查了连接池配置，我们决定把连接池大小改成50，并且加上超时重试。",
		"最终方案：统一按照主键升序加锁。",
		"根本原因是两个事务的加锁顺序不一致。",
	} {
		if !CarriesDecision(line) {
			t.Errorf("CarriesDecision(%q) = false", line)
		}
	}
	if CarriesDecision("这个方案是不是有问题？") {
		t.Error("a question about a plan read as a decision")
	}
}

// Technical Chinese has spaces only around the code it quotes, so each clause
// between two code spans is one field with its punctuation inside, and the
// listing rule counted an agent's bullet as an `ls` line. A handoff from an
// Antigravity answer kept its headings and lost the bullets under them. The
// link, the bold label and the full-width colon are not the cause: the bullet
// with none of them was dropped the same way.
func TestTechnicalChineseBulletIsNotAListing(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{
			name: "file link, bold label and full-width colon",
			line: "- **[package.json](file:///home/u/work/app/package.json#L52)**：仅改动一个直接开发依赖，将 `devDependencies.vue-tsc` 从 `^1.8.22` 升级为 `^2.2.12`（`typescript` 的版本范围 `^5.3.2` 及实际安装的 `5.8.3` 保持不变）。",
		},
		{
			name: "the same bullet without the link and the bold",
			line: "- package.json：将 `devDependencies.vue-tsc` 从 `^1.8.22` 升级为 `^2.2.12`（`typescript` 的版本范围 `^5.3.2` 及实际安装的 `5.8.3` 保持不变）。",
		},
		{
			name: "file link inside the sentence",
			line: "- 新版 `vue-tsc@2.2.12` 依赖的 `@volar/typescript@2.4.15` 在 [runTsc.js](file:///home/u/work/app/node_modules/@volar/typescript/lib/quickstart/runTsc.js#L24-L41) 中专门兼容了 TypeScript 5.7+ 的 `tsc.js` shim。",
		},
		{
			name: "no link, no bold, no colon",
			line: "- 相比降级/锁死 TypeScript（会丢失新版 TS 的特性和修复）或手动 patch `node_modules`，升级 `vue-tsc` 是改动最小、且能保留当前 TypeScript `5.8.3` 与现有类型检查配置的方案。",
		},
		{
			name: "Japanese, the same shape",
			line: "- `vue-tsc` を `^1.8.22` から `^2.2.12` に上げ、`typescript` の範囲 `^5.3.2` と実際に入っている `5.8.3` はそのまま残しました。",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if looksLikeListingDump(tt.line) {
				t.Errorf("read as a listing: %q", tt.line)
			}
			if got := MessageText(tt.line); got != tt.line {
				t.Errorf("MessageText = %q, want the bullet kept whole", got)
			}
		})
	}
}

// Full-width parentheses are left out of the marks on purpose: a file that was
// downloaded twice is "报告（1）.docx", and a listing of such files is still a
// listing.
func TestAChineseFileListingIsStillAListing(t *testing.T) {
	for _, line := range []string{
		"报告.docx 会议纪要.txt 设计文档.md 需求说明.pdf 测试用例.xlsx 周报.md 月报.md 年报.md",
		"-rw-r--r-- 1 u staff 1234 Dec 18 10:00 报告（终版）.docx",
	} {
		if !looksLikeListingDump(line) {
			t.Errorf("a listing got through: %q", line)
		}
	}
}
