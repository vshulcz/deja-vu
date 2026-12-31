package main

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/prompt"
	"github.com/vshulcz/deja-vu/internal/search"
)

type repoRemoteCacheEntry struct {
	words []string
	at    time.Time
}

var repoRemoteWordsCache sync.Map

func cachedRepoRemoteWords(cwd string) []string {
	if cwd == "" {
		return nil
	}
	if v, ok := repoRemoteWordsCache.Load(cwd); ok {
		if cached, ok := v.(repoRemoteCacheEntry); ok && time.Since(cached.at) < 10*time.Second {
			return cached.words
		}
	}
	root := orientMainRepoRoot(cwd)
	if root == "" {
		if g := gitRootOf(filepath.Join(cwd, "x")); g != "" {
			if main := orientMainRepoRoot(g); main != "" {
				root = main
			} else {
				root = g
			}
		}
	}
	seen := map[string]bool{}
	var words []string
	addWord := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if len(w) < 3 || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}
	if root != "" {
		if raw, err := os.ReadFile(filepath.Join(root, ".git", "config")); err == nil && len(raw) <= 128*1024 {
			inRemote := false
			for line := range strings.SplitSeq(string(raw), "\n") {
				tr := strings.TrimSpace(line)
				if strings.HasPrefix(tr, "[") {
					inRemote = strings.HasPrefix(strings.ToLower(tr), "[remote ")
					continue
				}
				if !inRemote {
					continue
				}
				k, v, ok := strings.Cut(tr, "=")
				if !ok || strings.ToLower(strings.TrimSpace(k)) != "url" {
					continue
				}
				u := strings.TrimSuffix(strings.TrimSpace(v), ".git")
				for part := range strings.FieldsFuncSeq(u, func(r rune) bool {
					return r == ':' || r == '/' || r == '@' || r == '.' || r == '-' || r == '_'
				}) {
					addWord(part)
				}
			}
		}
		for dir, depth := filepath.Dir(root), 0; depth < 4 && dir != "" && dir != "." && dir != string(filepath.Separator); dir, depth = filepath.Dir(dir), depth+1 {
			base := strings.ToLower(filepath.Base(dir))
			if len(base) < 4 || strings.HasPrefix(base, "test") || base == "folders" || base == "temp" || base == "code" || base == "repos" {
				continue
			}
			addWord(base)
		}
	}
	repoRemoteWordsCache.Store(cwd, repoRemoteCacheEntry{words: words, at: time.Now()})
	return words
}

func selfProjectWordSet(cwd string) map[string]bool {
	out := map[string]bool{
		"github": true, "gitlab": true, "bitbucket": true,
		"origin": true, "upstream": true, "master": true,
		"users": true, "home": true, "claude": true, "codex": true,
		"gemini": true, "opencode": true, "anthropic": true, "openai": true,
	}
	for _, w := range cachedRepoRemoteWords(cwd) {
		out[w] = true
		for _, tok := range extractPromptASCIIWords(w) {
			if len(tok) >= 3 {
				out[tok] = true
			}
		}
	}
	for _, p := range cachedProjectNameCandidates(cwd) {
		low := strings.ToLower(p)
		out[low] = true
		for _, tok := range extractPromptASCIIWords(low) {
			if len(tok) >= 3 {
				out[tok] = true
			}
		}
		for part := range strings.FieldsFuncSeq(low, func(r rune) bool {
			return r == '/' || r == '.'
		}) {
			if len(part) >= 3 {
				out[part] = true
			}
		}
	}
	return out
}

var conversationalHistStopWords = map[string]bool{
	"давай": true, "дава": true, "дальше": true, "дальш": true, "давайте": true,
	"изучать": true, "изуча": true, "изучи": true, "вопрос": true, "вопро": true, "вопросы": true,
	"низкоуровнево": true, "низкоуровн": true, "улучшать": true, "улучш": true,
	"улучшения": true, "улучшени": true, "инструмент": true, "инструм": true,
	"работы": true, "работ": true, "работа": true, "работать": true, "работает": true, "работают": true,
	"агент": true, "агентов": true, "агенты": true, "агента": true,
	"думать": true, "думай": true, "думаю": true, "подумать": true, "подумай": true, "подумаем": true,
	"механизм": true, "механизмы": true,
	"лечить": true, "помогать": true, "помочь": true, "людей": true, "людям": true,
	"разработчик": true, "разработчикам": true, "сделать": true, "сделай": true, "сделаем": true, "сделано": true,
	"посмотрим": true, "посмотреть": true, "посмотри": true, "продолжай": true, "продолжать": true,
	"проверь": true, "проверить": true, "проверим": true, "правильно": true,
	"покажи": true, "показать": true, "расскажи": true, "подскажи": true, "напиши": true,
	"исправь": true, "почини": true, "понять": true, "понятно": true,
	"нужно": true, "нужен": true, "нужна": true, "нужны": true,
	"можно": true, "может": true, "можем": true, "можешь": true, "сможешь": true, "могу": true,
	"сейчас": true, "теперь": true, "потом": true, "опять": true, "снова": true,
	"вообще": true, "просто": true, "реально": true, "полезно": true, "лучше": true, "хуже": true,
	"неделю": true, "последнюю": true, "какие": true, "почему": true,
	"когда": true, "через": true, "после": true, "перед": true, "сначала": true, "порядку": true,
	"какой": true, "какая": true, "какое": true, "каким": true, "каких": true,
	"которые": true, "который": true, "которая": true, "которое": true,
	"должен": true, "должна": true, "должны": true, "должно": true,
	"будет": true, "будем": true, "будут": true, "хочется": true, "хотим": true,
	"только": true, "очень": true, "более": true, "менее": true,
	"чтобы": true, "потому": true, "зачем": true, "кстати": true, "прямо": true, "вместе": true,
	"этап": true, "этапа": true, "этапе": true, "этапу": true, "этапы": true, "этапов": true,
	"план": true, "плана": true, "плане": true, "плану": true, "планы": true,
	"релиз": true, "релиза": true, "релизе": true, "релизу": true, "релизы": true,
	"задача": true, "задачи": true, "задачу": true, "задач": true, "задаче": true,
	"пункт": true, "пункта": true, "пункты": true, "пунктов": true,
	"ветка": true, "ветки": true, "ветку": true, "ветке": true, "веток": true,
	"коммит": true, "коммита": true, "коммиты": true, "коммитов": true, "коммитить": true,
	"мерж": true, "мержить": true, "смержить": true,
	"репо": true, "репозиторий": true, "репозитория": true, "репозитории": true,
	"проект": true, "проекта": true, "проекте": true, "проекту": true, "проекты": true,
	"сессия": true, "сессии": true, "сессию": true, "сессий": true,
	"бенч": true, "бенчи": true, "бенчах": true, "бенчмарк": true, "бенчмарки": true,
	"метрик": true, "метрика": true, "метрики": true, "метрику": true,
	"цифры": true, "цифр": true, "замеры": true, "замер": true,
	"версия": true, "версии": true, "версию": true,
	"пример": true, "примера": true, "например": true, "контекст": true, "контекста": true,
	"готов": true, "готово": true, "стоит": true, "получить": true, "получилось": true,
	"объясни": true, "опиши": true, "сравни": true, "оцени": true, "добей": true, "доделай": true, "допиши": true,
	"прогони": true, "прогнать": true, "запусти": true, "запустить": true, "разберись": true,
	"наш": true, "наша": true, "наше": true, "наши": true, "нашего": true, "нашим": true, "нашей": true, "наших": true,
	"твой": true, "ваш": true, "свой": true,
	"эту": true, "этой": true, "этим": true, "эти": true,
	"всё": true, "все": true, "всех": true, "всем": true,
	"глянь": true, "глянуть": true, "покритикуй": true, "критика": true, "критику": true,
	"плохо": true, "хорошо": true, "мешает": true, "мешают": true, "мешать": true,
	"стал": true, "стало": true, "стала": true, "стали": true,
	"стоило": true, "поправить": true, "поправь": true, "целом": true,
	"выполняй": true, "выполнять": true, "выполнить": true,
	"продукт": true, "продукта": true, "продукту": true, "продукте": true,
	"роадмап": true, "дорожную": true, "дорожной": true,
	"брать": true, "взять": true, "берем": true, "бери": true,
	"трек": true, "трека": true, "треки": true, "треков": true, "трекам": true,
	"волна": true, "волну": true, "волны": true, "волн": true,
	"пачка": true, "пачку": true, "пачки": true,
	"порядок": true, "сразу": true, "ладно": true, "ок": true, "окей": true,
}

var conversationalHistPrefixes = []string{
	"задач", "этап", "ветк", "веток", "комми", "релиз", "репозитор", "бенчм",
	"метрик", "замер", "цифр", "работ", "улучш", "инструм", "вопрос", "подум",
	"продолж", "разбир", "сдела", "делае", "делат", "делал", "хотел", "хочет",
	"нужн", "можн", "котор", "следу", "сначал", "наприм", "сесси",
	"поним", "начал", "изуч", "умн", "магич", "активн", "развив", "тем",
	"верн", "провер", "тест", "модул", "шаг", "подход", "будем", "будет",
	"даль", "лучш", "обсуд", "хорош", "понял", "отличн", "критик", "проработ",
	"покритик", "посмотр", "глян", "меша",
	"плох", "вчера", "сегодн", "вообщ",
	"дава", "возьм", "нрав", "дожд", "разобр", "смерж", "готов",
}

var foreignCodingToolNames = map[string]bool{
	"deja": true, "dejavu": true, "claude": true, "codex": true, "cursor": true,
	"windsurf": true, "aider": true, "copilot": true, "gemini": true, "opencode": true,
	"goose": true, "cline": true, "roo": true, "kilo": true, "amp": true, "warp": true,
	"kiro": true, "qoder": true, "trae": true, "hermes": true, "junie": true,
	"crush": true, "grok": true, "antigravity": true, "openclaw": true, "codewhale": true,
	"mcp": true,
}

var metaPlanningENWords = map[string]bool{
	"let": true, "lets": true, "continue": true, "continuing": true,
	"phase": true, "phases": true, "stage": true, "stages": true,
	"plan": true, "planning": true, "working": true, "making": true,
	"smart": true, "smarter": true, "better": true, "clean": true, "cleaner": true,
	"magic": true, "magical": true, "tool": true, "tools": true,
	"workflow": true, "workflows": true, "topic": true, "topics": true,
	"theme": true, "themes": true, "question": true, "questions": true,
	"discuss": true, "discussing": true, "discussion": true,
	"explore": true, "exploring": true, "study": true, "studying": true,
	"return": true, "returning": true, "back": true,
	"active": true, "actively": true, "develop": true, "developing": true, "development": true,
	"further": true, "forward": true, "ahead": true, "checking": true, "running": true,
	"unit": true, "units": true, "show": true, "showing": true,
	"failure": true, "failures": true, "order": true, "turn": true, "turns": true,
	"repo": true, "repos": true, "project": true, "projects": true,
	"module": true, "modules": true, "reviewing": true, "looking": true,
	"think": true, "thinking": true, "help": true, "helping": true,
	"start": true, "starting": true, "begin": true, "focus": true,
	"improve": true, "improving": true, "improvement": true,
	"optimize": true, "optimizing": true, "optimization": true,
	"proceeding": true, "hello": true, "hey": true, "great": true,
	"cool": true, "done": true, "everything": true, "something": true,
	"anything": true, "nothing": true, "here": true, "today": true, "ready": true,
	"critique": true, "critiquing": true, "feedback": true, "noisy": true, "annoying": true,
	"roadmap": true, "roadmaps": true, "backlog": true,
	"track": true, "tracks": true, "wave": true, "waves": true,
	"batch": true, "batches": true, "take": true, "taking": true,
}

var conversationalThreeLetterAcronyms = map[string]bool{
	"gfi": true, "prs": true, "wip": true, "tbd": true,
	"eta": true, "faq": true, "rfc": true, "lgtm": true,
}

func isAnchoredThreeCharASCII(t string, idx *repoSymbolMap, structVeryRareCap int) bool {
	if !isThreeCharASCIIToken(t) {
		return false
	}
	if idx != nil && idx.numFiles > 0 {
		if structVeryRareCap <= 0 {
			structVeryRareCap = max(5, idx.numFiles/55)
		}
		return idx.structDF[t] > 0 && idx.structDF[t] <= structVeryRareCap
	}
	return !conversationalThreeLetterAcronyms[t]
}

var cjkMetaReplacer = strings.NewReplacer(
	// Chinese
	"下一阶段", "", "接下来", "", "继续", "", "推进", "", "阶段", "",
	"下一步", "", "优化", "", "模块", "", "运行", "", "测试", "",
	"检查", "", "问题", "", "方面", "", "这个", "", "一下", "",
	"请", "", "直接", "", "把", "", "和", "", "并", "", "的", "", "吧", "", "了", "",
	// Japanese
	"次のステップ", "", "ステップ", "", "テスト", "", "確認", "", "進んで", "",
	"進めて", "", "進み", "", "順番", "", "それでは", "", "しましょう", "", "ください", "",
	"次", "", "に", "", "を", "", "の", "", "で", "", "へ", "", "て", "",
	// Korean
	"차례대로", "", "단계로", "", "진행해서", "", "진행해", "", "테스트를", "", "확인해", "",
	"주세요", "", "다음", "", "단계", "", "계속", "", "진행", "", "테스트", "", "확인", "", "네", "",
)

func isConversationalMetaCJK(t string) bool {
	if t == "" {
		return false
	}
	hasUnspaced := false
	for _, r := range t {
		if (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3040 && r <= 0x30FF) || (r >= 0xAC00 && r <= 0xD7AF) {
			hasUnspaced = true
			break
		}
	}
	if !hasUnspaced {
		return false
	}
	cleaned := strings.NewReplacer(
		" ", "", "\t", "", "\r", "", "\n", "",
		",", "", ".", "", "?", "", "!", "", "/", "", ":", "", ";", "", "-", "",
		"，", "", "。", "", "？", "", "！", "", "、", "", "：", "", "；", "", "—", "",
	).Replace(t)
	stripped := cjkMetaReplacer.Replace(cleaned)
	return stripped != cleaned && strings.TrimSpace(stripped) == ""
}

func isConversationalMetaTerm(t string) bool {
	low := strings.ToLower(strings.TrimSpace(t))
	if low == "" {
		return true
	}
	if localizeStopWords[low] || commonThreeLetterStopWords[low] || workflowMetaWords[low] ||
		metaPlanningENWords[low] || isConversationalHistStop(low) {
		return true
	}
	return isConversationalMetaCJK(low)
}

var rePromptSpecAnchor = regexp.MustCompile("(?:" +
	"`[^`\\n]{2,120}`|" +
	"(?:^|[\\s\"'(\\[])(?:--[a-zA-Z0-9][a-zA-Z0-9_-]*|#[0-9]{2,})|" +
	"[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+|" +
	"\\b[A-Za-z0-9_.-]+\\.(?:go|rs|ts|tsx|js|jsx|py|rb|java|kt|cs|cpp|c|h|hpp|sql|json|ya?ml|toml|sh|md|proto)\\b|" +
	"\\b[a-z]+_[a-z0-9_]+\\b|" +
	"\\b[a-z]{2,}[A-Z][A-Za-z0-9]*\\b|" +
	"\\b[A-Za-z0-9_]+::[A-Za-z0-9_:]+\\b|" +
	"\\b(?:v[0-9]+(?:\\.[0-9]+)*|[0-9]{3,})\\b" +
	")")

// promptHasDomainSpecificity reports whether a prompt carries at least one
// concrete file/symbol/flag/identifier anchor or non-conversational technical term.
func promptHasDomainSpecificity(asked string, terms []string) bool {
	if rePromptSpecAnchor.MatchString(asked) {
		return true
	}
	if isConversationalMetaCJK(asked) {
		return false
	}
	for _, t := range terms {
		hasAnchorChar, hasDigit, hasLetter := false, false, false
		for _, r := range t {
			switch {
			case r == '_' || r == '.' || r == '/' || r == '-':
				hasAnchorChar = true
			case r >= '0' && r <= '9':
				hasDigit = true
			case unicode.IsLetter(r):
				hasLetter = true
			}
		}
		if hasAnchorChar || (hasDigit && hasLetter) || (hasDigit && !hasLetter && len(t) >= 3) {
			return true
		}
		if hasDigit && !hasLetter {
			continue
		}
		if !isConversationalMetaTerm(t) {
			return true
		}
	}
	return false
}

func isConversationalHistStop(t string) bool {
	if conversationalHistStopWords[t] {
		return true
	}
	for _, pref := range conversationalHistPrefixes {
		if strings.HasPrefix(t, pref) {
			return true
		}
	}
	return false
}

func isLiteralASCIITechToken(t string) bool {
	if len(t) == 3 {
		return isThreeCharASCIIToken(t)
	}
	if len(t) < 4 {
		return false
	}
	hasLetter := false
	for i := range len(t) {
		b := t[i]
		switch {
		case b >= 'a' && b <= 'z':
			hasLetter = true
		case (b >= '0' && b <= '9') || b == '_':
		default:
			return false
		}
	}
	return hasLetter && !search.IsHexHashLike(t)
}

func isThreeCharASCIIToken(t string) bool {
	if len(t) != 3 || len([]rune(t)) != 3 {
		return false
	}
	hasLetter := false
	for i := range len(t) {
		b := t[i]
		if b >= 'a' && b <= 'z' {
			hasLetter = true
			continue
		}
		if b < '0' || b > '9' {
			return false
		}
	}
	return hasLetter
}

func extractHistoricalQueryTerms(asked string, projSelf map[string]bool) []string {
	return extractHistoricalQueryTermsWithIdx(asked, projSelf, nil)
}

func extractHistoricalQueryTermsWithIdx(asked string, projSelf map[string]bool, idx *repoSymbolMap) []string {
	focused, codeSpans, quotedPhrases := focusTaskPrompt(asked)
	seen := map[string]bool{}
	var out []string
	var structVeryRareCap int
	if idx != nil && idx.numFiles > 0 {
		structVeryRareCap = max(5, idx.numFiles/55)
	}
	add := func(t string) {
		t = strings.Trim(strings.ToLower(t), "._-/")
		rCount := len([]rune(t))
		if rCount < 3 || (rCount == 3 && !isAnchoredThreeCharASCII(t, idx, structVeryRareCap)) {
			return
		}
		if localizeStopWords[t] || commonThreeLetterStopWords[t] || workflowMetaWords[t] || metaPlanningENWords[t] || isConversationalHistStop(t) || projSelf[t] || (foreignCodingToolNames[t] && !projSelf[t]) || search.IsHexHashLike(t) || seen[t] {
			return
		}
		allDigits := true
		for _, r := range t {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	addWords := func(s string) {
		for _, w := range extractPromptASCIIWords(s) {
			add(w)
			for _, sub := range splitIdentifierWords(w) {
				add(sub)
			}
		}
	}
	for _, span := range codeSpans {
		addWords(span)
	}
	for _, qp := range quotedPhrases {
		addWords(qp)
	}
	for _, t := range prompt.Terms(focused) {
		if !projSelf[strings.ToLower(t)] {
			add(t)
		}
	}
	// Prioritize the opening problem statement before trailing instructions.
	for i, line := range strings.Split(focused, "\n") {
		if i >= 3 {
			break
		}
		addWords(line)
	}
	// Extract non-ASCII words and cross-script ASCII bridges before body filler can saturate out[:24].
	var cur []rune
	flushNonASCII := func() {
		if len(cur) >= 4 {
			add(string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range focused {
		if r > 127 && unicode.IsLetter(r) {
			cur = append(cur, unicode.ToLower(r))
		} else {
			flushNonASCII()
		}
	}
	flushNonASCII()
	for _, w := range extractPromptCrossScriptASCIIWords(focused) {
		add(w)
	}
	addWords(focused)
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

var workflowMetaWords = map[string]bool{
	"worktree": true, "worktrees": true, "branched": true, "commits": true,
	"committed": true, "pushed": true, "pushing": true, "merged": true,
	"merging": true, "deliverables": true, "contributor": true,
	"feat": true, "chore": true, "docs": true,
	"refactor": true, "perf": true, "style": true, "git": true,
	"head": true, "tmp": true, "temp": true, "goal": true,
	"approved": true, "current": true, "follow": true, "offline": true,
	"sounds": true, "step": true, "steps": true, "okay": true,
	"sure": true, "fine": true, "continue": true, "proceed": true,
	"going": true, "agree": true,
}

var workflowClausePrefixes = []string{
	"report:", "report pr ", "report branch", "report ",
	"return a ", "return 1", "return:", "return ",
	"commit ", "commits:", "commits ", "checks:", "hard rules:", "constraints:", "constraints ",
	"deliverables:", "deliverables", "output format:", "output:", "output report",
	"verification:", "verification",
	"non-goals:", "success criteria:",
	"run golangci-lint", "gofmt ",
	"do not push", "don't push", "do not post ", "do not merge", "never push",
	"never touch", "never run deja", "never go clean",
	"stop if free disk", "keep disk", "clean up", "when done",
	"save the final patch", "stage named paths", "use a temp home", "live dirs",
	"privacy:", "writing in issue",
	"work in your own worktree", "work from current origin/", "branch from origin/",
	"create branch ", "blanket ok to ", "house rule:", "keep disk low",
	"this is a read-only review", "post nothing to github",
}

func isWorkflowMetaSpan(span string) bool {
	low := strings.ToLower(strings.TrimSpace(span))
	for _, pfx := range []string{
		"gh issue ", "gh pr ", "gh run ", "gh api ",
		"git fetch", "git checkout", "git switch", "git branch", "git worktree",
		"git status", "git diff", "git log", "git show", "git rev-parse",
		"go test ", "pytest ", "cargo test", "npm test", "pnpm test",
	} {
		if strings.HasPrefix(low, pfx) {
			return true
		}
	}
	return false
}

func parseBranchSlugToken(prevLow, low string) string {
	for _, pfx := range []string{"fix/", "feat/", "perf/", "refactor/", "bugfix/", "hotfix/"} {
		if after, ok := strings.CutPrefix(low, pfx); ok {
			if len(after) < 4 || len(after) > 48 || strings.Contains(after, "/") {
				return ""
			}
			return after
		}
	}
	if prevLow != "branch" {
		return ""
	}
	ns, slug, ok := strings.Cut(low, "/")
	if !ok || len(ns) < 2 || len(slug) < 4 || len(low) > 56 ||
		strings.Contains(slug, "/") || strings.Contains(ns, ".") || strings.Contains(slug, ".") {
		return ""
	}
	switch ns {
	case "origin", "upstream", "refs", "heads":
		return ""
	}
	return ns + "-" + slug
}

func extractBranchFeatureSlugs(asked string) []string {
	var out []string
	seen := map[string]bool{}
	prevLow := ""
	for tok := range strings.FieldsSeq(asked) {
		trimmed := strings.Trim(tok, "\"'`(),:;!?[]{}<>.")
		low := strings.ToLower(trimmed)
		rest := parseBranchSlugToken(prevLow, low)
		prevLow = low
		if rest == "" {
			continue
		}
		var words []string
		for w := range strings.FieldsSeq(strings.NewReplacer("-", " ", "_", " ").Replace(rest)) {
			if len(w) < 3 || localizeStopWords[w] || workflowMetaWords[w] || search.IsAllDigitsWord(w) {
				continue
			}
			words = append(words, w)
		}
		if len(words) < 2 && (len(words) == 0 || len(words[0]) < 6) {
			continue
		}
		phrase := strings.Join(words, " ")
		if !seen[phrase] {
			seen[phrase] = true
			out = append(out, phrase)
		}
	}
	return out
}

func hasWorkflowClausePrefix(low string) bool {
	for _, pfx := range workflowClausePrefixes {
		if strings.HasPrefix(low, pfx) {
			return true
		}
	}
	return false
}

// focusTaskPrompt isolates the technical problem description, non-boilerplate
// backticked code/CLI spans, and quoted error diagnostics from multi-paragraph
// task specifications while stripping git/PR/reporting workflow instructions.
func focusTaskPrompt(asked string) (focused string, codeSpans []string, quotedPhrases []string) {
	cleaned := asked
	branchSlugs := extractBranchFeatureSlugs(asked)
	var keptSpans []string
	for rest := asked; ; {
		i := strings.IndexByte(rest, '`')
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i+1:], '`')
		if j < 0 {
			break
		}
		span := strings.TrimSpace(rest[i+1 : i+1+j])
		full := rest[i : i+2+j]
		rest = rest[i+2+j:]
		if span == "" || len(span) > 140 || strings.Contains(span, "\n") {
			continue
		}
		if isWorkflowMetaSpan(span) {
			cleaned = strings.ReplaceAll(cleaned, full, " ")
			continue
		}
		keptSpans = append(keptSpans, span)
	}
	for rest := cleaned; ; {
		i := strings.IndexByte(rest, '"')
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i+1:], '"')
		if j < 0 {
			break
		}
		phrase := strings.TrimSpace(rest[i+1 : i+1+j])
		rest = rest[i+2+j:]
		if len(phrase) >= 14 && len(phrase) <= 120 && !strings.ContainsAny(phrase, "\n`") && strings.Contains(phrase, " ") {
			quotedPhrases = append(quotedPhrases, phrase)
		}
	}
	var keptLines []string
	for rawLine := range strings.SplitSeq(cleaned, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if hasWorkflowClausePrefix(strings.ToLower(line)) {
			continue
		}
		var keptClauses []string
		for sent := range strings.SplitSeq(line, ". ") {
			sTrim := strings.TrimSpace(sent)
			if sTrim == "" {
				continue
			}
			if hasWorkflowClausePrefix(strings.ToLower(sTrim)) {
				continue
			}
			var keptSubs []string
			for sub := range strings.SplitSeq(sTrim, "; ") {
				subTrim := strings.TrimSpace(sub)
				if subTrim == "" || hasWorkflowClausePrefix(strings.ToLower(subTrim)) {
					continue
				}
				keptSubs = append(keptSubs, subTrim)
			}
			if len(keptSubs) > 0 {
				keptClauses = append(keptClauses, strings.Join(keptSubs, "; "))
			}
		}
		if len(keptClauses) > 0 {
			keptLines = append(keptLines, strings.Join(keptClauses, ". "))
		}
	}
	focused = strings.TrimSpace(strings.Join(keptLines, "\n"))
	if focused == "" {
		focused = asked
	}
	if len(branchSlugs) > 0 {
		lowFocused := strings.ToLower(focused)
		var missing []string
		for _, slug := range branchSlugs {
			keptSpans = append(keptSpans, slug)
			if !strings.Contains(lowFocused, slug) {
				missing = append(missing, slug)
			}
		}
		if len(missing) > 0 {
			focused += "\n" + strings.Join(missing, " ")
		}
	}
	return focused, keptSpans, quotedPhrases
}

var taskRecallPreamblePrefixes = []string{
	"read /", "read ~/.", "read and follow ", "work in ", "create a git worktree",
	"branch from ", "repo:", "workspace:", "cwd:",
}

func stripLeadingBriefPointer(line string) string {
	low := strings.ToLower(line)
	if strings.HasPrefix(low, "read ") {
		if idx := strings.Index(low, ".md"); idx > 0 && idx < 110 {
			if dot := strings.Index(line[idx:], ". "); dot >= 0 {
				return strings.TrimSpace(line[idx+dot+2:])
			}
		}
	}
	if len(line) < 110 {
		for _, pfx := range taskRecallPreamblePrefixes {
			if strings.HasPrefix(low, pfx) {
				return ""
			}
		}
	}
	return line
}

// focusPromptForTaskRecall narrows long task prompts to their opening technical
// problem statement and key code spans so prompt.Terms does not lock onto
// trailing git, lint, or reporting boilerplate.
func focusPromptForTaskRecall(asked string) string {
	trimmed := strings.TrimSpace(asked)
	if len(trimmed) < 240 || strings.HasSuffix(trimmed, "?") {
		return asked
	}
	focused, spans, _ := focusTaskPrompt(trimmed)
	var kept []string
	total := 0
	for rawLine := range strings.SplitSeq(focused, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if len(kept) == 0 {
			line = stripLeadingBriefPointer(line)
			if line == "" {
				continue
			}
		}
		if total > 0 && total+len(line) > 420 {
			if total < 220 {
				remain := 420 - total - 1
				if remain > 60 {
					kept = append(kept, strings.TrimSpace(line[:min(len(line), remain)]))
				}
			}
			break
		}
		kept = append(kept, line)
		total += len(line) + 1
	}
	if len(kept) == 0 {
		return focused
	}
	out := strings.Join(kept, "\n")
	var extraSpans []string
	outLow := strings.ToLower(out)
	for _, sp := range spans {
		if len(sp) < 4 || len(sp) > 40 || strings.Contains(sp, "/") || strings.ContainsAny(sp, " \t") {
			continue
		}
		if !strings.Contains(outLow, strings.ToLower(sp)) {
			extraSpans = append(extraSpans, sp)
			if len(extraSpans) >= 4 {
				break
			}
		}
	}
	if len(extraSpans) > 0 {
		out += "\n" + strings.Join(extraSpans, " ")
	}
	return out
}

func selectPrioritizedTaskWords(focused string, codeSpans, quotedPhrases []string, projSelf map[string]bool, idx *repoSymbolMap, structVeryRareCap, maxWords int) (qWords, boostWords map[string]bool) {
	qWords = map[string]bool{}
	boostWords = map[string]bool{}
	addToken := func(w string, boost bool) {
		if len(qWords) >= maxWords {
			return
		}
		if len(w) < 3 || localizeStopWords[w] || commonThreeLetterStopWords[w] || workflowMetaWords[w] || projSelf[w] || search.IsAllDigitsWord(w) || search.IsHexHashLike(w) {
			return
		}
		if len(w) == 3 && (idx == nil || idx.structDF[w] == 0 || idx.structDF[w] > structVeryRareCap) {
			return
		}
		qWords[w] = true
		if boost {
			boostWords[w] = true
		}
	}
	addText := func(s string, boost bool) {
		for _, w := range extractPromptASCIIWords(s) {
			for _, sub := range splitIdentifierWords(w) {
				addToken(sub, boost)
			}
			addToken(w, boost)
		}
		for _, w := range extractPromptCrossScriptASCIIWords(s) {
			addToken(w, boost)
		}
	}
	for _, span := range codeSpans {
		addText(span, true)
	}
	for _, qp := range quotedPhrases {
		addText(qp, true)
	}
	lines := strings.Split(focused, "\n")
	multiLine := len(lines) > 2
	for i, line := range lines {
		addText(line, multiLine && i < 5)
		if len(qWords) >= maxWords {
			break
		}
	}
	return qWords, boostWords
}

func matchDiagnosticPhraseFiles(cwd string, idx *repoSymbolMap, phrases []string, projSelf map[string]bool) map[string]float64 {
	if len(phrases) == 0 || idx == nil || idx.numFiles == 0 {
		return nil
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return nil
	}
	var out map[string]float64
	for _, ph := range phrases {
		lowPh := strings.ToLower(strings.TrimSpace(ph))
		if len(lowPh) < 16 {
			continue
		}
		var reqWords []string
		for _, w := range extractPromptASCIIWords(lowPh) {
			if len(w) >= 5 && !localizeStopWords[w] && !projSelf[w] {
				reqWords = append(reqWords, w)
			}
		}
		if len(reqWords) == 0 {
			continue
		}
		var prefiltered []string
		for _, f := range idx.files {
			ok := true
			for _, rw := range reqWords {
				if f.bodyWords[rw] == 0 {
					ok = false
					break
				}
			}
			if ok {
				prefiltered = append(prefiltered, f.rel)
			}
		}
		if len(prefiltered) == 0 || len(prefiltered) > 48 {
			continue
		}
		var hits []string
		for _, rel := range prefiltered {
			raw, err := os.ReadFile(filepath.Join(scanRoot, rel))
			if err != nil || len(raw) > 256<<10 {
				continue
			}
			if strings.Contains(strings.ToLower(string(raw)), lowPh) {
				hits = append(hits, rel)
				if len(hits) > 3 {
					break
				}
			}
		}
		if len(hits) >= 1 && len(hits) <= 3 {
			if out == nil {
				out = map[string]float64{}
			}
			for _, rel := range hits {
				out[rel] = max(out[rel], 10.5)
			}
		}
	}
	return out
}

func hayMatchesHistTerm(hay, qt string) bool {
	runes := []rune(qt)
	if len(runes) <= 3 {
		return containsWholeWord(hay, qt)
	}
	if strings.Contains(hay, qt) {
		return true
	}
	nonASCII := false
	for _, r := range runes {
		if r > 127 {
			nonASCII = true
			break
		}
	}
	if nonASCII {
		stemLen := 0
		switch {
		case len(runes) >= 9:
			stemLen = len(runes) - 3
		case len(runes) >= 6:
			stemLen = len(runes) - 2
		case len(runes) == 5:
			stemLen = 4
		}
		if stemLen >= 4 {
			return containsWordPrefix(hay, string(runes[:stemLen]))
		}
		return false
	}
	if stem := asciiMorphRoot(qt); stem != qt && len(stem) >= 4 {
		return containsWordPrefix(hay, stem)
	}
	return false
}

// containsWholeWord reports whether hay contains word bounded by non-alphanumeric runes.
func containsWholeWord(hay, word string) bool {
	if hay == "" || word == "" {
		return false
	}
	for off := 0; off < len(hay); {
		idx := strings.Index(hay[off:], word)
		if idx < 0 {
			return false
		}
		start := off + idx
		end := start + len(word)
		leftOK := start == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(hay[:start])
			leftOK = !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}
		rightOK := end == len(hay)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(hay[end:])
			rightOK = !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}
		if leftOK && rightOK {
			return true
		}
		off = start + len(word)
	}
	return false
}

func containsWordPrefix(hay, prefix string) bool {
	if prefix == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(hay[offset:], prefix)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		if pos == 0 {
			return true
		}
		prev, _ := utf8.DecodeLastRuneInString(hay[:pos])
		if !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
			return true
		}
		offset = pos + len(prefix)
	}
}

func isASCIIOnlyToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] > 127 {
			return false
		}
	}
	return true
}

func isStrongTechHistTerm(qt string, literal bool, dfVal, veryRareCap int) bool {
	if isThreeCharASCIIToken(qt) || (isASCIIOnlyToken(qt) && len(qt) >= 4) {
		return true
	}
	if dfVal > veryRareCap {
		return false
	}
	rLen := len([]rune(qt))
	return rLen >= 7 || (literal && rLen >= 6)
}

// fixPairTargetBoost consults in-scope FixPair edit remedies in RAM so prompts
// naming an error family, panic kind, or causal failure vocabulary inherit the
// exact repository file that previously settled it, even without pasted stderr.
func fixPairTargetBoost(dir, cwd, asked string, skip map[string]bool) (map[string]float64, map[string]int) {
	if dir == "" || cwd == "" || !planIndexReady(dir) {
		return nil, nil
	}
	projSelf := selfProjectWordSet(cwd)
	qTerms := extractHistoricalQueryTerms(asked, projSelf)
	if len(qTerms) < 2 {
		return nil, nil
	}
	pairs := index.ReadFixes(dir)
	if len(pairs) == 0 {
		return nil, nil
	}
	pol := policy.Load()
	projNames := hookProjectCandidates(dir, cwd)
	type fixDoc struct {
		rel     string
		sessID  string
		matched []string
		literal map[string]bool
	}
	var docs []fixDoc
	df := map[string]int{}
	pairFileDF := map[string]int{}
	totalPairs := 0
	pathMemo := newTouchedPathMemo(dir, cwd)
	for _, p := range pairs {
		if p.Edit == "" || p.Candidate {
			continue
		}
		sessID := ""
		if p.Key != "" {
			if _, id, ok := strings.Cut(p.Key, ":"); ok {
				sessID = id
				if skip != nil && skip[id] {
					continue
				}
			}
		}
		if p.Project != "" {
			if !pol.Allows(policy.ActivationAuto, p.Project) {
				continue
			}
			if len(projNames) > 0 && !slices.Contains(projNames, p.Project) {
				continue
			}
		}
		targets := resolveRepoTouchedTargetsMemo(cwd, []string{p.Edit}, pathMemo)
		if len(targets) == 0 {
			continue
		}
		rel := targets[0]
		pairFileDF[rel]++
		totalPairs++
		hay := strings.ToLower(p.Error + " " + p.Symbol + " " + p.Why)
		var matched []string
		var literal map[string]bool
		for _, qt := range qTerms {
			if hayMatchesHistTerm(hay, qt) {
				matched = append(matched, qt)
				df[qt]++
				if containsWholeWord(hay, qt) {
					if literal == nil {
						literal = map[string]bool{}
					}
					literal[qt] = true
				}
			}
		}
		if len(matched) >= 2 {
			docs = append(docs, fixDoc{rel: rel, sessID: sessID, matched: matched, literal: literal})
		}
	}
	if totalPairs == 0 || len(docs) == 0 {
		return nil, nil
	}
	effectiveTotal := max(totalPairs, 8)
	pairRareCap := max(4, totalPairs/8)
	pairVeryRareCap := max(2, totalPairs/20)
	hubPairCap := max(6, totalPairs/10)
	fileSessCap := max(4, totalPairs/10)
	fileSessionDF := projectFileSessionDFWithOrienter(dir, cwd, skip, pathMemo.orienter)
	bestBoost := map[string]float64{}
	bestHits := map[string]int{}
	pairSess := map[string]map[string]bool{}
	hasASCIILit := map[string]bool{}
	for _, d := range docs {
		rareMatched := 0
		veryRareMatched := 0
		literalRare := 0
		hasStrongTech := false
		docASCIILit := false
		var score float64
		for _, qt := range d.matched {
			dfVal := df[qt]
			if dfVal > 0 && dfVal <= pairRareCap {
				rareMatched++
				score += math.Log(1.0 + float64(effectiveTotal)/float64(dfVal))
				if dfVal <= pairVeryRareCap {
					veryRareMatched++
				}
				if d.literal[qt] {
					literalRare++
					if isLiteralASCIITechToken(qt) {
						docASCIILit = true
					}
				}
				if isStrongTechHistTerm(qt, d.literal[qt], dfVal, pairVeryRareCap) {
					hasStrongTech = true
				}
			}
		}
		if rareMatched < 2 || !hasStrongTech || (literalRare < 1 && veryRareMatched < 1 && len(d.matched) < 3) {
			continue
		}
		if d.sessID != "" {
			if pairSess[d.rel] == nil {
				pairSess[d.rel] = map[string]bool{}
			}
			pairSess[d.rel][d.sessID] = true
		}
		if docASCIILit {
			hasASCIILit[d.rel] = true
		}
		w := min(9.5, 2.0+1.65*score)
		if fdf := pairFileDF[d.rel]; fdf > hubPairCap {
			w *= float64(hubPairCap) / float64(fdf)
		}
		if fdf := fileSessionDF[d.rel]; fdf > fileSessCap {
			w *= float64(fileSessCap) / float64(fdf)
		}
		if w > bestBoost[d.rel] {
			bestBoost[d.rel] = w
		}
		if rareMatched > bestHits[d.rel] {
			bestHits[d.rel] = rareMatched
		}
	}
	boost := map[string]float64{}
	hits := map[string]int{}
	for rel, w := range bestBoost {
		if len(pairSess[rel]) < 2 && !hasASCIILit[rel] {
			continue
		}
		boost[rel] = w
		hits[rel] = bestHits[rel]
	}
	return boost, hits
}

func bm25SessionTouchedBoost(dir, cwd, asked string, skip map[string]bool) (map[string]float64, map[string]int) {
	return bm25SessionTouchedBoostWithIdx(dir, cwd, asked, nil, skip)
}

func bm25SessionTouchedBoostWithIdx(dir, cwd, asked string, idx *repoSymbolMap, skip map[string]bool) (map[string]float64, map[string]int) {
	if dir == "" || cwd == "" || !planIndexReady(dir) {
		return nil, nil
	}
	rawTerms := prompt.Terms(focusPromptForTaskRecall(asked))
	var structVeryRareCap int
	if idx != nil && idx.numFiles > 0 {
		structVeryRareCap = max(5, idx.numFiles/55)
	}
	terms := make([]string, 0, len(rawTerms))
	for _, raw := range rawTerms {
		low := strings.Trim(strings.ToLower(strings.TrimSpace(raw)), "._-/")
		if len([]rune(low)) == 3 && !isAnchoredThreeCharASCII(low, idx, structVeryRareCap) {
			continue
		}
		terms = append(terms, raw)
	}
	if len(terms) == 0 {
		return nil, nil
	}
	pol := policy.Load()
	rawProjects := hookProjectCandidates(dir, cwd)
	projNames := make([]string, 0, len(rawProjects))
	for _, p := range rawProjects {
		if pol.Allows(policy.ActivationAuto, p) {
			projNames = append(projNames, p)
		}
	}
	if len(projNames) == 0 {
		return nil, nil
	}
	ranked, matched, strong, err := index.ProjectRelevantMetas(dir, projNames, terms, 18, skip)
	if err != nil || len(ranked) == 0 {
		return nil, nil
	}
	metas, _ := index.AllMetaShared(dir)
	totalProj := 0
	for _, m := range metas {
		if slices.Contains(projNames, m.Project) {
			totalProj++
		}
	}
	pathMemo := newTouchedPathMemo(dir, cwd)
	fileSessionDF := projectFileSessionDFWithOrienter(dir, cwd, skip, pathMemo.orienter)
	hubFileCap := max(6, totalProj/14)
	qWords := extractTargetQueryWords(cwd, asked)
	var symIdx repoSymbolMap
	var byRel map[string]repoFileEntry
	boost := map[string]float64{}
	sessCount := map[string]int{}
	for i, s := range ranked {
		if i >= 15 {
			break
		}
		if (skip != nil && skip[s.ID]) || s.Kind == "cron" {
			continue
		}
		m, sc := 0, 0
		if i < len(matched) {
			m = matched[i]
		}
		if i < len(strong) {
			sc = strong[i]
		}
		if m < 2 && sc < 1 {
			continue
		}
		if len(s.Touched) == 0 {
			continue
		}
		targets, okT := filterAndRankTouchedTargetsWithDFMemo(cwd, &symIdx, &byRel, qWords, fileSessionDF, s.Touched, 28, pathMemo)
		if !okT {
			continue
		}
		docScore := 2.8 + 0.90*float64(min(m, 4)) + 1.40*float64(min(sc, 3))
		if i == 0 {
			docScore *= 1.15
		} else {
			docScore /= 1.0 + 0.12*float64(i)
		}
		capScore := 7.8
		if sc >= 2 || (sc >= 1 && m >= 3) || m >= 4 {
			capScore = 8.8
		}
		if docScore > capScore {
			docScore = capScore
		}
		div := math.Pow(float64(max(1, min(len(targets), 8))), 0.25)
		for pos, rel := range targets {
			if pos >= 6 {
				break
			}
			w := docScore * 0.85
			switch pos {
			case 0:
				w *= 1.45
			case 1:
				if fdf := fileSessionDF[rel]; fdf == 0 || fdf <= hubFileCap {
					w *= 1.12
				}
			case 2:
				w *= 0.75
			case 3:
				w *= 0.55
			case 4:
				w *= 0.42
			case 5:
				w *= 0.35
			}
			w /= div
			if fdf := fileSessionDF[rel]; fdf > hubFileCap {
				w *= float64(hubFileCap) / float64(fdf)
			}
			boost[rel] += w
			sessCount[rel]++
		}
	}
	if len(boost) == 0 {
		return nil, nil
	}
	return boost, sessCount
}
