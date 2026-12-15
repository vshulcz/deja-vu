package search

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
)

// RecallWorthShowing is the one bar both the hook and the benchmark apply. It
// lived in two places with two slightly different expressions, so the
// benchmark measured a gate the product did not have.
//
// A single rare word stands on its own: "pgbouncer" identifies something
// whether or not a second word joins it. Two ordinary words do not — scattered
// across a long session they are two words, not an answer. A session that
// really settled the question has them in the same breath, in one message.
// Measured by hand on ten real prompts against a frozen index: five were
// answered with plainly unrelated work, none with silence, and every one of
// those five rested on words that live in the project but never met.
// strong is how many of the terms this session matched are rare ones. It is
// what the hook has always had and the benchmark always discarded, which is how
// the two came to measure different rules twice. Taking it here makes that
// impossible rather than merely noticeable.
//
// It is taken and not yet read, on purpose. The obvious first use —
// "a session that matched a rare term is worth showing" — looked equivalent to
// the rule below and is not: strong counts rareness by corpus frequency and
// HasIdentifierTerm judges the shape of the word, so a short ordinary-looking
// word can be rare in a small corpus. Wired in as a shortcut it put two false
// fires on the benchmark's negative controls. Threading it changes nothing
// today; using it is the next rule's decision, and it will now land in every
// instrument at once.
func RecallWorthShowing(terms []string, matched, strong int, known map[string]float64) bool {
	return RecallWorthShowingNaming(terms, matched, strong, -1, known)
}

// RecallWorthShowingNaming is the same bar with one more fact: how many of the
// question's naming words this session actually matched.
//
// The question naming something was enough on its own, and for a question of
// three terms or fewer the store was not consulted at all — "a short question
// is all subject". So `decide saltmarsh` asked where saltmarsh has never been
// said still fired, on `decide`. Measured on the cross-paired arm, where every
// fire is a false one: 6 of 47, four of them that shape.
//
// naming < 0 means the caller has no such count — the bridged retry ranks on
// neighbouring terms, so counting the question's own words there would be a
// claim about a query that was not asked — and the old rule stands.
func RecallWorthShowingNaming(terms []string, matched, strong, naming int, known map[string]float64) bool {
	return RecallWorthShowingNamingTop(terms, matched, strong, naming, known, math.Inf(1))
}

// RecallWorthShowingNamingTop applies RecallWorthShowingNaming using the
// store's single-session IDF ceiling (top) so small stores can validate known
// domain subjects below fixed large-store IDF thresholds.
func RecallWorthShowingNamingTop(terms []string, matched, strong, naming int, known map[string]float64, top float64) bool {
	if matched < 1 {
		return false
	}
	if known != nil && len(terms) > identifierKnownFrom && strong == 0 {
		// Longer queries with no rare matched term must not coast on common
		// words when the named subject was never seen in the store.
		if matched < 2 && naming <= 0 {
			return false
		}
		if hasUnseenIdentifierTerm(terms, known) && !hasSupportedKnownSubject(terms, known, top) {
			return false
		}
	}
	// Either the session's match rested on a rare word, or the question itself
	// named something identifiable. The second is what the benchmark has been
	// applying all along while the hook applied only the first — measured on
	// the corpus, the pair answers 11 of 12 real questions with no false fire,
	// where the session-only rule answers 7 and fires on 2 controls.
	if HasIdentifierTermKnown(terms, known) {
		if naming >= 0 && HasIdentifierTerm(terms) {
			return naming >= 1
		}
		return true
	}
	if naming == 0 && HasIdentifierTerm(terms) {
		return false
	}
	return matched >= 2
}

const (
	smallStoreTopIDFCeiling = 2.0
	tinyStoreTopIDFCeiling  = 0.75
	knownStrongIDFFloor     = 3.0
	knownInformativeFloor   = 2.0
)

func hasSupportedKnownSubject(terms []string, known map[string]float64, top float64) bool {
	if top >= 0 && top < smallStoreTopIDFCeiling {
		// In a tiny corpus (<=3 sessions), a shared domain term can collapse
		// to idf == 0 in the IDF map while still identifying the store.
		floor := 0.05
		if top < tinyStoreTopIDFCeiling {
			floor = 0
		}
		for _, t := range terms {
			if v, ok := known[t]; ok && v >= floor && HasIdentifierTerm([]string{t}) {
				return true
			}
		}
		return false
	}
	informative := 0
	seen := make(map[string]struct{}, len(terms))
	for _, t := range terms {
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		v, ok := known[t]
		if !ok || !HasIdentifierTerm([]string{t}) {
			continue
		}
		if v >= knownStrongIDFFloor {
			return true
		}
		if v >= knownInformativeFloor {
			informative++
			if informative >= 2 {
				return true
			}
		}
	}
	return false
}

func hasUnseenIdentifierTerm(terms []string, known map[string]float64) bool {
	for _, t := range terms {
		if _, ok := known[t]; ok {
			continue
		}
		if HasIdentifierTerm([]string{t}) {
			return true
		}
	}
	return false
}

// identifierKnownFrom is how many words a question needs before its subject is
// checked against the store.
const identifierKnownFrom = 3

// identifierIDFFloor is how rare a word has to be in this store before its
// shape may carry a match on its own. Shape alone admits any word of three
// letters that is not on the working-word list, and that list is written by
// hand — "passed", "rows", "delay" are not on it and name nothing.
//
// Asking the store instead of the list: measured by cross-pairing 400 real
// prompts against a project that cannot hold their answer, where every fire is
// a false one, this takes them from 129 to 89 while the same questions asked at
// home still fire 398 times out of 400. Higher costs the home rate — at 5.5 it
// is 396 — and buys nothing: 91.
const identifierIDFFloor = 4.0

// IdentifierIDFFloor is identifierIDFFloor for sibling packages.
const IdentifierIDFFloor = identifierIDFFloor

// HasIdentifierTermKnown is HasIdentifierTerm over the words the corpus
// actually holds.
//
// A word is judged a term of art by its shape, which says nothing about whether
// this store has ever seen it. So a question naming something that lives in
// another project entirely — "which branch was the oauth rotation on when the
// suite passed" — cleared the bar on "oauth", and then a single match on
// "branch" was enough to answer it. The subject contributed nothing: what
// matched was the vocabulary every working session is made of, and the session
// that says those words most often is whichever session is longest.
//
// known is the idf of each term the corpus contains; a term missing from it
// appears nowhere in the store. Nil means the caller has no such map and every
// term is taken as known, which is the behaviour this had before.
func HasIdentifierTermKnown(terms []string, known map[string]float64) bool {
	// A short question is all subject: "как там pr, смержился?" names the thing
	// and one working verb, and there is nothing else in it for a candidate to
	// have matched instead. The vocabulary a session is carried by only exists
	// in a question long enough to hold it.
	if known == nil || len(terms) <= identifierKnownFrom {
		return HasIdentifierTerm(terms)
	}
	kept := make([]string, 0, len(terms))
	for _, t := range terms {
		if v, ok := known[t]; ok && v >= identifierIDFFloor {
			kept = append(kept, t)
		}
	}
	return HasIdentifierTerm(kept)
}

// IdentifyingTerms is the question's words that are rare enough in this store
// to say what a session is about. The caller that has the ranking's own idf
// gets that verdict; without it there is nothing to judge by and the whole
// question stands.
//
// top is the idf a word said in only one session reaches (index.TopIDF). A
// store of fewer than 109 sessions cannot give that word identifierIDFFloor,
// and a new user's one-word question would never be answered; there a word
// that belongs to one session counts. From 109 sessions up the floor is the
// fixed one.
func IdentifyingTerms(terms []string, known map[string]float64, top float64) []string {
	if known == nil {
		return terms
	}
	floor := identifierIDFFloor
	if top < floor {
		// A hair under top, so a word whose idf sits exactly on it is not
		// lost to rounding.
		floor = top - 1e-9
	}
	kept := make([]string, 0, len(terms))
	for _, t := range terms {
		if v, ok := known[t]; ok && v >= floor {
			kept = append(kept, t)
		}
	}
	return kept
}

// HasIdentifierTerm reports whether the question contains a word specific
// enough to carry a match on its own. In a small corpus even "file" clears the
// informativeness bar, so a single hit is only trusted when the question named
// something that reads like a term of art — long, or shaped like a symbol.
func HasIdentifierTerm(terms []string) bool {
	for _, t := range terms {
		// An id names one record and nothing else, and every rule below reads
		// it as a term of art.
		if isOpaqueID(t) {
			continue
		}
		// Letters, not bytes. Counting bytes read "kafka" as filler and every
		// Cyrillic word of three letters as a term of art, because Cyrillic
		// takes two bytes a letter. In real-world stores, "напомни, что мы
		// уже выясняли про офсеты в kafka" reduces to one term, three
		// sessions hold it, and nothing was recalled.
		//
		// Russian carries its meaning in shorter words — "сеть", "порт" name
		// something the way a five-letter Latin word does — so the bar is one
		// letter lower there. CJK terms arrive as two-rune bigrams from
		// ExpandCJKTokens, so a two-rune unspaced bigram is a full word.
		n := utf8.RuneCountInString(t)
		first, _ := utf8.DecodeRuneInString(t)
		if (n >= 3 || (n >= 2 && cjkfold.Unspaced(first))) && (n != 2 || !containsHiragana(t)) && !soleWorkingWord[t] && !soleWorkingWord[cjkfold.String(t)] {
			return true
		}
		for _, r := range t {
			if r == '_' || r == '.' || r == '/' || r == '-' || (r >= '0' && r <= '9') {
				return true
			}
		}
	}
	return false
}

func containsHiragana(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Hiragana, r) {
			return true
		}
	}
	return false
}

// isOpaqueID reports a token that identifies one record somewhere and nothing
// else: a task id, a tool-call id, a uuid fragment. It looks like a term of art
// to every rule above — long, mixed letters and digits — and carries the
// opposite: it exists in exactly one place, so a question holding nothing else
// can only match another record that happens to carry an id of the same shape
// (#3156).
//
// Three tests, all needed to keep real vocabulary out of it: long enough that a
// word is unlikely, alphanumeric after an optional `prefix_` (so `x86_64` and
// `go1.22` are never candidates), and switching between letters and digits at
// least three times. `sha256sum` and `iso8601` switch once or twice and stay
// identifiers; `br50mykp6` and `942cbc1e` switch three times and do not.
func isOpaqueID(t string) bool {
	if i := strings.IndexByte(t, '_'); i >= 0 {
		// One leading prefix only: `toolu_01A2B3` is an id, `snake_case_name`
		// is not a candidate at all.
		if strings.IndexByte(t[i+1:], '_') >= 0 {
			return false
		}
		t = t[i+1:]
	}
	if utf8.RuneCountInString(t) < 8 {
		return false
	}
	runs, digit, first := 0, false, true
	for _, r := range t {
		switch {
		case r >= '0' && r <= '9':
			if first || !digit {
				runs++
			}
			digit, first = true, false
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			if first || digit {
				runs++
			}
			digit, first = false, false
		default:
			return false
		}
	}
	return runs >= 4
}

// soleWorkingWord is the ordinary vocabulary a session is made of, long enough
// to pass the letter bar and carrying nothing on its own. The list is consulted
// only here, where the store has not been opened yet: keeping it shut for a
// lone filler word is worth 62ms of the 67ms such a prompt would otherwise
// cost, measured against a real index. Once the store is open the ranking
// decides on evidence and no list is needed.
var soleWorkingWord = map[string]bool{
	"tests": true, "test": true, "retry": true, "build": true, "error": true,
	"errors": true, "check": true, "checks": true, "files": true, "patch": true,
	"trace": true, "output": true, "command": true, "branch": true, "suite": true,
	"commit": true, "commits": true, "deploy": true, "fixes": true, "again": true,
	"write": true, "wrote": true, "merge": true, "start": true, "print": true,
	"there": true, "these": true, "those": true, "which": true, "where": true,
	// Four letters, once the bar came down to three: a question is never about
	// "line" or "file" on its own, and the negative controls built from them
	// started firing the moment they could reach the store.
	"line": true, "file": true, "code": true, "read": true, "open": true,
	"task": true, "step": true, "note": true, "logs": true, "docs": true,
	"time": true, "times": true,
	"failures": true, "failure": true, "prepared": true, "statement": true, "statements": true,
	// Chinese ordinary working/question bigrams: CJK terms are two runes each,
	// so the same ordinary vocabulary ("文件"=file, "代码"=code, "测试"=test,
	// "问题"=problem) is listed in Simplified form (Traditional folds to it).
	"文件": true, "代码": true, "测试": true, "构建": true, "错误": true,
	"报错": true, "修改": true, "检查": true, "任务": true, "步骤": true,
	"日志": true, "提交": true, "分支": true, "函数": true, "方法": true,
	"运行": true, "执行": true, "问题": true, "为什": true, "怎么": true,
	"哪里": true, "哪个": true, "多少": true, "可以": true, "需要": true,
	"应该": true, "现在": true, "刚才": true, "之前": true, "以前": true,
	"已经": true, "一下": true, "一个": true, "这个": true, "那个": true,
	"看下": true, "看看": true, "继续": true, "好的": true,
	// Russian ordinary conversational and working vocabulary (excluding domain nouns like сеть, порт, дедлок).
	"продолжай": true, "продолжать": true, "продолжим": true, "продолжаем": true,
	"подтверждаю": true, "подтвердить": true, "подтверди": true,
	"хорошо": true, "ладно": true, "давай": true, "согласен": true, "понял": true,
	"принято": true, "готово": true, "спасибо": true, "пожалуйста": true,
	"дальше": true, "далее": true, "теперь": true, "сейчас": true, "потом": true,
	"снова": true, "опять": true, "просто": true, "нужно": true, "надо": true, "можно": true,
	"делаем": true, "делать": true, "сделаем": true, "сделать": true, "сделай": true,
	"проверим": true, "проверить": true, "проверь": true, "проверка": true, "проверки": true,
	"тест": true, "тесты": true, "тестов": true, "тестах": true,
	"исправь": true, "исправить": true, "исправим": true, "почини": true, "починить": true,
	"поправь": true, "поправить": true,
	"ошибка": true, "ошибки": true, "ошибку": true, "ошибок": true,
	"файл": true, "файла": true, "файле": true, "файлы": true, "файлов": true,
	"код": true, "кода": true, "коде": true, "строка": true, "строки": true, "строку": true,
	"сборка": true, "сборки": true, "сборку": true, "ветка": true, "ветки": true, "ветку": true,
	"коммит": true, "коммиты": true, "задача": true, "задачи": true, "задачу": true,
	"шаг": true, "шаги": true, "лог": true, "логи": true, "логов": true, "вывод": true,
	"команда": true, "команды": true, "команду": true, "запусти": true, "запустить": true,
	"посмотри": true, "покажи": true, "статус": true, "план": true, "дела": true,
	// Japanese Katakana/Kanji ordinary working bigrams.
	"ファ": true, "ァイ": true, "イル": true, "テス": true, "スト": true,
	"コー": true, "ード": true, "ビル": true, "ルド": true, "エラ": true,
	"ラー": true, "ログ": true, "タス": true, "スク": true, "コミ": true,
	"ミッ": true, "ット": true, "チェ": true, "ェッ": true, "ック": true,
	"確認": true, "実行": true, "修正": true, "変更": true, "出力": true,
	"結果": true, "問題": true, "作業": true, "続行": true, "継続": true,
	// Korean Hangul ordinary working words and bigrams.
	"파일": true, "코드": true, "테스": true, "스트": true, "빌드": true,
	"오류": true, "에러": true, "수정": true, "확인": true, "검토": true,
	"실행": true, "계속": true, "진행": true, "작업": true, "단계": true,
	"로그": true, "커밋": true, "브랜": true, "랜치": true, "함수": true,
	"메서": true, "서드": true, "문제": true, "체크": true, "패치": true,
	"출력": true, "명령": true, "배포": true, "다시": true, "지금": true,
	"방금": true, "이전": true, "이미": true, "그냥": true, "다음": true,
	"좋아": true, "알겠": true, "겠어": true,
}
