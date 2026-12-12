package index

import (
	"slices"
	"testing"
)

func zhDefinitionalConcepts(t *testing.T, sent string) []string {
	t.Helper()
	es := makeExpSentence(sent, false)
	var got []string
	extractDefinitionalConceptsFromSentence(&es, func(raw, _ string, _, def bool) {
		disp := cleanExpToken(raw)
		if normalizeExpSubject(disp) != "" && isValidConceptToken(disp, def || hasQuoteDelimiters(raw)) {
			got = append(got, disp)
		}
	})
	return got
}

// Speech puts a pronoun, a modal or a hedge in front of 就是 / 是一个 / 用来 as
// often as a term. Each was a concept, and matched by substring every later
// prompt saying the same everyday words.
func TestZHDefinitionSubjectIsATermNotFraming(t *testing.T) {
	keep := map[string]string{
		"令牌桶是一种限流算法，按固定速率放令牌": "令牌桶",
		"连接池负责复用数据库连接，减少握手开销": "连接池",
		"熔断器用来在下游故障时快速失败":     "熔断器",
		"过滤器负责在请求进入前校验签名和时间戳": "过滤器",
		"缓存就是一份放在内存里的热点数据副本":  "缓存",
	}
	for sent, want := range keep {
		if got := zhDefinitionalConcepts(t, sent); !slices.Contains(got, want) {
			t.Errorf("%q: got %q, want %q among them", sent, got, want)
		}
	}
	for _, sent := range []string{
		"这其实就是一个缓存问题，和网络无关",
		"我们可以用来做限流，避免打满下游",
		"你应该就是想知道为什么会超时",
		"不需要负责这个模块的部署流程",
		"想知道的就是这个参数的默认值是多少",
		"过一遍就是把所有测试再跑一次",
		"这个函数是一个纯函数，没有副作用",
		"具体就是把配置文件里的端口改掉",
	} {
		if got := zhDefinitionalConcepts(t, sent); len(got) > 0 {
			t.Errorf("%q: framing taken as a concept: %q", sent, got)
		}
	}
}

// The content-run cut used every function rune, and 对, 会, 由 are the inside of
// a word as often as not: 对话记录 came out as 话记录. A run is still a phrase
// rather than a term — without a dictionary nothing tells 会话管理逻辑改过 from
// 会话管理逻辑 — but it no longer starts or ends in the middle of a word.
func TestZHContentRunsAreNotCutInsideAWord(t *testing.T) {
	if got := extractUnspacedCJKContentRuns("插件的对话记录"); !slices.Equal(got, []string{"对话记录"}) {
		t.Errorf("runs %q, want [对话记录]", got)
	}
	for sent, fragments := range map[string][]string{
		"这些插件的对话记录存放在工作区目录":   {"话记录", "些插件"},
		"网关的路由规则需要重新加载":       {"则需要", "规则需"},
		"服务端的会话管理逻辑改过了":       {"话管理"},
		"按下方向键没反应那个问题最后怎么解决的": {"个问题"},
	} {
		got := extractUnspacedCJKContentRuns(sent)
		for _, f := range fragments {
			if slices.Contains(got, f) {
				t.Errorf("%q: runs %q hold the fragment %q", sent, got, f)
			}
		}
	}
	if got := extractUnspacedCJKContentRuns("我们可以用来做限流"); len(got) > 0 {
		t.Errorf("a framing run was kept: %q", got)
	}
}

// A rewind or a fork copies the opening turn with its time. Counted by session
// key, everything the conversation said once recurred in its copy.
func TestConceptRecurrenceCountsACopyOnce(t *testing.T) {
	meta := func(id string, opening uint64) SessionMeta {
		m := SessionMeta{Harness: "claude", ID: id}
		m.Opening = opening
		return m
	}
	src, copyOf, other, untimed := meta("aaaa", 0x1234), meta("bbbb", 0x1234), meta("cccc", 0x9999), meta("dddd", 0)
	if conceptSessionKey(src) != conceptSessionKey(copyOf) {
		t.Fatal("a copy of a session counted as a second session")
	}
	if conceptSessionKey(src) == conceptSessionKey(other) {
		t.Fatal("two different sessions counted as one")
	}
	if conceptSessionKey(untimed) != untimed.Key() {
		t.Fatal("a session with no opening fingerprint lost its own key")
	}
}

// A space cuts a phrase too: "5 个问题里" splits into 个问题里 before any
// content-run rule sees it.
func TestZHTokenOpeningOnAMeasureWordIsNotAConcept(t *testing.T) {
	for _, tok := range []string{"个问题里", "些插件", "我们可以", "其实就是"} {
		if isCompoundConceptToken(tok, false) {
			t.Errorf("%q passed as a concept token", tok)
		}
	}
	for _, tok := range []string{"令牌桶", "对话记录", "熔断器"} {
		if !isCompoundConceptToken(tok, false) {
			t.Errorf("%q rejected as a concept token", tok)
		}
	}
	if !isCompoundConceptToken("「个人」", true) {
		t.Error("a quoted token lost its exemption")
	}
}

// Each way a Han subject reads as framing, and the terms that only look like it.
func TestZHFramingSubject(t *testing.T) {
	for s, want := range map[string]bool{
		"我们可以": true, // opens on a pronoun
		"其实这个": true, // opens on a hedge
		"这其实就": true, // closes on the 就 of 就是
		"配置也":  true, // closes on an adverb
		"过一遍":  true, // says how often
		"看一下":  true,
		"调度器":  false,
		"过滤器":  false, // 过 opens real terms
		"还原点":  false,
		"只读副本": false,
	} {
		if got := zhFramingSubject(s); got != want {
			t.Errorf("zhFramingSubject(%q) = %v, want %v", s, got, want)
		}
	}
	// A content run is held to the same rule: no particle cuts 其实应该重启,
	// so only the framing check keeps it out.
	if got := extractUnspacedCJKContentRuns("其实应该重启"); len(got) != 0 {
		t.Errorf("a framing run became a content run: %q", got)
	}
}
