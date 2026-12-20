package query

import (
	"strings"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
)

// CJK text carries no spaces, so the base tokenizer collapses whole phrases
// into one giant token and the exact tier never fires for it. The classic
// dictionary-free fix (Lucene's CJKAnalyzer family, proposed in #337) indexes
// overlapping bigrams inside every CJK run: 装订计数 -> 装订, 订计, 计数.
// A single-rune run keeps its unigram. Runs never cross a non-CJK boundary,
// so ASCII and Cyrillic paths are untouched, and bigrams are ordinary tokens
// downstream — postings, ranking and the ladder apply unchanged.

// ExpandCJKTokens maps each token to itself plus, for every CJK run of 2+
// runes inside it, that run's bigram set — the query-side mirror of the index
// emitter. A phrase query ANDs its bigrams (they are contiguous in the text
// that answers it); a sentence question's grammar bigrams cannot co-occur, so
// its AND simply finds nothing and the ladder falls through to the relevance
// tier, which is where a question belongs.
func ExpandCJKTokens(toks []string) []string {
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		runes := []rune(t)
		hasCJK := false
		allCJK := true
		for _, r := range runes {
			if cjkfold.Unspaced(r) {
				hasCJK = true
			} else {
				allCJK = false
			}
		}
		if !hasCJK {
			out = append(out, t)
			continue
		}
		i := 0
		for i < len(runes) {
			if !cjkfold.Unspaced(runes[i]) {
				// A glued CJK+latin token is cut where the script changes, as
				// the index cuts it: "redis超时" asks for redis and 超时, and
				// the whole glued form is a key no text is stored under.
				j := i
				for j < len(runes) && !cjkfold.Unspaced(runes[j]) {
					j++
				}
				if !allCJK {
					if seg := strings.Trim(string(runes[i:j]), "._-/"); len(seg) >= 2 {
						out = append(out, seg)
					}
				}
				i = j
				continue
			}
			j := i
			for j < len(runes) && cjkfold.Unspaced(runes[j]) {
				j++
			}
			out = append(out, cjkfold.Bigrams(string(runes[i:j]))...)
			i = j
		}
	}
	return out
}

// cjkFunctionRunes are Chinese particles, pronouns and question words: the
// closed class that carries no topic. A bigram made of two of them ("在哪",
// "什么", "怎么") is grammar, not content — it is the CJK counterpart of a
// stop word, and nothing else filters it because IsStopWord only knows
// Latin and Cyrillic.
//
// The test is deliberately "both runes", not "either": 中 and 个 are function
// runes on their own but carry meaning in 中国 and 个人, and dropping every
// bigram that merely contains one would delete real words.
//
// Both sides apply it. It began as a query-time filter with the index keeping
// every bigram, which meant the postings carried the most frequent pairs in
// the language for nothing: 的了是在 and their neighbours are what a Chinese
// text is mostly made of, and #492 measured bigram postings at +68% of the
// bucket bytes. The index drops them too now, and queryKeys drops them from
// the AND, so the two sides ask for the same thing.
//
// The list covers three scripts of the same closed class. Simplified Mandarin
// alone is not enough: a Traditional writer's 哪個 and a Cantonese writer's
// 我點 / 唔用 / 嘅索 are the same grammar, and without them a question ranks on
// its own wording instead of on the entity it asks about.
var cjkFunctionRunes = map[rune]bool{
	// Simplified Mandarin
	'的': true, '了': true, '是': true, '在': true, '和': true, '与': true,
	'或': true, '而': true, '但': true, '就': true, '都': true, '也': true,
	'还': true, '又': true, '再': true, '只': true, '才': true, '很': true,
	'我': true, '你': true, '他': true, '她': true, '它': true, '们': true,
	'这': true, '那': true, '些': true, '什': true, '么': true, '哪': true,
	'怎': true, '呢': true, '吗': true, '吧': true, '啊': true, '之': true,
	'其': true, '此': true, '所': true, '被': true, '把': true, '让': true,
	'给': true, '向': true, '于': true, '以': true, '从': true, '到': true,
	'由': true, '对': true, '因': true, '如': true, '若': true, '则': true,
	'并': true, '且': true, '为': true, '个': true, '有': true, '会': true,

	// Traditional forms of the entries above, for zh-TW / zh-HK writing
	'與': true, '還': true, '們': true, '這': true, '麼': true, '嗎': true,
	'讓': true, '給': true, '於': true, '從': true, '對': true, '則': true,
	'並': true, '為': true, '個': true, '會': true,

	// Cantonese closed class: 嘅=的 係=是 喺=在 唔=不 咩/乜=什麼 點=怎
	// 哋=們 嗰=那 啲=些 樣=樣(如「咁樣」) 冇=沒 嚟=來, plus the
	// sentence-final particles 咪 囉 喎 啦.
	'嘅': true, '係': true, '喺': true, '唔': true, '咩': true, '乜': true,
	'點': true, '哋': true, '嗰': true, '啲': true, '樣': true, '冇': true,
	'嚟': true, '咪': true, '囉': true, '喎': true, '啦': true, '咁': true,
}

// CJKFunctionRune reports whether r belongs to the closed class above: a
// particle, pronoun or question word that carries no topic on its own. The
// index asks this pair by pair, to keep grammar out of the postings.
func CJKFunctionRune(r rune) bool { return cjkFunctionRunes[r] }

// CJKFunctionBigram reports whether every rune of a CJK token is a function
// rune, i.e. the token is pure grammar.
func CJKFunctionBigram(tok string) bool {
	runes := []rune(tok)
	if len(runes) < 2 {
		return false
	}
	for _, r := range runes {
		if !cjkfold.IsCJK(r) || !cjkFunctionRunes[r] {
			return false
		}
	}
	return true
}

// cjkTechnicalCompounds holds 3–5 rune Chinese software engineering
// compounds in Simplified form. Matching folds Traditional runes first so both
// scripts hit the same table while returning the caller's original script.
var cjkTechnicalCompounds = map[string]bool{
	"内存泄漏":  true,
	"协程泄漏":  true,
	"竞态条件":  true,
	"连接池":   true,
	"连接超时":  true,
	"接口超时":  true,
	"超时重试":  true,
	"幂等性":   true,
	"向后兼容":  true,
	"空指针":   true,
	"环境变量":  true,
	"单元测试":  true,
	"数据库锁":  true,
	"死锁检测":  true,
	"正则表达式": true,
	"上下文窗口": true,
	"消息队列":  true,
	"缓存穿透":  true,
	"缓存击穿":  true,
	"缓存雪崩":  true,
	"负载均衡":  true,
	"反序列化":  true,
	"依赖注入":  true,
	"垃圾回收":  true,
	"事务隔离":  true,
	"权限校验":  true,
	"索引重建":  true,
	"增量索引":  true,
	"类型检查":  true,
	"类型错误":  true,
	"编译错误":  true,
	"语法错误":  true,
	"令牌桶":   true,
	"熔断器":   true,
	"过滤器":   true,
	"互斥锁":   true,
	"读写锁":   true,
	"分布式锁":  true,
	"线程安全":  true,
	"会话记录":  true,
	"对话记录":  true,
}

// CJKTechnicalCompounds returns any 3–5 rune Chinese technical compounds
// found in s, preserving the script (Simplified or Traditional) written in s.
func CJKTechnicalCompounds(s string) []string {
	ascii := true
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	var rawRun, foldRun []rune
	flush := func() {
		if len(rawRun) >= 3 {
			for i := range rawRun {
				for width := 5; width >= 3; width-- {
					if i+width > len(rawRun) {
						continue
					}
					if cjkTechnicalCompounds[string(foldRun[i:i+width])] {
						orig := string(rawRun[i : i+width])
						if !seen[orig] {
							seen[orig] = true
							out = append(out, orig)
						}
					}
				}
			}
		}
		rawRun = rawRun[:0]
		foldRun = foldRun[:0]
	}
	for _, r := range s {
		if cjkfold.Unspaced(r) {
			rawRun = append(rawRun, r)
			foldRun = append(foldRun, cjkfold.Rune(r))
			continue
		}
		flush()
	}
	flush()
	return out
}

// cjkParticleEdge are runes that only ever close or open grammar at the edge of
// a bigram: a sentence-final or structural particle (的 了 吗 呢 吧 啊), the
// copula 是 and 之 as a second rune, 么 as a first. A bigram the slide made
// across a word boundary carries one at its edge — 修的, 时是, 锁之, 么修 —
// and it was those that filled the hook's six-term budget ahead of the words
// a question is about. Unlike the both-runes rule above, an edge rule is safe
// here: 目的 or 了解 are lost, and they are ordinary words a recall should not
// ride on anyway.
var (
	cjkParticleSecond = map[rune]bool{
		'的': true, '了': true, '吗': true, '呢': true, '吧': true, '啊': true,
		'是': true, '之': true, '么': true, '嘛': true, '呀': true, '哦': true,
		'嗎': true, '麼': true, '係': true, '嘅': true, '咗': true,
	}
	cjkParticleFirst = map[rune]bool{
		'的': true, '了': true, '吗': true, '呢': true, '吧': true, '啊': true,
		'么': true, '之': true, '嘛': true, '呀': true, '哦': true,
		'嗎': true, '麼': true, '嘅': true, '咗': true,
	}
	// cjkFillerBigrams are the words a question is framed with rather than
	// about: when it happened (上次, 之前, 刚才) and the request around it
	// (帮我, 看下, 一下). They are content runes, so the edge rule keeps them.
	cjkFillerBigrams = map[string]bool{
		"上次": true, "上回": true, "之前": true, "以前": true, "刚才": true,
		"刚刚": true, "先前": true, "帮我": true, "我看": true, "看下": true,
		"看看": true, "一下": true, "请问": true, "麻烦": true, "我想": true,
		"想问": true, "问一": true, "我们": true, "咱们": true,
	}
)

// CJKNoiseBigram reports whether a two-rune CJK term is grammar or framing
// rather than a subject: an edge particle, or one of the filler words above.
// It folds Traditional first, so 這個 and 这个 answer the same.
func CJKNoiseBigram(tok string) bool {
	runes := []rune(cjkfold.String(tok))
	if len(runes) != 2 || !cjkfold.Unspaced(runes[0]) || !cjkfold.Unspaced(runes[1]) {
		return false
	}
	return cjkParticleFirst[runes[0]] || cjkParticleSecond[runes[1]] ||
		cjkFillerBigrams[string(runes)] || CJKFunctionBigram(tok)
}
