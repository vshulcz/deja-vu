package digest

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/redact"
)

// Standing instructions are the constraints a user gave earlier in a session
// and expects to hold for the rest of it: "never touch internal/legacy", "run
// tests only through ./check.sh". A host summary keeps the task and drops
// these, and the packet's objective is the newest turn, which in a long
// session is "Next: T13, T14 and T15" and nothing else. On a 16-turn stand
// whose rules were stated once in turn 1, the agent ran `go test` itself after
// a compaction with the packet delivered and without it alike.
const (
	standingRulesMax   = 8
	standingRuleBytes  = 240
	standingRulesBytes = 1000
	// A user turn longer than this is a paste — a log, a spec, a file — and a
	// "never" inside it is the pasted text talking, not the user.
	standingTurnMax = 6 << 10
	// User text only; the turns are small next to the tool output around them.
	standingScanBytes = 1 << 20
	goalBytes         = 400
)

var (
	// A sentence that opens with one of these is an instruction about how to
	// work, not a description of what happened.
	standingStartRE = regexp.MustCompile(`(?i)^(?:never|don't|dont|do not|always|avoid|must not|must|make sure|from now on|each time|every time|whenever|stop using|keep using|prefer\b|use \S+(?: \S+)? (?:instead of|rather than|not)\b|` +
		`никогда|всегда|нельзя|обязательно|запомни|впредь|с этого момента|каждый раз|только не|ни в коем случае|не надо|не нужно|не смей|используй \S+(?: \S+)? (?:вместо|а не)(?:$|[^\p{L}])|` +
		// "не трогай", "не запускай", "не пиши": a negated imperative. The
		// ending is what separates it from "не работает", "не знаю", "не понял".
		`(?:ничего\s+|никуда\s+|нигде\s+|никому\s+)?не \p{L}+(?:й|йте|ь|ьте|и|ите)(?:сь|ся)?(?:$|[^\p{L}])|` +
		`永远不要|千万不要|绝对不要|不要|别|禁止|严禁|必须|务必|一定要|总是|始终|记住|以后|从现在起|每次都|优先使用|` +
		`絶対に|決して|必ず|常に|毎回|今後は|これからは|覚えておいて)`)
	// Optional leading acknowledgement + conjunction ("ок, но ", "да, только ",
	// "ok, but ", "好，但", "はい、でも") before a standing instruction in a short user reply.
	standingLeadAckRE = regexp.MustCompile(`(?i)^(?:(?:ок|окей|да|ладно|хорошо|ага|угу|понял|ok|okay|yes|yeah|sure|alright|got it|好|好的|可以|行|没问题|はい|ええ|わかった|了解|オッケー)[,\s，、]+)*(?:(?:но|только|и|а|просто|главное|при этом|but|just|and|only|不过|但是|但|只是|でも|ただし|ただ|しかし|けど)[,\s，、]+)+`)
	// The ones that open the same way and instruct nothing.
	standingNotRE = regexp.MustCompile(`(?i)^(?:never mind|nevermind|don't worry|dont worry|do not worry|don't know|dont know|do not know|don't think|dont think|don't see|don't get|always has|always had|always was|always were|always been|не знаю|не помню|не понимаю|не уверен|не важно|не страшно|не надо было|не нужно было|` +
		// "не удалось", "не нашлось": a past tense whose ending passes for an imperative.
		`не \p{L}+(?:ось|ась|ись)(?:$|[^\p{L}])|` +
		`不要紧|没关系|不用谢|不知道|不清楚|不确定|不重要|` +
		`気にしないで|気にするな|大丈夫|問題ない|問題ありません|わかりません|知りません)`)
	// An instruction keeps its list item; the item is rewritten in full.
	standingItemRE      = regexp.MustCompile(`^\s*(?:[-*+•]\s+|\d{1,2}[.)]\s+)`)
	standingFenceRE     = regexp.MustCompile("(?s)```.*?```")
	standingTagRE       = regexp.MustCompile(`(?s)<([A-Za-z][\w-]*)(?:\s[^<>]*)?>.*?</([A-Za-z][\w-]*)>`)
	standingSentRE      = regexp.MustCompile(`([.!;]\s+|[。！；]\s*)`)
	standingRulesHeadRE = regexp.MustCompile(`(?i)^(?:standing instructions\b|house rules\b|rules for (?:this|the) (?:repo|repository|project|session)\b|правила (?:для )?(?:этого )?(?:репо|репозитория|проекта|сессии)\b).*:$`)
	standingClauseRE    = regexp.MustCompile(`(?i)(?:,\s*(?:а\s+вот|а|но|только|однако|зато|при\s+этом|просто|but|except|however|though)\s+|\s+(?:но|однако)(?:\s+вс[её][- ]?таки)?\s+|\s+только\s+вс[её][- ]?таки\s+|[,，；]\s*(?:不过|但是|但|只是|就是|而)|[、,，]\s*(?:ただし|ただ|でも|しかし|けれど|けど)\s*|(?:だけど|ですが|ますが)[、,，\s]+)`)
	standingPredicateRE = regexp.MustCompile(`(?i)(?:` +
		`(?:^|[^\p{L}])(?:` +
		`(?:я\s+|мы\s+)?не\s+(?:буду|будем|собираюсь|стану)\s+\p{L}+|` +
		`\p{L}+(?:ть|ти|чь|ться|тися)\s+(?:я\s+|мы\s+)?не\s+(?:буду|будем|собираюсь|стану|надо|нужно|стоит|следует|льзя)|` +
		`\p{L}+\s+(?:я\s+|мы\s+)\p{L}+(?:ть|ти|чь|ться|тися)\s+не\s+(?:буду|будем|собираюсь|стану)|` +
		`(?:это|этого|так)\s+(?:делать\s+)?не\s+(?:надо|нужно|стоит|следует)|` +
		`не\s+(?:надо|нужно|стоит|следует)\s+\p{L}+(?:ть|ти|чь|ться|тися)|` +
		`не\s+предлагай\p{L}*|хватит\s+\p{L}+|перестань\p{L}*\s+\p{L}+|` +
		`не\s+забывай\p{L}*,?\s+что\s+(?:нужно|надо|следует|нельзя|обязательно)|` +
		`лучше\s+на\s+\p{L}+\s+делать|` +
		`i\s+(?:won't|will\s+not|am\s+not\s+going\s+to)\s+\w+|i'm\s+not\s+going\s+to\s+\w+|` +
		`we\s+(?:don't|do\s+not|won't|never)\s+(?:use|run|do|need|want|touch|modify|disable|enable|allow|set|pass|add|drop|delete|remove|commit|push)\b|` +
		`stop\s+(?:suggesting|recommending|asking|using|doing|running)\b|` +
		`(?:do\s+not|don't|never)\s+(?:suggest|recommend)\b|no\s+need\s+to\s+\w+|` +
		`(?:shouldn't|should\s+not|mustn't|must\s+not|let's\s+not|lets\s+not|please\s+don't|please\s+do\s+not|better\s+not)\s+\w+|` +
		`(?:давай\s+без|лучше\s+не|не\s+вздумай|не\s+задевай)\s+\p{L}+` +
		`)(?:$|[^\p{L}])|` +
		// Chinese (Simplified & Traditional after cjkfold) clause-internal refusal/prohibition predicates:
		`(?:我|我们)?(?:不会|不打算|不需要|不用|不必|不要|别)\s*(?:再\s*|手动\s*)?(?:做|用|使用|运行|执行|跑|改|修改|动|建议|推荐|提及|推送|提交)|` +
		`(?:不需要|不用|不要|禁止|严禁|不能|不可以|最好不要)(?:手动|再)?(?:做|用|使用|运行|执行|修改|动|建议|推荐|推送|提交)|` +
		`(?:切勿|请勿|千万别|严禁|禁止)\p{Han}{1,8}|` +
		`(?:别再|不要再)(?:建议|推荐|提|用|改|问)|记住(?:不要|一定要|要|目标)|` +
		// Japanese SOV prohibition/refusal predicates:
		`(?:しないで|やめて|使わないで|変更しないで|触らないで|いじらないで|手を出さないで|提案しないで|実行しないで|プッシュしないで|コミットしないで)(?:ください)?|` +
		`(?:するつもりはない|するつもりはありません|しないつもり|やりません|使いません|実行しません|しなくていい|やらなくていい|不要です|必要ありません)|` +
		`(?:ではなく|じゃなく).*?(?:を使って|にして|で実行して)|(?:忘れないで|覚えておいて)(?:ください)?` +
		`)`)
	standingSymptomRE = regexp.MustCompile(`(?i)(?:` +
		`(?:^|[^\p{L}])не\s+(?:работает|отвечает|может|хватает|открывается|собирается|проходит|дотягивает|видит|находит|помогает|успевает)(?:$|[^\p{L}])|` +
		`(?:doesn't|does\s+not|isn't|is\s+not)\s+(?:work|working|respond|responding|compile|compiling|pass|passing)\b|` +
		`(?:動かない|動きません|応答しない|応答しません|反応しない|通らない)` +
		`)`)
	standingNumRefusalRE       = regexp.MustCompile(`(?i)^\s*(\d{1,2})(?:\s*[-–—]\s*(\d{1,2}))?(?:[.)、．]|\s+иде[ияй])?\s*(?:нет|не\s+надо|не\s+буду|не\s+нужно|мимо|отбой|no|don't|won't|skip|不要|不用|不需要|不做|算了|跳过|いいえ|いや|やらない|しない|スキップ)(?:$|[^\p{L}]|[，,、：:\s])(.*)$`)
	standingDirectRefusalRE    = regexp.MustCompile(`(?i)^\s*(?:нет|не-а|не\s+надо|не\s+буду|не\s+нужно|не\s+стоит|отбой|no|nope|nah|不用|不要|不需要|算了|いいえ|いや)(?:[,，、.。:：!！\s]+)(.+)$`)
	standingBareRefusalWordRE  = regexp.MustCompile(`(?i)^\s*(?:нет|не-а|не\s+надо|не\s+буду|не\s+нужно|не\s+стоит|отбой|no|nope|nah|不用|不要|不需要|算了|いいえ|いや)\s*$`)
	standingContrastivePrefRE  = regexp.MustCompile(`(?i)(?:\b(?:instead\s+of|rather\s+than)\b|(?:^|[^\p{L}])(?:вместо|а\s+не)(?:$|[^\p{L}])|ではなく|じゃなく)`)
	standingPositiveReminderRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:(?:don't|dont|do\s+not|never)\s+forget\b|не\s+забывай\p{L}*)|(?:不要|别|千万不要|千万别)忘(?:记|了)|忘れないで)`)
	standingSubClauseSplitRE   = regexp.MustCompile(`[,;，；]+`)
	standingRefusalPolarityRE  = regexp.MustCompile(`(?i)(?:` +
		`(?:^|[^\p{L}])(?:never|don't|dont|do\s+not|avoid|must\s+not|mustn't|won't|will\s+not|not\s+going\s+to|stop\s+(?:using|suggesting|recommending|asking|doing|running)|no\s+need\s+to|shouldn't|should\s+not|let's\s+not|lets\s+not|better\s+not|cannot|can't|` +
		`никогда|нельзя|не\s+(?:надо|нужно|стоит|следует|буду|будем|собираюсь|стану|смей|предлагай\p{L}*|вздумай|задевай)|только\s+не|ни\s+в\s+коем\s+случае|хватит\s+\p{L}+|перестань\p{L}*|давай\s+без|лучше\s+не|не\s+\p{L}+(?:й|йте|ь|ьте|и|ите)(?:сь|ся)?)(?:$|[^\p{L}])|` +
		`(?:永远不要|千万不要|绝对不要|千万别|切勿|请勿|禁止|严禁|不要|不用|不需要|不必|不会|不打算|不能|不可以|最好不要|别再|不要再|别\s*(?:再\s*|手动\s*)?(?:做|用|使用|运行|执行|跑|改|修改|动|建议|推荐|提及|推送|提交))|` +
		`(?:絶対に|決して|しないで|やめて|使わないで|変更しないで|触らないで|いじらないで|手を出さないで|提案しないで|実行しないで|プッシュしないで|コミットしないで|するつもりはない|するつもりはありません|しないつもり|やりません|使いません|実行しません|しなくていい|やらなくていい|不要です|必要ありません)` +
		`)`)
	standingSlashCmdRE          = regexp.MustCompile(`(?:^|[\s` + "`" + `(*"«「『（])(\/[a-z][a-z0-9_-]{2,20})\b`)
	standingBacktickRE          = regexp.MustCompile("`([^`\\n]{2,60})`")
	standingProvenanceRE        = regexp.MustCompile(`\s*\[[A-Za-z0-9_-]+:[^\]]+/[A-Za-z_-]+(?:\s+@[^\]]+)?\]\s*$`)
	standingContrastModalRE     = regexp.MustCompile(`(?i)^не\s+(?:надо|нужно|стоит|следует|буду|будем|собираюсь|стану|смей|вздумай|забывай|предлагай)(?:$|[^\p{L}])`)
	standingRulePrefixRE        = regexp.MustCompile(`(?i)^(?:[-*+•]\s*)?rule:\s*`)
	standingTelemetryCountRE    = regexp.MustCompile(`(?i)(?:[—–]\s*\d+\s*(?:раз\p{L}*|times?\b|x\b)|\(\+\d+\s*(?:раз\p{L}*|times?\b))`)
	standingRuPastNegLeadRE     = regexp.MustCompile(`(?i)^(?:[-*+•]\s*|\d{1,2}[.)]\s*)*(?:(?:давай|ок|окей|ладно|нет|и|а|но|кстати|просто)[,\s]+)*не\s+(\p{Cyrillic}+)`)
	standingRuPastPluralRE      = regexp.MustCompile(`(?:али|яли|ели|оли|ули|ыли|или|лили|[бвгджзкмнпрстфхцчшщ]ли)(?:сь)?$`)
	standingForgetReminderRE    = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:не\s+забыва(?:й|йте)|не\s+забудь(?:те)?|(?:don't|dont|do\s+not|never)\s+forget)(?:$|[^\p{L}])`)
	standingTechAnchorRE        = regexp.MustCompile("(?:" + "`[^`\\n]+`" + `|(?:^|\s)--?[a-zA-Z0-9][a-zA-Z0-9_-]*|/[a-zA-Z0-9_.-]+|\b[a-zA-Z0-9_.-]+\.(?:go|py|ts|tsx|js|jsx|rs|sql|json|yaml|yml|toml|md|sh|proto)\b|\b[a-zA-Z0-9]+_[a-zA-Z0-9_]+\b|\b[a-z]+[A-Z][a-zA-Z0-9]*\b)`)
	standingEngActionVerbRE     = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:обновлять|обновить|запускать|запустить|проверять|проверить|прогонять|прогнать|пересобрать|пересобирать|добавлять|добавить|удалять|удалить|линтовать|форматировать|коммитить|пушить|мержить|мигрировать)(?:$|[^\p{L}])|\b(?:run|update|check|test|verify|build|lint|format|add|remove|clean|rebuild|regenerate|keep|pass|set|use)\b)`)
	standingEngArtifactNounRE   = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}])(?:тест\p{L}*|билд\p{L}*|сборк\p{L}*|миграц\p{L}*|схем\p{L}*|индекс\p{L}*|линтер\p{L}*|ветк\p{L}*|коммит\p{L}*|бинар\p{L}*|кэш\p{L}*|флаг\p{L}*|конфиг\p{L}*)(?:$|[^\p{L}])|\b(?:tests?|builds?|schemas?|migrations?|linters?|branches|commits?|binaries|caches?|configs?|flags?)\b)`)
	standingTaskItemLeadRE      = regexp.MustCompile(`(?i)^(?:[-*+•]\s*)?(?:п\.?|пункт|шаг|подпункт)\s*№?\s*\d+(?:[.)]|\s)`)
	standingSoftHedgingRE       = regexp.MustCompile(`(?i)(?:^|[^\p{L}])не\s+(?:будем|буду|надо|нужно|стоит|следует|хочу|хочется)\s+(?:(?:сильно|слишком|особо|пока|сейчас|тут|здесь|далеко|глубоко|долго|лишний\s+раз)(?:$|[^\p{L}])|(?:уходить\s+от\s+(?:темы|сути)|углубляться|распыляться|отвлекаться|закапываться)(?:$|[^\p{L}]))`)
	standingRuImperativeLiAllow = map[string]bool{
		"удали": true, "раздели": true, "выдели": true, "подели": true,
		"отдели": true, "определи": true, "надели": true, "распредели": true,
		"обнули": true, "рули": true, "зарули": true, "разрули": true,
		"стели": true, "постели": true, "застели": true,
		"коли": true, "расколи": true, "уколи": true,
		"пили": true, "распили": true, "вали": true, "свали": true,
		"хвали": true, "соли": true, "пали": true, "продли": true,
		"округли": true, "замедли": true, "осветли": true, "заземли": true,
		"пришли": true, "перешли": true, "отошли": true, "разошли": true,
	}
)

// IsRussianPastTenseNegation reports whether text opens with a Russian plural
// past-tense negation ("не страховали", "не проверяли", "не смогли") that the
// generic -и imperative pattern would otherwise mistake for a rule.
func IsRussianPastTenseNegation(text string) bool {
	s := strings.TrimLeft(text, "\"'«“`(「『 \t\r\n")
	s = standingRulePrefixRE.ReplaceAllString(s, "")
	m := standingRuPastNegLeadRE.FindStringSubmatch(s)
	if len(m) < 2 {
		return false
	}
	v := strings.ToLower(m[1])
	if standingRuImperativeLiAllow[v] {
		return false
	}
	switch v {
	case "были", "жили", "дали", "шли":
		return true
	}
	return utf8.RuneCountInString(v) >= 4 && standingRuPastPluralRE.MatchString(v)
}

// IsUnanchoredForgetReminder reports whether text is only a conversational
// "don't forget" / "не забывай" / "не забудь" reminder without a concrete
// technical anchor, engineering verb+artifact pair, or independent constraint.
func IsUnanchoredForgetReminder(text string) bool {
	if !standingForgetReminderRE.MatchString(text) {
		return false
	}
	for _, sub := range standingSubClauseSplitRE.Split(text, -1) {
		sub = strings.TrimSpace(sub)
		if sub == "" || standingForgetReminderRE.MatchString(sub) {
			continue
		}
		folded := standingLeadAckRE.ReplaceAllString(cjkfold.String(sub), "")
		if standingNotRE.MatchString(folded) || standingSymptomRE.MatchString(folded) || IsRussianPastTenseNegation(sub) {
			continue
		}
		if standingStartRE.MatchString(folded) || standingPredicateRE.MatchString(folded) {
			return false
		}
	}
	if standingTechAnchorRE.MatchString(text) {
		return false
	}
	if standingEngActionVerbRE.MatchString(text) && standingEngArtifactNounRE.MatchString(text) {
		return false
	}
	return true
}

// IsTaskDirectiveOrSoftHedgingNoise reports whether text starts with a numbered
// task shorthand ("п 3 доделай", "пункт 2 закрой") or contains soft
// conversational hedging without a concrete technical anchor or engineering
// verb+artifact pair.
func IsTaskDirectiveOrSoftHedgingNoise(text string) bool {
	s := strings.TrimLeft(text, "\"'«“`(「『 \t\r\n")
	s = standingRulePrefixRE.ReplaceAllString(s, "")
	if standingTaskItemLeadRE.MatchString(s) {
		return true
	}
	if standingSoftHedgingRE.MatchString(s) {
		if !standingTechAnchorRE.MatchString(s) && !standingEngArtifactNounRE.MatchString(s) {
			return true
		}
	}
	return false
}

// IsStandingRuleNoise reports whether text is quoted telemetry/hook output,
// a severed infinitive fragment, a Russian plural past-tense negation, or an
// unanchored conversational forget-reminder rather than a standing rule.
func IsStandingRuleNoise(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return true
	}
	if standingRulePrefixRE.MatchString(s) || standingTelemetryCountRE.MatchString(s) {
		return true
	}
	low := strings.ToLower(s)
	for _, marker := range []string{
		"active constraints refresh",
		"compaction context",
		"recall radar:",
		"known trap here:",
		"deja past fix",
		"<deja-recall>",
		"</deja-recall>",
		"[experience]",
		"has been worked on in ",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return IsSeveredInfinitiveRuleFragment(s) || IsRussianPastTenseNegation(s) || IsUnanchoredForgetReminder(s) || IsTaskDirectiveOrSoftHedgingNoise(s)
}

// IsSeveredInfinitiveRuleFragment reports whether text is a headless clause
// starting with lowercase Russian "не <infinitive>" — the shape produced when
// a compound contrastive phrase (", а не вызывать...") is split across ", а ".
func IsSeveredInfinitiveRuleFragment(text string) bool {
	s := strings.TrimLeft(text, "\"'«“`(「『 \t\r\n")
	if strings.HasPrefix(s, "а ") || strings.HasPrefix(s, "а\t") {
		s = strings.TrimLeft(s[len("а"):], " \t")
	}
	var rest string
	switch {
	case strings.HasPrefix(s, "не "):
		rest = s[len("не "):]
	case strings.HasPrefix(s, "не\t"):
		rest = s[len("не\t"):]
	default:
		return false
	}
	rest = strings.TrimLeft(rest, " \t")
	end := len(rest)
	for i, r := range rest {
		if !unicode.IsLetter(r) {
			end = i
			break
		}
	}
	v := strings.ToLower(rest[:end])
	if utf8.RuneCountInString(v) < 5 {
		return false
	}
	// Exclude 2nd-person imperatives that end in vowel+ть.
	switch v {
	case "трать", "коммить", "закоммить", "отметь", "ответь", "встреть", "чисть", "порть", "почисть", "испорть":
		return false
	}
	for _, suf := range []string{
		"ать", "ять", "еть", "ёть", "ить", "ыть", "оть", "уть", "ють",
		"аться", "яться", "еться", "ёться", "иться", "ыться", "оться", "уться", "ються",
		"чь", "чься", "тись",
	} {
		if strings.HasSuffix(v, suf) {
			return true
		}
	}
	return false
}

// ExtractStandingRules returns the user's standing instructions from every
// user turn of the session, oldest first, merged with the ones the last
// compaction carried — a transcript read from its tail may no longer reach
// the turn that stated them.
func ExtractStandingRules(s model.Session, prev []model.ContextFact) []model.ContextFact {
	var out []model.ContextFact
	seen := map[string]bool{}
	size := 0
	add := func(f model.ContextFact) {
		if IsStandingRuleNoise(f.Text) {
			return
		}
		key := normalizedContextText(f.Text)
		if key == "" || seen[key] || len(f.Text) > standingRulesBytes {
			return
		}
		for len(out) > 0 && (len(out) == standingRulesMax || size+len(f.Text) > standingRulesBytes) {
			size -= len(out[0].Text)
			delete(seen, normalizedContextText(out[0].Text))
			out = out[1:]
		}
		seen[key] = true
		size += len(f.Text)
		out = append(out, f)
	}
	for _, f := range prev {
		if isDejaPacketItem(f.Text) || isHarnessDirectiveLine(f.Text) || IsStandingRuleNoise(f.Text) {
			continue
		}
		add(f)
	}
	scanned := 0
	prevAssistant := ""
	for _, m := range s.Messages {
		if m.Role == "assistant" {
			if strings.TrimSpace(m.Text) != "" && !IsAgentArtifact(m.Text) {
				prevAssistant = m.Text
			}
			continue
		}
		if m.Role != "user" {
			continue
		}
		scanned += len(m.Text)
		if scanned > standingScanBytes {
			break
		}
		if len(m.Text) > standingTurnMax || IsAgentArtifact(m.Text) || IsCompactionSummary(m.Text) {
			continue
		}
		for _, text := range turnPairRules(prevAssistant, m.Text) {
			add(model.ContextFact{Text: text, Provenance: contextRef(s, m)})
		}
		for _, text := range standingLinesWithContext(prevAssistant, m.Text) {
			add(model.ContextFact{Text: text, Provenance: contextRef(s, m)})
		}
	}
	return out
}

// standingLines are the instructions in one user turn.
func standingLines(text string) []string {
	text, _ = redact.Text(text)
	text = redact.SafeForDisplay(text)
	text = standingFenceRE.ReplaceAllString(text, "\n")
	text = stripTagBlocks(text)
	var items, hits []string
	inRulesBlock := false
	flushItems := func() {
		if len(items) == 0 {
			inRulesBlock = false
			return
		}
		if inRulesBlock {
			for _, it := range items {
				if !IsStandingRuleNoise(it) {
					hits = append(hits, it)
				}
			}
		} else {
			for _, it := range items {
				for _, sentence := range standingSentences(it) {
					if standingRule(sentence) && fitsStanding(sentence) {
						hits = append(hits, sentence)
					}
				}
			}
		}
		items = nil
		inRulesBlock = false
	}
	for line := range strings.SplitSeq(text, "\n") {
		raw := strings.TrimSpace(line)
		if raw == "" || strings.HasPrefix(raw, ">") || strings.HasPrefix(raw, "|") {
			flushItems()
			continue
		}
		if strings.HasPrefix(raw, "Standing instructions ") || standingRulesHeadRE.MatchString(raw) {
			flushItems()
			inRulesBlock = true
			continue
		}
		item := standingItemRE.MatchString(raw)
		if !item {
			flushItems()
		}
		line := strings.TrimSpace(standingItemRE.ReplaceAllString(raw, ""))
		line = strings.ReplaceAll(line, "**", "")
		if isDejaPacketItem(line) || isHarnessDirectiveLine(line) {
			continue
		}
		hit := slices.ContainsFunc(standingSentences(line), standingRule)
		switch {
		case item && fitsStanding(line):
			items = append(items, line)
		case hit:
			for _, sentence := range standingSentences(line) {
				if standingRule(sentence) && fitsStanding(sentence) {
					hits = append(hits, sentence)
				}
			}
		}
	}
	flushItems()
	return hits
}

func isDejaPacketItem(line string) bool {
	if standingProvenanceRE.MatchString(line) || IsStandingRuleNoise(line) {
		return true
	}
	for _, prefix := range []string{
		"Session started with:",
		"Latest request:",
		"Latest request before compaction:",
		"[passed] ",
		"[failed] ",
		"[recorded] ",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// isHarnessDirectiveLine rejects system/compaction continuation instructions
// injected by hosts or summaries so they are never saved as user standing rules.
func isHarnessDirectiveLine(line string) bool {
	low := strings.ToLower(strings.TrimSpace(cjkfold.String(line)))
	for _, marker := range []string{
		"не повторяй выполненные команды",
		"не начинай задачу заново",
		"do not repeat completed commands",
		"don't repeat completed commands",
		"do not restart the task",
		"don't restart the task",
		"summary of the conversation history",
		"context_summary",
		"system_message",
		"plan review due",
		"plan mode is off",
		"plan mode is on",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func standingSentences(line string) []string {
	var out []string
	for s := range strings.SplitSeq(standingSentRE.ReplaceAllString(line, "$1\n"), "\n") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		// If a compound conversational sentence starts with agreement ("давай
		// доработаем все дыры, а компакт я делать не буду, он итак
		// автоматический на 262к") rather than opening directly with a rule,
		// split on contrastive conjunctions and keep the constraint clause
		// together with its trailing rationale ("он итак ...", "потому что ...").
		locs := standingClauseRE.FindAllStringIndex(s, -1)
		if len(locs) > 0 && (!standingStartRE.MatchString(cjkfold.String(s)) || !fitsStanding(s)) {
			addedClause := false
			for _, loc := range locs {
				delim := strings.ToLower(strings.TrimSpace(s[loc[0]:loc[1]]))
				clause := strings.TrimSpace(strings.TrimRight(s[loc[1]:], "；;。"))
				if subIdx := strings.Index(strings.ToLower(clause), ", а вот "); subIdx > 0 {
					clause = strings.TrimSpace(clause[:subIdx])
				}
				lowClause := strings.ToLower(clause)
				if strings.HasSuffix(delim, "а") &&
					(strings.HasPrefix(lowClause, "не ") || strings.HasPrefix(lowClause, "не\t")) &&
					!standingContrastModalRE.MatchString(clause) {
					continue
				}
				if strings.HasSuffix(delim, "而") && (strings.HasPrefix(clause, "不是") || strings.HasPrefix(clause, "非")) {
					continue
				}
				if clause != "" && standingRule(clause) && fitsStanding(clause) {
					out = append(out, clause)
					addedClause = true
					break
				}
			}
			if addedClause {
				continue
			}
		}
		if standingRule(s) {
			out = append(out, s)
		}
	}
	return out
}

func standingRule(sentence string) bool {
	if IsStandingRuleNoise(sentence) {
		return false
	}
	s := strings.TrimLeft(sentence, "\"'«“`(「『")
	trimmed := strings.TrimRight(s, " \"'»”)」』。")
	if strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "？") ||
		strings.HasSuffix(trimmed, "吗") || strings.HasSuffix(trimmed, "嗎") ||
		strings.HasSuffix(trimmed, "ですか") || strings.HasSuffix(trimmed, "ますか") {
		return false
	}
	folded := cjkfold.String(s)
	folded = standingLeadAckRE.ReplaceAllString(folded, "")
	if standingNotRE.MatchString(folded) || standingSymptomRE.MatchString(folded) {
		return false
	}
	return standingStartRE.MatchString(folded) || standingPredicateRE.MatchString(folded)
}

func standingLinesWithContext(prevAssistant, text string) []string {
	hits := standingLines(text)
	if len(hits) == 0 || strings.TrimSpace(prevAssistant) == "" {
		return hits
	}
	entities := proposedEntities(prevAssistant)
	if len(entities) == 0 {
		return hits
	}
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		foldedH := cjkfold.String(h)
		lowH := strings.ToLower(foldedH)
		matchedEnt := false
		mentionedAnyEnt := false
		if !strings.HasPrefix(h, "Do not suggest ") && !IsBareRefusalBody(h) {
			for _, ent := range entities {
				lowEnt := strings.ToLower(ent)
				if entityMatchesStandingClause(lowH, ent, lowEnt, strings.TrimPrefix(lowEnt, "/")) {
					mentionedAnyEnt = true
					if entityRefusedInStandingLine(foldedH, lowH, ent) {
						h = "Do not suggest " + ent + ": " + h
						matchedEnt = true
						break
					}
				}
			}
		}
		if !matchedEnt && !mentionedAnyEnt && !strings.HasPrefix(h, "Do not suggest ") && standingDirectRefusalRE.MatchString(foldedH) && !IsBareRefusalBody(h) {
			if target := unambiguousProposalTarget(prevAssistant, entities); target != "" {
				h = "Do not suggest " + target + ": " + h
			}
		}
		out = append(out, h)
	}
	return out
}

func entityMatchesStandingClause(lowClause, ent, lowEnt, bare string) bool {
	return strings.Contains(lowClause, lowEnt) ||
		(strings.HasPrefix(ent, "/") && (strings.Contains(lowClause, bare) || (bare == "compact" &&
			(strings.Contains(lowClause, "компакт") || strings.Contains(lowClause, "压缩") || strings.Contains(lowClause, "コンパクト") || strings.Contains(lowClause, "圧縮")))))
}

func splitStandingSubClauses(foldedH string) []string {
	parts := strings.Split(standingSubClauseSplitRE.ReplaceAllString(foldedH, "\n"), "\n")
	if len(parts) > 1 && standingBareRefusalWordRE.MatchString(parts[0]) {
		parts[1] = strings.TrimSpace(parts[0]) + ", " + strings.TrimSpace(parts[1])
		parts = parts[1:]
	}
	return parts
}

func entityRefusedInStandingLine(foldedH, lowH, ent string) bool {
	lowEnt := strings.ToLower(ent)
	bare := strings.TrimPrefix(lowEnt, "/")
	if !entityMatchesStandingClause(lowH, ent, lowEnt, bare) || standingContrastivePrefRE.MatchString(foldedH) {
		return false
	}
	for _, clause := range splitStandingSubClauses(foldedH) {
		if !entityMatchesStandingClause(strings.ToLower(clause), ent, lowEnt, bare) {
			continue
		}
		hasReminder := standingPositiveReminderRE.MatchString(clause)
		cleaned := standingPositiveReminderRE.ReplaceAllString(clause, " ")
		if standingRefusalPolarityRE.MatchString(cleaned) || (!hasReminder && standingDirectRefusalRE.MatchString(clause)) {
			return true
		}
	}
	return false
}

func turnPairRules(prevAssistant, userText string) []string {
	if strings.TrimSpace(prevAssistant) == "" || strings.TrimSpace(userText) == "" {
		return nil
	}
	cleanU, _ := redact.Text(userText)
	cleanU = redact.SafeForDisplay(cleanU)
	cleanU = standingFenceRE.ReplaceAllString(cleanU, "\n")
	cleanU = stripTagBlocks(cleanU)

	assistantItems := extractNumberedProposals(prevAssistant)
	entities := proposedEntities(prevAssistant)
	var out []string
	for rawLine := range strings.SplitSeq(cleanU, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasSuffix(line, "?") || strings.HasSuffix(line, "？") {
			continue
		}
		if m := standingNumRefusalRE.FindStringSubmatch(line); m != nil {
			if utf8.RuneCountInString(line) < 12 || !hasSubstantiveRefusalReason(m[3]) {
				continue
			}
			itemNum := m[1]
			proposed := assistantItems[itemNum]
			target := ""
			if proposed != "" {
				target = unambiguousProposalTarget(proposed, proposedEntities(proposed))
			} else if len(assistantItems) == 0 {
				target = unambiguousProposalTarget(prevAssistant, entities)
			}
			if target != "" {
				rule := "Do not suggest " + target + ": " + line
				if fitsStanding(rule) {
					out = append(out, rule)
				}
			}
			continue
		}
		// Direct unnumbered refusal to an assistant proposal naming concrete
		// technical entities (e.g. Assistant: "Should I run `docker compose down -v`?"
		// or "Try running `--skip-fsync`" -> User: "No, that will wipe the local database"
		// / "Нет, там локальная база"), where the user states a declarative reason
		// without repeating the command or using an imperative verb.
		if len(assistantItems) == 0 && len(standingLines(line)) == 0 {
			if target := unambiguousProposalTarget(prevAssistant, entities); target != "" {
				foldedLine := cjkfold.String(line)
				if dm := standingDirectRefusalRE.FindStringSubmatch(foldedLine); len(dm) > 1 && hasSubstantiveRefusalReason(dm[1]) && !turnPairConflictsWithTarget(foldedLine, target, entities) {
					rule := "Do not suggest " + target + ": " + line
					if fitsStanding(rule) {
						out = append(out, rule)
					}
				}
			}
		}
	}
	return out
}

func turnPairConflictsWithTarget(foldedLine, target string, entities []string) bool {
	lowLine := strings.ToLower(foldedLine)
	lowTarget := strings.ToLower(target)
	if entityMatchesStandingClause(lowLine, target, lowTarget, strings.TrimPrefix(lowTarget, "/")) {
		return !entityRefusedInStandingLine(foldedLine, lowLine, target)
	}
	for _, ent := range entities {
		lowEnt := strings.ToLower(ent)
		if entityMatchesStandingClause(lowLine, ent, lowEnt, strings.TrimPrefix(lowEnt, "/")) {
			return true
		}
	}
	return false
}

func unambiguousProposalTarget(text string, entities []string) string {
	if qClause, ok := trailingQuestionClause(text); ok {
		text = qClause
		entities = proposedEntities(qClause)
	}
	if cmds := proposedSlashCommands(text); len(cmds) == 1 {
		return cmds[0]
	}
	var flags []string
	for _, e := range entities {
		if strings.HasPrefix(e, "-") && len(e) >= 3 {
			flags = append(flags, e)
		}
	}
	if len(flags) == 1 {
		return flags[0]
	}
	if len(entities) == 1 {
		return entities[0]
	}
	return ""
}

func trailingQuestionClause(text string) (string, bool) {
	clean := standingFenceRE.ReplaceAllString(text, "\n")
	lastQ := -1
	lastQLen := 0
	inTick := false
	for i, r := range clean {
		switch {
		case r == '\n':
			inTick = false
		case r == '`':
			inTick = !inTick
		case !inTick && r == '？':
			lastQ = i
			lastQLen = utf8.RuneLen(r)
		case !inTick && r == '?':
			after := i + 1
			if after == len(clean) {
				lastQ = i
				lastQLen = 1
			} else {
				next, _ := utf8.DecodeRuneInString(clean[after:])
				if unicode.IsSpace(next) || strings.ContainsRune("\"'»”)*_])},;:", next) {
					lastQ = i
					lastQLen = 1
				}
			}
		}
	}
	if lastQ < 0 {
		return "", false
	}
	if tail := strings.TrimSpace(clean[lastQ+lastQLen:]); len(proposedEntities(tail)) > 0 {
		return "", false
	}
	prefix := clean[:lastQ]
	cut := 0
	inTick = false
	for i, r := range prefix {
		if r == '\n' {
			inTick = false
			cut = i + 1
			continue
		}
		if r == '`' {
			inTick = !inTick
			continue
		}
		if inTick {
			continue
		}
		switch r {
		case '。', '！', '？':
			cut = i + utf8.RuneLen(r)
		case '!', ';', '?':
			if after := i + 1; after < len(prefix) {
				if next, _ := utf8.DecodeRuneInString(prefix[after:]); unicode.IsSpace(next) {
					cut = after
				}
			}
		case '.':
			if after := i + 1; after < len(prefix) {
				if next, _ := utf8.DecodeRuneInString(prefix[after:]); unicode.IsSpace(next) && !isAbbrevOrListDot(prefix, cut, i) {
					cut = after
				}
			}
		}
	}
	return strings.TrimSpace(clean[cut : lastQ+lastQLen]), true
}

func isAbbrevOrListDot(prefix string, lineStart, dotIdx int) bool {
	if seg := strings.TrimSpace(prefix[lineStart:dotIdx]); seg != "" && isDigitsOnly(seg) {
		return true
	}
	low := strings.ToLower(prefix[:dotIdx+1])
	for _, abbr := range []string{"e.g.", "i.e.", "vs.", "cf."} {
		if strings.HasSuffix(low, abbr) {
			return true
		}
	}
	return false
}

func isDigitsOnly(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func proposedEntities(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, cmd := range proposedSlashCommands(text) {
		low := strings.ToLower(cmd)
		if !seen[low] {
			seen[low] = true
			out = append(out, cmd)
		}
	}
	for _, m := range standingBacktickRE.FindAllStringSubmatch(text, -1) {
		tok := strings.TrimSpace(m[1])
		if !isValidProposalEntity(tok) {
			continue
		}
		low := strings.ToLower(tok)
		if !seen[low] {
			seen[low] = true
			out = append(out, tok)
		}
	}
	return out
}

var (
	standingDeferralFiller = map[string]bool{
		"давай": true, "давайте": true, "пока": true, "сейчас": true, "может": true,
		"ладно": true, "ок": true, "окей": true, "ok": true, "lets": true, "let's": true,
		"just": true, "please": true, "maybe": true, "actually": true, "well": true,
		"нет": true, "не": true, "надо": true, "нужно": true, "буду": true, "стоит": true,
		"потом": true, "позже": true, "мимо": true, "отбой": true, "пропустим": true,
		"пропусти": true, "сегодня": true, "раз": true, "другой": true, "этого": true,
		"no": true, "nope": true, "nah": true, "not": true, "now": true, "yet": true,
		"right": true, "later": true, "skip": true, "this": true, "that": true, "it": true,
		"pass": true, "thanks": true, "thank": true, "you": true, "today": true,
		"never": true, "mind": true, "nevermind": true,
	}
	standingBareDeferral = map[string]bool{
		"нет": true, "не надо": true, "не нужно": true, "не буду": true, "не стоит": true,
		"потом": true, "позже": true, "не сейчас": true, "пока нет": true, "пока не надо": true,
		"пока не нужно": true, "пока не стоит": true, "давай потом": true, "давай позже": true,
		"потом сделаем": true, "позже сделаем": true, "мимо": true, "отбой": true,
		"пропустим": true, "пропусти": true, "не сегодня": true, "другой раз": true,
		"в другой раз": true, "без этого": true,
		"no": true, "nope": true, "nah": true, "later": true, "not now": true, "not yet": true,
		"not right now": true, "skip": true, "skip it": true, "skip this": true, "skip that": true,
		"pass": true, "no thanks": true, "maybe later": true, "do it later": true, "leave it": true,
		"never mind": true, "nevermind": true, "not today": true,
		"不用": true, "不要": true, "不需要": true, "不做": true, "算了": true, "跳过": true,
		"以后再说": true, "之后再说": true, "回头再说": true, "先不用": true, "先不要": true, "暂不需要": true, "暂时不用": true,
		"いいえ": true, "いや": true, "やらない": true, "しない": true, "スキップ": true,
		"あとで": true, "後で": true, "今はいい": true, "今は不要": true, "また今度": true, "見送り": true,
	}
	standingLeadingFillers = map[string]bool{
		"давай": true, "давайте": true, "пока": true, "сейчас": true, "может": true,
		"ладно": true, "ок": true, "окей": true, "ok": true, "let's": true, "lets": true,
		"just": true, "please": true, "maybe": true, "actually": true, "well": true,
	}
	proposalCLIBinaries = map[string]bool{
		"docker": true, "git": true, "go": true, "kubectl": true, "helm": true,
		"npm": true, "pnpm": true, "yarn": true, "bun": true, "cargo": true,
		"python": true, "python3": true, "pytest": true, "pip": true, "uv": true,
		"make": true, "deja": true, "gh": true, "brew": true, "terraform": true,
		"systemctl": true, "psql": true, "redis-cli": true, "sqlite3": true,
		"curl": true, "ssh": true, "rsync": true, "tar": true, "ffmpeg": true,
		"rm": true, "mv": true, "cp": true, "chmod": true,
	}
	proposalPathRoots = map[string]bool{
		"cmd": true, "internal": true, "pkg": true, "src": true, "lib": true,
		"app": true, "apps": true, "api": true, "web": true, "docs": true,
		"doc": true, "scripts": true, "script": true, "test": true, "tests": true,
		"bin": true, "config": true, "configs": true, "deploy": true, "infra": true,
		"tools": true, "tool": true, "examples": true, "testdata": true, "assets": true,
		"ui": true, "server": true, "client": true, "core": true, "common": true,
		"shared": true, "utils": true, "util": true, "models": true, "model": true,
		"handlers": true, "services": true, "store": true, "stores": true,
	}
)

func hasSubstantiveRefusalReason(tail string) bool {
	cleaned := strings.Trim(strings.TrimSpace(tail), ",.:;!?-—–，。、：！\"'«»“”`()[]{}")
	if cleaned == "" {
		return false
	}
	low := strings.ToLower(cjkfold.String(cleaned))
	fields := strings.Fields(low)
	for len(fields) > 0 && standingLeadingFillers[strings.Trim(fields[0], ",.:;!?")] {
		fields = fields[1:]
	}
	for len(fields) > 0 {
		last := strings.Trim(fields[len(fields)-1], ",.:;!?")
		if last == "please" || last == "thanks" || last == "пожалуйста" || last == "спасибо" {
			fields = fields[:len(fields)-1]
			continue
		}
		break
	}
	norm := strings.Join(fields, " ")
	if norm == "" || standingBareDeferral[norm] || standingBareDeferral[strings.ReplaceAll(low, " ", "")] {
		return false
	}
	cjkCount := 0
	for _, r := range norm {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			cjkCount++
		}
	}
	if cjkCount >= 6 {
		return true
	}
	substantiveWords := 0
	word := strings.Builder{}
	flushWord := func() {
		if word.Len() == 0 {
			return
		}
		w := word.String()
		word.Reset()
		if utf8.RuneCountInString(w) < 2 || standingDeferralFiller[w] {
			return
		}
		for _, r := range w {
			if unicode.IsLetter(r) {
				substantiveWords++
				return
			}
		}
	}
	for _, r := range norm {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '-' {
			word.WriteRune(r)
		} else {
			flushWord()
		}
	}
	flushWord()
	return substantiveWords >= 2
}

// IsBareRefusalBody reports whether the rationale half of a "Do not suggest X: body"
// rule is only a bare refusal or deferral with no substantive reason.
func IsBareRefusalBody(body string) bool {
	folded := strings.TrimSpace(cjkfold.String(body))
	if folded == "" {
		return true
	}
	if m := standingNumRefusalRE.FindStringSubmatch(folded); m != nil {
		return !hasSubstantiveRefusalReason(m[3])
	}
	if m := standingDirectRefusalRE.FindStringSubmatch(folded); m != nil {
		return !hasSubstantiveRefusalReason(m[1])
	}
	if hasSubstantiveRefusalReason(folded) {
		return false
	}
	low := strings.ToLower(strings.Trim(folded, ",.:;!?-—–，。、：！"))
	fields := strings.Fields(low)
	if len(fields) > 0 {
		head := strings.TrimRight(fields[0], ".)、．")
		isDigits := head != ""
		for _, r := range head {
			if r < '0' || r > '9' {
				isDigits = false
				break
			}
		}
		if isDigits {
			low = strings.TrimSpace(strings.Join(fields[1:], " "))
		}
	}
	return low == "" || standingBareDeferral[low]
}

func isValidProposalEntity(tok string) bool {
	if len(tok) < 2 || len(tok) > 80 || strings.ContainsAny(tok, "\n\r") {
		return false
	}
	switch tok[0] {
	case ',', ';', ':', '!', '?', ')', ']', '}':
		return false
	}
	switch tok[len(tok)-1] {
	case ',', ';', ':', '(', '[', '{':
		return false
	}
	if strings.HasPrefix(tok, "/") && !strings.Contains(tok[1:], "/") {
		cmds := proposedSlashCommands(tok)
		return len(cmds) == 1 && cmds[0] == tok
	}
	if strings.HasPrefix(tok, "-") {
		if len(tok) < 3 || strings.ContainsAny(tok, " \t") {
			return false
		}
		for _, r := range tok {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
				return true
			}
		}
		return false
	}
	if strings.ContainsAny(tok, " \t") {
		return isProposalCLICommand(tok)
	}
	if len(tok) > 0 && (tok[0] >= '0' && tok[0] <= '9' || (tok[0] == '~' && len(tok) > 1 && tok[1] >= '0' && tok[1] <= '9')) {
		return false
	}
	if strings.Contains(tok, "/") {
		return isProposalPath(tok)
	}
	if isProposalFilename(tok) {
		return true
	}
	return isProposalCodeSymbol(tok)
}

func isProposalCLICommand(tok string) bool {
	fields := strings.Fields(tok)
	if len(fields) < 2 || len(fields) > 6 || strings.ContainsAny(tok, ",?!") {
		return false
	}
	for _, r := range tok {
		if r > 127 {
			return false
		}
	}
	bin := fields[0]
	if len(bin) < 2 || bin[0] < 'a' || bin[0] > 'z' {
		return false
	}
	for _, r := range bin {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	if proposalCLIBinaries[bin] {
		return true
	}
	for _, arg := range fields[1:] {
		if strings.HasPrefix(arg, "-") || strings.ContainsAny(arg, "/_=:") || isProposalFilename(arg) {
			return true
		}
	}
	return false
}

func isProposalFilename(tok string) bool {
	dot := strings.LastIndexByte(tok, '.')
	if dot <= 0 || dot == len(tok)-1 {
		return false
	}
	ext := tok[dot+1:]
	if len(ext) < 1 || len(ext) > 8 || ext[0] < 'a' || ext[0] > 'z' {
		return false
	}
	for _, r := range ext {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	base := tok[:dot]
	if strings.HasPrefix(base, ".") {
		return false
	}
	letters := 0
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			letters++
		case r >= '0' && r <= '9', r == '_', r == '-', r == '.', r == '/':
		default:
			return false
		}
	}
	return letters >= 1
}

func isProposalPath(tok string) bool {
	if isProposalFilename(tok) {
		return true
	}
	trimmed := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(tok, "./"), "../"), "/")
	segs := strings.Split(trimmed, "/")
	if len(segs) < 2 {
		return false
	}
	hasTechHint := len(segs) >= 3 || strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") || strings.HasPrefix(tok, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for _, r := range seg {
			if r > 127 || ((r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' && r != '.') {
				return false
			}
			if r == '_' || r == '-' || (r >= '0' && r <= '9') {
				hasTechHint = true
			}
		}
	}
	return hasTechHint || proposalPathRoots[strings.ToLower(segs[0])]
}

func isProposalCodeSymbol(tok string) bool {
	letters := 0
	hasLower, hasUpperAfterZero, hasDigit := false, false, false
	hasDelim := false
	for i, r := range tok {
		switch {
		case r >= 'a' && r <= 'z':
			letters++
			hasLower = true
		case r >= 'A' && r <= 'Z':
			letters++
			if i > 0 {
				hasUpperAfterZero = true
			}
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '_' || r == ':' || r == '-':
			if i == 0 || i == len(tok)-1 {
				return false
			}
			hasDelim = true
		default:
			return false
		}
	}
	if letters < 2 {
		return false
	}
	if hasDelim {
		return true
	}
	if hasLower && hasUpperAfterZero {
		return true
	}
	return (tok[0] >= 'a' && tok[0] <= 'z') && hasDigit
}

func proposedSlashCommands(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range standingSlashCmdRE.FindAllStringSubmatch(text, -1) {
		cmd := m[1]
		// Exclude filesystem paths like /Users/..., /tmp/..., /etc/..., /home/..., /var/...
		low := strings.ToLower(cmd)
		switch low {
		case "/users", "/tmp", "/var", "/etc", "/opt", "/usr", "/bin", "/dev", "/home", "/proc", "/sys", "/root", "/lib":
			continue
		}
		if strings.Contains(text, cmd+"/") {
			continue
		}
		if !seen[low] {
			seen[low] = true
			out = append(out, cmd)
		}
	}
	return out
}

func extractNumberedProposals(text string) map[string]string {
	out := map[string]string{}
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		for i := 0; i < len(line) && i < 3; i++ {
			if line[i] < '0' || line[i] > '9' {
				break
			}
			if i+2 < len(line) && (line[i+1] == '.' || line[i+1] == ')') && line[i+2] == ' ' {
				num := line[:i+1]
				body := strings.TrimSpace(strings.ReplaceAll(line[i+3:], "**", ""))
				if body != "" {
					out[num] = body
				}
				break
			}
		}
	}
	return out
}

func onlyStandingRules(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(standingLines(text)) == 0 {
		return false
	}
	sents := standingSentences(text)
	if len(sents) == 0 {
		return false
	}
	for _, s := range sents {
		if !standingRule(s) {
			return false
		}
	}
	return true
}

func fitsStanding(s string) bool {
	if len(s) > standingRuleBytes {
		return false
	}
	return utf8.RuneCountInString(s) >= 12 || cjkfold.CountCJK(s) >= 6
}

// stripTagBlocks drops XML-wrapped plumbing a harness puts inside a user turn
// — a reminder, a pasted block, a command echo — whose wording is not the
// user's.
func stripTagBlocks(text string) string {
	for range 8 {
		loc := standingTagRE.FindStringSubmatchIndex(text)
		if loc == nil {
			return text
		}
		if text[loc[2]:loc[3]] != text[loc[4]:loc[5]] {
			// Mismatched names: drop the opening tag alone and look again.
			text = text[:loc[0]] + text[loc[3]:]
			continue
		}
		text = text[:loc[0]] + "\n" + text[loc[1]:]
	}
	return text
}

// sessionGoal is the first thing the user asked for in the session, its first
// paragraph. The objective is the newest request; in a session worked in
// steps that is "Next: T13" and says nothing of what the steps add up to.
func sessionGoal(s model.Session) model.ContextFact {
	scanned := 0
	for _, m := range s.Messages {
		scanned += len(m.Text)
		if scanned > maxContextScanBytes {
			break
		}
		if m.Role != "user" || IsAgentArtifact(m.Text) {
			continue
		}
		raw := unwrapHandoffPrompt(m.Text, true)
		text := strings.TrimSpace(stripTagBlocks(standingFenceRE.ReplaceAllString(raw, " ")))
		if i := strings.Index(text, "\n\n"); i > 0 {
			text = text[:i]
		}
		text = contextProse(text, goalBytes)
		if text != "" && !trivialContinuation(text) && !notARequest(raw) {
			return model.ContextFact{Text: text, Provenance: contextRef(s, m)}
		}
	}
	return model.ContextFact{}
}

// unwrapHandoffPrompt extracts the underlying goal or latest request from a
// `deja handoff` prompt so a session started from a handoff does not report
// the handoff framing sentence ("You are picking up work handed off from...")
// as its own objective or goal.
func unwrapHandoffPrompt(text string, wantGoal bool) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "You are picking up work handed off from ") && !strings.Contains(trimmed, handoffQuoteOpen) {
		return text
	}
	if !wantGoal {
		if _, after, ok := strings.Cut(trimmed, handoffQuoteClose); ok {
			tail := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), cutMark))
			if tail != "" && !strings.HasPrefix(tail, "paste this into a new chat") {
				return tail
			}
		}
	}
	var started, latest string
	if _, afterObj, ok := strings.Cut(trimmed, "\nObjective\n"); ok {
		for line := range strings.SplitSeq(afterObj, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || !strings.HasPrefix(line, "- ") {
				break
			}
			item := strings.TrimSpace(strings.TrimPrefix(line, "- "))
			item = strings.TrimSpace(standingProvenanceRE.ReplaceAllString(item, ""))
			switch {
			case strings.HasPrefix(item, "Session started with:"):
				started = strings.TrimSpace(strings.TrimPrefix(item, "Session started with:"))
			case strings.HasPrefix(item, "Latest request before compaction:"):
				latest = strings.TrimSpace(strings.TrimPrefix(item, "Latest request before compaction:"))
			case strings.HasPrefix(item, "Latest request:"):
				latest = strings.TrimSpace(strings.TrimPrefix(item, "Latest request:"))
			case latest == "":
				latest = item
			}
		}
	}
	if wantGoal {
		if started != "" {
			return started
		}
		return latest
	}
	if latest != "" && !trivialContinuation(latest) && !notARequest(latest) {
		return latest
	}
	return started
}

// sameRequest reports whether the goal is the objective, or the start of it:
// in a one-request session the first turn is the newest one too.
func sameRequest(goal, objective string) bool {
	g := normalizedContextText(strings.TrimSuffix(goal, cutMark))
	o := normalizedContextText(objective)
	return g == "" || o == "" || strings.HasPrefix(o, g) || strings.HasPrefix(g, strings.TrimSuffix(o, normalizedContextText(cutMark)))
}

// The section prints the user's words without a provenance tag per line: the
// tag is ~70 bytes and eight of them would cost more than the rules.
const rulesHeader = "Standing instructions the user gave earlier in this session (quoted; a later turn may have changed them)"

func addRulesSection(b *strings.Builder, omitted *bool, limit int, rules []model.ContextFact) {
	var clean []model.ContextFact
	for _, r := range rules {
		stripped := strings.TrimSpace(standingRulePrefixRE.ReplaceAllString(strings.TrimSpace(r.Text), ""))
		if stripped == "" || IsStandingRuleNoise(r.Text) || IsStandingRuleNoise(stripped) {
			continue
		}
		r.Text = stripped
		clean = append(clean, r)
	}
	if len(clean) == 0 {
		return
	}
	if b.Len()+len("\n"+rulesHeader+"\n") > limit {
		*omitted = true
		return
	}
	b.WriteString("\n" + rulesHeader + "\n")
	for _, r := range clean {
		line := "- " + r.Text + "\n"
		if b.Len()+len(line) > limit {
			*omitted = true
			return
		}
		b.WriteString(line)
	}
}
