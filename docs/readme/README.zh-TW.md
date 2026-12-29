<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>為 Claude Code、Codex、Cursor、OpenCode、Gemini CLI（+52 款）提供即裝即用的本機記憶 — 直接讀取磁碟上既有的工作階段紀錄。</b><br>
跨代理工作階段交接 &middot; 跨機器加密 SSH 同步 &middot; <b>0</b> 次 LLM 呼叫、<b>$0</b> API 成本 &middot; 本機倒排索引 &middot; 單一 Go 執行檔。</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | 繁體中文 | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">官網</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">線上展示</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">文件</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">基準評測</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">競品比較</a> &middot; <a href="../ARCHITECTURE.md">架構</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu 從過往工作階段歷史回答問題"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # 安裝並自動接上已偵測的代理（約 10 秒）
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>亦支援 Homebrew、Scoop / winget，以及 Claude Code、Codex、Gemini CLI、opencode 原生外掛 — 詳見 <a href="#install">安裝</a>。</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # 跨 57 款程式設計代理的詞法與結構化搜尋
$ deja handoff --to codex              # 在代理之間交接目標、決策與待辦工作
$ deja sync ssh devbox                 # 透過 SSH 在多台機器間同步加密工作階段與記憶
$ deja restore internal/auth/jwt.go    # 救回在 git commit 前被覆寫的編輯片段
$ deja blame internal/auth/jwt.go:42   # 追蹤是哪個代理工作階段撰寫或取代了這一行
```

## 總覽

程式設計代理早已將對話紀錄寫入本機 JSONL 與 SQLite（`~/.claude`、`~/.codex`、Cursor `state.vscdb`、OpenCode、Gemini CLI、Hermes 與其餘已支援的代理）。`deja` 直接原地索引這些既有檔案並存入 `~/.cache/deja` 下的僅附加倒排索引，透過終端機 TUI、CLI、MCP 伺服器與生命週期 hooks 提供檢索與交接能力。

- **第一天起即支援回溯查詢。** 無需背景錄製常駐程式或 API 金鑰，安裝完成即可搜尋全部[五十七個代理](#supported-harnesses)的既有紀錄。
- **跨越 `/compact` 與上下文重置。** 在壓縮開始時擷取進行中任務、已定案決策、相關檔案與驗證指令，並於下一輪注入有界限的恢復摘要（[詳情](../compaction.md)）。
- **跨代理工作交接（`deja handoff`）。** 在不同代理之間傳遞目標、常駐規範、異動檔案、通過的檢查與未完成工作。
- **跨機器加密 SSH 同步（`deja sync ssh`）。** 透過單一 SSH 指令在本機工作站與遠端開發機之間雙向同步加密工作階段差異、釘選記憶與刪除標記。
- **程式碼救回與歸因（`deja restore`、`deja blame`）。** 索引編輯片段、開啟過的檔案與附退出碼的命令紀錄，救回未提交卻被覆蓋的修改並將提交或程式行對應回來源工作階段。
- **決策生命週期與過期警示。** 團隊知識條目可透過 `deja remember --scope team --topic <key>` 更新，或以 `deja team retract <id>` 撤回；若參照的工作區檔案在工作階段之後有所異動，搜尋會自動提示。
- **透過 Git 分享團隊記憶。** `deja remember --scope team` 將去識別與脫敏後的結論寫入團隊專屬 Git 儲存庫，不在專案程式碼中留下任何檔案（[詳情](#team-memory)）。
- **增量索引與憑證遮罩。** 僅附加 `records.bin`、token 分桶覆蓋層與帶水位線的 `manifest.gob` 讓重複新鮮度檢查維持在約 50 ms，對數 GB 原始紀錄的索引體積約佔 ~4%；已知金鑰於建立索引時即完成遮罩（[架構](../ARCHITECTURE.md)、[隱私](#privacy)）。

<!-- compare:start -->
### 與主流方案比較

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| 工具 | 既有歷史（第零天） | 需要 LLM / 金鑰 | MCP schema 開銷 / 輪 | 索引 19,195 個工作階段 | 執行環境佔用 |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **支援** — 57 個代理（`36/100` hit@5） | **不需要**（`$0`） | **477 tokens**（1 個工具） | **13.6 s**（`97 ms` p50） | **18.6 MB** Go 單一執行檔，無背景常駐 |
| [claude-mem](https://github.com/thedotmack/claude-mem) | 不支援 — 從零開始（`0/100`） | 需要（模型觀察器） | 2,307 tokens（15 個工具） | —（僅向後記錄） | Bun 背景程式 + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | 需執行 `mine`（`20/100` hit@5） | 本機嵌入模型 | 8,183 tokens（45 個工具） | 約 3 h（`2.6 s` p50） | 312 MB + 168 MB 模型 + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | 匯入 Claude JSONL（`34/100`） | 選配（無金鑰 BM25） | 745 tokens（7 個工具） | 95 s（`145 ms` p50） | 689 MB npm + 28 MB 引擎，4 連接埠 |
| [Mem0](https://github.com/mem0ai/mem0) | 不支援 — 僅向後記錄 | 需要（`gpt-5-mini` / API） | 託管 / Docker / SDK | —（僅向後記錄） | 雲端 API 或 Docker 伺服器 |

<sub>所有測試驅動程式、語料與 `tools/list` token 計數器（`tiktoken o200k_base`）均附於本儲存庫 — [第零天評測](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [完整比較](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval 與 LoCoMo 結果](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)。</sub>
<!-- compare:end -->

## 互動式搜尋

不帶參數執行 `deja` 會開啟終端機搜尋介面，優先顯示與未提交異動相關的工作階段以及專案近期紀錄。

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="互動式終端搜尋與跨代理交接"></p>

- **瀏覽導覽：** `↑↓` 選擇工作階段、`↵` 在命中位置開啟、`/` 在對話內容中搜尋、`]` / `[` 依輪次跳轉、`^s` 切換關聯度與時間排序（`deja search --sort date`）。
- **條件篩選：** 使用代理前綴（`codex:`）、時間（`today`、`yesterday`、`week`、`month`）或專案（`in:<專案>`）過濾。
- **後續操作：** `r` 於原生代理繼續執行；`o` 交接給其他代理；`tab` 在目前專案、全部專案與 **Deleted**（已被代理移除但仍保留於索引中的紀錄）之間切換（`R` 還原、`D` 刪除、`?` 顯示按鍵說明）。

<a id="install"></a>

## 安裝

`install.sh` 會將執行檔安裝至 `~/.local/bin`；`deja install --auto` 自動替偵測到的代理接上 MCP 與生命週期 hooks，並建立初始索引（約 10 秒）。

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="首次執行索引摘要與查詢範例"></p>

<details>
<summary><b>套件管理員、Windows（Scoop / winget）、原生外掛與單一執行檔設定</b></summary>

其他安裝方式：`brew install deja-vu`、`mise use -g aqua:vshulcz/deja-vu`、`nix run github:numtide/llm-agents.nix#deja-vu`、`go install github.com/vshulcz/deja-vu/cmd/deja@latest`，或直接執行 `npx @vshulcz/deja-vu "查詢詞"` 免安裝試用。桌面版 MCP 用戶端可於[最新版本](https://github.com/vshulcz/deja-vu/releases/latest)取得已簽章的 `.mcpb` 套件。

Codex CLI、opencode、Claude Code、Gemini CLI、Qwen 與 OpenClaw 亦支援各自生態系的原生市場安裝（同時提供 Cursor 的 [`cursor-plugin/`](../../cursor-plugin/) 與 Antigravity 的 [`antigravity-plugin/`](../../antigravity-plugin/)；Copilot CLI 從套件僅安裝 skill — 請執行 `deja install copilot-auto` 設定 hooks 與 MCP）：

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` 僅支援 macOS 與 Linux，在 Windows 上會退出並提示 `unsupported OS`。Windows 請透過 Scoop 或 winget 安裝，或從[最新版本](https://github.com/vshulcz/deja-vu/releases/latest)下載 `deja-vu_<version>_windows_amd64.zip` 並解壓至 `PATH`：

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

僅憑單一執行檔即可進行索引、搜尋、`show`、`ctx` 與 `blame`；是否執行 `deja install` 接線 MCP 與 hooks 完全屬於可選步驟。未接線時，`deja doctor` 會將偵測到的 MCP 目標標記為 `config missing` 或 `not-wired`。對於依賴 CLI skill 而非 MCP 的代理，`deja install` 也會安裝 `~/.agents/skills/deja-search/SKILL.md`（[`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)）。`deja install --all` 僅設定 MCP 而不寫入工作階段啟動 hooks；詳見[代理設定指南](https://vshulcz.github.io/deja-vu/guide/agents.html)。

</details>

<details>
<summary>使用者層級指導檔寫入目標</summary>

安裝程序也會為偵測到的代理寫入使用者層級指導內容：Claude Code、Codex、opencode、Gemini CLI、Antigravity、Qwen、GigaCode CLI、Kimi Code、pi、Senpi、Copilot、VS Code Copilot Chat、Goose、OpenClaw、Hermes、Roo Code、omp、Amp、prime-agent、DeepSeek Harness、Continue、Crush、CodeBuddy Code、WorkBuddy、Zed、TRAE CLI、TRAE IDE、Muse Code、CodeWhale、ZCode 與 Junie 皆會寫入各自的規則檔（或遵循 `XDG_CONFIG_HOME`）。重複執行只會重寫 deja 的區塊或 skill，保留原有設定。傳入 `deja install --all --no-guidance` 可選擇略過；Grok Build、Devin CLI 與 Ante 會讀取 `~/.agents/skills` 中的共用 skill（一旁的 `~/.grok/GROK.md` 則供同名社群 CLI 使用）。Cursor 沒有單一使用者層級指令檔，因此取得 `~/.agents/skills` 共用 skill，僅於判斷相關時載入。Kilo Code、gajae-code、Kimchi、Command Code、Cherry Studio 與 Reasonix 取得 skill，MiniMax Code 隨外掛套件提供，Kiro 則從其安裝目標同時取得 skill 與 steering 檔。

</details>

<a id="team-memory"></a>

## 團隊記憶

透過團隊專用的 Git 儲存庫分享經過驗證的專案決策、踩坑紀錄與交接事項，無需在產品程式碼樹中新增任何檔案：

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

團隊成員在任何 Git 伺服器或 bare 遠端倉庫上執行 `deja team join <git-url>` 即可連線。條目寫入前會進行遮罩處理（清除或阻擋金鑰、本機主目錄路徑與私有主機），依成員分片存為 JSONL，並以信任分級與 Git blob 雜湊過期檢查載入。詳見[指令指南](https://vshulcz.github.io/deja-vu/guide/commands.html)。

在 GitHub Actions 中無需額外安裝步驟即可執行：

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## 隱私

索引建立與搜尋皆完全於本機執行，不仰賴遠端推論服務。僅當明確執行 `deja update`、`deja sync ssh`、`deja doctor` 版本檢查、指向自訂端點的 `deja embed`，以及每日一次的版本釋出通知（設定 `DEJA_OFFLINE=1` 或 `DEJA_NO_UPDATE_NOTICE=1` 可關閉）時才會連線外部網路。

已知型態的憑證（雲端/模型金鑰、Bearer 權杖、JWT、PEM/PGP 私鑰區塊、含認證資訊 URL、CLI 密碼旗標、高熵賦值）於建索引階段皆會替換為 `[redacted:<kind>]`，同時保留前後文脈可供檢索。`deja secrets [--scrub]` 可掃描並選擇性清理原始工作階段紀錄中的憑證（自動備份原檔）；`deja forget` 可跨重建永久排除特定工作階段；`~/.config/deja/exclude` 則可依專案名稱、路徑規則或整個代理類別（`harness:opencode`）過濾。詳見[安全模型](../SECURITY-MODEL.md)。

## CLI 與 MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| 指令 | 用途 |
| --- | --- |
| `deja <query>` | 跨所有紀錄來源的多詞 AND 與引號精確片語搜尋；精確比對未命中時自動退回詞形與近似拼寫（例如 `code` 可找到 `opencode`）。支援 `--sort date`、`--harness`、`--project`、`--since`、`--role`。 |
| `deja` | 開啟互動式 TUI 搜尋。 |
| `deja handoff [id]` | 重建目前作用中的任務停止點（`handoff`），或輸出跨代理交接套件（`--to <harness>`、`--all`）。 |
| `deja blame <path>[:line\|rev\|range]` | 列出討論或修改過檔案的工作階段，結合 git commit 與編輯紀錄追蹤程式行歸屬（`--attribution`、`--json`），或追溯 commit 來源。 |
| `deja review [rev\|range]` | 彙整工作目錄 diff 或提交區間內更動檔案的過往工作階段與精選筆記。 |
| `deja how <tool>` | 檢視曾在此環境中成功執行的指令呼叫與參數組合。 |
| `deja fix <error>` | 檢視出現相同錯誤輸出後實際成功的修復指令（絕不回傳破壞性操作）。 |
| `deja team <subcommand>` | 透過 Git 分享團隊知識（`init`、`join`、`sync`、`status`、`search`、`show`、`verify`、`retract`、`queue`、`leave`）。 |

<details>
<summary>工作階段檢視、整理、同步與診斷指令</summary>

| 指令 | 用途 |
| --- | --- |
| `deja ctx <query>` | 產生包含變更程式碼片段的 Markdown 摘要，便於提示詞注入。 |
| `deja recall <words>` | 與 MCP `recall` 模式相同的約 4 KB 有界片段頁（設定 `DEJA_RECALL_GLOBAL=1` 移除專案偏重）。 |
| `deja orient` | 彙整近期執行的指令、涉及的檔案與反覆出現的錯誤。使用 `--since 7d --json` 可查看過去七天的結果及其來源工作階段。 |
| `deja resume <id>` | 在原代理中重新開啟工作階段（`--app` 可開啟 Codex 桌面版）。 |
| `deja restore <path>` | 救回被代理覆寫但尚未提交的 `old_string` 編輯片段（不會自動覆蓋檔案）。 |
| `deja remember "<fact>"` | 儲存持久化的本機筆記或團隊記憶條目（`--scope`、`--kind`、`--topic`、`--tag`、`--project`）。 |
| `deja sync export\|import\|ssh` | 基於水位線且具冪等性的跨裝置僅附加同步。 |
| `deja stats` | 檢視儲存統計與索引狀態。 |
| `deja secrets [--scrub]` | 回報或清理原始工作階段紀錄中的憑證。 |
| `deja rules [sync\|candidates]` | 同步 `~/.config/deja/rules.md` 常駐規則或檢視糾錯輪次候選。 |
| `deja doctor [--sources\|--secrets\|--json]` | 檢查保留期限設定、已清除工作階段、可恢復片段與 hook/MCP 接線。 |
| `deja doctor [--deep]` / `deja mcp` | 驗證紀錄庫狀態，並啟動 stdio（`--http` 啟用 Streamable HTTP）MCP 伺服器。 |

</details>

參考文件：[CLI 指令指南](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON 結構說明](../json-output.md)。

### MCP 工具

`deja mcp` 僅提供 **1 個工具** `deja`，透過 `mode` 區分用途（每輪僅需 477 schema tokens；舊版六工具名稱於 `tools/call` 仍相容）。`deja mcp --context-search` 則依 Qwen Code External Context MCP Profile v1 暴露單一 `context_search` 工具（[詳情](../registry/qwen.md)）。

<details>
<summary>工具綱要與模式</summary>

| 工具 | 參數 | 回傳 |
| --- | --- | --- |
| `deja` | `mode`、`q`、`scope?`、`kind?`、`topic?`、`body?`、`harness?`、`project?`、`since?`、`limit?`、`offset?`、`role?` | 以下各模式的有限長度負載。 |

| 模式 | `q` | 其他參數 | 回傳 |
| --- | --- | --- | --- |
| `recall` | 1–3 個精確詞（路徑、錯誤、旗標、符號） | `harness?`、`scope?`、`limit?`、`offset?` | 上限 4 KB 的精簡片段。 |
| `context` | 搜尋詞或工作階段 ID | `harness?` | 長度受限的摘要，包含修改過的程式碼片段。 |
| `show` | 完整且正確的工作階段 ID | `harness` (必填)、`role?` (`user` / `assistant`)、`offset?`、`limit?` | [已建立索引的對話](../INTEGRATING.md#reading-a-session-over-mcp)。將 `next_offset` 的值當作下一次請求的 `offset`，直到該值為 `null`。 |
| `blame` | 檔案路徑（可選 `:line`）、commit 或 `rev..rev` 區間 | `harness?`、`project?`、`scope?`、`since?`、`limit?`、`all?` | 相關工作階段、行級歸屬或提交來源。 |
| `fix` | 錯誤輸出原文 | `scope?`、`limit?` | 相同錯誤之後執行成功的歷史指令。 |
| `how` | 指令或工具名稱（如 `go test`） | `project?`、`scope?`、`limit?` | 在此環境觀測到的實際呼叫與旗標。 |
| `orient` | 留空或專案主題 | `project?`、`scope?`、`since?`、`limit?` | 專案中常用的指令、活躍檔案與反覆出現的錯誤。 |
| `remember` | 事實或決策 | `project?`、`scope?`、`kind?`、`topic?`、`body?`、`tags?` | 儲存持久化的本機筆記或團隊記憶條目。 |
| `handoff` | 工作階段 id、目標代理名或留空取得目前停止點 | `harness?`、`project?`、`scope?` | 用於切換代理繼續工作的結構化交接包或目前工作停止點。 |
| `review` | 工作區、diff 或 Git 修訂版 | `harness?`、`project?`、`scope?`、`limit?` | 變更檔案對應的過往工作階段與筆記。 |

</details>

<a id="supported-harnesses"></a>

## 支援的代理

全部五十七款程式設計代理共用同一份索引、CLI 與 MCP 伺服器（支援 `DEJA_*_ROOT` 與上游路徑環境變數；[工作階段格式登錄表](https://vshulcz.github.io/deja-vu/registry/README.html)）。TRAE IDE 的紀錄儲存於加密資料庫，因此 `deja install trae-ide` 僅接線 MCP 與 skill（於 IDE 設定啟用後可透過 `trae-ide-auto` 掛載 hooks）而不解析對話庫。

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>各代理支援一覽</summary>

| 代理 | MCP 召回 | 自動召回 | Skill | 命令 | 恢復 | 交接 | 前置條件 |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | 貼上 | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | 貼上 | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼上 | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼上 | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | 貼上 | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼上 | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | 貼上 | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | 貼上 | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | 貼上 | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | 貼上 | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | 貼上 | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | 貼上 | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼上 | sqlite3 |

✅ 可用 &middot; — 可實作，尚未建置 &middot; ✕ 該代理無此機制 &middot; ⚠ 等待上游支援 &middot; ? 尚未測試

</details>
<!-- matrix:end -->

<details>
<summary><h3>具備獨立套件的代理</h3></summary>

`deja install --auto` 已直接接線所有整合；各生態系亦已發佈獨立套件，並可共存而不重複註冊：

<!-- packages:start -->
| 代理 / 客戶端 | 套件 | 安裝指令 |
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

**OpenClaw 選用的逐輪召回。** OpenClaw 2026.8.1 及以上版本要求為外掛的 `before_prompt_build` 鉤子開啟 `hooks.allowConversationAccess`。此權限讓 deja 將目前提示與本機工作階段索引比對，並向模型提供相關歷史。工作階段開始時的召回不需要此權限。如需開啟，請執行

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

獨立代理 skill（`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`、`openclaw skills install @vshulcz/deja-search`、`hermes skills install vshulcz/deja-vu/skills/deja-search`）直接呼叫已安裝的 `deja` 執行檔。

</details>

## 語意召回（選用）

透過 `DEJA_EMBED_URL` 將 `deja embed` 指向本機 Ollama、LM Studio 或相容 OpenAI 的嵌入端點，即可在 BM25 上啟用混合向量重排。未設定或端點不可連線時，詞法檢索與 MCP 召回仍正常運作。

<details>
<summary>端點環境變數、指令前綴與旁側向量儲存</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

當未設定 `DEJA_EMBED_URL` 時，除非指定 `DEJA_EMBED_OFF=1` 或 `DEJA_EMBED_URL=off`，否則 `deja embed` 會探測 `localhost:11434` 與 `localhost:1234`。自訂驗證端點請使用 `DEJA_EMBED_KEY`（`OPENAI_API_KEY` 僅會傳送給 `https://api.openai.com`）。支援前綴的模型可使用 `DEJA_EMBED_QUERY_PREFIX` 與 `DEJA_EMBED_PASSAGE_PREFIX`。

向量儲存於 `index.db` 旁的 `.vectors.bin`。1,024 維度的 float32 向量每 1k 則訊息約佔 4 MB。送出嵌入前會完成遮罩並截斷至 ~2k 字元。

</details>

## 基準評測

於 470 題 LongMemEval-S 清理資料集達到 88.9% hit@1（全部 500 題為 `88.2% hit@1`、`97.2% R@5`），LoCoMo 達到 `71.9% hit@1`，重複儲存庫任務節省 `58%` token，程序內檢索延遲為 `0.7–0.8 ms`（`go run ./scripts/bench recall`）。可重現的測試驅動皆附於本儲存庫中（[基準評測指南](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)）。

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">召回率<br><b>97.2% R@5</b>（LongMemEval-S）<br><sub>全部 500 題</sub></td>
<td align="center" width="33%">Token 成本<br>重複任務 <b>節省 58% token</b><br><sub>53,558 vs 126,222 · 每輪 477 schema tokens · 0 LLM 呼叫</sub></td>
<td align="center" width="33%">速度<br><b>13.6 s</b> 索引 19,195 個工作階段<br><sub>同程序 0.7–0.8 ms · 首答 26 ms · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100 題雙語排序回歸檢查
go run ./scripts/bench context    # 30 條預置任務鏈與負向對照
go run ./scripts/bench block      # 上下文壓縮與啟動恢復存活測試
go run ./scripts/bench prompt     # 逐輪自動觸發精確率與誤報測試組
go run ./scripts/bench ingest     # 增量附加、覆寫與更名寫入成本
go run ./scripts/bench read       # SQLite 儲存庫解析擴展性基準
```

<details>
<summary>量測數據與架構比較</summary>

- **LongMemEval-S / LoCoMo：** 儲存庫 [`docs/benchmarks/`](../benchmarks/) 中的 JSON 產物紀錄顯示：470 題清理集 `88.9% hit@1`、500 題完整集 `88.2% hit@1` / `97.2% R@5`，以及 LoCoMo `71.9% hit@1`。
- **任務 token 成本（`Bench` A/B 對照）：** 53,558 對比無記憶 126,222 tokens（**減少 `58%`**）；在交替進行的 11 輪實驗中為 52,815 對比 103,443 tokens（**減少 `~49%`**）。
- **實測儲存延遲（2,419–2,754 個工作階段、179k–358k 則訊息、1.9–5.7 GB）：** 程序內檢索中位數 0.7–0.8 ms（LongMemEval-S 長語料約 ~15 ms）、CLI 端到端（含新鮮度檢查）約 `~0.2–0.25 s`、無變更時檢查約 `~50 ms`、索引體積佔 `4%`（5.7 GB 上佔 232 MB；19k 工作階段壓縮後為 185 MB）。

| 模型架構 | 安裝前既有紀錄 | 擷取步驟 | 執行期相依 | 檔案恢復 |
| --- | --- | --- | --- | --- |
| **deja-vu**（對話紀錄索引） | 完整涵蓋 57 個代理既有機史 | 無須 | 單一 Go 執行檔 | `deja restore <path>` |
| 向後紀錄型 MCP 伺服器 | 安裝後從空開始 | 明確寫入或觀察者 hook | 背景行程 / LLM 呼叫 | 無 |
| 原始紀錄 grep | 完整文字檔 | 無須 | 人工比對，雜訊高 | 無 |

方法細節請見[比較方法說明](https://vshulcz.github.io/deja-vu/guide/compare.html)。

</details>

## 設定與常見問題

<details>
<summary><b>~/.config/deja 下的設定檔</b></summary>

- `policy.json`（`DEJA_POLICY_FILE`）：依來源設定啟用規則（`local` / `imported` 在 `search` / `mcp` / `auto` 下的控制）、`ignore` 路徑萬用字元、`auto_index`、`search_only`。
- `exclude`：每行指定要跳過的專案名稱、路徑樣式或 `harness:<name>` 來源（`DEJA_EXCLUDE_PROJECTS`、`DEJA_EXCLUDE_HARNESSES`）。
- `projects`：`<path> = <name>` 對應表，將多個 worktree 合併歸入同一專案。
- `rules.md`：透過 `deja rules sync` 同步至已安裝代理規則檔的常駐準則。
- Hook 詳略度：`DEJA_RECALL=safe`（預設，2 KB / 3 個工作階段）、`aggressive`（4 KB / 6 個工作階段）或 `off`。

</details>

<details>
<summary><b>多工作樹專案與完整解除安裝</b></summary>

在 `~/.config/deja/projects` 設定對應（例如 `~/work/repo = work`）後執行 `deja index --rebuild`。若要完全清除所有狀態與 hooks：

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## 文件

- [快速入門](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [系統架構](../ARCHITECTURE.md) · [CLI 與設定參考](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [壓縮恢復機制](../compaction.md) · [安全模型](../SECURITY-MODEL.md) · [工作階段格式登錄表](https://vshulcz.github.io/deja-vu/registry/README.html)
- [工作階段儲存位置](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [基準評測](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## 貢獻與支援

提交 Pull Request 前請先執行 `make build test lint`；詳見 [CONTRIBUTING.md](../../CONTRIBUTING.md) 與 [ROADMAP.md](../../ROADMAP.md)。新增代理支援請從 [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers) 開始。

請至 [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) 回報錯誤，安全性問題請依 [SECURITY.md](../../SECURITY.md) 通報。

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
