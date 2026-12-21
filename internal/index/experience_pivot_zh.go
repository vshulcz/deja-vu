package index

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const zhReasonExpr = `因为|由于|为了|避免|以免|这样`

// The Chinese frames took a 2–20 rune argument up to the next space, so one
// regexp per frame could not see a question, a negation or a quote around
// it, and its argument ran past colons (全局锁 -> 分片锁：按键的哈希分成). Each
// frame is found here, checked against its own sentence, and its arguments
// are cut at the clause. Verbs stay whole: matching just 换成 in 替换成 left
// a stray 替 on the abandoned term. 删除 / 移除 / 停用 are not stop verbs: they
// say what was done to a thing (已删除旧英文版本), not an approach given up.
var (
	zhPossible  = regexp.MustCompile(`将来|以后|后续|今后|如果|要是`)
	zhConsider  = regexp.MustCompile(`可以\s*考虑`)
	zhUseEnd    = regexp.MustCompile(`(?:弃用|放弃使用|禁用|停用)$`)
	zhStop      = regexp.MustCompile(`不要再使用|不再使用|不再用|不要使用|不要用|别用|放弃使用|放弃了?|弃用了?`)
	zhInstead   = regexp.MustCompile(`使用|改用|用`)
	zhReplace   = regexp.MustCompile(`把|将|从`)
	zhNext      = regexp.MustCompile(`\s*[,，、]?\s*(改用|改走|转换[为成]|换成|改为|改成|切换为|切换到|转为)`)
	zhPrevious  = regexp.MustCompile(`(?:应该使用|使用|改用)([^,，、：…]+)[,，]\s*$`)
	zhContrast  = regexp.MustCompile(`来?(?:替代|代替|取代)|而非|而不是`)
	zhChange    = regexp.MustCompile(`替换为|替换成|转换[为成]|换成|改为|改成|修改为|切换为|切换到`)
	zhSwap      = regexp.MustCompile(`^替换[为成]$`)
	zhManner    = regexp.MustCompile(`(?:彻底|直接|全部|统一)$`)
	zhReason    = regexp.MustCompile(zhReasonExpr)
	zhBoundary  = regexp.MustCompile(`[,，、：…()（）]|\.{3}|然后|但是|所以|` + zhReasonExpr)
	zhQuestion  = regexp.MustCompile(`[?？]|[吗么][。.!！；;”」]*$`)
	zhCondition = regexp.MustCompile(`^(?:万一|如果|假如|一旦)`)
	zhOffer     = regexp.MustCompile(`是否|是不是|要不要|需不需要|要我`)
	zhNegative  = regexp.MustCompile(`(?:不|别|没有).{0,8}$`)
	// An assignment, a count (一个), a colour, a duration, a URL or a path
	// names a value, not an approach.
	zhValue        = regexp.MustCompile(`=|^一[个块条张段件份项种套]|#[\da-fA-F]{3,8}\b|\d+(?:秒|分钟|小时|天|毫秒|像素)|://|(?:^|\s)(?:\.{0,2}/|~/)|[\w-]+/[\w./-]*\.\w{1,6}\b|\\`)
	zhLocation     = regexp.MustCompile(`^(?:.{1,12}?(?:中的|里的)|和.{1,8}?一样的)`)
	zhPostposition = regexp.MustCompile(`^[后时中里上下]$`)
	zhHead         = regexp.MustCompile(`^\p{Han}{1,3}$`)
	// 不过 (but) and 不同 (different) start with 不 without negating anything.
	zhNotNegation = strings.NewReplacer("不过", "", "不同", "")
)

func matchExpPivotsZH(text string, fn func(bool, string, string) bool) bool {
	if !strings.ContainsAny(text, "用弃把将从") {
		return true
	}
	// Nearby edits pass the whole message. A question or a reason in the
	// next sentence says nothing about the decision in this one.
	text = strings.ReplaceAll(text, "?", "?\n")
	for line := range strings.SplitSeq(text, "\n") {
		for _, s := range splitExpSentences(line) {
			if zhQuestion.MatchString(s) {
				continue
			}
			s = strings.ReplaceAll(strings.TrimRight(s, "。.!！；;"), "**", "")
			reason := zhReason.MatchString(s)
			for _, frame := range []*regexp.Regexp{zhStop, zhInstead, zhReplace} {
				for _, pos := range frame.FindAllStringIndex(s, -1) {
					before, verb, after := s[:pos[0]], s[pos[0]:pos[1]], s[pos[1]:]
					if blockedZHFrame(before, verb, after, frame) {
						continue
					}
					x, y := zhPivotArgs(before, verb, after, frame, reason)
					if x != "" && !fn(frame != zhInstead, x, y) {
						return false
					}
				}
			}
		}
	}
	return true
}

func blockedZHFrame(before, verb, after string, frame *regexp.Regexp) bool {
	if insideZHQuote(before) {
		return true
	}
	prefix := strings.TrimSpace(before)
	if i := strings.LastIndexAny(prefix, ",，：、"); i >= 0 {
		prefix = strings.TrimLeft(prefix[i:], ",，：、 ")
	}
	// 将来可以把 Codex CUA 替换成 Playwright leaves the choice open.
	if zhConsider.MatchString(prefix) || strings.Contains(prefix, "可以") && zhPossible.MatchString(before) {
		return true
	}
	// Reading 用 in 弃用 Redis 而不是 Valkey as a separate verb reverses the choice.
	if frame == zhInstead && zhUseEnd.MatchString(before+verb) {
		return true
	}
	// 把超时从 30s 改为 60s belongs to the 把 frame.
	if verb == "从" && strings.ContainsAny(prefix, "把将") {
		return true
	}
	// 要不要用 X 替换 Y asks; the 不要用 inside it is not a stop.
	if zhOffer.MatchString(prefix+verb) || zhNegative.MatchString(zhNotNegation.Replace(prefix)) {
		return true
	}
	// In 万一请求卡死，Shutdown 就放弃等待 the program is the actor.
	if strings.HasPrefix(verb, "放弃") && strings.HasSuffix(prefix, "就") && zhCondition.MatchString(before) {
		return true
	}
	// Uno 的 regex 会把注释替换成 CSS says what a tool does; 我会把 is a plan.
	if frame == zhReplace || strings.HasPrefix(verb, "放弃") {
		if prefix != "会" && strings.HasSuffix(prefix, "会") && !strings.HasSuffix(prefix, "我会") && !strings.HasSuffix(prefix, "我们会") {
			return true
		}
	}
	// 分别用 is not 别用, and 用户, 用途 or 用法 is a noun, not 用 + an argument.
	// 将来可以把 X 换成 Y is "in future", not 将 + X.
	if after != "" {
		r, _ := utf8.DecodeRuneInString(after)
		if verb == "用" && strings.ContainsRune("户途法量例", r) || verb == "将" && r == '来' {
			return true
		}
	}
	return verb == "别用" && strings.HasSuffix(prefix, "分")
}

func insideZHQuote(s string) bool {
	var end rune
	for _, r := range s {
		if end != 0 {
			if r == end {
				end = 0
			}
		} else {
			end = zhQuoteEnd[r]
		}
	}
	return end != 0
}

var zhQuoteEnd = map[rune]rune{'“': '”', '‘': '’', '「': '」', '『': '』', '【': '】', '«': '»', '"': '"', '\'': '\'', '`': '`'}

func zhPivotArgs(before, verb, after string, frame *regexp.Regexp, reason bool) (string, string) {
	var x, y, change string
	openX, openY := frame != zhReplace, frame != zhInstead
	switch frame {
	case zhStop:
		// 不要用 Y 替代 X rejects the substitution itself.
		if zhContrast.MatchString(zhClause(after)) {
			return "", ""
		}
		if p := zhNext.FindStringSubmatchIndex(after); len(p) == 4 && !zhBoundary.MatchString(after[:p[0]]) {
			if strings.HasPrefix(after[p[2]:], "转换") {
				return "", ""
			}
			x, y = after[:p[0]], after[p[1]:]
			openX = false
		} else {
			x = after
			if m := zhPrevious.FindStringSubmatchIndex(before); len(m) == 4 && !blockedZHFrame(before[:m[0]], "使用", "", zhInstead) {
				y = before[m[2]:m[3]]
				openY = false
			}
		}
	case zhInstead:
		// 替代品 is a noun: 用国内可用替代品 names a substitute product.
		p := zhContrast.FindStringIndex(zhClause(after))
		if len(p) != 2 || strings.HasPrefix(after[p[1]:], "品") {
			return "", ""
		}
		y, x = after[:p[0]], after[p[1]:]
	case zhReplace:
		p := zhChange.FindStringIndex(zhClause(after))
		if p == nil {
			return "", ""
		}
		change = after[p[0]:p[1]]
		// 转换成 changes a format: 把错误响应转换成正常返回值.
		if strings.HasPrefix(change, "转换") || verb == "从" && change != "改为" && change != "换成" && change != "切换到" {
			return "", ""
		}
		x, y = strings.TrimSpace(after[:p[0]]), after[p[1]:]
		if lead, old, ok := strings.Cut(x, "从"); ok && verb != "从" && !insideZHQuote(lead) {
			x = old
		}
		x = zhManner.ReplaceAllString(x, "")
	}
	// In 改用 Valkey 替代 Redis the contrast repeats the old name.
	if openY {
		if p := zhContrast.FindStringIndex(y); p != nil {
			y = y[:p[0]]
		}
	}
	paired := y != "" || frame != zhStop
	x = zhArg(x, openX)
	y = zhArg(strings.TrimPrefix(strings.TrimSpace(y), "了"), openY)
	if x == "" || (paired && y == "") || strings.EqualFold(cleanExpToken(x), cleanExpToken(y)) {
		return "", ""
	}
	// 改为 / 换成 / 改成 mostly report an edit: 把 SheetContent 改成可关闭默认按钮,
	// 从 top-890px 改为 top-1055px, 把状态改为「失败」. Taken on an identifier or
	// a quote alone, they were 234 of the 341 items a first version of this
	// matcher added on one machine's sessions, nearly all edits. The ones that
	// recorded a decision gave a reason. 替换为 / 替换成 already name a
	// substitution (把 img 标签替换为 NImage 组件).
	if change != "" && !reason && !zhSwap.MatchString(change) {
		return "", ""
	}
	return x, y
}

func zhClause(s string) string {
	if p := zhBoundary.FindStringIndex(s); p != nil {
		return s[:p[0]]
	}
	return s
}

// Only the last slot lacks a closing verb. Keep short heads like CSS 变量
// and coordinated names like 代理 + Tailscale, but stop before 后 or a
// longer clause such as 装全局依赖 in 系统自带 Python 装全局依赖.
func zhArg(s string, open bool) string {
	s = strings.TrimSpace(zhClause(s))
	s = zhLocation.ReplaceAllString(s, "")
	if utf8.RuneCountInString(s) > 64 {
		return ""
	}
	fields := strings.Fields(s)
	if open {
		for i := 1; i < len(fields); i++ {
			word := fields[i]
			if fields[i-1] == "+" || word == "+" || insideZHQuote(strings.Join(fields[:i], " ")) {
				continue
			}
			if hasUnspacedScript(word) && (!zhHead.MatchString(word) || zhPostposition.MatchString(word) || hasUnspacedScript(fields[i-1])) {
				fields = fields[:i]
				break
			}
		}
	}
	s = trimZHParticle(strings.Join(fields, " "))
	first, n := utf8.DecodeRuneInString(s)
	// Carry quote provenance through the existing candidate checks.
	if first == '“' || first == '‘' {
		if inner, ok := strings.CutSuffix(s[n:], string(zhQuoteEnd[first])); ok && !insideZHQuote(inner) {
			s = `"` + inner + `"`
		}
	}
	clean := cleanExpToken(s)
	// 不再用到的 status.waiting describes a leftover, not 不再用 + 到的.
	if insideZHQuote(s) || strings.HasPrefix(s, "的") || strings.HasPrefix(s, "到") || strings.HasPrefix(s, "!") || zhValue.MatchString(clean) {
		return ""
	}
	if !isPivotCandidateToken(clean, hasQuoteDelimiters(s)) {
		return ""
	}
	for f := range strings.FieldsSeq(s) {
		t := cleanExpToken(f)
		if isDigitsOrHex(t) || isNumericOrVersionToken(t) || reMeasurementToken.MatchString(t) {
			return ""
		}
	}
	return s
}
