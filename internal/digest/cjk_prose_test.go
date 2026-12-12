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
