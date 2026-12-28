<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 और) के लिए तुरंत उपलब्ध लोकल मेमोरी — आपके डिस्क पर पहले से मौजूद सेशन लॉग पढ़ता है।</b><br>
एजेंट-से-एजेंट हैंडऑफ &middot; मशीनों के बीच एन्क्रिप्टेड SSH सिंक &middot; <b>0</b> LLM कॉल, <b>$0</b> API लागत &middot; लोकल इनवर्टेड इंडेक्स &middot; एक Go बाइनरी।</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | हिन्दी</p>
<!-- lang-switcher:end -->

<!-- badges:start -->
<p align="center">
  <a href="https://trendshift.io/repositories/83640" target="_blank"><img src="https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go" alt="vshulcz/deja-vu — #1 Go Repository Of The Day on Trendshift" width="250" height="55"></a>
</p>

<p align="center">
  <a href="https://github.com/vshulcz/deja-vu/actions/workflows/ci.yml"><img src="https://github.com/vshulcz/deja-vu/actions/workflows/ci.yml/badge.svg?branch=main&event=push" alt="CI"></a>
  <a href="https://app.codecov.io/gh/vshulcz/deja-vu"><img src="https://codecov.io/gh/vshulcz/deja-vu/graph/badge.svg?branch=main" alt="Coverage"></a>
  <a href="https://goreportcard.com/report/github.com/vshulcz/deja-vu"><img src="https://goreportcard.com/badge/github.com/vshulcz/deja-vu" alt="Go Report Card"></a>
  <a href="https://github.com/vshulcz/deja-vu/releases"><img src="https://img.shields.io/github/v/release/vshulcz/deja-vu" alt="Release"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License"></a>
  &middot;
  <a href="https://vshulcz.github.io/deja-vu/">वेबसाइट</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">लाइव डेमो</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">दस्तावेज़</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">बेंचमार्क</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">तुलना</a> &middot; <a href="../ARCHITECTURE.md">आर्किटेक्चर</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu पिछले सेशन इतिहास से सवाल का जवाब देते हुए"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # इंस्टॉल करें और पहचाने गए एजेंट ऑटो-वायर करें (~10 s)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Homebrew, Scoop/winget तथा Claude Code, Codex, Gemini CLI और opencode के नेटिव प्लगइन से भी उपलब्ध — देखें <a href="#install">इंस्टॉल</a>।</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # 57 कोडिंग एजेंट में शब्द और संरचनात्मक खोज
$ deja handoff --to codex              # लक्ष्य, निर्णय और बाकी काम एजेंटों के बीच सौंपें
$ deja sync ssh devbox                 # SSH के ज़रिए मशीनों के बीच एन्क्रिप्टेड सेशन और मेमोरी सिंक
$ deja restore internal/auth/jwt.go    # git commit से पहले ओवरराइट हुए बदलाव वापस पाएं
$ deja blame internal/auth/jwt.go:42   # जानें किस एजेंट सेशन ने कौन सी लाइन लिखी या बदली
```

## अवलोकन

कोडिंग एजेंट अपने ट्रांसक्रिप्ट पहले से लोकल JSONL और SQLite स्टोर (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes और बाकी समर्थित क्लाइंट्स) में सहेजते हैं। `deja` इन ट्रांसक्रिप्ट्स को बिना कॉपी किए `~/.cache/deja` में append-only इनवर्टेड इंडेक्स बनाता है और टर्मिनल TUI, CLI, MCP सर्वर तथा लाइफसाइकल hooks के जरिए उपलब्ध कराता है।

- **पहले दिन से पुराने इतिहास पर काम करता है।** किसी बैकग्राउंड कैप्चर डेमन या API कुंजी के बिना सभी [57 एजेंट्स](#supported-harnesses) के मौजूदा सेशंस में तुरंत खोजें।
- **`/compact` और कॉन्टेक्स्ट रीसेट के पार बना रहता है।** कॉम्पैक्शन शुरू होने से पहले सक्रिय काम, तय निर्णय, बदली फाइलें और जांच कमांड निकालकर अगले टर्न में सीमित रिकवरी पैकेट जोड़ता है ([विवरण](../compaction.md))।
- **क्रॉस-एजेंट हैंडऑफ (`deja handoff`)।** एक एजेंट से दूसरे एजेंट तक लक्ष्य, नियम, बदली फाइलें, पास टेस्ट और बाकी काम पहुंचाता है।
- **मशीनों के बीच एन्क्रिप्टेड SSH सिंक (`deja sync ssh`)।** एक SSH कमांड से लोकल मशीन और रिमोट डेवबॉक्स के बीच एन्क्रिप्टेड सेशन डेल्टा, पिन की गई मेमोरी और डिलीट मार्कर सिंक करता है।
- **कोड रिकवरी और स्रोत पहचान (`deja restore`, `deja blame`)।** दर्ज एडिट स्पैन, खुली फाइलें और एग्ज़िट-कोड सहित कमांड इंडेक्स करता है ताकि बिना कमिट ओवरराइट हुए बदलाव वापस मिल सकें और कमिट या लाइन को उसके मूल सेशन से जोड़ा जा सके।
- **निर्णय लाइफसाइकल और पुराना बदलाव चेतावनी।** टीम नॉलेज के विषय कार्ड `deja remember --scope team --topic <key>` से अपडेट या `deja team retract <id>` से वापस लिए जा सकते हैं; सेशन के बाद संबंधित फाइल बदल जाने पर खोज चेतावनी देती है।
- **Git के माध्यम से टीम मेमोरी।** `deja remember --scope team` रेडैक्ट किए गए निर्णय और गलत रास्ते अलग टीम Git रेपो में सहेजता है बिना प्रोजेक्ट कोड में फाइलें जोड़े ([विवरण](#team-memory))।
- **इंक्रीमेंटल इंडेक्सिंग और सीक्रेट मास्किंग।** append-only `records.bin`, टोकन-बकेट ओवरले और वॉटरमार्क वाला `manifest.gob` दोहराई जांच को ~50 ms और मल्टी-GB स्टोर पर इंडेक्स आकार ~4% रखते हैं; ज्ञात सीक्रेट्स इंडेक्स करते समय छिपा दिए जाते हैं ([आर्किटेक्चर](../ARCHITECTURE.md), [गोपनीयता](#privacy))।

<!-- compare:start -->
### तुलना

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| टूल | मौजूदा इतिहास (पहले दिन) | LLM / कुंजी आवश्यक | MCP स्कीमा लागत / टर्न | 19,195 सत्र बिल्ड | रनटाइम फ़ुटप्रिंट |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **हाँ** — 57 एजेंट (`36/100` hit@5) | **नहीं** (`$0`) | **477 टोकन** (1 टूल) | **13.6 s** (`97 ms` p50) | **18.6 MB** Go बाइनरी, कोई डेमन नहीं |
| [claude-mem](https://github.com/thedotmack/claude-mem) | नहीं — खाली शुरू होता है (`0/100`) | हाँ (मॉडल ऑब्ज़र्वर) | 2,307 टोकन (15 टूल) | — (केवल आगे की रिकॉर्डिंग) | Bun वर्कर + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | `mine` द्वारा (`20/100` hit@5) | लोकल एम्बेडिंग्स | 8,183 टोकन (45 टूल) | ≈3 h (`2.6 s` p50) | 312 MB + 168 MB मॉडल + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Claude JSONL आयात (`34/100`) | वैकल्पिक (कुंजी-रहित BM25) | 745 टोकन (7 टूल) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB इंजन, 4 पोर्ट |
| [Mem0](https://github.com/mem0ai/mem0) | नहीं — केवल आगे रिकॉर्ड करता है | हाँ (`gpt-5-mini` / API) | होस्टेड / Docker / SDK | — (केवल आगे की रिकॉर्डिंग) | क्लाउड API या Docker सर्वर |

<sub>हर ड्राइवर, कॉर्पस और `tools/list` टोकन काउंटर (`tiktoken o200k_base`) इसी रेपो में है — [डे-ज़ीरो बेंचमार्क](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [पूरी तुलना](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval व LoCoMo परिणाम](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)।</sub>
<!-- compare:end -->

## इंटरैक्टिव खोज

बिना किसी तर्क के `deja` चलाने पर टर्मिनल खोज खुलती है, जिसमें बिना कमिट बदलावों से जुड़े सेशन सबसे ऊपर दिखते हैं।

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="इंटरैक्टिव टर्मिनल खोज और क्रॉस-एजेंट हैंडऑफ"></p>

- **नेविगेट करें:** `↑↓` सेशन चुनता है, `↵` मिलान पर खोलता है, `/` ट्रांसक्रिप्ट के अंदर खोजता है, `]` / `[` टर्न बदलता है, `^s` प्रासंगिकता/तारीख क्रम बदलता है (`deja search --sort date`)।
- **फ़िल्टर करें:** एजेंट (`codex:`), समय (`today`, `yesterday`, `week`, `month`) या प्रोजेक्ट (`in:<प्रोजेक्ट>`) से सीमित करें।
- **कार्रवाई करें:** `r` मूल एजेंट में फिर खोलता है; `o` दूसरे एजेंट को सौंपता है; `tab` वर्तमान प्रोजेक्ट, सभी प्रोजेक्ट्स और **Deleted** (मूल टूल से हटने के बाद भी इंडेक्स में बचे सेशन) में बदलता है (`R` पुनर्स्थापित, `D` हटाएं, `?` शॉर्टकट दिखाएं)।

<a id="install"></a>

## इंस्टॉलेशन

`install.sh` बाइनरी को `~/.local/bin` में रखता है; `deja install --auto` पहचाने गए एजेंट्स में MCP और hooks जोड़ता है और पहला इंडेक्स (~10 सेकंड) बना देता है।

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="पहली बार इंडेक्स सारांश और उदाहरण क्वेरी"></p>

<details>
<summary><b>पैकेज मैनेजर, Windows (Scoop / winget), नेटिव प्लगइन और केवल बाइनरी उपयोग</b></summary>

अन्य तरीके: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest`, या बिना इंस्टॉल किए `npx @vshulcz/deja-vu "query"` चलाएं। डेस्कटॉप MCP क्लाइंट [नवीनतम रिलीज़](https://github.com/vshulcz/deja-vu/releases/latest) से साइन किया हुआ `.mcpb` बंडल खोल सकते हैं।

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen और OpenClaw अपने नेटिव प्लगइन मार्केटप्लेस भी समर्थित करते हैं (Cursor के लिए [`cursor-plugin/`](../../cursor-plugin/) और Antigravity के लिए [`antigravity-plugin/`](../../antigravity-plugin/) सहित; Copilot CLI बंडल से केवल skill इंस्टॉल करता है — hooks और MCP के लिए `deja install copilot-auto` चलाएं):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` केवल macOS और Linux के लिए है और Windows पर `unsupported OS` कहकर रुक जाता है। Windows पर Scoop या winget से इंस्टॉल करें, या [नवीनतम रिलीज़](https://github.com/vshulcz/deja-vu/releases/latest) से `deja-vu_<version>_windows_amd64.zip` को अनज़िप करके `PATH` में रखें:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

अकेली बाइनरी बिना किसी वायरिंग के इंडेक्सिंग, खोज, `show`, `ctx` और `blame` पूरी तरह चलाती है; MCP और hooks जोड़ने के लिए `deja install` चलाना वैकल्पिक (`optional`) है। सेटअप के बिना `deja doctor` पहचाने गए MCP लक्ष्यों को `config missing` या `not-wired` दिखाता है। `deja install` MCP के बजाय CLI skills उपयोग करने वाले एजेंट्स के लिए `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)) लिखता है। `deja install --all` सेशन-स्टार्ट hooks के बिना MCP जोड़ता है; विवरण के लिए [एजेंट गाइड](https://vshulcz.github.io/deja-vu/guide/agents.html)।

</details>

<details>
<summary>उपयोगकर्ता-स्तरीय निर्देश फाइलें कहां लिखी जाती हैं</summary>

`install` पहचाने गए एजेंट्स के लिए उपयोगकर्ता-स्तरीय निर्देश भी लिखता है: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode और Junie को अपनी-अपनी नियम फाइल मिलती है (या `XDG_CONFIG_HOME` के अंतर्गत)। दोबारा चलाने पर केवल skill या deja ब्लॉक अपडेट होता है, आपकी लिखी लाइनें सुरक्षित रहती हैं। इसे छोड़ने के लिए `deja install --all --no-guidance` उपयोग करें; Grok Build, Devin CLI और Ante `~/.agents/skills` की साझा skill पढ़ते हैं (साथ में `~/.grok/GROK.md` उसी नाम के कम्युनिटी CLI के लिए है)। Cursor में एक वैश्विक निर्देश फाइल न होने के कारण उसे `~/.agents/skills` मिलता है जिसे जरूरत पड़ने पर पढ़ा जाता है। Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio और Reasonix को skill मिलती है, MiniMax Code प्लगइन पैकेज में आता है और Kiro को अपने इंस्टॉल टारगेट से skill और steering फाइल मिलती है।

</details>

<a id="team-memory"></a>

## टीम मेमोरी

प्रोजेक्ट सोर्स ट्री में अतिरिक्त फाइलें जोड़े बिना समर्पित टीम Git रिपॉज़िटरी के जरिए जांचे हुए प्रोजेक्ट निर्णय, गलत रास्ते और हैंडऑफ साझा करने के लिए:

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

टीम के साथी किसी भी Git होस्ट या bare रिमोट पर `deja team join <git-url>` से जुड़ते हैं। लिखते समय प्रविष्टियां साफ की जाती हैं (सीक्रेट, लोकल होम पथ और निजी होस्ट हटाए या रोके जाते हैं), प्रति-सदस्य शार्ड JSONL में सहेजी जाती हैं और ट्रस्ट स्तर व Git blob हैश जांच के साथ लोड होती हैं। देखें [कमांड गाइड](https://vshulcz.github.io/deja-vu/guide/commands.html)।

GitHub Actions में अलग इंस्टॉल चरण के बिना सीधे चलता है:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## गोपनीयता

इंडेक्सिंग और खोज पूरी तरह लोकल चलते हैं, कोई रिमोट अनुमान कॉल नहीं होती। नेटवर्क अनुरोध केवल तभी जाते हैं जब आप स्पष्ट रूप से `deja update`, `deja sync ssh`, `deja doctor` संस्करण जांच, कॉन्फ़िगर किए गए `deja embed` एंडपॉइंट या दैनिक अपडेट जांच चलाते हैं (`DEJA_OFFLINE=1` या `DEJA_NO_UPDATE_NOTICE=1` इसे बंद करते हैं)।

ज्ञात क्रेडेंशियल पैटर्न (क्लाउड/प्रोवाइडर कुंजियां, Bearer टोकन, JWT, PEM/PGP ब्लॉक, URL क्रेडेंशियल, CLI पासवर्ड फ्लैग, उच्च-एंट्रॉपी मान) इंडेक्सिंग के दौरान `[redacted:<kind>]` से बदल दिए जाते हैं जबकि आसपास का संदर्भ खोजने योग्य रहता है। `deja secrets [--scrub]` मूल ट्रांसक्रिप्ट्स में सीक्रेट्स की जांच कर वैकल्पिक सफाई (बैकअप सहित) करता है। `deja forget` रीबिल्ड के बाद भी सेशंस को बाहर रखता है; `~/.config/deja/exclude` प्रोजेक्ट या पूरे एजेंट (`harness:opencode`) को फ़िल्टर करता है। देखें [सुरक्षा मॉडल](../SECURITY-MODEL.md)।

## CLI और MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| कमांड | काम |
| --- | --- |
| `deja <query>` | सभी स्टोर में बहु-शब्द AND और सटीक वाक्यांश खोज, शब्द-रूप/समीपवर्ती मिलान सहित (`code` से `opencode` मिलता है)। `--sort date`, `--harness`, `--project`, `--since`, `--role` समर्थित। |
| `deja` | इंटरैक्टिव TUI खोज खोलता है। |
| `deja handoff [id]` | सक्रिय कार्य का स्टॉप-पॉइंट (`handoff`) या क्रॉस-एजेंट हैंडऑफ पैकेट बनाता है (`--to <harness>`, `--all`)। |
| `deja blame <path>[:line\|rev\|range]` | फाइल से जुड़े सेशन दिखाता है, Git + एडिट स्पैन से लाइन का स्रोत बताता है (`--attribution`, `--json`), या कमिट का मूल सेशन खोजता है। |
| `deja review [rev\|range]` | वर्किंग diff या कमिट रेंज में बदली फाइलों के पुराने सेशन और चुने हुए नोट्स दिखाता है। |
| `deja how <tool>` | इस वातावरण में पहले चले असली कमांड और फ्लैग दिखाता है। |
| `deja fix <error>` | उसी त्रुटि संदेश के बाद सफल रहे सुधार कमांड दिखाता है (कभी विनाशकारी नहीं)। |
| `deja team <subcommand>` | Git आधारित साझा टीम मेमोरी (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`)। |

<details>
<summary>सेशन निरीक्षण, नोट्स, सिंक और जांच कमांड</summary>

| कमांड | काम |
| --- | --- |
| `deja ctx <query>` | प्रॉम्प्ट में जोड़ने के लिए बदले हुए कोड अंशों वाला Markdown सार। |
| `deja recall <words>` | MCP `recall` मोड जैसा ही सीमित ~4 KB स्निपेट पेज (`DEJA_RECALL_GLOBAL=1` मौजूदा प्रोजेक्ट प्राथमिकता बंद करता है)। |
| `deja orient` | हाल के कमांड, संबंधित फाइलें और बार-बार आने वाली त्रुटियाँ दिखाता है। पिछले सात दिनों की जानकारी सेशन के संदर्भों के साथ देखने के लिए `--since 7d --json` का उपयोग करें। |
| `deja resume <id>` | सेशन को मूल एजेंट में दोबारा खोलता है (`--app` Codex डेस्कटॉप खोलता है)। |
| `deja restore <path>` | कमिट से पहले ओवरराइट हुआ `old_string` बिना फाइल अपने आप बदले वापस लाता है। |
| `deja remember "<fact>"` | स्थायी लोकल नोट या टीम मेमोरी कार्ड सहेजता है (`--scope`, `--kind`, `--topic`, `--tag`, `--project`)। |
| `deja sync export\|import\|ssh` | मशीनों के बीच वॉटरमार्क-आधारित, idempotent और append-only सिंक। |
| `deja stats` | स्टोर आंकड़े और इंडेक्स स्थिति दिखाता है। |
| `deja secrets [--scrub]` | मूल ट्रांसक्रिप्ट्स में संदिग्ध सीक्रेट पैटर्न दिखाता या साफ करता है। |
| `deja rules [sync\|candidates]` | `~/.config/deja/rules.md` से स्थायी नियम सिंक करता है या सुधार टर्न दिखाता है। |
| `deja doctor [--sources\|--secrets\|--json]` | डेटा रखरखाव, हटे सेशन, रिकवर योग्य एडिट और hook/MCP वायरिंग जांचता है। |
| `deja doctor [--deep]` / `deja mcp` | स्टोर संगति जांचता है और stdio (`--http` से Streamable HTTP) MCP सर्वर चलाता है। |

</details>

संदर्भ: [CLI कमांड](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON स्कीमा](../json-output.md)।

### MCP टूल्स

`deja mcp` केवल **एक ही टूल** `deja` पंजीकृत करता है जो `mode` द्वारा रूट होता है (प्रति टर्न 477 स्कीमा टोकन; पिछले छह टूल नाम `tools/call` पर समर्थित रहते हैं)। `deja mcp --context-search`, Qwen Code External Context MCP Profile v1 के लिए एकल `context_search` टूल देता है ([विवरण](../registry/qwen.md))।

<details>
<summary>टूल स्कीमा और मोड्स</summary>

| टूल | तर्क | आउटपुट |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | मोड के अनुसार आकार-सीमित पेलोड। |

| मोड | `q` | अन्य तर्क | आउटपुट |
| --- | --- | --- | --- |
| `recall` | 1–3 सटीक शब्द (पाथ, एरर, फ्लैग, सिम्बल) | `harness?`, `scope?`, `limit?`, `offset?` | अधिकतम ~4 KB के संक्षिप्त अंश। |
| `context` | खोज शब्द या सेशन आईडी | `harness?` | बदले हुए कोड अंशों सहित सीमित लंबाई का सार। |
| `show` | सटीक सेशन आईडी | `harness` (अनिवार्य), `role?` (`user` / `assistant`), `offset?`, `limit?` | [अनुक्रमित संवाद](../INTEGRATING.md#reading-a-session-over-mcp)। `next_offset` का मान `null` होने तक उसे `offset` में दें। |
| `blame` | फाइल पथ (`:line`), कमिट या `rev..rev` रेंज | `harness?`, `project?`, `scope?`, `since?`, `limit?`, `all?` | फाइल से जुड़े सेशन, लाइन या कमिट स्रोत। |
| `fix` | सटीक एरर स्ट्रिंग | `scope?`, `limit?` | उसी त्रुटि के बाद सफल कमांड। |
| `how` | कमांड या टूल नाम (जैसे `go test`) | `project?`, `scope?`, `limit?` | इस मशीन पर देखे गए कॉल और फ्लैग। |
| `orient` | खाली या प्रोजेक्ट विषय | `project?`, `scope?`, `since?`, `limit?` | प्रोजेक्ट में अक्सर चलाए जाने वाले कमांड, सक्रिय फाइलें और बार-बार आने वाली त्रुटियाँ। |
| `remember` | तथ्य या निर्णय | `project?`, `scope?`, `kind?`, `topic?`, `body?`, `tags?` | स्थायी लोकल नोट या टीम मेमोरी कार्ड सहेजता है। |
| `handoff` | सेशन ID, क्लाइंट नाम या सक्रिय बिंदु के लिए खाली | `harness?`, `project?`, `scope?` | संरचित कार्य पैकेट या सक्रिय स्टॉप-पॉइंट। |
| `review` | वर्किंग ट्री, डिफ या रिविज़न | `harness?`, `project?`, `scope?`, `limit?` | बदली हुई फाइलों से जुड़े पिछले सेशन और नोट्स। |

</details>

<a id="supported-harnesses"></a>

## समर्थित एजेंट्स

सभी 57 समर्थित कोडिंग एजेंट्स एक ही इंडेक्स, CLI और MCP सर्वर साझा करते हैं (`DEJA_*_ROOT` और अपस्ट्रीम एनवायरनमेंट वेरिएबल्स माने जाते हैं; [सेशन फॉर्मेट रजिस्ट्री](https://vshulcz.github.io/deja-vu/registry/README.html))। TRAE IDE अपने चैट डेटाबेस को एन्क्रिप्ट करता है, इसलिए `deja install trae-ide` बिना ट्रांसक्रिप्ट पढ़े MCP और skills सेटअप करता है (IDE में चालू करने पर `trae-ide-auto` hooks भी जोड़ता है)।

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>हर एजेंट क्या सपोर्ट करता है</summary>

| एजेंट | MCP रीकॉल | ऑटो-रीकॉल | Skill | कमांड | रीज़्यूम | हैंडऑफ़ | आवश्यकता |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | पेस्ट | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | पेस्ट | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | पेस्ट | — |
| CodeBuddy Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| CodeWhale | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Codex CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Command Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Continue | ✅ | ⚠ | ✅ | ✅ | ✅ | ✅ | — |
| Copilot CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| VS Code Copilot Chat | ✅ | ✅ | ✅ | ✅ | ✕ | ✅ | — |
| Crush | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Cursor | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (IDE chats, CLI tool output) |
| DeepSeek Harness | ✅ | ✅ | ✅ | ✅ | ✕ | ✅ | zstd |
| Devin CLI | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | sqlite3 |
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | पेस्ट | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | पेस्ट | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | पेस्ट | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | पेस्ट | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | पेस्ट | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | पेस्ट | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | पेस्ट | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | पेस्ट | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | पेस्ट | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | पेस्ट | sqlite3 |

✅ काम करता है &middot; — संभव, अभी बना नहीं &middot; ✕ एजेंट में सुविधा नहीं &middot; ⚠ अपस्ट्रीम प्रतीक्षारत &middot; ? जांचा नहीं

</details>
<!-- matrix:end -->

<details>
<summary><h3>अलग पैकेज वाले एजेंट्स</h3></summary>

`deja install --auto` सभी इंटीग्रेशन जोड़ देता है। अपने पसंदीदा इकोसिस्टम पैकेज मैनेजर से इंस्टॉल करने के लिए अलग पैकेज उपलब्ध हैं जो बिना दोहराव के साथ काम करते हैं:

<!-- packages:start -->
| एजेंट / क्लाइंट | पैकेज | इंस्टॉल |
| --- | --- | --- |
| opencode | npm `opencode-deja` | `opencode plugin add opencode-deja` |
| DeepSeek Harness | npm `dsh-deja` | `dsh plugin --profile web add dsh-deja` |
| Zed | `deja-context-server` | Zed → Extensions → deja |
| Kimi Code | plugin `deja` | `/plugins install https://github.com/vshulcz/deja-vu` |
| Gemini CLI | extension `@vshulcz/deja` | `gemini extensions install https://github.com/vshulcz/deja-vu` |
| Antigravity | plugin `deja-vu` ([`antigravity-plugin/`](../../antigravity-plugin/)) | `agy plugin install deja-vu` |
| Codex CLI | plugin `deja-vu` | `codex plugin marketplace add https://github.com/vshulcz/deja-vu` then `codex plugin add deja-vu@deja-vu` |
| Grok Build | plugin `deja` | `grok plugin marketplace add vshulcz/deja-vu` then `grok plugin install deja` |
| OpenClaw | ClawHub &amp; npm `@vshulcz/openclaw-deja` | `openclaw plugins install clawhub:@vshulcz/openclaw-deja` |
| pi (and omp) | npm `@vshulcz/pi-deja` | `pi install npm:@vshulcz/pi-deja` |
| Hermes | memory provider `deja-memory` | `hermes plugins install vshulcz/deja-vu/extensions/hermes` |
| Magpie | npm `@vshulcz/magpie-deja` | `magpie plugin add @vshulcz/magpie-deja` |
| Orca | v2 `trusted-worker` plugin `deja` | `Orca → Plugins → extensions/orca` |
| CodeWhale | bundle `deja-vu` | `/plugin install extensions/codewhale` |
| VS Code / Cursor / Windsurf | status extension `vshulcz.deja-status` | `code --install-extension vshulcz.deja-status` |
| JetBrains IDEs | [JetBrains Marketplace](https://plugins.jetbrains.com/plugin/35998-deja-vu-cross-agent-ai-session-memory) | `idea installPlugins com.github.vshulcz.deja-vu` |
| Neovim | `lazy.nvim` &amp; CodeCompanion ([`extensions/nvim/`](../../extensions/nvim/)) | `{ "vshulcz/deja-vu", opts = {} }` |
| tmux | TPM popup &amp; status (`deja.tmux`) | `set -g @plugin 'vshulcz/deja-vu'` |
| Raycast | [Raycast Store](https://www.raycast.com/vshulcz/deja-vu) | `open raycast://extensions/vshulcz/deja-vu` |
| Spec Kit | Spec Kit extension | `specify extension add deja-vu --from https://github.com/vshulcz/deja-vu/releases/latest/download/deja-spec-kit.zip` |
| CC Switch | 1-click import (`ccswitch://`) | [Add MCP to CC Switch](ccswitch://v1/import?resource=mcp&apps=claude,codex,gemini,opencode&config=eyJtY3BTZXJ2ZXJzIjp7ImRlamEiOnsiY29tbWFuZCI6Im5weCIsImFyZ3MiOlsiLXkiLCJAdnNodWxjei9kZWphLXZ1Iiwic2VydmUiXX19fQ==) |
<!-- packages:end -->

**OpenClaw के लिए वैकल्पिक प्रति-टर्न recall.** OpenClaw 2026.8.1 और बाद के संस्करणों में प्लगइन के `before_prompt_build` hook के लिए `hooks.allowConversationAccess` ज़रूरी है। यह अनुमति deja को मौजूदा prompt को उसके लोकल session index से मिलाने और मॉडल को प्रासंगिक इतिहास देने देती है। Session-start recall इस अनुमति के बिना भी काम करता है। चालू करने के लिए चलाएँ

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

स्टैंडअलोन एजेंट skills (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) इंस्टॉल की गई `deja` बाइनरी का उपयोग करती हैं।

</details>

## सिमैंटिक रिकॉल (वैकल्पिक)

BM25 के ऊपर हाइब्रिड वेक्टर री-रैंकिंग सक्षम करने के लिए `deja embed` में `DEJA_EMBED_URL` को लोकल Ollama, LM Studio या OpenAI-संगत एम्बेडिंग एंडपॉइंट पर सेट करें। एंडपॉइंट कॉन्फ़िगर न होने या अनुपलब्ध होने पर भी शब्द-आधारित खोज और MCP रिकॉल सामान्य चलते हैं।

<details>
<summary>एंडपॉइंट वेरिएबल्स, प्रिफिक्स और साइडकार स्टोरेज</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

यदि `DEJA_EMBED_URL` सेट नहीं है, तो `DEJA_EMBED_OFF=1` या `DEJA_EMBED_URL=off` न होने पर `deja embed` `localhost:11434` और `localhost:1234` की जांच करता है। कस्टम ऑथ एंडपॉइंट्स के लिए `DEJA_EMBED_KEY` उपयोग करें (`OPENAI_API_KEY` केवल `https://api.openai.com` को भेजी जाती है)। क्वेरी/पैसेज प्रिफिक्स वाले मॉडल `DEJA_EMBED_QUERY_PREFIX` और `DEJA_EMBED_PASSAGE_PREFIX` स्वीकार करते हैं।

वेक्टर `index.db` के बगल में `.vectors.bin` में रहते हैं। 1,024-आयामी float32 एम्बेडिंग्स प्रति 1k संदेश लगभग 4 MB लेते हैं। केवल ~2k अक्षरों तक ट्रिम और रेडैक्ट किया हुआ टेक्स्ट ही भेजा जाता है।

</details>

## बेंचमार्क

88.9% hit@1 (470 साफ किए LongMemEval-S प्रश्न), `88.2% hit@1` और `97.2% R@5` (500 पूर्ण प्रश्न), LoCoMo पर `71.9% hit@1`, दोहराए जाने वाले रिपॉज़िटरी कार्यों में `58%` कम टोकन और `0.7–0.8 ms` इन-प्रोसेस खोज (`go run ./scripts/bench recall`)। दोहराने योग्य स्क्रिप्ट रिपॉज़िटरी में शामिल हैं ([बेंचमार्क गाइड](https://vshulcz.github.io/deja-vu/guide/benchmarks.html))।

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">रीकॉल<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>सभी 500 प्रश्न</sub></td>
<td align="center" width="33%">टोकन लागत<br>दोहराए गए कार्यों पर <b>58% कम टोकन</b><br><sub>53,558 बनाम 126,222 · 477 स्कीमा टोकन/टर्न · 0 LLM कॉल</sub></td>
<td align="center" width="33%">गति<br>19,195 सत्रों को इंडेक्स करने में <b>13.6 s</b><br><sub>इन-प्रोसेस 0.7–0.8 ms · 26 ms पहला उत्तर · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100-क्वेरी द्विभाषी रैंकिंग रिग्रेशन गेट
go run ./scripts/bench context    # 30 निश्चित टास्क चेन और नकारात्मक नियंत्रण
go run ./scripts/bench block      # कॉम्पैक्शन और सेशन स्टार्ट सर्वाइवल दर
go run ./scripts/bench prompt     # प्रति-प्रॉम्प्ट ट्रिगर सटीकता और झूठे अलार्म
go run ./scripts/bench ingest     # अपेंड, रीराइट और रीनेम लागत
go run ./scripts/bench read       # SQLite रीडर स्केलिंग बेंचमार्क
```

<details>
<summary>मापे गए आंकड़े और आर्किटेक्चर तुलना</summary>

- **LongMemEval-S / LoCoMo:** [`docs/benchmarks/`](../benchmarks/) के JSON आउटपुट दिखाते हैं: `88.9% hit@1` (470 प्रश्न), `88.2% hit@1` / `97.2% R@5` (500 प्रश्न) और LoCoMo `71.9% hit@1`।
- **टोकन लागत (`Bench` A/B):** बिना मेमोरी 126,222 टोकन बनाम 53,558 (**`58%` कम टोकन**); 11 वैकल्पिक रन में 103,443 बनाम 52,815 (**`~49%` कम टोकन**)।
- **वास्तविक स्टोर लेटेंसी (2,419–2,754 सेशन, 179k–358k संदेश, 1.9–5.7 GB):** 0.7–0.8 ms इन-प्रोसेस माध्यिका (LongMemEval-S पर ~15 ms), फ्रेशनेस जांच सहित CLI एंड-टू-एंड `~0.2–0.25 s`, बदलाव न होने पर `~50 ms`, मूल आकार का लगभग `4%` इंडेक्स (5.7 GB पर 232 MB; 19k सेशन पर संपीड़ित 185 MB)।

| मॉडल | इंस्टॉल से पहले का इतिहास | कैप्चर चरण | रनटाइम निर्भरता | फाइल रिकवरी |
| --- | --- | --- | --- | --- |
| **deja-vu** (ट्रांसक्रिप्ट इंडेक्स) | 57 एजेंट्स के पूर्ण स्टोर | कोई नहीं | एक Go बाइनरी | `deja restore <path>` |
| फॉरवर्ड-रिकॉर्डिंग MCP सर्वर | खाली शुरू होते हैं | स्पष्ट लेखन / ऑब्जर्वर hooks | बैकग्राउंड वर्कर / LLM कॉल | नहीं |
| कच्चा ट्रांसक्रिप्ट grep | पूर्ण लॉग | कोई नहीं | मैन्युअल खोज, अधिक शोर | नहीं |

विवरण के लिए [तुलना पद्धति](https://vshulcz.github.io/deja-vu/guide/compare.html)।

</details>

## कॉन्फ़िगरेशन और अक्सर पूछे जाने वाले सवाल

<details>
<summary><b>~/.config/deja के अंतर्गत कॉन्फ़िगरेशन फाइलें</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`): स्रोत के अनुसार सक्रियण (`search`/`mcp`/`auto` के लिए `local`/`imported`), `ignore` पाथ ग्लोब, `auto_index`, `search_only`।
- `exclude`: प्रति पंक्ति प्रोजेक्ट नाम, पाथ पैटर्न या `harness:<name>` (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`)।
- `projects`: एकाधिक वर्क-ट्री को एक प्रोजेक्ट में जोड़ने के लिए `<path> = <name>` मैपिंग।
- `rules.md`: `deja rules sync` से इंस्टॉल नियम फाइलों में सिंक होने वाले स्थायी नियम।
- Hook दायरा: `DEJA_RECALL=safe` (डिफ़ॉल्ट, 2 KB / 3 सेशन सीमा), `aggressive` (4 KB / 6 सेशन) या `off`।

</details>

<details>
<summary><b>मल्टी-चेकआउट प्रोजेक्ट और पूर्ण अनइंस्टॉल</b></summary>

`~/.config/deja/projects` में चेकआउट जोड़ें (`~/work/repo = work`) और `deja index --rebuild` चलाएं। सभी स्टेट और इंस्टॉल किए hooks हटाने के लिए:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## दस्तावेज़

- [शुरुआत करें](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [आर्किटेक्चर](../ARCHITECTURE.md) · [CLI और कॉन्फ़िगरेशन संदर्भ](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [कॉम्पैक्शन रिकवरी](../compaction.md) · [सुरक्षा मॉडल](../SECURITY-MODEL.md) · [सेशन फॉर्मेट रजिस्ट्री](https://vshulcz.github.io/deja-vu/registry/README.html)
- [सेशन कहां सहेजे जाते हैं](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [बेंचमार्क](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## योगदान और सहायता

PR से पहले `make build test lint` चलाएं; देखें [CONTRIBUTING.md](../../CONTRIBUTING.md) और [ROADMAP.md](../../ROADMAP.md)। नए पार्सर [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers) से शुरू करें।

बग [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) पर दर्ज करें और सुरक्षा खामियां [SECURITY.md](../../SECURITY.md) के अनुसार भेजें।

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
