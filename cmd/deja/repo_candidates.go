package main

import (
	"regexp"
	"strings"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
)

var (
	reSituationalDeferral = regexp.MustCompile(`(?i)(?:^|[\s,(\-])(?:пока|temporarily|for now|right now|on this step|this turn|step by step|на этом шаге|сейчас пока)(?:$|[\s,.!?)])|(?:这一步先|这次先|暂时先|先跳过|先不用|今回は|今は|とりあえず|一旦|이번에는|일단|지금은)`)
	reTechnicalArtifact   = regexp.MustCompile(`(?i)(?:` + "`[^`]+`" + `|(?:^|\s)\.[a-z0-9_-]+/?|(?:^|[\s(])[a-z0-9_.-]+/[a-z0-9_./-]*|\b[a-z0-9_/-]+\.[a-z]{1,5}\b|(?:^|\s)--?[a-z][a-z0-9-]{2,}\b|\b[a-z]+_[a-z0-9_]+\b|\b[A-Z][a-z]+[A-Z][A-Za-z0-9]*\b|\b(?:git|commit|push|merge|branch|test|tests|build|lint|migrat\w*|deploy|prod|staging|config|flag|hook|repo|коммит\w*|пуш\w*|ветк\w*|тест\w*|билд\w*|миграц\w*|прод\w*|стейдж\w*|конфиг\w*|файл\w*|флаг\w*|хук\w*|репо\w*)\b|(?:数据库|迁移|生产|预发|测试|构建|分支|提交|配置|锁|缓存|索引|二进制|代码|接口|マイグレーション|本番|ステージング|テスト|ビルド|ブランチ|コミット|設定|ロック|キャッシュ|インデックス|마이그레이션|프로덕션|스테이징|테스트|빌드|브랜치|커밋|설정|락|캐시|인덱스))`)

	rePRIssueCommitRef = regexp.MustCompile(`(?i)(?:^(?:pr|pull request|issue|mr)\s*(?:#\d+|` + "`" + `)|(?:^|\s)(?:closes?|merged pr|opened pr|opened issue|in)\s+#\d+\b|\bissuecomment-\d+\b|\([0-9a-f]{7,12}\)|\b(?:in\s+)?commit\s+[0-9a-f]{7,12}\b|\bfixed\s+(?:on|in)\s+(?:fix|feat|chore|bug)/|(?:^|\s)(?:release|релиз)\s+v?\d+\.\d+|/(?:private/)?tmp/|^you asked whether\b|\bneeds your ok\b|^\s*(?:открыл|завел|завёл)\s+(?:pr|issue)\b|\(` + "`?" + `@[a-z0-9_.-]+` + "`?" + `\))`)
	reMetricOrPassLog  = regexp.MustCompile(`(?i)(?:\b\d+/\d+\s+(?:checks?|tests?|suites?|assertions?)\b|\b0\s+(?:errors?|warnings?|failures?|ошибок)\b|\b(?:all tests pass|tests pass(?:ed)?|checks pass(?:ed)?|ci checks pass|ci is green|non-windows checks pass)\b|все (?:тесты|проверки) зел[её]н|\b(?:before\s*:.*\bafter\s*:|\bбыло\b.*\bстало\b|до\s*(?:->|→)\s*после)|(?:测试|测试全部|检查).{0,6}(?:通过|合格|完成)|(?:测试|单元测试)全部通过|错误\s*0\s*个|エラー\s*0\s*件|テスト.{0,8}(?:通過|合格)|오류\s*0\s*건|체크\s*통과)`)
	reLeadingStatusEN  = regexp.MustCompile(`(?i)^(?:(?:now\s+)?i(?:'m|'ve|'ll|'d|\s+will|\s+would|\s+have)?\s+(?:now\s+)?(?:inspect|check|validat|trac|send|sent|updat|implement|fix|add|ran|run|push|merg|open|clos|rebuild|rebuilt)\w*\b|(?:merged pr|opened (?:pr|issue)|closed pr)\b)`)
	reLeadingActionLog = regexp.MustCompile(`(?i)^(?:implemented|updated|fixed|added|rebuilt|pushed|merged|rebased)\b`)
	reRolloutClause    = regexp.MustCompile(`(?i)(?:\brebuilt\s+(?:the\s+)?(?:local\s+)?binary\b|\bbinary\s+rebuilt\b|\bpushed\s+(?:the\s+)?branch(?:\s+to\s+origin)?\b|\bbranch\s+(?:is\s+)?(?:pushed|deleted)\b|\b(?:automatically|автоматически)\s+(?:merged|объедин[её]н)\b|\b(?:ran|прогнал)\s+(?:gofmt|linter|linters|тесты)\b|(?:бинарник|сборка).{0,16}пересобран|ветка\s+(?:удалена|запушена)|коммит\s+запушен|\b(?:in\s+worktree\s+|remaining)\b|重新编译.{0,10}二进制)`)
	reLeadingStatusRU  = regexp.MustCompile(`(?i)^(?:починил|исправлено|исправил|реализован|реализовал|добавил|добавлю|добавляю|откатываю|завел|завёл|слил|слит[аы]?|объедин[её]н\w*|открыл|закрываем|перехожу|проверяю|прогнал|пересобрал|пересобран|откатил(?:\s+(?:ветку|fix/|feat/|коммит)|[:.(]))`)
	reLeadingStatusCJK = regexp.MustCompile(`^(?:已完成|已修复|已实现|已添加|已更新|已合并|现在(?:我)?将?(?:检查|查看|修改)|単体テストを|テストを\d+件|実装した|修正した|更新した|これから.{0,24}(?:確認|修正)|이제\s+.{0,32}(?:확인|수정|테스트)|단위\s*테스트|구현했|수정했|업데이트했)`)
)

func isStandingCorrection(s string) bool {
	trimmed := strings.TrimSpace(s)
	minRunes := 12
	if containsUnspacedScript(trimmed) {
		minRunes = 10
	}
	if len([]rune(trimmed)) < minRunes || strings.Contains(trimmed, "\n") || len([]rune(trimmed)) > 220 || strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "？") {
		return false
	}
	folded := cjkfold.String(trimmed)
	low := strings.ToLower(folded)
	if strings.HasPrefix(low, "1. ") || strings.HasPrefix(low, "2. ") {
		return false
	}
	hasAlwaysNever := false
	for _, kw := range []string{
		"always ", "never ", "всегда", "никогда",
		"绝对不要", "永远不要", "总是要", "絶対", "常に", "절대", "항상",
	} {
		if strings.Contains(low, kw) {
			hasAlwaysNever = true
			break
		}
	}
	if !hasAlwaysNever && reSituationalDeferral.MatchString(low) {
		return false
	}
	hasDirectImperative := false
	for _, imp := range []string{
		"never ", "do not ", "don't ", "must not ", "always ",
		"не запускай", "не делай", "не пушь", "не трогай", "не создавай", "не удаляй", "никогда", "нельзя ",
		"绝对不要", "千万不要", "永远不要", "请勿", "不要直接", "必须始终",
		"ないでください", "使わないで", "禁止", "必ず",
		"절대", "마세요", "반드시",
	} {
		if strings.Contains(low, imp) {
			hasDirectImperative = true
			break
		}
	}
	if !isCorrection(trimmed) && !hasDirectImperative {
		return false
	}
	hasSignal := hasDirectImperative
	if !hasSignal {
		for _, signal := range []string{
			"не надо", "всегда ", "пусть будет", "стоп,", "стоп ", "avoid ", "stop ", "instead of ",
		} {
			if strings.Contains(low, signal) {
				hasSignal = true
				break
			}
		}
	}
	if !hasSignal {
		return false
	}
	return reTechnicalArtifact.MatchString(folded)
}

func cleanRepoCandidateLine(s string) string {
	s = stripMarkdownLinks(s)
	s = strings.ReplaceAll(s, "**", "")
	s = strings.TrimLeft(s, "#*->• \t")
	for len(s) > 2 && s[0] >= '0' && s[0] <= '9' && (s[1] == '.' || s[1] == ')') {
		s = strings.TrimSpace(s[2:])
	}
	return strings.Trim(s, "#*->• \t")
}

func stripMarkdownLinks(s string) string {
	for _, scheme := range []string{"](file://", "](https://", "](http://"} {
		for {
			idx := strings.Index(s, scheme)
			if idx < 0 {
				break
			}
			open := strings.LastIndex(s[:idx], "[")
			end := strings.Index(s[idx+2:], ")")
			if open < 0 || end < 0 {
				break
			}
			label := s[open+1 : idx]
			s = s[:open] + label + s[idx+2+end+1:]
		}
	}
	return s
}

func isEphemeralStatusOrRolloutLine(s string) bool {
	folded := strings.TrimSpace(cjkfold.String(s))
	if folded == "" {
		return true
	}
	if rePRIssueCommitRef.MatchString(folded) ||
		reMetricOrPassLog.MatchString(folded) ||
		reLeadingStatusEN.MatchString(folded) ||
		reLeadingStatusRU.MatchString(folded) ||
		reLeadingStatusCJK.MatchString(folded) ||
		reRolloutClause.MatchString(folded) {
		return true
	}
	if reLeadingActionLog.MatchString(folded) {
		low := strings.ToLower(folded)
		if !strings.Contains(low, " because ") && !strings.Contains(low, " to prevent ") && !strings.Contains(low, " to avoid ") && !strings.Contains(low, " unless ") {
			if strings.Contains(low, "binary") || strings.Contains(low, "branch") || strings.Contains(low, "origin") || strings.Contains(low, "tests") || strings.Contains(low, "linter") || strings.Contains(low, "commit") || strings.Contains(low, "errors") {
				return true
			}
		}
	}
	return false
}

func usableRepoCandidateLine(s string) bool {
	s = strings.TrimSpace(s)
	minRunes := 45
	if containsUnspacedScript(s) {
		minRunes = 20
	}
	if len([]rune(s)) < minRunes {
		return false
	}
	if strings.HasSuffix(s, "?") || strings.HasSuffix(s, "？") || strings.HasSuffix(s, ":") || strings.HasSuffix(s, "：") ||
		strings.Contains(s, " | ") || strings.HasPrefix(s, "|") || strings.HasPrefix(s, "#") ||
		strings.Contains(s, "```") || strings.Contains(s, " ### ") || strings.Contains(s, " ## ") ||
		strings.Contains(s, ": - ") || strings.Contains(s, " 2. ") ||
		strings.Count(s, " - ") >= 2 || strings.Contains(s, " ✓") || strings.Contains(s, " ✅") {
		return false
	}
	return !isEphemeralStatusOrRolloutLine(s)
}
