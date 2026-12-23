package digest

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	waitUserRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:жду|ждём|ожидаю)\s+(?:твоего|вашего|ответа|подтверждения|решения|отмашки|ок|ревью|мейнтейнер\p{L}*|мерж\p{L}*|мердж\p{L}*)(?:$|[^\p{L}])|\bwaiting\s+(?:for|on)\s+(?:your|the\s+user|user|approval|confirmation|reply|input|review|the\s+maintainer|maintainer|merge)\b)`)

	waitOutcomeRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:готово|исправил\p{L}*|исправлен\p{L}*|починил\p{L}*|добавил\p{L}*|удалил\p{L}*|обновил\p{L}*|открыл\p{L}*|создал\p{L}*|закоммитил\p{L}*|вмержил\p{L}*|см[её]ржен\p{L}*|влит\p{L}*|наш[её]л\p{L}*|найден\p{L}*|причина|ошибк\p{L}+|упал\p{L}*|падает|падут|сломал\p{L}*|прош[её]л|прошли|зел[её]н\p{L}*|чист(?:ый|о|ая|ые)|итог|вывод)(?:$|[^\p{L}])|\b(?:fixed|merged|committed|resolved|opened|created|root\s+cause|failed|failure|error:|panic:|---\s*fail|passed|all\s+green|0\s+issues)\b|(?:pr|issue)\s*#\d+)`)

	waitActionRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:жду|ждём|подожду|ожидаю\s+завершения|продолжаю\s+ждать)(?:$|[^\p{L}])|\b(?:waiting\s+(?:briefly\s+)?(?:for|on)|still\s+waiting|polling)\b)`)

	waitShortTimerRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:(?:проверю|гляну|посмотрю|вернусь)\s+через\s+(?:\d+\s*)?(?:пару\s+)?(?:сек\p{L}*|с|мин\p{L}*)|поставлен\s+таймер|поставил\s+таймер|таймер\s+на\s+\d+)(?:$|[^\p{L}])|\b(?:(?:will\s+)?(?:check|re-?check|poll)(?:\s+back)?\s+in\s+(?:a|an|one|two|\d+)\s*(?:s|sec|seconds?|m|min|minutes?)|timer\s+set\s+for\s+\d+)\b)`)

	waitInProgressRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:ещё\s+(?:выполняется|собирается|собирается/выполняется|идёт|работает|крутится|бежит)|всё\s+ещё\s+выполняет\p{L}*|активно\s+работает|идёт\s+~?\d+|получил\s+раннер|в\s+процессе)(?:$|[^\p{L}])|\b(?:still\s+(?:running|building|executing|in\s+progress)|in[_\s]progress|elapsed\s+\d+)\b)`)

	waitSentenceSplitRE = regexp.MustCompile(`(?:\n|[.!?;]\s+)`)
	waitListItemRE      = regexp.MustCompile(`^\d+\.\s`)
)

// IsWaitStatusTurn reports whether an assistant turn only reports waiting or
// short-interval polling on a running job, with no completed finding, error,
// decision, or question for the user.
func IsWaitStatusTurn(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" || utf8.RuneCountInString(s) > 360 {
		return false
	}
	if strings.Contains(s, "```") || strings.Contains(s, "](") || strings.Contains(s, "? ") || strings.HasSuffix(s, "?") {
		return false
	}
	if CarriesDecision(s) {
		return false
	}
	lineCount := 0
	for raw := range strings.SplitSeq(s, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lineCount++
		if lineCount > 4 {
			return false
		}
		if strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || waitListItemRE.MatchString(line) {
			return false
		}
	}
	if waitUserRE.MatchString(s) || waitOutcomeRE.MatchString(s) {
		return false
	}
	if !waitActionRE.MatchString(s) && !waitShortTimerRE.MatchString(s) {
		return false
	}
	checked := 0
	for _, part := range waitSentenceSplitRE.Split(s, -1) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		checked++
		if !waitActionRE.MatchString(part) && !waitShortTimerRE.MatchString(part) && !waitInProgressRE.MatchString(part) {
			return false
		}
	}
	return checked > 0
}
