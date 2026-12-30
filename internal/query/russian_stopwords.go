package query

// russianStopWords holds the single canonical e-folded Russian closed-class
// function-word list shared by query ranking and prompt term extraction
// (extending #7055). Keep technical nouns and "почему"/"зачем" out of this
// list: query callers still search on those (see TestRelevanceTerms).
var russianStopWords = map[string]bool{
	// Personal, reflexive, and reciprocal pronouns (all cases, e-folded).
	"я": true, "меня": true, "мне": true, "мной": true, "мною": true,
	"ты": true, "тебя": true, "тебе": true, "тобой": true, "тобою": true,
	"он": true, "его": true, "него": true, "ему": true, "нему": true, "им": true, "ним": true, "нем": true,
	"она": true, "ее": true, "нее": true, "ей": true, "ней": true, "ею": true, "нею": true,
	"оно": true,
	"мы":  true, "нас": true, "нам": true, "нами": true,
	"вы": true, "вас": true, "вам": true, "вами": true,
	"они": true, "их": true, "них": true, "ими": true, "ними": true,
	"себя": true, "себе": true, "собой": true, "собою": true,

	// Possessive pronouns (all genders/cases, e-folded).
	"мой": true, "моя": true, "мое": true, "мои": true, "моего": true, "моей": true, "моих": true, "моему": true, "моим": true, "мою": true, "моем": true, "моими": true,
	"твой": true, "твоя": true, "твое": true, "твои": true, "твоего": true, "твоей": true, "твоих": true, "твоему": true, "твоим": true, "твою": true, "твоем": true, "твоими": true,
	"свой": true, "своя": true, "свое": true, "свои": true, "своего": true, "своей": true, "своих": true, "своему": true, "своим": true, "свою": true, "своем": true, "своими": true,
	"наш": true, "наша": true, "наше": true, "наши": true, "нашего": true, "нашей": true, "наших": true, "нашему": true, "нашим": true, "нашу": true, "нашем": true, "нашими": true,
	"ваш": true, "ваша": true, "ваше": true, "ваши": true, "вашего": true, "вашей": true, "ваших": true, "вашему": true, "вашим": true, "вашу": true, "вашем": true, "вашими": true,

	// Demonstrative, determinative, and emphatic pronouns.
	"этот": true, "эта": true, "это": true, "эти": true, "этого": true, "этой": true, "этих": true, "этому": true, "этим": true, "эту": true, "этом": true, "этими": true,
	"тот": true, "та": true, "то": true, "те": true, "того": true, "той": true, "тех": true, "тому": true, "тем": true, "ту": true, "том": true, "теми": true,
	"такой": true, "такая": true, "такое": true, "такие": true, "такого": true, "таких": true, "такому": true, "таким": true, "такую": true, "таком": true, "такими": true,
	"таков": true, "такова": true, "таково": true, "таковы": true,
	"самый": true, "самая": true, "самое": true, "самые": true, "самого": true, "самой": true, "самых": true, "самому": true, "самым": true, "самую": true, "самом": true, "самыми": true,
	"сам": true, "сама": true, "само": true, "сами": true, "самих": true, "самим": true, "самими": true,
	"весь": true, "вся": true, "все": true, "всех": true, "всего": true, "всей": true, "всему": true, "всем": true, "всю": true, "всеми": true,
	"оба": true,

	// Interrogative, relative, indefinite, and negative pronouns.
	"кто": true, "кого": true, "кому": true, "кем": true, "ком": true,
	"что": true, "чего": true, "чему": true, "чем": true,
	"какой": true, "какая": true, "какое": true, "какие": true, "какого": true, "каких": true, "какому": true, "каким": true, "какую": true, "каком": true, "какими": true,
	"который": true, "которая": true, "которое": true, "которые": true, "которого": true, "которой": true, "которых": true, "которому": true, "которым": true, "которую": true, "котором": true, "которыми": true,
	"чей": true, "чья": true, "чье": true, "чьи": true, "чьего": true, "чьей": true, "чьих": true, "чьему": true, "чьим": true, "чью": true, "чьем": true, "чьими": true,
	"каждый": true, "каждая": true, "каждое": true, "каждые": true, "каждого": true, "каждой": true, "каждых": true, "каждому": true, "каждым": true, "каждую": true, "каждом": true,
	"любой": true, "любая": true, "любое": true, "любые": true, "любого": true, "любых": true, "любому": true, "любым": true, "любую": true, "любом": true, "любыми": true,
	"всякий": true, "всякая": true, "всякое": true, "всякие": true,
	"другой": true, "другая": true, "другое": true, "другие": true, "другого": true, "других": true, "другому": true, "другим": true, "другую": true, "другом": true, "другими": true,
	"иной": true, "иная": true, "иное": true, "иные": true, "иного": true, "иных": true,
	"никто": true, "никого": true, "никому": true, "никем": true,
	"ничто": true, "ничего": true, "ничему": true, "ничем": true,
	"никакой": true, "никакая": true, "никакое": true, "никакие": true, "никакого": true, "никаких": true, "никакому": true, "никаким": true, "никакую": true, "никаком": true,
	"кто-то": true, "что-то": true, "какой-то": true, "некий": true, "некто": true, "нечто": true,

	// Prepositions.
	"в": true, "во": true, "на": true, "с": true, "со": true, "к": true, "ко": true,
	"о": true, "об": true, "обо": true, "от": true, "ото": true, "до": true, "по": true,
	"из": true, "изо": true, "у": true, "за": true, "для": true, "при": true, "про": true,
	"без": true, "безо": true, "над": true, "надо": true, "под": true, "подо": true,
	"перед": true, "передо": true, "между": true, "меж": true, "через": true, "чрез": true,
	"после": true, "вместо": true, "возле": true, "около": true, "среди": true,
	"вдоль": true, "мимо": true, "вокруг": true, "кроме": true, "благодаря": true,
	"согласно": true, "вопреки": true, "ради": true, "из-за": true, "из-под": true,

	// Conjunctions.
	"и": true, "а": true, "но": true, "да": true, "или": true, "либо": true, "ни": true,
	"однако": true, "зато": true, "причем": true, "поэтому": true, "потому": true,
	"поскольку": true, "чтобы": true, "чтоб": true, "хотя": true, "хоть": true,
	"если": true, "пока": true, "когда": true, "словно": true, "будто": true,
	"также": true, "тоже": true,

	// Particles.
	"не": true, "бы": true, "б": true, "ли": true, "ль": true, "же": true, "ж": true,
	"ну": true, "вот": true, "вон": true, "ведь": true, "даже": true, "лишь": true,
	"только": true, "именно": true, "просто": true, "прямо": true, "почти": true,
	"совсем": true, "разве": true, "неужели": true, "вряд": true, "едва": true,
	"мол": true, "дескать": true, "якобы": true, "пусть": true, "пускай": true, "вроде": true,

	// Auxiliaries, copulas, and modals.
	"быть": true, "был": true, "была": true, "было": true, "были": true,
	"буду": true, "будешь": true, "будет": true, "будем": true, "будете": true, "будут": true,
	"будь": true, "будьте": true, "есть": true, "нет": true, "нету": true,
	"нужно": true, "нужен": true, "нужна": true, "нужны": true,
	"можно": true, "нельзя": true,
	"должен": true, "должна": true, "должно": true, "должны": true,
	"могу": true, "можешь": true, "может": true, "можем": true, "можете": true, "могут": true,
	"мог": true, "могла": true, "могло": true, "могли": true,
	"стать": true, "стал": true, "стала": true, "стало": true, "стали": true, "стану": true, "станет": true,

	// General deictic, temporal, and degree adverbs.
	"там": true, "тут": true, "здесь": true, "туда": true, "сюда": true, "оттуда": true, "отсюда": true,
	"где": true, "куда": true, "откуда": true, "как": true, "так": true,
	"тогда": true, "потом": true, "теперь": true, "сейчас": true, "уже": true, "еще": true,
	"снова": true, "опять": true, "всегда": true, "никогда": true, "иногда": true,
	"дальше": true, "далее": true, "иначе": true, "очень": true, "слишком": true, "чуть": true,

	// Existing query-time conversational verbs kept for search relevance (#313).
	"давай": true, "давайте": true,
	"делай": true, "делайте": true, "делать": true,
	"сделай": true, "сделайте": true, "сделать": true,
	"скажи": true, "скажите": true,
	"говори": true, "говорите": true,
	"покажи": true, "покажите": true,
	"посмотри": true, "посмотрите": true,
	"пожалуйста": true,
}

func init() {
	for w := range russianStopWords {
		stopWords[w] = true
	}
}
