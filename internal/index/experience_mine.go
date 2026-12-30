package index

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

func extractSessionExperience(meta SessionMeta, s model.Session) experienceSessionCache {
	touched := cleanProjectFiles(meta.Project, meta.Touched, 4)
	ms := windowExpMessages(s.Messages)
	ctx := newExpSessionCtx(ms)
	abandoned, adopted := extractSessionAbandonedAndAdopted(meta.Project, touched, ms, ctx)
	settled := extractSessionSettled(meta.Project, meta.GaveUp, touched, abandoned, ctx)
	concepts := extractSessionConcepts(touched, ctx)
	if len(abandoned) > 0 && len(concepts) > 0 {
		abandonedSubs := make(map[string]bool, len(abandoned))
		for _, ab := range abandoned {
			abandonedSubs[ab.Subject] = true
		}
		kept := concepts[:0]
		for _, con := range concepts {
			if !con.Definitional && abandonedSubs[con.Subject] {
				continue
			}
			kept = append(kept, con)
		}
		concepts = kept
	}

	return experienceSessionCache{
		UpdatedNano: meta.Updated.UnixNano(),
		StartedNano: meta.Started.UnixNano(),
		Ord:         meta.Ord,
		Words:       meta.Words,
		Path:        meta.Path,
		Project:     meta.Project,
		SessionID:   meta.ID,
		GaveUp:      meta.GaveUp,
		Touched:     touched,
		Abandoned:   abandoned,
		Settled:     settled,
		Concepts:    concepts,
		Adopted:     adopted,
	}
}

var (
	// EN switch/motion: "(switched|migrated|moved) [away] from <old> [to/into/in favor of <new>]"
	reExpPivotENSwitch = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])(?:switched|migrated|moved)(?:\s+away)?\s+from\s+(?:the\s+|using\s+)?(` + expTokenExpr + `)(?:\s+(?:to|into|in\s+favor\s+of)\s+(?:the\s+)?(` + expTokenExpr + `))?`)
	// EN replacement: "replaced/replace <old> [with/by/in favor of <new>]"
	reExpPivotENReplace = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])(?:replaced|replace)\s+(?:the\s+|using\s+)?(` + expTokenExpr + `)(?:\s+(?:with|by|in\s+favor\s+of)\s+(?:the\s+)?(` + expTokenExpr + `))?`)
	// EN drop/exchange: "(dropped|abandoned|ditched|scrapped) <old> [for/in favor of/and switched to <new>]"
	reExpPivotENDrop = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])(?:dropped|drop|abandoned|abandon|ditched|ditch|scrapped|scrap)\s+(?:the\s+|using\s+)?(` + expTokenExpr + `)(?:\s+(?:for|in\s+favor\s+of|and\s+(?:switched|moved|migrated|went)\s+to)\s+(?:the\s+)?(` + expTokenExpr + `))?`)
	// EN removal/prohibition: only attach ReplacedBy on explicit replacement cues, never "for", "to <verb>", or "along with".
	reExpPivotENRemove = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_-])(?:deprecated|deprecate|reverted|revert|removed|remove|avoid|stopped\s+using|don't\s+use|do\s+not\s+use|no\s+longer\s+use)\s+(?:the\s+|using\s+)?(` + expTokenExpr + `)(?:\s+(?:in\s+favor\s+of|and\s+(?:switched|moved|migrated|went)\s+to)\s+(?:the\s+)?(` + expTokenExpr + `))?`)
	// EN: "<verb> <new> instead of <old>"
	reExpPivotENInstead = regexp.MustCompile(`(?i)\b(?:use|using|switched\s+to|switch\s+to|migrated\s+to|migrate\s+to|moved\s+to|prefer|chose|pick(?:ed)?)\s+(?:the\s+)?(` + expTokenExpr + `)(?:\s+v[0-9.]+)?\s+instead\s+of(?:\s+using)?\s+(?:the\s+)?(` + expTokenExpr + `)`)
	// RU: "отказались от / заменили / вместо / не используем <old> [и перешли на / на / в пользу <new>]"
	reExpPivotRUForward = regexp.MustCompile(`(?i)(?:отказались\s+от|убрали|убираем|не\s+используем|не\s+используй(?:те)?|не\s+тащи(?:ть)?|не\s+ставь|заменили|замени(?:ть)?|перешли\s+с|мигрировали\s+с)\s+(?:пакета\s+|библиотеки\s+)?(` + expTokenExpr + `)(?:\s*(?:и\s+(?:перешли|переходим)\s+на|на|в\s+пользу|используем|бер[её]м)\s+(` + expTokenExpr + `))?`)
	// RU: "перешли на / используем <new> вместо <old>"
	reExpPivotRUInstead = regexp.MustCompile(`(?i)(?:используем|перешли\s+на|бер[её]м|выбрали|лучше\s+взять)\s+(` + expTokenExpr + `)\s+вместо\s+(` + expTokenExpr + `)`)

	// JA: <old>をやめて/を使わずに [<new>に切り替える], <old>から<new>に移行, <old>の代わりに<new>を使う.
	reExpPivotJAForward = regexp.MustCompile(`(` + jaNounExpr + `)\s*(?:をやめて|を廃止して|は使わず(?:に)?|を使わず(?:に)?|を使わないで)(?:\s*(` + jaNounExpr + `)\s*(?:に切り替え|に変更|に移行|へ移行|を使う|を使った|にした|にする|を採用))?`)
	reExpPivotJAFromTo  = regexp.MustCompile(`(` + jaNounExpr + `)から\s*(` + jaNounExpr + `)\s*(?:に切り替え|に変更|に移行|へ移行)`)
	reExpPivotJAInstead = regexp.MustCompile(`(` + jaNounExpr + `)\s*(?:の代わりに|ではなく(?:て)?)\s*(?:[,、\s]*)?(` + jaNounExpr + `)\s*(?:を使う|を使った|にした|にする|に切り替え|へ移行|に移行|を採用)`)

	// KO: <old>을/를 버리고/사용하지 않고 [<new>로 전환], <old>에서 <new>로 전환, <old> 대신 <new> 사용.
	reExpPivotKOForward = regexp.MustCompile(`(` + koTokenExpr + `)\s*(?:을|를)?\s*(?:버리고|제거하고|포기하고|사용하지\s*않고|쓰지\s*않고|중단하고)(?:\s*(` + koTokenExpr + `)\s*(?:으로|로|을|를)?\s*(?:전환|교체|변경|마이그레이션|사용|채택|선택))?`)
	reExpPivotKOFromTo  = regexp.MustCompile(`(` + koTokenExpr + `)에서\s+(` + koTokenExpr + `)\s*(?:으로|로)\s*(?:전환|교체|마이그레이션)`)
	reExpPivotKOInstead = regexp.MustCompile(`(` + koTokenExpr + `)\s*(?:대신에?|말고)\s*(` + koTokenExpr + `)\s*(?:을|를)?\s*(?:사용|쓰자|쓰기|선택|도입|적용|채택)`)

	// Adoption statements in a later session for temporal belief revision.
	// A quoted token now has to end on its closing quote, and \b cannot match
	// between that quote and the space after it.
	reExpAdopt   = regexp.MustCompile(`(?i)(?:\bswitched\s+(?:back\s+)?to|\badopted|\badopt|\bmigrated\s+(?:back\s+)?to|\bre-?enabled|\busing|\buse|\bперешли\s+на|\bвернули|\bиспользуем)\s+(?:the\s+)?(` + expTokenExpr + `)(?:\b|$|\W)`)
	reExpAdoptZH = regexp.MustCompile(`(?:重新启用了?|改回了?|切回了?|重新采用|换回了?|使用了|采用)\s*(` + zhPivotArgExpr + `)(?:[,，。；;、\s]|因为|由于|$)`)
	reExpAdoptJA = regexp.MustCompile(`(` + jaNounExpr + `)\s*(?:を再導入|に戻した|に戻す|を採用した|を採用する|を使うことにした)`)
	reExpAdoptKO = regexp.MustCompile(`(` + koTokenExpr + `)\s*(?:을|를)?\s*(?:재도입|복원|다시\s*사용|채택|사용하기로)`)

	// Definitional concept frames across EN, RU, ZH, JA, KO.
	reExpDefEN       = regexp.MustCompile(`(?i)(?:^|\s)(` + expDefTokenExpr + `)\s+(?:is\s+(?:the|our|an?)|means|refers\s+to|represents|tracks|guards|stores|enforces)\s+(.+)`)
	reExpDefRU       = regexp.MustCompile(`(?:^|\s)(` + expDefTokenExpr + `)\s+(?:—\s*это|-\s*это|это|означает|отвечает\s+за|хранит|гарантирует)\s+(.+)`)
	reExpDefZH       = regexp.MustCompile(`(?:^|[\s，、。：「『【“])(` + expDefTokenExpr + `|[\p{Han}]{2,8})\s*(?:指的是|是指|定义为|定义是|就是|是一种|是一个|负责|用来|用于)\s*(.{5,})`)
	reExpDefZHStrict = regexp.MustCompile(`(?:^|[\s，、。：「『【“])(` + expDefTokenExpr + `)\s*是\s*(.{5,})`)
	reExpDefJA       = regexp.MustCompile(`(?:^|[\s、。「『【“])(` + jaNounExpr + `)\s*とは\s*(.{5,})|(?:^|[\s、。「『【“])(` + expDefTokenExpr + `)\s*は\s*(.{6,})`)
	reExpDefKO       = regexp.MustCompile(`(?:^|[\s,.「『【“])(` + expDefTokenExpr + `|[\p{Hangul}A-Za-z0-9_\-]{2,16})(?:이란|란)\s+(.{5,})|(?:^|[\s,.「『【“])(` + expDefTokenExpr + `)\s*(?:은|는)\s+(.{5,})`)

	reExpWhyClause = regexp.MustCompile(`(?i)\b(?:because|since|due\s+to|as)\s+(.+)|(?:из-за|потому\s+что|так\s+как|чтобы)\s+(.+)|(?:因为|由于|原因是)\s*(.+)|(?:なぜなら|ため)\s*(.+)|때문\S*\s*(.*)`)
	reExpReasonHit = regexp.MustCompile(`(?i)\b(deadlock\w*|panic\w*|race\w*|conflict\w*|eviction\w*|overhead|crash\w*|fail\w*|timeout\w*|oom|incompatib\w*|broken|broke)\b|(?:дедлок|паник|гонк|конфликт|утечк|падает|упал|ошибк|таймаут|сломал)|(?:死锁|竞态|崩溃|超时|冲突|溢出|失败|卡死|报错)|(?:デッドロック|競合|パニック|タイムアウト|クラッシュ|失敗|エラー)|(?:데드락|경합|패닉|타임아웃|크래시|실패|오류|충돌)`)
	reExpSuccess   = regexp.MustCompile(`(?i)\b(passed|ok\b|0\s+failed|success|succeeded)\b|(?:прошли|успешно|все\s+тесты\s+прошли)|(?:通过|成功|パス|通った|통과|성공)`)

	// Explicit settled engineering decisions across EN, RU, ZH, JA, KO.
	reExpSettleEN = regexp.MustCompile(`(?i)\b(?:settled\s+on|standardized\s+on|standardised\s+on|committed\s+to|locked\s+in|decided\s+on|switched\s+to|went\s+with|stick(?:ing)?\s+with|stay(?:ing)?\s+with|chose|always\s+use)\s+(?:using\s+|the\s+)?(` + expTokenExpr + `)`)
	reExpSettleRU = regexp.MustCompile(`(?i)(?:остановились\s+на|зафиксировали|утвердили|приняли\s+за\s+стандарт|стандартизировали(?:\s+на)?|перешли\s+на|оставляем|оста[её]мся\s+на|выбрали|делаем\s+через|всегда\s+используем)\s+(?:использование\s+|пакет\s+|библиотеку\s+)?(` + expTokenExpr + `)`)
	reExpSettleZH = regexp.MustCompile(`(?:最终选定|正式选定|确定采用|定型为|统一采用|最终采用|敲定(?:使用|采用)?|选定了?)\s*(` + zhPivotArgExpr + `)(?:\s*(?:作为|做为|为|方案|[,，。；;、\s]|因为|由于|$))`)
	reExpSettleJA = regexp.MustCompile(`(?:検討の結果|最終的に|結論として|正式に|標準として)\s*[、,]?\s*(` + jaNounExpr + `)\s*(?:に決定(?:した|しました)?|で確定(?:した|しました)?|を採用(?:した|しました|することにした)?|に統一(?:した|しました)?|を選定(?:した|しました)?)|(` + jaNounExpr + `)\s*(?:に正式決定(?:した|しました)?|で最終確定(?:した|しました)?|に標準化(?:した|しました)?)`)
	reExpSettleKO = regexp.MustCompile(`(?:결론적으로|최종적으로|검토\s*끝에|표준으로)\s*[,，]?\s*(` + koTokenExpr + `)\s*(?:으로|로|을|를)?\s*(?:확정\S*|최종\s*(?:선택|채택)\S*|결정\S*|표준화\S*|채택\S*)|(` + koTokenExpr + `)\s*(?:으로|로)\s*최종\s*확정\S*`)

	reExpSettleWhyPrefix     = regexp.MustCompile(`(?i)\b(?:because|since|due\s+to|so\s+that|to\s+(?:avoid|prevent|eliminate|keep|reduce))\s+(.+)|(?:потому\s+что|так\s+как|из-за|поскольку|чтобы)\s+(.+)|(?:因为|由于|原因是|原因在于|为了)\s*(.+)|(?:理由は|なぜなら|というのは)\s*[,、：:]?\s*(.+)|(?:왜냐하면|이유는)\s*[,:]?\s*(.+)`)
	reExpSettleWhyNextPrefix = regexp.MustCompile(`(?i)^\s*(?:because|since|due\s+to|this\s+(?:avoids|prevents|keeps|eliminates)|потому\s+что|так\s+как|из-за|поскольку|因为|由于|原因是|原因在于|理由は|なぜなら|というのは|왜냐하면|이유는)\s*[,，、：:]?\s*(.+)`)
	reExpSettleWhyJAPost     = regexp.MustCompile(`(.{4,}(?:ため(?:だ|です)?|ので))$`)
	reExpSettleWhyKOPost     = regexp.MustCompile(`(.{4,}(?:기\s*때문\S*|위해서\S*))$`)
)

// quotedExpExpr is body inside one matching pair of quotes. The opener and the
// closer used to be two independent classes, so 「只读】 read as a quoted term and
// made a definition. RE2 has no backreferences, so each pair is spelled out, in
// a group that captures nothing and leaves the callers' groups where they were.
func quotedExpExpr(body string) string {
	alternatives := make([]string, 0, utf8.RuneCountInString(expQuoteOpeners))
	for _, r := range expQuoteOpeners {
		open := string(r)
		_, closeStr, _, _ := expQuoteSpanSpec(open, 0)
		alternatives = append(alternatives, regexp.QuoteMeta(open)+body+regexp.QuoteMeta(closeStr))
	}
	return "(?:" + strings.Join(alternatives, "|") + ")"
}

const expBareIdentifierExpr = `[A-Za-zА-Яа-яЁё0-9_\@\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ](?:[A-Za-zА-Яа-яЁё0-9_\-@./:\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ]*[A-Za-zА-Яа-яЁё0-9_\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ])?`

var (
	expTokenExpr       = "(?:" + quotedExpExpr(expBareIdentifierExpr) + "|" + expBareIdentifierExpr + ")"
	expQuotedTokenExpr = quotedExpExpr(`[A-Za-zА-Яа-яЁё0-9_\-@./:\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}ーｰ]{2,}`)
	expDefTokenExpr    = `(?:` + expQuotedTokenExpr + `|[A-Za-zА-Яа-яЁё][A-Za-zА-Яа-яЁё0-9\-]*_[A-Za-zА-Яа-яЁё0-9_\-]+|[A-Za-zА-Яа-яЁё]+[a-zа-яё][A-ZА-ЯЁ][A-Za-zА-Яа-яЁё0-9]*)`
	zhPivotArgExpr     = expQuotedTokenExpr + `|[^\s,，。；;、()（）` + expQuoteChars + `]{2,20}?`
	jaNounExpr         = `(?:` + expQuotedTokenExpr + `|[A-Za-z0-9_\@][A-Za-z0-9_\-@./:]*[A-Za-z0-9_]|[\p{Han}\p{Katakana}ーｰ]{2,16})`
	koTokenExpr        = `(?:` + expQuotedTokenExpr + `|[A-Za-z0-9_\@\p{Hangul}][A-Za-z0-9_\-@./:\p{Hangul}]*[A-Za-z0-9_\p{Hangul}])`
)

func firstNonEmptyCapture(m []string) string {
	for i := 1; i < len(m); i++ {
		if tr := strings.TrimSpace(m[i]); tr != "" {
			return tr
		}
	}
	return ""
}

func isValidSettledWhy(raw string) string {
	clean := cleanExpGloss(raw)
	if clean == "" {
		return ""
	}
	if len(clean) >= 10 || (hasUnspacedScript(clean) && utf8.RuneCountInString(clean) >= 3) {
		return clean
	}
	return ""
}

func extractSettledReason(es, nextEs *expSentence) string {
	tryWhy := func(re *regexp.Regexp, s string) string {
		experienceRegexEvals.Add(1)
		if m := re.FindStringSubmatch(s); len(m) >= 2 {
			if clean := isValidSettledWhy(firstNonEmptyCapture(m)); clean != "" {
				return clean
			}
		}
		return ""
	}
	if clean := tryWhy(reExpSettleWhyPrefix, es.raw); clean != "" {
		return clean
	}
	if es.scripts&expScriptHan != 0 {
		if clean := tryWhy(reExpSettleWhyPrefix, es.folded); clean != "" {
			return clean
		}
	}
	if nextEs == nil {
		return ""
	}
	if clean := tryWhy(reExpSettleWhyNextPrefix, nextEs.raw); clean != "" {
		return clean
	}
	if nextEs.scripts&expScriptHan != 0 {
		if clean := tryWhy(reExpSettleWhyNextPrefix, nextEs.folded); clean != "" {
			return clean
		}
	}
	if nextEs.scripts&expScriptKana != 0 {
		if clean := tryWhy(reExpSettleWhyJAPost, nextEs.raw); clean != "" {
			return clean
		}
	}
	if nextEs.scripts&expScriptHangul != 0 {
		if clean := tryWhy(reExpSettleWhyKOPost, nextEs.raw); clean != "" {
			return clean
		}
	}
	return ""
}

type expSettleSpec struct {
	re       *regexp.Regexp
	script   uint8
	triggers []string
	onFold   bool
	lowGate  bool
	trim     func(string) string
}

var (
	expSettleTriggersEN = []string{"settled", "standardi", "committed", "locked", "decided", "switched to", "went with", "stick", "stay", "chose", "always use"}
	expSettleTriggersRU = []string{"остановились", "зафиксировали", "утвердили", "приняли", "стандартизировали", "перешли на", "оставляем", "остаемся", "остаёмся", "выбрали", "делаем через", "всегда используем"}
	expSettleTriggersZH = []string{"选定", "采用", "定型为", "敲定"}
	expSettleTriggersJA = []string{"決定", "確定", "を採用", "に統一", "を選定", "に標準化"}
	expSettleTriggersKO = []string{"확정", "선택", "채택", "결정", "표준화"}

	expSettleSpecs = []expSettleSpec{
		{re: reExpSettleEN, script: expScriptASCII, triggers: expSettleTriggersEN, lowGate: true},
		{re: reExpSettleRU, script: expScriptCyrillic, triggers: expSettleTriggersRU, lowGate: true},
		{re: reExpSettleZH, script: expScriptHan, triggers: expSettleTriggersZH, onFold: true, trim: trimZHParticle},
		{re: reExpSettleJA, script: expScriptKana, triggers: expSettleTriggersJA, trim: trimJapaneseParticle},
		{re: reExpSettleKO, script: expScriptHangul, triggers: expSettleTriggersKO, trim: trimKoreanParticle},
	}
)

func sentenceMatchesSettleSpec(es *expSentence, sp expSettleSpec) bool {
	if es.scripts&sp.script == 0 {
		return false
	}
	gateText := es.raw
	if sp.onFold {
		gateText = es.folded
	} else if sp.lowGate {
		gateText = es.lowFold
	}
	return containsAnySubstr(gateText, sp.triggers)
}

func hasSettledTriggerInMsg(pm expProseMsg) bool {
	for _, sp := range expSettleSpecs {
		if pm.scriptMask&sp.script == 0 {
			continue
		}
		for i := range pm.sents {
			if sentenceMatchesSettleSpec(&pm.sents[i], sp) {
				return true
			}
		}
	}
	return false
}

func collectSettledCandidatesFromSentence(es *expSentence) []string {
	var candidates []string
	for _, sp := range expSettleSpecs {
		if !sentenceMatchesSettleSpec(es, sp) {
			continue
		}
		target := es.raw
		if sp.onFold {
			target = es.folded
		}
		experienceRegexEvals.Add(1)
		for _, mat := range sp.re.FindAllStringSubmatch(target, -1) {
			cand := firstNonEmptyCapture(mat)
			if sp.trim != nil {
				cand = sp.trim(cand)
			}
			if cand != "" {
				candidates = append(candidates, cand)
			}
		}
	}
	return candidates
}

func upsertSettledExp(settled map[string]rawSettledExp, abandonedSubs map[string]bool, ctx *expSessionCtx, project string, touched []string, rawDisp, why string) {
	dispClean := cleanExpToken(rawDisp)
	dispQuoted := hasQuoteDelimiters(rawDisp)
	if !isPivotCandidateToken(dispClean, dispQuoted) || isHyphenatedProseModifier(dispClean, dispQuoted) {
		return
	}
	sub := normalizeExpSubject(dispClean)
	if sub == "" || abandonedSubs[sub] || isProjectSelfSubject(project, sub) {
		return
	}
	if isUnquotedPlainProseWord(dispClean, dispQuoted) && !ctx.hasSessionTech(sub) {
		return
	}
	cur := settled[sub]
	cur.Subject = sub
	if cur.Display == "" || (hasMixedOrUpper(dispClean) && !hasMixedOrUpper(cur.Display)) {
		cur.Display = dispClean
	}
	if len(why) > len(cur.Why) {
		cur.Why = why
	}
	cur.Files = mergeUniqueStrings(cur.Files, touched, 3)
	settled[sub] = cur
}

func extractSessionSettled(project string, gaveUp bool, touched []string, abandoned []rawAbandonedExp, ctx *expSessionCtx) []rawSettledExp {
	if gaveUp || len(ctx.ms) == 0 {
		return nil
	}
	abandonedSubs := make(map[string]bool, len(abandoned)*2)
	for _, ab := range abandoned {
		abandonedSubs[ab.Subject] = true
		if replSub := normalizeExpSubject(ab.Replacement); replSub != "" {
			abandonedSubs[replSub] = true
		}
	}
	settled := map[string]rawSettledExp{}

	for _, pm := range ctx.proseMsgs() {
		if !hasSettledTriggerInMsg(pm) {
			continue
		}
		if len(touched) == 0 && !ctx.hasPassingVerifyNear(max(0, pm.idx-3), 7) {
			continue
		}
		for si := range pm.sents {
			es := &pm.sents[si]
			if strings.HasSuffix(es.raw, "?") || strings.HasSuffix(es.raw, "？") || isMetaCritiqueOrAuditSentence(es.raw, es.lowFold) {
				continue
			}
			candidates := collectSettledCandidatesFromSentence(es)
			if len(candidates) == 0 {
				continue
			}
			var nextEs *expSentence
			if es.nextInLine {
				nextEs = &pm.sents[si+1]
			}
			why := extractSettledReason(es, nextEs)
			if why == "" {
				continue
			}
			for _, cand := range candidates {
				upsertSettledExp(settled, abandonedSubs, ctx, project, touched, cand, why)
			}
		}
	}
	if len(settled) == 0 {
		return nil
	}
	keys := make([]string, 0, len(settled))
	for k := range settled {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]rawSettledExp, 0, len(keys))
	for _, k := range keys {
		out = append(out, settled[k])
	}
	return out
}

type editSpanEntry struct {
	msgIdx int
	path   string
	tokens []string
}

func isBarePlumbingSubject(sub string) bool {
	switch sub {
	case "stash", "stashes", "tag", "tags", "temp", "tmp", "cache", "caches", "debug", "head", "orig_head", "fetch_head", "wip", "user", "assistant", "system":
		return true
	}
	return false
}

func isRoleSubject(sub string) bool {
	switch sub {
	case "user", "assistant", "system":
		return true
	}
	return false
}

func isUnquotedProseReplacement(tok string, quoted bool) bool {
	if !isUnquotedPlainProseWord(tok, quoted) {
		return false
	}
	for _, r := range tok {
		if r >= utf8.RuneSelf && unicode.IsLetter(r) {
			return true
		}
	}
	low := strings.ToLower(tok)
	if expSyntaxStopwords[low] || query.IsStopWord(low) {
		return true
	}
	switch low {
	case "something", "anything", "everything", "nothing",
		"someone", "anyone", "everyone", "nobody",
		"somewhere", "anywhere", "manual", "manually",
		"direct", "directly", "normal", "normally",
		"simple", "simply", "plain", "clean", "fresh",
		"current", "existing", "previous", "earlier", "later",
		"other", "another", "either", "neither", "whether",
		"whatever", "whichever",
		"performance", "readability", "compatibility", "consistency",
		"reliability", "stability", "security", "speed",
		"correctness", "efficiency", "convenience", "brevity",
		"portability", "maintainability", "production", "staging",
		"real", "cleanup", "cleanups":
		return true
	}
	return false
}

func extractSessionAbandonedAndAdopted(project string, touched []string, ms []model.Message, ctx *expSessionCtx) ([]rawAbandonedExp, []string) {
	abandoned := map[string]rawAbandonedExp{}
	adopted := map[string]bool{}
	var edits []editSpanEntry

	addAbandoned := func(disp, repl, why string, files, syms []string, confirmed bool) {
		trimmedDisp := strings.Trim(strings.TrimSpace(disp), "`\"'")
		if strings.Contains(trimmedDisp, "@{") || (strings.HasSuffix(trimmedDisp, "@") && (!strings.HasPrefix(trimmedDisp, "@") || !strings.Contains(trimmedDisp, "/"))) {
			return
		}
		dispClean := cleanExpToken(disp)
		sub := normalizeExpSubject(dispClean)
		dispQuoted := hasQuoteDelimiters(disp)
		if sub == "" || isRoleSubject(sub) || isProjectSelfSubject(project, sub) || !isPivotCandidateToken(dispClean, dispQuoted) || isHyphenatedProseModifier(dispClean, dispQuoted) {
			return
		}
		replClean := cleanExpToken(repl)
		replQuoted := hasQuoteDelimiters(repl)
		replSub := normalizeExpSubject(replClean)
		if replSub == sub || isProjectSelfSubject(project, replSub) || !isPivotCandidateToken(replClean, replQuoted) ||
			isHyphenatedProseModifier(replClean, replQuoted) || isBarePlumbingSubject(replSub) ||
			(isUnquotedProseReplacement(replClean, replQuoted) && (ctx == nil || !ctx.hasSessionTech(replSub))) {
			replClean = ""
		}
		if replClean == "" && isBarePlumbingSubject(sub) {
			return
		}
		if isUnquotedPlainProseWord(dispClean, dispQuoted) && !confirmed && !ctx.hasSessionTech(sub) {
			if replClean == "" || (isUnquotedPlainProseWord(replClean, replQuoted) && !ctx.hasSessionTech(replSub)) {
				return
			}
		}
		whyClean := cleanExpGloss(why)
		if whyClean == "" {
			whyClean = dispClean
		}
		cur := abandoned[sub]
		cur.Subject = sub
		if cur.Display == "" || (hasMixedOrUpper(dispClean) && !hasMixedOrUpper(cur.Display)) {
			cur.Display = dispClean
		}
		if cur.Replacement == "" && replClean != "" {
			cur.Replacement = replClean
		}
		if len(whyClean) > len(cur.Why) {
			cur.Why = whyClean
		}
		cur.Files = mergeUniqueStrings(cur.Files, files, 3)
		cur.Symbols = mergeUniqueStrings(cur.Symbols, syms, 3)
		abandoned[sub] = cur
	}
	addProseAbandoned := func(disp, repl, why string, files, syms []string) {
		addAbandoned(disp, repl, why, files, syms, false)
	}
	addConfirmedAbandoned := func(disp, repl, why string, files, syms []string) {
		addAbandoned(disp, repl, why, files, syms, true)
	}

	// Pass 1: Collect edit spans and check prose pivot / adoption frames.
	for idx, m := range ms {
		if m.Role != roleEdit {
			continue
		}
		p, body, ok := strings.Cut(m.Text, "\n")
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		edits = append(edits, editSpanEntry{
			msgIdx: idx,
			path:   cleanExpFilePath(project, p),
			tokens: extractEditCodeIdentifiers(body),
		})
	}
	for _, pm := range ctx.proseMsgs() {
		for i := range pm.sents {
			es := &pm.sents[i]
			matchedForward := extractPivotsFromSentence(es.raw, es.folded, es.lowFold, es.scripts, ms, pm.idx, touched, addProseAbandoned)
			extractAdoptionsFromSentence(es.raw, es.folded, es.lowFold, es.scripts, matchedForward, ctx, pm.idx, adopted)
		}
	}

	// Pass 2: Edit reversals after failing test/build output (e.g. RwLock -> Mutex).
	extractEditReversalAbandonments(edits, ms, ctx, addConfirmedAbandoned)

	// Pass 3: Package-manager install -> remove/uninstall sequences & clean installs.
	extractCommandPackageHistory(ms, touched, abandoned, adopted, ctx, addConfirmedAbandoned)

	foldBareAbandonedIntoQualified(abandoned)

	outAbandoned := make([]rawAbandonedExp, 0, len(abandoned))
	for _, ab := range abandoned {
		outAbandoned = append(outAbandoned, ab)
	}
	sort.Slice(outAbandoned, func(i, j int) bool { return outAbandoned[i].Subject < outAbandoned[j].Subject })

	outAdopted := make([]string, 0, len(adopted))
	for sub := range adopted {
		if _, wasAbandoned := abandoned[sub]; !wasAbandoned {
			outAdopted = append(outAdopted, sub)
		}
	}
	sort.Strings(outAdopted)
	return outAbandoned, outAdopted
}

// foldBareAbandonedIntoQualified folds unqualified subjects from code diffs
// into qualified siblings (e.g. "rwlock" into "std::sync::rwlock") so
// unrelated namespaces do not false-match on the bare leaf token.
func foldBareAbandonedIntoQualified(abandoned map[string]rawAbandonedExp) {
	qualKeys := make([]string, 0, len(abandoned))
	bareKeys := make([]string, 0, len(abandoned))
	for sub := range abandoned {
		if strings.ContainsAny(sub, ":./") {
			qualKeys = append(qualKeys, sub)
		} else {
			bareKeys = append(bareKeys, sub)
		}
	}
	sort.Strings(qualKeys)
	for _, sub := range bareKeys {
		bare := abandoned[sub]
		for _, qSub := range qualKeys {
			if strings.HasSuffix(qSub, "::"+sub) || strings.HasSuffix(qSub, "."+sub) || strings.HasSuffix(qSub, "/"+sub) {
				qual := abandoned[qSub]
				qual.Files = mergeUniqueStrings(qual.Files, bare.Files, 3)
				qual.Symbols = mergeUniqueStrings(qual.Symbols, bare.Symbols, 3)
				if qual.Why == "" || qual.Why == qual.Display {
					qual.Why = bare.Why
				}
				abandoned[qSub] = qual
				delete(abandoned, sub)
				break
			}
		}
	}
}

func extractEditReversalAbandonments(edits []editSpanEntry, ms []model.Message, ctx *expSessionCtx, addConfirmedAbandoned func(disp, repl, why string, files, syms []string)) {
	for eIdx, ed := range edits {
		// Find closest prior edit on the same normalized file path to compute
		// which identifiers changed between edits.
		var prevOldSet map[string]bool
		for prevIdx := eIdx - 1; prevIdx >= 0; prevIdx-- {
			if edits[prevIdx].path == ed.path {
				prevOldSet = toLowerSet(edits[prevIdx].tokens)
				break
			}
		}

		failIdx, failLine := findNearestFailureBefore(ms, ed.msgIdx, 6)
		pivotCtxIdx, pivotText := findNearestPivotProse(ms, ed.msgIdx, 4, 3, failIdx >= 0)
		if failIdx < 0 && pivotCtxIdx < 0 {
			continue
		}

		var failTokSet map[string]bool
		if failIdx >= 0 && failLine != "" {
			failTokSet = extractWholeExpTokens(strings.ToLower(cjkfold.String(failLine)))
		}
		allowCandidate := func(tok string) bool {
			if !isEditReversalIdentifier(tok) {
				return false
			}
			sub := normalizeExpSubject(tok)
			if isUnquotedPlainProseWord(tok, false) && (ctx == nil || !ctx.hasSessionTech(sub)) {
				if prevOldSet == nil || failIdx < 0 || !failTokSet[sub] {
					return false
				}
			}
			return true
		}

		var candidates []string
		for _, tok := range ed.tokens {
			low := strings.ToLower(tok)
			if prevOldSet != nil && prevOldSet[low] {
				continue
			}
			if !allowCandidate(tok) {
				continue
			}
			candidates = append(candidates, tok)
		}
		if len(candidates) == 0 && prevOldSet != nil {
			// Fallback to edit tokens mentioned explicitly in nearby failure/prose.
			for _, tok := range ed.tokens {
				if allowCandidate(tok) {
					candidates = append(candidates, tok)
				}
			}
		}
		bestDisp, bestRepl, bestWhy := pickRemovedIdentifierFromEdit(candidates, prevOldSet != nil, failLine, pivotText)
		if bestDisp == "" {
			continue
		}
		var files []string
		if ed.path != "" {
			files = []string{ed.path}
		}
		addConfirmedAbandoned(bestDisp, bestRepl, bestWhy, files, []string{bestDisp})
	}
}

// IsNonHumanArtifact filters harness-injected reminders or giant pastes quickly.
func IsNonHumanArtifact(text string) bool {
	if len(text) > 16*1024 {
		return true
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "<system-reminder>") ||
		strings.HasPrefix(trimmed, "<SYSTEM_MESSAGE>") ||
		strings.HasPrefix(trimmed, "[deja]") ||
		strings.HasPrefix(trimmed, "<deja-recall>") ||
		strings.HasPrefix(trimmed, "deja: [experience]") ||
		strings.Contains(trimmed, "[experience] abandoned ") ||
		strings.Contains(trimmed, "[experience] settled ") ||
		strings.Contains(trimmed, "Active project invariants:") ||
		(strings.Contains(trimmed, "- active: ") && strings.Contains(trimmed, " (replaces ")) ||
		(strings.Contains(trimmed, "- settled: ") && strings.Contains(trimmed, " (deja:")) ||
		strings.HasPrefix(strings.ToLower(trimmed), "déjà vu:") ||
		strings.HasPrefix(strings.ToLower(trimmed), "deja vu:") {
		return true
	}
	// Approval rationales describe permission, not engineering decisions.
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"risk_level"`) {
		var verdict struct {
			RiskLevel         string `json:"risk_level"`
			UserAuthorization string `json:"user_authorization"`
			Outcome           string `json:"outcome"`
			Rationale         string `json:"rationale"`
		}
		return json.Unmarshal([]byte(trimmed), &verdict) == nil &&
			verdict.RiskLevel != "" && verdict.UserAuthorization != "" &&
			(verdict.Outcome == "allow" || verdict.Outcome == "deny") && verdict.Rationale != ""
	}
	return false
}

const (
	expScriptASCII uint8 = 1 << iota
	expScriptCyrillic
	expScriptHan
	expScriptKana
	expScriptHangul
	expScriptUnspaced = expScriptHan | expScriptKana | expScriptHangul
)

func firstNonASCII(s string) int {
	i := 0
	for ; i+64 <= len(s); i += 64 {
		b := s[i : i+64]
		or := b[0] | b[1] | b[2] | b[3] | b[4] | b[5] | b[6] | b[7] |
			b[8] | b[9] | b[10] | b[11] | b[12] | b[13] | b[14] | b[15] |
			b[16] | b[17] | b[18] | b[19] | b[20] | b[21] | b[22] | b[23] |
			b[24] | b[25] | b[26] | b[27] | b[28] | b[29] | b[30] | b[31] |
			b[32] | b[33] | b[34] | b[35] | b[36] | b[37] | b[38] | b[39] |
			b[40] | b[41] | b[42] | b[43] | b[44] | b[45] | b[46] | b[47] |
			b[48] | b[49] | b[50] | b[51] | b[52] | b[53] | b[54] | b[55] |
			b[56] | b[57] | b[58] | b[59] | b[60] | b[61] | b[62] | b[63]
		if or&0x80 != 0 {
			for j := range 64 {
				if b[j] >= 0x80 {
					return i + j
				}
			}
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= 0x80 {
			return i
		}
	}
	return -1
}

// hasExpASCIILetter uses 8-byte SWAR so pure-ASCII scans avoid per-byte branches under -covermode=atomic.
func hasExpASCIILetter(s string) bool {
	const (
		ones80 = 0x8080808080808080
		mask7f = 0x7f7f7f7f7f7f7f7f
		lowBit = 0x2020202020202020
		addLo  = 0x1f1f1f1f1f1f1f1f
		addHi  = 0x0505050505050505
	)
	i := 0
	for ; i+8 <= len(s); i += 8 {
		b := s[i : i+8]
		x := uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
			uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
		ascii := ^x & ones80
		y := (x & mask7f) | lowBit
		if (y+addLo)&^(y+addHi)&ascii != 0 {
			return true
		}
	}
	for ; i < len(s); i++ {
		if (s[i]|0x20)-'a' < 26 {
			return true
		}
	}
	return false
}

func expScriptMaskAt(s string, nonASCIIIdx int) uint8 {
	if nonASCIIIdx < 0 {
		if hasExpASCIILetter(s) {
			return expScriptASCII
		}
		return 0
	}
	var mask uint8
	if nonASCIIIdx > 0 && hasExpASCIILetter(s[:nonASCIIIdx]) {
		mask |= expScriptASCII
	}
	for i := nonASCIIIdx; i < len(s); {
		if s[i] < 0x80 {
			next := firstNonASCII(s[i:])
			if next < 0 {
				if mask&expScriptASCII == 0 && hasExpASCIILetter(s[i:]) {
					mask |= expScriptASCII
				}
				break
			}
			if next > 0 && mask&expScriptASCII == 0 && hasExpASCIILetter(s[i:i+next]) {
				mask |= expScriptASCII
			}
			i += next
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			mask |= expScriptCyrillic
		case unicode.Is(unicode.Han, r):
			mask |= expScriptHan
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || r == 'ー' || r == 'ｰ':
			mask |= expScriptKana
		case unicode.Is(unicode.Hangul, r):
			mask |= expScriptHangul
		}
		i += size
	}
	return mask
}

func expScriptMask(s string) uint8 {
	return expScriptMaskAt(s, firstNonASCII(s))
}

func foldIfHan(s string, mask uint8) string {
	if mask&expScriptHan == 0 {
		return s
	}
	return cjkfold.String(s)
}

func containsAnySubstr(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsWordBoundedSubstr(s string, subs []string) bool {
	for _, sub := range subs {
		for off := 0; ; {
			idx := strings.Index(s[off:], sub)
			if idx < 0 {
				break
			}
			pos := off + idx
			if pos == 0 || !isASCIIWordByte(s[pos-1]) {
				return true
			}
			off = pos + 1
		}
	}
	return false
}

func containsASCIIWord(s, word string) bool {
	for off := 0; ; {
		idx := strings.Index(s[off:], word)
		if idx < 0 {
			return false
		}
		pos := off + idx
		end := pos + len(word)
		if (pos == 0 || !isASCIIWordByte(s[pos-1])) && (end == len(s) || !isASCIIWordByte(s[end])) {
			return true
		}
		off = pos + 1
	}
}

func hasExpQuoteCharAt(s string, asciiOnly bool) bool {
	if asciiOnly {
		return strings.ContainsAny(s, "`\"'")
	}
	return strings.ContainsAny(s, expQuoteOpeners)
}

func hasExpQuoteChar(s string) bool {
	return hasExpQuoteCharAt(s, firstNonASCII(s) < 0)
}

type expPivotSpec struct {
	re        *regexp.Regexp
	script    uint8
	triggers  []string
	lowGate   bool
	wordBound bool
	forward   bool
	swap      bool
	trim      func(string) string
	// match replaces re for a language whose frames need more than one
	// regexp; it reports pivots itself and returns false to stop.
	match func(folded string, fn func(forward bool, disp, repl string) bool) bool
}

var expPivotSpecs = []expPivotSpec{
	{
		re:        reExpPivotENSwitch,
		script:    expScriptASCII,
		triggers:  []string{"switch", "migrat", "moved"},
		lowGate:   true,
		wordBound: true,
		forward:   true,
	},
	{
		re:        reExpPivotENReplace,
		script:    expScriptASCII,
		triggers:  []string{"replac"},
		lowGate:   true,
		wordBound: true,
		forward:   true,
	},
	{
		re:        reExpPivotENDrop,
		script:    expScriptASCII,
		triggers:  []string{"drop", "abandon", "ditch", "scrap"},
		lowGate:   true,
		wordBound: true,
		forward:   true,
	},
	{
		re:        reExpPivotENRemove,
		script:    expScriptASCII,
		triggers:  []string{"deprecat", "revert", "remov", "avoid", "stopped", "don't", "not", "longer"},
		lowGate:   true,
		wordBound: true,
		forward:   true,
	},
	{
		re:        reExpPivotENInstead,
		script:    expScriptASCII,
		triggers:  []string{"instead"},
		lowGate:   true,
		wordBound: true,
		swap:      true,
	},
	{
		re:       reExpPivotRUForward,
		script:   expScriptCyrillic,
		triggers: []string{"отказались", "убрал", "убира", "использу", "тащи", "ставь", "замен", "перешли", "мигрировали"},
		lowGate:  true,
		forward:  true,
	},
	{
		re:       reExpPivotRUInstead,
		script:   expScriptCyrillic,
		triggers: []string{"вместо"},
		lowGate:  true,
		swap:     true,
	},
	{script: expScriptHan, match: matchExpPivotsZH},
	{
		re:       reExpPivotJAForward,
		script:   expScriptKana,
		triggers: []string{"をやめて", "を廃止して", "使わず", "使わないで"},
		forward:  true,
		trim:     trimJapaneseParticle,
	},
	{
		re:       reExpPivotJAFromTo,
		script:   expScriptKana,
		triggers: []string{"から"},
		trim:     trimJapaneseParticle,
	},
	{
		re:       reExpPivotJAInstead,
		script:   expScriptKana,
		triggers: []string{"の代わりに", "ではなく"},
		trim:     trimJapaneseParticle,
	},
	{
		re:       reExpPivotKOForward,
		script:   expScriptHangul,
		triggers: []string{"버리고", "제거하고", "포기하고", "않고", "중단하고"},
		forward:  true,
		trim:     trimKoreanParticle,
	},
	{
		re:       reExpPivotKOFromTo,
		script:   expScriptHangul,
		triggers: []string{"에서"},
		trim:     trimKoreanParticle,
	},
	{
		re:       reExpPivotKOInstead,
		script:   expScriptHangul,
		triggers: []string{"대신", "말고"},
		trim:     trimKoreanParticle,
	},
}

func matchesPivotGate(sp expPivotSpec, sent, low string) bool {
	gateText := sent
	if sp.lowGate {
		gateText = low
	}
	if sp.wordBound {
		return containsWordBoundedSubstr(gateText, sp.triggers)
	}
	return containsAnySubstr(gateText, sp.triggers)
}

func matchExpPivots(sent, folded, low string, scripts uint8, fn func(forward bool, disp, repl string) bool) {
	for _, sp := range expPivotSpecs {
		if scripts&sp.script == 0 {
			continue
		}
		if sp.match != nil {
			if !sp.match(folded, fn) {
				return
			}
			continue
		}
		if !matchesPivotGate(sp, sent, low) {
			continue
		}
		experienceRegexEvals.Add(1)
		m := sp.re.FindStringSubmatch(sent)
		if len(m) == 0 {
			continue
		}
		var disp, repl string
		if sp.swap {
			if len(m) < 3 {
				continue
			}
			disp, repl = m[2], m[1]
		} else {
			if len(m) < 2 || (!sp.forward && len(m) < 3) {
				continue
			}
			disp, repl = m[1], optSubmatch(m, 2)
		}
		if sp.trim != nil {
			disp = sp.trim(disp)
			repl = sp.trim(repl)
		}
		if !fn(sp.forward, disp, repl) {
			return
		}
	}
}

var calloutEmojiPrefixes = []string{
	"✅", "❌", "⚠", "☑", "✔", "✘", "🔥", "💡", "🚀", "🎯", "✨", "⭐",
}

func isCalloutOrTestimonialSentence(sent, lowFold string) bool {
	s := strings.TrimSpace(sent)
	low := strings.TrimSpace(lowFold)
	for {
		trimmed := false
		for _, pfx := range []string{"- ", "* ", "+ ", "> "} {
			if rest, ok := strings.CutPrefix(s, pfx); ok {
				s = strings.TrimSpace(rest)
				low = strings.TrimSpace(strings.TrimPrefix(low, pfx))
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	for _, em := range calloutEmojiPrefixes {
		if strings.HasPrefix(s, em) {
			return true
		}
	}
	return strings.HasPrefix(low, "i switched from ") && strings.Contains(low, "lost all context")
}

func isMetaCritiqueOrAuditSentence(sent, lowFold string) bool {
	s := strings.TrimSpace(sent)
	low := strings.TrimSpace(lowFold)
	for {
		trimmed := false
		for _, pfx := range []string{"- ", "* ", "+ ", "> "} {
			if rest, ok := strings.CutPrefix(s, pfx); ok {
				s = strings.TrimSpace(rest)
				low = strings.TrimSpace(strings.TrimPrefix(low, pfx))
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	for _, marker := range []string{
		"<deja-recall>",
		"recall radar:",
		"active constraints refresh",
		"active project invariants:",
		"likely target:",
		"[experience]",
		"fail-before check",
		"| p0 |",
		"| p1 |",
		"| p2 |",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	if (strings.HasPrefix(low, "active: ") && strings.Contains(low, " (replaces ")) ||
		(strings.HasPrefix(low, "settled: ") && strings.Contains(low, " (deja:")) ||
		(strings.Contains(low, "temporarily") && strings.Contains(low, "revert")) ||
		(strings.Contains(low, "временн") && (strings.Contains(low, "откат") || strings.Contains(low, "убра"))) {
		return true
	}
	for _, pfx := range []string{
		"critical —", "critical -",
		"high —", "high -",
		"medium —", "medium -",
		"low —", "low -",
		"p0 —", "p0 -",
		"p1 —", "p1 -",
		"p2 —", "p2 -",
	} {
		if strings.HasPrefix(low, pfx) {
			return true
		}
	}
	return false
}

var hyphenatedProseModifiers = map[string]bool{
	"still-open": true, "read-only": true, "write-only": true, "in-memory": true,
	"non-empty": true, "non-nil": true, "non-zero": true, "built-in": true,
	"long-running": true, "up-to-date": true, "out-of-date": true, "end-to-end": true,
	"one-off": true, "opt-in": true, "opt-out": true, "no-op": true,
	"best-effort": true, "fail-open": true, "fail-closed": true, "first-party": true,
	"third-party": true, "cross-project": true, "mid-session": true, "pre-existing": true,
	"short-lived": true, "single-line": true, "multi-line": true,
}

func isHyphenatedProseModifier(tok string, quoted bool) bool {
	if quoted || !strings.ContainsRune(tok, '-') {
		return false
	}
	return hyphenatedProseModifiers[strings.ToLower(strings.TrimSpace(tok))]
}

func isDescriptiveAuditPivot(lowFold, disp, repl string) bool {
	if strings.TrimSpace(repl) != "" || hasQuoteDelimiters(disp) {
		return false
	}
	lowDisp := strings.ToLower(cleanExpToken(disp))
	if lowDisp == "" {
		return false
	}
	for _, phrase := range []string{
		"commands remove ", "commands drop ",
		"workers remove ", "workers drop ",
		"failures remove ", "failures drop ",
		"errors remove ", "errors drop ",
		"tasks remove ", "tasks drop ",
	} {
		if strings.Contains(lowFold, phrase+lowDisp) {
			return true
		}
	}
	for _, det := range []string{"a ", "an ", "the ", "any ", "every ", "each "} {
		for _, part := range []string{"abandoned ", "removed ", "dropped ", "reverted ", "deprecated ", "ditched ", "replaced "} {
			if strings.Contains(lowFold, det+part+lowDisp) {
				return true
			}
		}
	}
	return false
}

func extractPivotsFromSentence(sent, folded, lowFold string, scripts uint8, ms []model.Message, msgIdx int, touched []string, add func(disp, repl, why string, files, syms []string)) bool {
	if isCalloutOrTestimonialSentence(sent, lowFold) || isMetaCritiqueOrAuditSentence(sent, lowFold) {
		return false
	}
	matchedForward := false
	matchExpPivots(sent, folded, lowFold, scripts, func(forward bool, disp, repl string) bool {
		if forward && isDescriptiveAuditPivot(lowFold, disp, repl) {
			return true
		}
		if forward {
			matchedForward = true
		}
		add(disp, repl, extractPivotReason(sent, ms, msgIdx, disp), touched, nil)
		return true
	})
	return matchedForward
}

func extractPivotReason(sent string, ms []model.Message, msgIdx int, rawTok string) string {
	folded := foldIfHan(sent, expScriptMask(sent))
	experienceRegexEvals.Add(1)
	if m := reExpWhyClause.FindStringSubmatch(folded); len(m) >= 2 {
		for idx := 1; idx < len(m); idx++ {
			reason := strings.TrimSpace(m[idx])
			if reason == "" {
				continue
			}
			if len(reason) >= 12 || (hasUnspacedScript(reason) && utf8.RuneCountInString(reason) >= 2) {
				return reason
			}
		}
	}
	sub := normalizeExpSubject(rawTok)
	for j := msgIdx - 1; j >= 0 && j >= msgIdx-5; j-- {
		if isFailureCandidateToolOutput(ms, j) && commandFailed(ms[j].Text) {
			if line := firstMeaningfulFailLine(ms[j].Text, sub); line != "" {
				return line
			}
		}
	}
	return sent
}

func hasENRUAdoptTrigger(lowFold string, scripts uint8) bool {
	if scripts&expScriptASCII != 0 && (containsWordBoundedSubstr(lowFold, []string{
		"switch", "adopt", "migrat", "re-enabl", "reenabl", "using",
	}) || containsASCIIWord(lowFold, "use")) {
		return true
	}
	return scripts&expScriptCyrillic != 0 && containsAnySubstr(lowFold, []string{
		"перешли", "вернули", "используем",
	})
}

func extractAdoptionsFromSentence(sent, folded, lowFold string, scripts uint8, matchedForward bool, ctx *expSessionCtx, msgIdx int, adopted map[string]bool) {
	if matchedForward {
		return
	}
	wantENRU := hasENRUAdoptTrigger(lowFold, scripts)
	wantZH := scripts&expScriptHan != 0 && containsAnySubstr(folded, []string{
		"重新启用", "改回", "切回", "重新采用", "换回", "使用了", "采用",
	})
	wantJA := scripts&expScriptKana != 0 && containsAnySubstr(sent, []string{
		"を再導入", "に戻した", "に戻す", "を採用", "を使うことにした",
	})
	wantKO := scripts&expScriptHangul != 0 && containsAnySubstr(sent, []string{
		"재도입", "복원", "사용", "채택",
	})
	if !wantENRU && !wantZH && !wantJA && !wantKO {
		return
	}
	var cands []string
	collect := func(raw string) {
		sub := normalizeExpSubject(raw)
		if sub == "" || !isPivotCandidateToken(cleanExpToken(raw), hasQuoteDelimiters(raw)) {
			return
		}
		cands = append(cands, sub)
	}
	if wantENRU {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdopt.FindAllStringSubmatch(sent, 4) {
			collect(m[1])
		}
	}
	if wantZH {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdoptZH.FindAllStringSubmatch(folded, 4) {
			collect(trimZHParticle(m[1]))
		}
	}
	if wantJA {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdoptJA.FindAllStringSubmatch(sent, 4) {
			collect(trimJapaneseParticle(m[1]))
		}
	}
	if wantKO {
		experienceRegexEvals.Add(1)
		for _, m := range reExpAdoptKO.FindAllStringSubmatch(sent, 4) {
			collect(trimKoreanParticle(m[1]))
		}
	}
	if len(cands) == 0 {
		return
	}
	verified := containsAnySubstr(lowFold, []string{
		"verified", "pass", "прошли", "успешно", "通过", "成功", "パス", "通った", "통과", "성공",
	}) || ctx.hasPassingVerifyNear(msgIdx, 4)
	if !verified {
		return
	}
	for _, sub := range cands {
		adopted[sub] = true
	}
}

func extractCommandPackageHistory(ms []model.Message, touched []string, abandoned map[string]rawAbandonedExp, adopted map[string]bool, ctx *expSessionCtx, add func(disp, repl, why string, files, syms []string)) {
	removed := map[string]bool{}

	for i, m := range ms {
		if m.Role != roleCommand {
			continue
		}
		// Inspect following tool-output for failure or success.
		failed := false
		failLine := ""
		passed := false
		for j := i + 1; j < len(ms) && j <= i+2; j++ {
			if ms[j].Role == roleCommand || ms[j].Role == "user" {
				break
			}
			if ms[j].Role == roleToolOutput {
				if commandFailed(ms[j].Text) {
					failed = true
					failLine = firstMeaningfulFailLine(ms[j].Text, "")
				} else if isPassingVerifyOutput(ms[j].Text) {
					passed = true
				}
			}
		}

		for _, seg := range splitShellChainSegments(m.Text) {
			verb, pkgs := parsePackageManagerCmd(seg)
			switch verb {
			case "install":
				for _, p := range pkgs {
					sub := normalizeExpSubject(p)
					if sub == "" || !isPivotCandidateToken(p, false) {
						continue
					}
					if !failed && (passed || ctx.hasPassingVerifyNear(i, 4)) && !removed[sub] {
						adopted[sub] = true
					}
				}
			case "remove":
				for _, p := range pkgs {
					sub := normalizeExpSubject(p)
					if sub == "" || !isPivotCandidateToken(p, false) {
						continue
					}
					removed[sub] = true
					delete(adopted, sub)
					var repl string
					for _, seg2 := range splitShellChainSegments(m.Text) {
						if v2, p2 := parsePackageManagerCmd(seg2); v2 == "install" && len(p2) > 0 {
							repl = p2[0]
							break
						}
					}
					why := failLine
					if why == "" {
						why = firstSessionFailureReason(ms, sub, i)
					}
					if _, exists := abandoned[sub]; !exists || repl != "" {
						add(p, repl, why, touched, nil)
					}
				}
			}
		}
	}
}

func firstSessionFailureReason(ms []model.Message, sub string, beforeIdx int) string {
	for j := beforeIdx - 1; j >= 0 && j >= beforeIdx-6; j-- {
		if isFailureCandidateToolOutput(ms, j) && commandFailed(ms[j].Text) {
			if line := firstMeaningfulFailLine(ms[j].Text, sub); line != "" {
				return line
			}
		}
	}
	return "removed after verification failure"
}

func splitShellChainSegments(cmd string) []string {
	cmd = strings.ReplaceAll(cmd, "&&", "\n")
	cmd = strings.ReplaceAll(cmd, ";", "\n")
	return strings.Split(cmd, "\n")
}

func parsePackageManagerCmd(seg string) (verb string, pkgs []string) {
	fields := strings.Fields(seg)
	if len(fields) < 3 {
		return "", nil
	}
	idx := 0
	if fields[0] == "uv" && len(fields) >= 4 && fields[1] == "pip" {
		idx = 1
	}
	mgr := strings.ToLower(filepath.Base(fields[idx]))
	act := strings.ToLower(fields[idx+1])

	argStart := idx + 2
	switch mgr {
	case "go":
		if act != "get" {
			return "", nil
		}
		verb = "install"
	case "npm", "pip", "pip3":
		switch act {
		case "install", "i", "add":
			verb = "install"
		case "uninstall", "remove", "rm":
			verb = "remove"
		default:
			return "", nil
		}
	case "pnpm", "yarn", "bun", "uv", "poetry", "cargo", "bundle":
		switch act {
		case "add", "install":
			verb = "install"
		case "remove", "rm", "uninstall":
			verb = "remove"
		default:
			return "", nil
		}
	case "gem":
		switch act {
		case "install":
			verb = "install"
		case "uninstall":
			verb = "remove"
		default:
			return "", nil
		}
	case "composer":
		switch act {
		case "require":
			verb = "install"
		case "remove":
			verb = "remove"
		default:
			return "", nil
		}
	case "dotnet":
		switch act {
		case "add", "remove":
			if argStart < len(fields) && strings.EqualFold(fields[argStart], "package") {
				argStart++
			}
			if argStart >= len(fields) {
				return "", nil
			}
			if act == "add" {
				verb = "install"
			} else {
				verb = "remove"
			}
		default:
			return "", nil
		}
	default:
		return "", nil
	}
	for _, tok := range fields[argStart:] {
		if strings.HasPrefix(tok, "-") || strings.ContainsAny(tok, "|><$") {
			continue
		}
		tok = strings.TrimRight(tok, ",;")
		// Strip version constraints like pkg@1.2.3 or pkg==1.2.3 while preserving @scope/pkg.
		if at := strings.LastIndexByte(tok, '@'); at > 0 && !strings.Contains(tok[at:], "/") {
			tok = tok[:at]
		}
		if eq := strings.IndexAny(tok, "=<>!"); eq > 0 {
			tok = tok[:eq]
		}
		if tok != "" {
			pkgs = append(pkgs, tok)
		}
	}
	return verb, pkgs
}

func canImproveConceptWhy(cur rawConceptExp, gloss string, asciiOnly, definitional bool) bool {
	if gloss == "" {
		return false
	}
	if cur.Why == "" || (definitional && !cur.Definitional) {
		return true
	}
	if len(cur.Why) >= experienceWhyMaxRunes && asciiOnly {
		return false
	}
	return true
}

func extractSessionConcepts(touched []string, ctx *expSessionCtx) []rawConceptExp {
	bySub := map[string]rawConceptExp{}
	var lastRawGloss, lastCleanWhy string
	cleanGloss := func(gloss string) string {
		if gloss == lastRawGloss {
			return lastCleanWhy
		}
		lastRawGloss = gloss
		lastCleanWhy = cleanExpGloss(gloss)
		return lastCleanWhy
	}
	addConcept := func(c conceptCandidate, gloss string, asciiOnly, definitional bool) {
		disp := c.token
		sub := normalizeExpSubject(disp)
		if sub == "" || !isValidConceptToken(disp, definitional || c.quotedOrCurated) {
			return
		}
		cur := bySub[sub]
		var why string
		if canImproveConceptWhy(cur, gloss, asciiOnly, definitional) {
			why = cleanGloss(gloss)
		}
		cur.Subject = sub
		if cur.Display == "" || (definitional && cur.Display == cur.Subject) {
			cur.Display = disp
		}
		if definitional {
			cur.Definitional = true
		}
		if why != "" && (cur.Why == "" || (definitional && !cur.Definitional) || len(why) > len(cur.Why)) {
			cur.Why = why
		}
		cur.Files = mergeUniqueStrings(cur.Files, touched, 3)
		bySub[sub] = cur
	}

	seenNonDef := map[string]bool{}
	for _, pm := range ctx.proseMsgs() {
		for i := range pm.sents {
			es := &pm.sents[i]
			if isConceptFillerExpSentence(es) {
				continue
			}
			extractDefinitionalConceptsFromSentence(es, func(raw, gloss string, asciiOnly, def bool) {
				addConcept(conceptCandidate{cleanExpToken(raw), hasQuoteDelimiters(raw)}, gloss, asciiOnly, def)
			})
			if seenNonDef[es.raw] {
				continue
			}
			seenNonDef[es.raw] = true

			minRunes := 25
			if es.unspaced {
				minRunes = 10
			}
			if es.runes < minRunes {
				continue
			}
			// Capture recurring compound technical/domain identifiers for cross-session promotion.
			for _, tok := range extractConceptCandidatesFromSentence(es) {
				addConcept(tok, es.raw, es.asciiOnly, false)
			}
		}
	}

	out := make([]rawConceptExp, 0, len(bySub))
	for _, c := range bySub {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subject < out[j].Subject })
	return out
}

func extractDefinitionalConceptsFromSentence(es *expSentence, addConcept func(rawTok, gloss string, asciiOnly, definitional bool)) {
	if es.scripts&expScriptASCII != 0 && containsAnySubstr(es.lowFold, []string{" is", "\tis", "\nis", "means", "refers", "represents", "tracks", "guards", "stores", "enforces"}) {
		experienceRegexEvals.Add(1)
		if match := reExpDefEN.FindStringSubmatch(es.raw); len(match) >= 3 && match[1] != "" {
			addConcept(match[1], es.raw, es.asciiOnly, true)
		}
	}
	if es.scripts&expScriptCyrillic != 0 && containsAnySubstr(es.raw, []string{"это", "означает", "отвечает", "хранит", "гарантирует"}) {
		experienceRegexEvals.Add(1)
		if match := reExpDefRU.FindStringSubmatch(es.raw); len(match) >= 3 && match[1] != "" {
			addConcept(match[1], es.raw, es.asciiOnly, true)
		}
	}
	if es.scripts&expScriptKana != 0 && strings.Contains(es.raw, "は") {
		experienceRegexEvals.Add(1)
		if match := reExpDefJA.FindStringSubmatch(es.raw); len(match) >= 3 {
			if tok := trimJapaneseParticle(firstNonEmptyStr(optSubmatch(match, 1), optSubmatch(match, 3))); tok != "" {
				addConcept(tok, es.raw, es.asciiOnly, true)
			}
		}
	}
	if es.scripts&expScriptHangul != 0 && containsAnySubstr(es.raw, []string{"란", "은", "는"}) {
		experienceRegexEvals.Add(1)
		if match := reExpDefKO.FindStringSubmatch(es.raw); len(match) >= 3 {
			if tok := trimKoreanParticle(firstNonEmptyStr(optSubmatch(match, 1), optSubmatch(match, 3))); tok != "" {
				addConcept(tok, es.raw, es.asciiOnly, true)
			}
		}
	}
	if es.scripts&expScriptHan != 0 {
		if containsAnySubstr(es.folded, []string{"指的是", "是指", "定义为", "定义是", "就是", "是一种", "是一个", "负责", "用来", "用于"}) {
			experienceRegexEvals.Add(1)
			if match := reExpDefZH.FindStringSubmatch(es.folded); len(match) >= 3 {
				addConcept(trimZHParticle(match[1]), es.raw, es.asciiOnly, true)
			}
		}
		if strings.Contains(es.folded, "是") {
			experienceRegexEvals.Add(1)
			if match := reExpDefZHStrict.FindStringSubmatch(es.folded); len(match) >= 3 {
				addConcept(trimZHParticle(match[1]), es.raw, es.asciiOnly, true)
			}
		}
	}
}

var reExpViewerNumberedLine = regexp.MustCompile(`^\s*\d+(?::\s|\s*→\s?|\|\s)`)

func findNearestFailureBefore(ms []model.Message, editIdx, window int) (int, string) {
	for j := editIdx - 1; j >= 0 && j >= editIdx-window; j-- {
		if !isFailureCandidateToolOutput(ms, j) {
			continue
		}
		txt := ms[j].Text
		if commandFailed(txt) || (!isPassingVerifyOutput(txt) && reExpReasonHit.MatchString(txt)) {
			if line := firstMeaningfulFailLine(txt, ""); line != "" {
				return j, line
			}
		}
	}
	return -1, ""
}

func isFailureCandidateToolOutput(ms []model.Message, j int) bool {
	if j < 0 || j >= len(ms) || ms[j].Role != roleToolOutput {
		return false
	}
	return !precededByViewerOrInspectionCmd(ms, j) && !looksLikeViewerToolOutput(ms[j].Text)
}

func precededByViewerOrInspectionCmd(ms []model.Message, j int) bool {
	steps := 0
	for k := j - 1; k >= 0 && steps < 4; k-- {
		steps++
		switch ms[k].Role {
		case roleToolOutput:
			continue
		case roleCommand:
			cmd := strings.TrimSpace(ms[k].Text)
			return cmd != "" && (ViewerCommand(cmd) || InspectionCommand(cmd))
		default:
			return false
		}
	}
	return false
}

func looksLikeViewerToolOutput(text string) bool {
	if text == "" {
		return false
	}
	numbered := 0
	checked := 0
	sawMeta := true
	for line := range strings.SplitSeq(text, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" {
			continue
		}
		if sawMeta {
			if strings.HasPrefix(tr, "Showing lines ") {
				return true
			}
			if !strings.HasPrefix(tr, "Created At:") && !strings.HasPrefix(tr, "Completed At:") {
				sawMeta = false
			}
		}
		if reExpViewerNumberedLine.MatchString(line) {
			numbered++
			if numbered >= 2 {
				return true
			}
		}
		checked++
		if checked >= 25 {
			break
		}
	}
	return false
}

var expStrongPivotMarkers = []string{
	"switching to ", "switch to ", "switched to ",
	"moved to ", "migrated to ", "replaced with ", "replaced by ",
	"перешли на ", "переключились на ", "заменили на ",
	"改用", "切换到", "改为", "->", "→",
}

func containsAnyFoldedMarker(foldedLower, raw string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(foldedLower, m) || strings.Contains(raw, m) {
			return true
		}
	}
	return false
}

func findNearestPivotProse(ms []model.Message, editIdx, back, fwd int, allowReasonOnly bool) (int, string) {
	start := max(0, editIdx-back)
	end := min(len(ms)-1, editIdx+fwd)
	for j := start; j <= end; j++ {
		if (ms[j].Role == "assistant" || ms[j].Role == "user") && !IsNonHumanArtifact(ms[j].Text) {
			txt := stripToolTelemetryLines(ms[j].Text)
			if strings.TrimSpace(txt) == "" {
				continue
			}
			scripts := expScriptMask(txt)
			folded := foldIfHan(txt, scripts)
			low := folded
			if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
				low = strings.ToLower(folded)
			}
			if containsAnyFoldedMarker(low, txt, expStrongPivotMarkers) {
				return j, txt
			}
			hit := false
			matchExpPivots(txt, folded, low, scripts, func(_ bool, _, _ string) bool {
				hit = true
				return false
			})
			// Reason tokens alone (e.g. "eviction", "timeout") can appear in domain prose
			// without a failure or pivot marker, so require a nearby failure when hit is false.
			if hit || (allowReasonOnly && reExpReasonHit.MatchString(folded)) {
				return j, txt
			}
		}
	}
	return -1, ""
}

type expSentence struct {
	raw        string
	folded     string
	lowFold    string
	nonASCII   int
	scripts    uint8
	unspaced   bool
	runes      int
	lowRunes   int
	asciiOnly  bool
	nextInLine bool
}

type expProseMsg struct {
	idx        int
	scriptMask uint8
	sents      []expSentence
}

func makeExpSentence(raw string, nextInLine bool) expSentence {
	nonASCII := firstNonASCII(raw)
	asciiOnly := nonASCII < 0
	scripts := expScriptMaskAt(raw, nonASCII)
	folded := foldIfHan(raw, scripts)
	lowFold := folded
	if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
		lowFold = strings.ToLower(folded)
	}
	var runes, lowRunes int
	var unspaced bool
	if asciiOnly {
		runes = len(raw)
		lowRunes = len(lowFold)
	} else {
		runes = utf8.RuneCountInString(raw)
		lowRunes = utf8.RuneCountInString(lowFold)
		unspaced = hasUnspacedScriptAt(raw, nonASCII)
	}
	return expSentence{
		raw:        raw,
		folded:     folded,
		lowFold:    lowFold,
		nonASCII:   nonASCII,
		scripts:    scripts,
		unspaced:   unspaced,
		runes:      runes,
		lowRunes:   lowRunes,
		asciiOnly:  asciiOnly,
		nextInLine: nextInLine,
	}
}

type expSessionCtx struct {
	ms           []model.Message
	tech         map[string]bool
	techBuilt    bool
	verifyStates []uint8
	prose        []expProseMsg
	proseBuilt   bool
}

func newExpSessionCtx(ms []model.Message) *expSessionCtx {
	return &expSessionCtx{ms: ms}
}

func (c *expSessionCtx) proseMsgs() []expProseMsg {
	if c.proseBuilt {
		return c.prose
	}
	c.proseBuilt = true
	for idx, m := range c.ms {
		if (m.Role != "user" && m.Role != "assistant") || IsNonHumanArtifact(m.Text) {
			continue
		}
		var pm expProseMsg
		pm.idx = idx
		for _, line := range nonCodeLines(m.Text) {
			lineSents := splitExpSentences(line)
			for si, raw := range lineSents {
				es := makeExpSentence(raw, si+1 < len(lineSents))
				pm.scriptMask |= es.scripts
				pm.sents = append(pm.sents, es)
			}
		}
		if len(pm.sents) > 0 {
			c.prose = append(c.prose, pm)
		}
	}
	return c.prose
}

func (c *expSessionCtx) hasSessionTech(sub string) bool {
	if !c.techBuilt {
		c.tech = collectSessionTechTokens(c.ms)
		c.techBuilt = true
	}
	return c.tech[sub]
}

func (c *expSessionCtx) hasPassingVerifyNear(fromIdx, window int) bool {
	if len(c.ms) == 0 {
		return false
	}
	end := min(len(c.ms)-1, fromIdx+window)
	start := max(0, fromIdx)
	if start > end {
		return false
	}
	if c.verifyStates == nil {
		c.verifyStates = make([]uint8, len(c.ms))
	}
	for j := start; j <= end; j++ {
		if c.ms[j].Role != roleToolOutput {
			continue
		}
		if c.verifyStates[j] == 0 {
			if isPassingVerifyOutput(c.ms[j].Text) {
				c.verifyStates[j] = 2
			} else {
				c.verifyStates[j] = 1
			}
		}
		if c.verifyStates[j] == 2 {
			return true
		}
	}
	return false
}

func isPassingVerifyOutput(txt string) bool {
	if txt == "" {
		return false
	}
	scripts := expScriptMask(txt)
	if scripts&(expScriptASCII|expScriptCyrillic|expScriptHan|expScriptKana|expScriptHangul) == 0 {
		return false
	}
	folded := foldIfHan(txt, scripts)
	var low string
	if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
		low = strings.ToLower(folded)
	}
	matchedTrigger := (scripts&expScriptASCII != 0 && containsAnySubstr(low, []string{"passed", "ok", "failed", "success", "succeeded"})) ||
		(scripts&expScriptCyrillic != 0 && containsAnySubstr(low, []string{"прошли", "успешно"})) ||
		(scripts&expScriptHan != 0 && containsAnySubstr(folded, []string{"通过", "成功"})) ||
		(scripts&expScriptKana != 0 && containsAnySubstr(txt, []string{"パス", "通った"})) ||
		(scripts&expScriptHangul != 0 && containsAnySubstr(txt, []string{"통과", "성공"}))
	if !matchedTrigger || commandFailed(txt) {
		return false
	}
	experienceRegexEvals.Add(1)
	return reExpSuccess.MatchString(folded)
}

func scoreEditReversalCandidate(tok, failFoldLow, pivotFoldLow string) int {
	return scoreEditReversalCandidateTokens(tok, extractWholeExpTokens(failFoldLow), extractWholeExpTokens(pivotFoldLow))
}

func scoreEditReversalCandidateTokens(tok string, failTokens, pivotTokens map[string]bool) int {
	sc := 0
	low := strings.ToLower(cjkfold.String(tok))
	if pivotTokens[low] {
		sc += 12
	}
	if failTokens[low] {
		sc += 10
	}
	if strings.ContainsAny(tok, ":./") {
		sc += 8
	}
	if strings.ContainsAny(tok, "_-") {
		sc += 6
	}
	if hasCamelTransition(tok) || hasMixedOrUpper(tok) {
		sc += 5
	}
	if hasAnyDigit(tok) {
		sc += 3
	}
	if !strings.ContainsAny(tok, ":./_-") && !hasMixedOrUpper(tok) && !hasAnyDigit(tok) && utf8.RuneCountInString(tok) <= 4 {
		sc -= 5
	}
	return sc
}

func extractPivotReplacementCands(sent string) []string {
	var cands []string
	add := func(cand string) {
		clean := cleanExpToken(cand)
		quoted := hasQuoteDelimiters(cand)
		if clean == "" || isHyphenatedProseModifier(clean, quoted) || isBarePlumbingSubject(normalizeExpSubject(clean)) {
			return
		}
		if isPivotCandidateToken(clean, quoted) {
			cands = append(cands, clean)
		}
	}
	scripts := expScriptMask(sent)
	folded := foldIfHan(sent, scripts)
	low := folded
	if scripts&(expScriptASCII|expScriptCyrillic) != 0 {
		low = strings.ToLower(folded)
	}
	matchExpPivots(sent, folded, low, scripts, func(_ bool, _, repl string) bool {
		if repl != "" {
			add(repl)
		}
		return true
	})
	for _, marker := range append(append([]string(nil), expStrongPivotMarkers...), "используем ") {
		if idx := strings.Index(low, marker); idx >= 0 {
			add(extractFirstTechToken(folded[idx+len(marker):]))
		}
	}
	if idx := strings.Index(low, "instead of "); idx >= 0 {
		add(extractFirstTechToken(folded[:idx]))
	}
	return cands
}

func collectPivotReplacements(pivotText string) map[string]bool {
	out := map[string]bool{}
	if pivotText == "" {
		return out
	}
	for _, sent := range splitExpSentences(pivotText) {
		for _, cand := range extractPivotReplacementCands(sent) {
			out[strings.ToLower(cjkfold.String(cand))] = true
		}
	}
	return out
}

func pickRemovedIdentifierFromEdit(candidates []string, hasPriorEdit bool, failLine, pivotText string) (disp, repl, why string) {
	failFoldLow := strings.ToLower(cjkfold.String(failLine))
	pivotFoldLow := strings.ToLower(cjkfold.String(pivotText))
	failTokens := extractWholeExpTokens(failFoldLow)
	pivotTokens := extractWholeExpTokens(pivotFoldLow)
	replTargets := collectPivotReplacements(pivotText)

	// Prefer the highest-scoring candidate explicitly named in the nearby failure or causal pivot prose,
	// excluding explicit replacement targets unless confirmed in failure output.
	bestScore := -1 << 30
	for _, c := range candidates {
		lowC := strings.ToLower(cjkfold.String(c))
		if replTargets[lowC] && !failTokens[lowC] {
			continue
		}
		if !failTokens[lowC] && !pivotTokens[lowC] {
			continue
		}
		sc := scoreEditReversalCandidateTokens(c, failTokens, pivotTokens)
		if sc > bestScore {
			bestScore = sc
			disp = c
		}
	}
	// A switch can name only the replacement after a failed edit.
	if disp == "" && hasPriorEdit && len(candidates) == 1 && failLine != "" && len(replTargets) == 1 {
		if !replTargets[strings.ToLower(cjkfold.String(candidates[0]))] {
			disp = candidates[0]
		}
	}
	if disp == "" {
		return "", "", ""
	}

	// Extract replacement target if assistant/user named one across EN/RU/ZH/JA/KO or arrows.
	lowDisp := strings.ToLower(cjkfold.String(disp))
	pivotMentionsDisp := pivotTokens[lowDisp]
	carried := !pivotMentionsDisp
	for _, sent := range splitExpSentences(pivotText) {
		folded := cjkfold.String(sent)
		low := strings.ToLower(folded)
		mentionsDisp := hasWholeTokenIn(low, lowDisp)
		if mentionsDisp {
			carried = true
		}
		if repl == "" && carried {
			hasOtherExplicitOld := false
			scripts := expScriptMask(sent)
			matchExpPivots(sent, folded, low, scripts, func(_ bool, oldTok, _ string) bool {
				cleanOld := cleanExpToken(oldTok)
				if cleanOld != "" && !strings.EqualFold(cleanOld, disp) {
					hasOtherExplicitOld = true
				}
				return !hasOtherExplicitOld
			})
			if !hasOtherExplicitOld {
				for _, cand := range extractPivotReplacementCands(sent) {
					if !strings.EqualFold(cand, disp) {
						repl = cand
						break
					}
				}
			}
		}
		if why == "" && (mentionsDisp || (carried && reExpReasonHit.MatchString(folded))) {
			why = sent
		}
		if mentionsDisp {
			continue
		}
		if pivotMentionsDisp {
			carried = false
		}
	}
	if why == "" {
		why = failLine
	}
	return disp, repl, why
}

func extractFirstTechToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// First check explicit whitespace-delimited fields (fast path for spaced prose).
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，。；;、()（）", r)
	})
	for _, raw := range fields {
		tok := cleanExpToken(raw)
		if isPivotCandidateToken(tok, hasQuoteDelimiters(raw)) {
			return tok
		}
	}
	return ""
}
