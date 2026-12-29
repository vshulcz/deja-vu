package query

// Russian function words shared by prompt recall and explicit search.
var russianFunctionWords = map[string]bool{
	"без": true, "будет": true, "был": true, "была": true, "были": true, "было": true,
	"быть": true, "в": true, "вам": true, "вами": true, "вас": true, "ваш": true,
	"ваша": true, "ваше": true, "вашего": true, "вашей": true, "ваши": true, "вашим": true,
	"ваших": true, "ведь": true, "во": true, "вот": true, "все": true, "всего": true,
	"всей": true, "всем": true, "всеми": true, "всех": true, "вся": true, "всё": true,
	"вы": true, "где": true, "даже": true, "дальше": true, "для": true, "до": true,
	"его": true, "ее": true, "если": true, "есть": true, "еще": true, "ещё": true,
	"её": true, "же": true, "за": true, "зачем": true, "здесь": true, "и": true,
	"из": true, "или": true, "иначе": true, "их": true, "к": true, "как": true,
	"какая": true, "какие": true, "каким": true, "какими": true, "каких": true, "какого": true,
	"какой": true, "какую": true, "ко": true, "когда": true, "кого": true, "кому": true,
	"которая": true, "которого": true, "которое": true, "которой": true, "котором": true, "которую": true,
	"которые": true, "который": true, "которым": true, "которыми": true, "которых": true, "куда": true,
	"либо": true, "лишь": true, "меня": true, "мне": true, "мной": true, "мое": true,
	"моего": true, "моей": true, "может": true, "можешь": true, "можно": true, "мои": true,
	"моим": true, "моими": true, "моих": true, "мой": true, "мою": true, "моя": true,
	"моё": true, "мы": true, "на": true, "над": true, "надо": true, "нам": true,
	"нами": true, "нас": true, "наш": true, "наша": true, "наше": true, "нашего": true,
	"нашей": true, "нашему": true, "наши": true, "нашим": true, "нашими": true, "наших": true,
	"не": true, "нее": true, "ней": true, "нельзя": true, "нему": true, "нет": true,
	"неё": true, "ним": true, "ними": true, "них": true, "ничего": true, "но": true,
	"ну": true, "нужно": true, "о": true, "об": true, "оба": true, "обо": true,
	"однако": true, "он": true, "она": true, "они": true, "оно": true, "опять": true,
	"от": true, "оттуда": true, "очень": true, "перед": true, "по": true, "под": true,
	"пока": true, "потом": true, "потому": true, "почему": true, "прямо": true, "поэтому": true, "при": true,
	"про": true, "просто": true, "с": true, "сам": true, "сама": true, "сами": true,
	"само": true, "свое": true, "своего": true, "своему": true, "свои": true, "своим": true,
	"своими": true, "своих": true, "свой": true, "свою": true, "своя": true, "своё": true,
	"себе": true, "себя": true, "сейчас": true, "снова": true, "со": true, "собой": true,
	"сюда": true, "та": true, "так": true, "такая": true, "также": true, "такие": true,
	"таким": true, "таких": true, "такого": true, "такое": true, "такой": true, "такую": true,
	"там": true, "твоего": true, "твоей": true, "твои": true, "твоих": true, "твой": true,
	"твоя": true, "те": true, "тебе": true, "тебя": true, "тем": true, "теперь": true,
	"тех": true, "тобой": true, "того": true, "тоже": true, "той": true, "только": true,
	"том": true, "тому": true, "тот": true, "тут": true, "ты": true, "у": true,
	"уже": true, "хотя": true, "чего": true, "чем": true, "чему": true, "через": true,
	"что": true, "чтоб": true, "чтобы": true, "чём": true, "эта": true, "эти": true,
	"этим": true, "этими": true, "этих": true, "это": true, "этого": true, "этой": true, "этом": true,
	"этому": true, "этот": true, "эту": true, "я": true,
}

// Russian words that open or soften a request without naming a subject.
// Imperative forms are listed with their polite plural; matching whole words
// keeps nouns derived from the same roots searchable.
var russianDiscourseWords = map[string]bool{
	"вообще": true, "гляди": true, "глядите": true, "глянь": true, "гляньте": true, "говори": true,
	"говорите": true, "давай": true, "давайте": true, "делай": true, "делайте": true, "делать": true,
	"думаю": true, "имеет": true, "кажется": true, "кстати": true, "напомни": true, "напомните": true,
	"объясни": true, "объясните": true, "ответь": true, "ответьте": true, "погоди": true, "погодите": true,
	"подожди": true, "подождите": true, "подскажи": true, "подскажите": true, "пожалуйста": true, "покажи": true,
	"покажите": true, "показать": true, "помнишь": true, "помню": true, "понимаешь": true, "понимаю": true,
	"послушай": true, "послушайте": true, "посмотреть": true, "посмотри": true, "посмотрите": true, "продолжай": true,
	"продолжайте": true, "продолжи": true, "продолжите": true, "расскажи": true, "расскажите": true, "сделай": true,
	"сделайте": true, "сделать": true, "скажи": true, "скажите": true, "слушай": true, "слушайте": true,
	"смотри": true, "смотрите": true, "смысл": true, "спасибо": true, "честно": true,
}

func init() {
	for _, list := range []map[string]bool{russianFunctionWords, russianDiscourseWords} {
		for w := range list {
			stopWords[w] = true
		}
	}
}
