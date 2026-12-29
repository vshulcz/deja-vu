<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 araç daha) için anında yerel bellek — diskinizde zaten duran oturum kayıtlarını okur.</b><br>
Araçlar arası devir &middot; makineler arası şifreli SSH eşitleme &middot; <b>0</b> LLM çağrısı, <b>$0</b> API maliyeti &middot; yerel ters dizin &middot; tek Go ikilisi.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | Türkçe | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">Web sitesi</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">Canlı demo</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">Belgeler</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">Kıyaslamalar</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">Karşılaştırma</a> &middot; <a href="../ARCHITECTURE.md">Mimari</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu geçmiş oturum kaydından soru yanıtlarken"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # kur ve algılanan ajanları bağla (~10 sn)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Homebrew, Scoop/winget ve Claude Code, Codex, Gemini CLI ile opencode için yerel eklentilerle de kurulabilir — bkz. <a href="#install">Kurulum</a>.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # 57 kodlama aracı arasında sözcüksel ve yapısal arama
$ deja handoff --to codex              # hedefi, kararları ve açık işi araçlar arasında devret
$ deja sync ssh devbox                 # şifreli oturumları ve belleği makineler arasında SSH ile eşitle
$ deja restore internal/auth/jwt.go    # git commit öncesi üzerine yazılan düzenlemeleri kurtar
$ deja blame internal/auth/jwt.go:42   # bir satırı hangi ajan oturumunun yazdığını bul
```

## Genel bakış

Kodlama ajanları oturum kayıtlarını zaten yerel JSONL ve SQLite depolarında saklar (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes ve diğer tüm desteklenen araçlar). `deja` bu kayıtları yerinde tarayarak `~/.cache/deja` altında yalnızca eklemeli bir ters dizine yazar ve terminal TUI, CLI, MCP sunucusu ile yaşam döngüsü hook'ları üzerinden sunar.

- **İlk günden geriye dönük çalışır.** Arka plan yakalama servisi veya API anahtarı olmadan tüm [57 aracın](#supported-harnesses) mevcut kayıtlarında anında arama yapın.
- **`/compact` ve bağlam sıfırlamalarını atlatır.** Sıkıştırma başlamadan önce aktif işi, alınan kararları, değiştirilen dosyaları ve doğrulama komutlarını çıkarır; sonraki turda sınırlı bir kurtarma paketi enjekte eder ([ayrıntılar](../compaction.md)).
- **Araçlar arası devir (`deja handoff`).** Hedefi, kalıcı kısıtları, dokunulan dosyaları, geçen kontrolleri ve açık işleri bir araçtan diğerine aktarır.
- **Makineler arası şifreli SSH eşitleme (`deja sync ssh`).** Şifreli oturum farklarını, sabitlenmiş bellekleri ve silme kayıtlarını yerel makine ile uzak devbox arasında SSH üzerinden eşitler.
- **Kod kurtarma ve kaynak takibi (`deja restore`, `deja blame`).** Kaydedilen düzenleme aralıklarını, açılan dosyaları ve çıkış kodlu komutları dizinler; commit edilmeden ezilen değişiklikleri geri getirir ve satırları ya da commit'leri kaynak oturumlarla eşleştirir.
- **Karar yaşam döngüsü ve eskime uyarısı.** `deja remember ... --tag rejected` sonraki aramalarda vazgeçilen yaklaşımları işaretler; arama, başvurulan çalışma alanı dosyaları oturumdan sonra değiştiyse uyarı verir.
- **Git ile yalıtılmış ekip belleği.** `deja team init` ve `deja team sync` gizli verileri maskelenmiş `summary + body` kartlarını (`decision`, `gotcha`, `fix`, `topic`, `handoff`) ayrı bir Git deposunda kullanıcıya göre bölünmüş dosyalarla paylaşır ve dosya blob özetiyle eskimeyi algılar ([ayrıntılar](#team-memory)).
- **Artımlı dizinleme ve gizli veri maskeleme.** Yalnızca eklemeli `records.bin`, token kovası katmanları ve filigranlı `manifest.gob` tekrar kontrollerini ~50 ms düzeyinde ve dizin boyutunu çoklu-GB depolarda ~4% civarında tutar; bilinen gizli bilgiler dizinleme sırasında maskelenir ([mimari](../ARCHITECTURE.md), [gizlilik](#privacy)).

<!-- compare:start -->
### Karşılaştırma

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| Araç | Mevcut geçmiş (ilk gün) | LLM / anahtar gerekli mi | MCP şema maliyeti / tur | 19,195 oturum indeksleme | Çalışma boyutu |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Evet** — 57 ajan (`36/100` hit@5) | **Hayır** (`$0`) | **477 token** (1 araç) | **13.6 s** (`97 ms` p50) | **18.6 MB** Go ikili dosyası, daemon yok |
| [claude-mem](https://github.com/thedotmack/claude-mem) | Hayır — boş başlar (`0/100`) | Evet (model gözlemcisi) | 2,307 token (15 araç) | — (yalnızca ileriye dönük) | Bun worker + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | `mine` ile (`20/100` hit@5) | Yerel gömme modeli | 8,183 token (45 araç) | ≈3 saat (`2.6 s` p50) | 312 MB + 168 MB model + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Claude JSONL içe aktarma (`34/100`) | İsteğe bağlı (anahtarsız BM25) | 745 token (7 araç) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB motor, 4 port |
| [Mem0](https://github.com/mem0ai/mem0) | Hayır — yalnızca ileri kaydeder | Evet (`gpt-5-mini` / API) | Barındırılan / Docker / SDK | — (yalnızca ileriye dönük) | Bulut API veya Docker sunucusu |

<sub>Tüm sürücüler, derlem ve `tools/list` token sayacı (`tiktoken o200k_base`) bu depodadır — [ilk gün testi](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [tam karşılaştırma](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval &amp; LoCoMo](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## Etkileşimli arama

Parametresiz `deja` çalıştırmak, commit edilmemiş değişikliklerle ilişkili oturumları üstte gösteren terminal arayüzünü açar (`deja orient` etkin projeleri, son komutları ve kesinleşmiş kişisel/ekip notlarını özetler).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="Etkileşimli terminal araması ve araçlar arası devir"></p>

- **Gezinme:** `↑↓` oturum seçer, `↵` eşleşen konumda açar, `/` kayıt içinde arar, `]` / `[` kullanıcı turları arasında atlar, `^s` ilgi/tarih sıralamasını değiştirir (`deja search --sort date`).
- **Filtreleme:** ajan ön eki (`codex:`), zaman aralığı (`today`, `yesterday`, `week`, `month`) veya proje (`in:<proje>`) ile süzün.
- **Eylemler:** `r` yerel araçta oturumu sürdürür; `o` başka bir araca devreder; `tab` geçerli proje, tüm projeler ve **Deleted** (kaynak araçtan silinse de dizinde tutulan kayıtlar) arasında geçiş yapar (`R` geri yükler, `D` siler, `?` kısayolları gösterir).

<a id="install"></a>

## Kurulum

`install.sh` ikili dosyayı `~/.local/bin` altına kurar; `deja install --auto` algılanan araçlara MCP ve hook bağlantılarını kurup ilk dizinlemeyi (~10 sn) tamamlar.

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="İlk çalıştırma dizin özeti ve örnek sorgu"></p>

<details>
<summary><b>Paket yöneticileri, Windows (Scoop / winget), yerel eklentiler ve salt ikili kullanımı</b></summary>

Diğer kurulum yolları: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest`, ya da kurulum olmadan doğrudan `npx @vshulcz/deja-vu "sorgu"`. Masaüstü MCP istemcileri [son sürümdeki](https://github.com/vshulcz/deja-vu/releases/latest) imzalı `.mcpb` paketini açabilir.

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen ve OpenClaw kendi yerel eklenti mağaza/kayıtlarını da destekler (Cursor için [`cursor-plugin/`](../../cursor-plugin/) ve Antigravity için [`antigravity-plugin/`](../../antigravity-plugin/) ile birlikte; Copilot CLI paketten yalnızca skill kurar — hook ve MCP için `deja install copilot-auto` çalıştırın):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` yalnızca macOS ve Linux içindir; Windows'ta `unsupported OS` ile çıkar. Windows üzerinde Scoop veya winget kullanın ya da [son sürümden](https://github.com/vshulcz/deja-vu/releases/latest) `deja-vu_<version>_windows_amd64.zip` arşivini `PATH` içine açın:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

Tek başına ikili dosya araç bağlantısı olmadan dizinleme, arama, `show`, `ctx` ve `blame` işlevlerini tamamen çalıştırır; MCP ve hook bağlantısı için `deja install` çalıştırmak isteğe bağlıdır (`optional`). Kurulum yapılmadan `deja doctor` algılanan MCP hedefleri için `config missing` veya `not-wired` bildirir. `deja install` MCP yerine CLI skill kullanan araçlar için `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)) dosyasını yazar. `deja install --all` oturum başlangıç hook'ları olmadan yalnızca MCP bağlar; ayrıntılar için [araç kurulum kılavuzu](https://vshulcz.github.io/deja-vu/guide/agents.html).

</details>

<details>
<summary>Kullanıcı düzeyi yönergelerin yazıldığı yerler</summary>

`install` ayrıca algılanan araçlara kullanıcı düzeyi yönergeler yazar: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode ve Junie her biri kendi kural dosyasını alır (veya ayarlıysa `XDG_CONFIG_HOME` altında). Tekrar çalıştırmak yalnızca skill veya deja işaretli bloğu günceller, kullanıcı metnine dokunmaz. Atlamak için `deja install --all --no-guidance` kullanın; Grok Build, Devin CLI ve Ante `~/.agents/skills` içindeki ortak skill'i okur (yanındaki `~/.grok/GROK.md` aynı adlı topluluk CLI içindir). Cursor tek bir global talimat dosyasına sahip olmadığından `~/.agents/skills` alır ve ilgili olduğunda yükler. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio ve Reasonix skill alır; MiniMax Code eklenti paketi içinde gelir ve Kiro kendi kurulum hedefinden bir skill ile steering dosyası alır.

</details>

<a id="team-memory"></a>

## Ekip belleği

Kod çalışma ağacını kirletmeden kararları, tuzakları, düzeltmeleri, konu notlarını ve devir kartlarını ayrı bir Git deposunda (`~/.local/share/deja/teams/` altında kullanıcı parçalı JSONL dosyalarıyla) ekiple paylaşın:

```text
$ deja team init --remote https://git.example.internal/acme/deja-team.git
$ deja remember "Jitter'lı yeniden deneme gönderenin yeniden imzalaması nedeniyle eşgüçlülüğü bozdu" --scope team --kind gotcha
$ deja team search idempotency
4cd7e7bb9c [gotcha, verified] Jitter'lı yeniden deneme gönderenin yeniden imzalaması nedeniyle eşgüçlülüğü bozdu
$ deja team verify 4cd7e7bb9c
```

Hem yazarken hem otomatik çıkarımda gizli veriler, `$HOME`, yerel yollar ve özel IP'ler maskelenir (kalan kimlik bilgisi kalıpları engellenir); dosya blob SHA'sı kod değişince eskiyen kartları işaretler. GitHub Actions içinde ayrıca bir kurulum adımı olmadan doğrudan çalışır:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## Gizlilik

Dizinleme ve arama tamamen yerelde çalışır, uzak çıkarım çağrısı yapmaz. Ağ istekleri yalnızca açıkça `deja update`, `deja sync ssh`, `deja doctor` sürüm kontrolü, yapılandırılmış bir `deja embed` vektör uç noktası çalıştırdığınızda veya günlük sürüm denetiminde gerçekleşir (`DEJA_OFFLINE=1` ya da `DEJA_NO_UPDATE_NOTICE=1` ile kapatılabilir).

Bilinen gizli bilgi kalıpları (bulut/model API anahtarları, Bearer token'lar, JWT'ler, PEM/PGP blokları, URL kimlik bilgileri, CLI parola bayrakları, yüksek entropili atamalar) dizinleme sırasında `[redacted:<kind>]` ile değiştirilir, çevreleyen bağlam aranabilir kalır. `deja secrets [--scrub]` kaynak kayıtlardaki gizli verileri denetler ve isteğe bağlı olarak (yedekle birlikte) temizler. `deja forget` oturumları yeniden dizinleme boyunca hariç tutar; `~/.config/deja/exclude` proje veya tam araç bazında (`harness:opencode`) filtreleme sağlar. Bkz. [güvenlik modeli](../SECURITY-MODEL.md).

## CLI ve MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| Komut | İşlevi |
| --- | --- |
| `deja <query>` | Tüm depolarda çok sözcüklü AND ve tam ifade araması; kök/bulanık geri dönüşle (`code` sorgusu `opencode` bulur). `--sort date`, `--harness`, `--project`, `--since`, `--role` destekler. |
| `deja` | Etkileşimli TUI arayüzünü başlatır. |
| `deja orient` | Son komutları, ilgili dosyaları ve yinelenen hataları gösterir. Son yedi günün sonuçlarını ilgili oturumlara yapılan atıflarla birlikte görmek için `--since 7d --json` kullanın. |
| `deja handoff` | Sonraki oturum veya başka bir ajan için yapılandırılmış devir paketi ve durma noktası üretir (`--to`, `--exec`, `--scope`, `--json`). |
| `deja blame <path\|rev\|range>` | Dosyayı düzenleyen/anlatan oturumları listeler, satır ataması yapar (`<path>:<line> --attribution --json`) veya commit/aralıkları eşler (`--scope`). |
| `deja review [rev\|range]` | Çalışma diff'i veya commit aralığında değişen dosyalar için geçmiş oturumları ve kesinleşmiş kişisel/ekip notlarını gösterir (`--scope`). |
| `deja how <what>` | Bu projede veya makinede daha önce gözlemlenen komut çağrılarını ve bayrakları gösterir (`--all-projects`, `--scope`). |
| `deja fix <error>` | Aynı hata iletisinden sonra başarıyla çalışmış komutları gösterir (`--scope`). |
| `deja doctor [--sources\|--secrets\|--json]` | Depoları, silinen oturumları, kurtarılabilir aralıkları, gizli verileri (`--fail-on-secrets`) ve hook/MCP kurulumunu denetler (`--deep`, `--verify`). |

<details>
<summary>Oturum inceleme, seçme, ekip eşitleme ve tanılama</summary>

| Komut | İşlevi |
| --- | --- |
| `deja ctx <query\|id>` | İsteme eklenmeye hazır değiştirilmiş kod aralıklarıyla Markdown özeti (`--scope all\|personal\|team`). |
| `deja recall <words>` | MCP `recall` moduyla aynı ~4 KB sınırlı parça sayfası (`DEJA_RECALL_GLOBAL=1`, `--scope`). |
| `deja show <id>` / `deja last [n]` | Oturumu ileti ileti okur veya son oturumları listeler. |
| `deja resume <id>` | Oturumu yerel aracında yeniden açar (`--exec`, `--write-back`, `--app`). |
| `deja restore <path>` | Commit öncesi ezilmiş `old_string` düzenlemesini dosyayı otomatik üzerine yazmadan kurtarır. |
| `deja remember "<text>"` | Aramada üstte çıkan not kaydeder (`--tag rejected\|gotcha`, `--scope personal\|team\|auto`, `--kind`, `--topic`, `--body`, `--team`). |
| `deja team <alt-komut>` | Yalıtılmış Git deposuyla ekip kartlarını paylaşır (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`, `import-repo`). |
| `deja sync [export\|import\|ssh]` | Makineler arası filigranlı, eşgüçlü ve yalnızca eklemeli eşitleme. |
| `deja stats [--json]` | Depo sayılarını, maskeleme toplamlarını ve etkinliği gösterir (`--redaction`, `--no-index`). |
| `deja secrets [--scrub]` | Kaynak kayıtlardaki gizli bilgi kalıplarını raporlar veya temizler. |
| `deja rules [sync\|candidates]` | `~/.config/deja/rules.md` dosyasından kalıcı kuralları eşitler veya düzeltme turlarını listeler. |
| `deja index` / `deja embed` / `deja mcp` | Oturumları dizinler, anlamsal yan dizini oluşturur veya MCP sunucusunu (`--http`, `--unix-socket`, `--connect`) başlatır. |

</details>

Başvuru: [CLI komutları](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON şeması](../json-output.md).

### MCP araçları

`deja mcp` yalnızca `mode` ile yönlendirilen **tek bir araç** `deja` kaydeder (tur başına 477 şema token'ı; önceki altı araç adı `tools/call` üzerinden uyumlu kalır). `deja mcp --context-search`, Qwen Code External Context MCP Profile v1 için tek `context_search` aracını sunar ([ayrıntılar](../registry/qwen.md)).

<details>
<summary>Araç şeması ve modlar</summary>

| Araç | Parametreler | Dönüş değeri |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | Seçilen moda özel boyut sınırlı yanıt. |

| Mod | `q` | Diğer bağımsız değişkenler | Dönüş değeri |
| --- | --- | --- | --- |
| `recall` | 1–3 kesin terim (yol, hata, bayrak, sembol) | `scope?`, `harness?`, `limit?`, `offset?` | En fazla ~4 KB kompakt kişisel ve ekip parçaları. |
| `context` | Arama terimleri, oturum kimliği veya `team:<id>` | `scope?`, `harness?` | Değiştirilen kod parçalarını içeren sınırlı uzunlukta özet veya ekip kartının tam metni. |
| `show` | Tam oturum kimliği | `harness` (zorunlu), `role?` (`user` / `assistant`), `offset?`, `limit?` | [Dizine eklenmiş diyalog](../INTEGRATING.md#reading-a-session-over-mcp). `next_offset` değeri `null` olana kadar bu değeri `offset` olarak iletin. |
| `blame` | Dosya yolu (isteğe bağlı `:line`) veya commit/aralık | `scope?`, `harness?`, `project?`, `since?`, `limit?`, `all?` | Dosya, satır ve commit'lerle ilişkili oturumlar ve kararlar. |
| `fix` | Birebir hata metni | `scope?`, `limit?` | Aynı hatadan sonra çalışan komutlar ve ekip düzeltmeleri. |
| `how` | Komut veya araç adı (örn. `go test`) | `scope?`, `project?`, `limit?` | Bu ortamda gözlenen çağrılar ve bayraklar. |
| `orient` | Boş veya proje konusu | `project?`, `scope?`, `since?`, `limit?` | Projede sık kullanılan komutlar, etkin dosyalar ve yinelenen hatalar. |
| `remember` | Bilgi veya düzeltme notu | `scope?`, `kind?`, `topic?`, `body?`, `project?`, `tags?` | Kişisel not kaydeder veya `scope:"team"` / `"auto"` ile ekip kartı paylaşır. |
| `handoff` | Oturum kimliği, araç adı veya geçerli proje için boş | `scope?`, `project?`, `harness?` | Araç geçişi için yapılandırılmış devir paketi ve ekip `handoff` kartları. |
| `review` | Çalışma ağacı, diff veya revizyon | `scope?`, `harness?`, `project?`, `limit?` | Değişen dosyalar için geçmiş oturumlar ve kesinleşmiş kişisel/ekip notları. |

</details>

<a id="supported-harnesses"></a>

## Desteklenen araçlar

Desteklenen 57 kodlama aracının tamamı tek bir dizini, CLI'ı ve MCP sunucusunu paylaşır (`DEJA_*_ROOT` ve üst akım ortam değişkenleri dikkate alınır; [oturum biçimi kayıt defteri](https://vshulcz.github.io/deja-vu/registry/README.html)). TRAE IDE sohbet veritabanını şifrelediği için `deja install trae-ide` kayıtları okumadan MCP ve skill kurar (IDE ayarlarında açıldığında `trae-ide-auto` hook'ları da bağlar).

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>Her birinin destekledikleri</summary>

| Ajan | MCP recall | Oto-çağırma | Skill | Komut | Devam | Devretme | Gereksinim |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | yapıştır | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | yapıştır | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | yapıştır | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | yapıştır | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | yapıştır | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | yapıştır | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | yapıştır | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | yapıştır | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | yapıştır | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | yapıştır | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | yapıştır | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | yapıştır | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | yapıştır | sqlite3 |

✅ çalışır &middot; — mümkün, henüz yapılmadı &middot; ✕ ajanda mekanizma yok &middot; ⚠ ajan desteği bekleniyor &middot; ? incelenmedi

</details>
<!-- matrix:end -->

<details>
<summary><h3>Kendi paketine sahip araçlar</h3></summary>

`deja install --auto` tüm entegrasyonları bağlar. Ekosistemin kendi paket yöneticisini tercih edenler için çakışmasız birlikte çalışan paketler mevcuttur:

<!-- packages:start -->
| Ajan / İstemci | Paket | Kurulum |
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

**OpenClaw için isteğe bağlı tur başına hatırlama.** OpenClaw 2026.8.1 ve sonrası, eklentinin `before_prompt_build` hook'u için `hooks.allowConversationAccess` ister. Bu izin, deja'nın geçerli istemi yerel oturum diziniyle eşleştirmesini ve modele ilgili geçmişi sunmasını sağlar. Oturum başlangıcındaki hatırlama bu izin olmadan da çalışır. Etkinleştirmek için şunu çalıştırın:

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

Bağımsız ajan skill'leri (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) kurulu `deja` ikilisini kullanır.

</details>

## Anlamsal arama (isteğe bağlı)

BM25 üzerinde hibrit vektör yeniden sıralamasını açmak için `DEJA_EMBED_URL` değişkenini `deja embed` için yerel Ollama, LM Studio veya OpenAI uyumlu bir embedding uç noktasına yönlendirin. Uç nokta yapılandırılmadığında veya erişilemediğinde sözcüksel arama ve MCP çağrısı normal çalışmayı sürdürür.

<details>
<summary>Uç nokta değişkenleri, ön ekler ve yan depolama</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

`DEJA_EMBED_URL` tanımlı değilse `deja embed`, `DEJA_EMBED_OFF=1` veya `DEJA_EMBED_URL=off` verilmedikçe `localhost:11434` ve `localhost:1234` adreslerini yoklar. Özel yetkili uç noktalar için `DEJA_EMBED_KEY` kullanın (`OPENAI_API_KEY` yalnızca `https://api.openai.com` adresine gönderilir). Sorgu/pasaj ön eki isteyen modeller `DEJA_EMBED_QUERY_PREFIX` ve `DEJA_EMBED_PASSAGE_PREFIX` değişkenlerini kabul eder.

Vektörler `index.db` yanında `.vectors.bin` dosyasında tutulur. 1,024 boyutlu float32 embedding'ler her 1k ileti için ~4 MB kaplar. Gönderilen metin maskelenir ve ~2k karakterle sınırlandırılır.

</details>

## Karşılaştırmalar

88.9% hit@1 (LongMemEval-S temizlenmiş 470 soru), `88.2% hit@1` ve `97.2% R@5` (500 sorunun tamamı), LoCoMo üzerinde `71.9% hit@1`, tekrarlanan depo görevlerinde `58%` daha az token ve süreç içi `0.7–0.8 ms` arama (`go run ./scripts/bench recall`). Yinelenebilir ölçüm sürücüleri depoda yer alır ([ölçüm kılavuzu](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">Geri çağırma<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>500 sorunun tamamı</sub></td>
<td align="center" width="33%">Token maliyeti<br>Tekrarlanan görevlerde <b>58% daha az token</b><br><sub>53,558 vs 126,222 · tur başına 477 şema tokenı · 0 LLM çağrısı</sub></td>
<td align="center" width="33%">Hız<br>19,195 oturumu <b>13.6 s</b> içinde indeksler<br><sub>işlem içi 0.7–0.8 ms · 26 ms ilk yanıt · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100 sorguluk çift dilli sıralama gerileme eşiği
go run ./scripts/bench context    # 30 sabit görev zinciri ve negatif kontrol
go run ./scripts/bench block      # compaction ve oturum başlangıcı kalıcılık oranı
go run ./scripts/bench prompt     # tur başına tetikleme kesinliği ve yanlış pozitif paketi
go run ./scripts/bench ingest     # ekleme, yeniden yazma ve yeniden adlandırma maliyeti
go run ./scripts/bench read       # SQLite okuyucu ölçekleme testi
```

<details>
<summary>Ölçüm sonuçları ve mimari karşılaştırma</summary>

- **LongMemEval-S / LoCoMo:** [`docs/benchmarks/`](../benchmarks/) altındaki JSON çıktıları `88.9% hit@1` (470 soru), `88.2% hit@1` / `97.2% R@5` (500 soru) ve LoCoMo `71.9% hit@1` gösterir.
- **Token maliyeti (`Bench` A/B):** belleksiz 126,222 token'a karşı 53,558 (**`58%` daha az token**); 11 dönüşümlü koşuda 103,443'e karşı 52,815 (**`~49%` daha az token**).
- **Gerçek depo gecikmesi (2,419–2,754 oturum, 179k–358k ileti, 1.9–5.7 GB):** 0.7–0.8 ms süreç içi medyan arama (LongMemEval-S yığınlarında ~15 ms), tazelik denetimi dahil CLI uçtan uca `~0.2–0.25 s`, değişiklik yokken `~50 ms`, ham boyutun ~`4%`ü kadar dizin (5.7 GB üzerinde 232 MB; 19k oturumda sıkıştırılmış 185 MB).

| Model | Kurulum öncesi geçmiş | Yakalama adımı | Çalışma zamanı bağımlılığı | Dosya kurtarma |
| --- | --- | --- | --- | --- |
| **deja-vu** (kayıt dizini) | 57 araçtaki tüm kayıtlar | Yok | Tek Go ikilisi | `deja restore <path>` |
| İleri kayıt MCP sunucuları | Boş başlar | Açık yazma / gözlemci hook'ları | Arka plan işçisi / LLM çağrıları | Hayır |
| Ham kayıt grep'i | Tam metin kayıtlar | Yok | Elle arama, yüksek gürültü | Hayır |

Yöntem ayrıntıları için [karşılaştırma metodolojisi](https://vshulcz.github.io/deja-vu/guide/compare.html).

</details>

## Yapılandırma ve SSS

<details>
<summary><b>~/.config/deja altındaki yapılandırma dosyaları</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`): kaynağa göre etkinleştirme kuralları (`local`/`imported` için `search`/`mcp`/`auto`), `ignore` yol kalıpları, `auto_index`, `search_only`.
- `exclude`: satır başına proje adları, yol kalıpları veya `harness:<name>` (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects`: birden çok worktree'yi tek proje altında toplayan `<path> = <name>` eşlemeleri.
- `rules.md`: `deja rules sync` ile kurulu kural dosyalarına aktarılan kalıcı yönergeler.
- Hook kapsamı: `DEJA_RECALL=safe` (varsayılan, 2 KB / 3 oturum sınırı), `aggressive` (4 KB / 6 oturum) veya `off`.

</details>

<details>
<summary><b>Çoklu checkout projeleri ve tam kaldırma</b></summary>

Checkout yollarını `~/.config/deja/projects` altında birleştirin (`~/work/repo = work`) ve `deja index --rebuild` çalıştırın. Tüm durum verilerini ve kurulan hook'ları kaldırmak için:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## Dokümantasyon

- [Başlangıç](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [Mimari](../ARCHITECTURE.md) · [CLI ve yapılandırma başvurusu](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [Compaction kurtarma](../compaction.md) · [Güvenlik modeli](../SECURITY-MODEL.md) · [Oturum biçimi kayıt defteri](https://vshulcz.github.io/deja-vu/registry/README.html)
- [Oturumların saklandığı yerler](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [Karşılaştırmalar](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## Katkı ve destek

PR göndermeden önce `make build test lint` çalıştırın; bkz. [CONTRIBUTING.md](../../CONTRIBUTING.md) ve [ROADMAP.md](../../ROADMAP.md). Yeni ayrıştırıcılar için başlangıç: [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers).

Hata bildirimlerini [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) üzerinden açın; güvenlik açıklarını [SECURITY.md](../../SECURITY.md) aracılığıyla bildirin.

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
