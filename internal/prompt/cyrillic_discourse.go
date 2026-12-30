package prompt

import (
	"strings"

	"github.com/vshulcz/deja-vu/internal/query"
)

func foldCyrYo(w string) string {
	if strings.ContainsRune(w, 'ё') {
		return strings.ReplaceAll(w, "ё", "е")
	}
	return w
}

func isCyrPromptStop(w string) bool {
	w = foldCyrYo(w)
	return query.IsStopWord(w) || isCyrPromptDiscourse(w) || cyrPromptMeta[w]
}

// cyrDiscourseExact lists e-folded Russian discourse, stance, address, and
// interrogative forms that open or soften a prompt without naming a topic.
// "почему"/"зачем" live here rather than in query.stopWords so query callers
// keep searching on them. "погоди*" and "ответь*" stay exact to avoid
// colliding with "погода" and "ответ"/"ответа".
var cyrDiscourseExact = map[string]bool{
	"почему": true, "зачем": true, "сколько": true, "насколько": true, "почем": true,
	"пожалуйста": true, "спасибо": true, "привет": true, "здравствуй": true, "здравствуйте": true,
	"извини": true, "извините": true, "прости": true, "простите": true,
	"ладно": true, "окей": true, "хорошо": true, "отлично": true, "понятно": true, "ясно": true,
	"короче": true, "кстати": true, "впрочем": true, "наверное": true, "наверно": true,
	"пожалуй": true, "кажется": true, "казалось": true, "видимо": true, "очевидно": true,
	"конечно": true, "разумеется": true, "честно": true, "серьезно": true, "правда": true,
	"действительно": true, "собственно": true, "буквально": true, "примерно": true,
	"допустим": true, "положим": true, "предположим": true, "скажем": true, "значит": true,
	"уверен": true, "уверена": true, "уверены": true, "вообще": true,
	"смысл": true, "смысла": true, "смысле": true, "смыслу": true, "смыслом": true,
	"имеет": true, "имело": true, "имеют": true, "имела": true, "иметь": true,
	"погоди": true, "погодите": true, "подожди": true, "подождите": true,
	"ответь": true, "ответьте": true, "ответить": true,
	"ответил": true, "ответила": true, "ответили": true,
	"отвечу": true, "ответишь": true, "ответит": true, "ответим": true, "ответите": true, "ответят": true,
	// Infinitive forms whose suffix is outside cyrVerbEndings.
	"посмотреть": true, "объяснить": true, "напомнить": true, "проверить": true, "продолжить": true, "выяснить": true,
}

var cyrDiscourseVerbStems = []string{
	"слуша", "послуша", "смотр", "посмотр", "глян", "глядь", "гляд", "взглян",
	"скаж", "сказа", "подскаж", "подсказа", "расскаж", "рассказа", "покаж", "показа",
	"объясн", "напомн", "отвеча", "помн", "вспомн", "забуд", "забы",
	"понима", "пойм", "поня", "дума", "подума", "зна", "счита", "предполага", "сомнева",
	"продолжа", "продолж", "провер", "разбер", "разбира", "выясн", "выясня", "работа",
}

// cyrVerbEndings contains strictly verbal suffixes so noun derivatives like
// "проверка" never match a discourse verb stem.
var cyrVerbEndings = map[string]bool{
	"й": true, "йте": true, "йся": true, "йтесь": true,
	"и": true, "ите": true, "ись": true, "итесь": true,
	"ь": true, "ьте": true, "ься": true, "ьтесь": true,
	"ю": true, "юсь": true, "у": true, "усь": true,
	"ешь": true, "ешься": true, "ет": true, "ется": true,
	"ем": true, "емся": true, "ете": true, "етесь": true,
	"ут": true, "утся": true, "ют": true, "ются": true,
	"ишь": true, "ишься": true, "ит": true, "ится": true,
	"им": true, "имся": true, "ат": true, "атся": true, "ят": true, "ятся": true,
	"ть": true, "ться": true, "ти": true, "тись": true,
	"л": true, "ла": true, "ло": true, "ли": true,
	"лся": true, "лась": true, "лось": true, "лись": true,
}

func isCyrPromptDiscourse(w string) bool {
	if cyrDiscourseExact[w] {
		return true
	}
	for _, stem := range cyrDiscourseVerbStems {
		if rest, ok := strings.CutPrefix(w, stem); ok && cyrVerbEndings[rest] {
			return true
		}
	}
	return false
}

// cyrPromptMeta keeps prompt-only workflow and meta nouns out of auto-recall
// slots without turning them into global query stop words. "ответ"/"ответа"
// remain unblocked.
var cyrPromptMeta = map[string]bool{
	"итоге": true, "итог": true, "конце": true, "концов": true,
	"раз": true, "два": true, "три": true,
	"текущую": true, "текущий": true, "хочу": true, "хотели": true, "хочется": true,
	"нашел": true, "найти": true, "разобрать": true, "порядку": true,
	"проблемы": true, "проблема": true, "улучшения": true, "улучшить": true,
	"интереснее": true, "вариантом": true, "вариант": true, "варианты": true,
	"лучшим": true, "лучше": true, "заметно": true, "требуется": true,
	"механизмы": true, "механизм": true, "структуру": true, "структура": true,
	"архитектуру": true, "архитектура": true, "продукт": true, "продукта": true,
	"приоритетно": true, "остальном": true, "остальное": true,
	"заменить": true, "изменить": true, "исправить": true, "починить": true,
	"умнее": true, "эффективнее": true, "инструментом": true, "инструмент": true,
	"схему": true, "схема": true, "сначала": true, "происходит": true,
	"проекте": true, "проект": true, "последние": true, "последний": true,
	"сломалось": true, "сломался": true, "пушить": true, "пуш": true,
	"коммиты": true, "коммит": true, "коммитом": true,
	"файлы": true, "файл": true, "изменения": true,
	"выводы": true, "вывод": true,
	"короткими": true, "коротко": true, "лишней": true, "воды": true,
}
