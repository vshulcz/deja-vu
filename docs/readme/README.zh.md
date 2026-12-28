<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>为 Claude Code、Codex、Cursor、OpenCode、Gemini CLI（+52 款）提供即用型本地记忆 — 直接读取磁盘上已有的会话日志。</b><br>
跨智能体会话交接 &middot; 跨机器加密 SSH 同步 &middot; <b>0</b> 次 LLM 调用，<b>$0</b> API 费用 &middot; 本地倒排索引 &middot; 单文件 Go 二进制。</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | 简体中文 | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">官网</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">在线演示</a> &middot; <a href="https://vshulcz.github.io/deja-vu/zh/guide/getting-started.html">中文文档</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">基准评测</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">竞品对比</a> &middot; <a href="../ARCHITECTURE.md">架构设计</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu 从过往会话历史中回答问题"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # 安装并自动接入检测到的智能体（约 10 秒）
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>也支持 Homebrew、Scoop / winget、国内 npm 镜像，以及 Claude Code、Codex、Gemini CLI、opencode 原生插件 — 详见 <a href="#install">安装</a>。</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # 跨越 57 款编程智能体的词法与结构化搜索
$ deja handoff --to codex              # 在智能体之间移交目标、决策与待办工作
$ deja sync ssh devbox                 # 通过 SSH 在多台机器间同步加密会话与记忆
$ deja restore internal/auth/jwt.go    # 找回在 git commit 前被覆盖的编辑片段
$ deja blame internal/auth/jwt.go:42   # 追踪是哪次智能体会话编写或替换了某一行
```

## 概览

编程智能体已经把对话记录保存在本地 JSONL 和 SQLite 存储中（`~/.claude`、`~/.codex`、Cursor `state.vscdb`、OpenCode、Gemini CLI、Hermes 以及其余已接入的客户端）。`deja` 直接原地索引这些历史记录，写入 `~/.cache/deja` 下的只追加倒排索引，并通过终端 TUI、CLI、MCP 服务器和生命周期 hooks 对外提供统一记忆。

- **安装即用，追溯已有历史。** 无需后台捕获守护进程或 API 密钥，安装后即可立刻检索全部 [五十七个编程智能体](#supported-harnesses) 的存量会话。
- **跨 `/compact` 与上下文重置留存记忆。** 在压缩开始前提取待办任务、已敲定决策、相关文件与验证命令，并在下一轮触发时注入有界恢复包（[详情](../compaction.md)）。
- **跨智能体无缝交接（`deja handoff`）。** 把目标、持久约束、改动文件、已通过校验及未完成事项在智能体之间交接。
- **跨机器加密 SSH 同步（`deja sync ssh`）。** 通过一条 SSH 命令在本地工作站与远程开发机之间同步加密会话增量、固定记忆与删除标记。
- **代码找回与溯源（`deja restore`、`deja blame`）。** 索引每次编辑替换片段、打开过的文件及带退出码的命令输出，找回未提交却被覆盖的代码修改，并将提交或代码行映射回起源会话。
- **决策生命周期与陈旧度预警。** 团队知识条目可通过 `deja remember --scope team --topic <key>` 更新或用 `deja team retract <id>` 撤回。当引用的工作区文件在会话后发生变动时，搜索结果会自动给出提示。
- **基于 Git 的团队记忆。** 通过 `deja remember --scope team` 将脱敏后的决策与踩坑写入团队专用 Git 仓库，不在代码库里留下文件（[详情](#team-memory)）。
- **增量索引与凭证脱敏。** 只追加 `records.bin`、token 分桶叠加层与带水位线的 `manifest.gob` 让重复新鲜度检查保持在约 50 ms，索引占用约为多 GB 原文体积的 ~4%；已知密钥在建索引时直接脱敏（[架构](../ARCHITECTURE.md)、[隐私](#privacy)）。

<!-- compare:start -->
### 对比主流记忆方案

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| 工具 | 已有历史（第零天） | 需要 LLM / 密钥 | MCP schema 开销 / 轮 | 索引 19,195 个会话 | 运行时体积 |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **支持** — 57 款智能体（`36/100` hit@5） | **不需要**（`$0`） | **477 tokens**（1 个工具） | **13.6 s**（`97 ms` p50） | **18.6 MB** 单文件 Go 二进制，无常驻进程 |
| [claude-mem](https://github.com/thedotmack/claude-mem) | 不支持 — 从空开始（`0/100`） | 需要（模型观察器） | 2,307 tokens（15 个工具） | —（仅向后记录） | Bun 进程 + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | 需执行 `mine`（`20/100` hit@5） | 本地嵌入模型 | 8,183 tokens（45 个工具） | 约 3 h（`2.6 s` p50） | 312 MB + 168 MB 模型 + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | 导入 Claude JSONL（`34/100`） | 可选（无密钥 BM25） | 745 tokens（7 个工具） | 95 s（`145 ms` p50） | 689 MB npm + 28 MB 引擎，4 端口 |
| [Mem0](https://github.com/mem0ai/mem0) | 不支持 — 仅向后记录 | 需要（`gpt-5-mini` / API） | 托管 / Docker / SDK | —（仅向后记录） | 云端 API 或 Docker 服务 |

<sub>97.2% R@5 为 LongMemEval-S（全部 500 题）；36/100 hit@5 为更严格的 100 条原始记录第零天评测。每个驱动、测试语料及 `tools/list` token 统计（`tiktoken o200k_base`）均已随仓库提供 — [第零天基准评测](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [完整对比](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval 与 LoCoMo 运行记录](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)。</sub>
<!-- compare:end -->

## 交互式搜索

不带参数运行 `deja` 会启动终端搜索界面，优先列出未提交改动关联的会话与项目最近历史。

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="交互式终端搜索与跨智能体交接"></p>

- **浏览定位：** `↑↓` 选择会话，`↵` 在命中位置打开，`/` 在当前记录内搜索，`]` / `[` 按用户轮次跳转，`^s` 切换相关性/时间排序（`deja search --sort date`）。
- **条件筛选：** 按智能体前缀（`codex:`）、时间范围（`today`、`yesterday`、`week`、`month`）或项目（`in:<项目>`）过滤。
- **后续操作：** `r` 在原智能体中恢复会话；`o` 交接给其他智能体；`tab` 在当前项目、全部项目和 **Deleted**（已被原客户端删去但索引仍保留的会话）间切换（`R` 还原、`D` 删除、`?` 查看全部快捷键）。

<a id="install"></a>

## 安装

`install.sh` 将二进制安装到 `~/.local/bin`；`deja install --auto` 自动为检测到的智能体配置 MCP 召回与生命周期 hooks，并完成首次索引（约 10 秒）。

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="首次运行索引摘要与示例查询"></p>

<details>
<summary><b>包管理器、国内镜像、Windows（Scoop / winget）、原生插件与纯二进制用法</b></summary>

若网络直连 `raw.githubusercontent.com` 受限，可直接使用国内 npm 镜像安装同版本：

```sh
npm i -g @vshulcz/deja-vu --registry=https://registry.npmmirror.com && deja install --auto
```

其他安装途径：`brew install deja-vu`、`mise use -g aqua:vshulcz/deja-vu`、`nix run github:numtide/llm-agents.nix#deja-vu`、`go install github.com/vshulcz/deja-vu/cmd/deja@latest`，或直接运行 `npx @vshulcz/deja-vu "查询词"` 零安装体验。桌面端 MCP 客户端可在[最新发布](https://github.com/vshulcz/deja-vu/releases/latest)中打开已签名的 `.mcpb` 扩展包。

Codex CLI、opencode、Claude Code、Gemini CLI、Qwen 与 OpenClaw 也支持通过各自官方插件市场安装（配合 Cursor 的 [`cursor-plugin/`](../../cursor-plugin/) 和 Antigravity 的 [`antigravity-plugin/`](../../antigravity-plugin/)；Copilot CLI 仅从 bundle 安装 skill — 请运行 `deja install copilot-auto` 启用 hooks 与 MCP）：

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` 仅支持 macOS 与 Linux，在 Windows 下会退出并提示 `unsupported OS`。Windows 请使用 Scoop 或 winget 安装，或从[最新发布](https://github.com/vshulcz/deja-vu/releases/latest)下载 `deja-vu_<version>_windows_amd64.zip` 并将解压后的可执行文件放入 `PATH`：

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

只使用单一 `deja` 二进制即可完成建索引、搜索、`show`、`ctx` 与 `blame`；是否运行 `deja install` 接入 MCP 与 hooks 完全可选（optional）。未执行配置前，`deja doctor` 会将检测到的 MCP 目标标注为 `config missing` 或 `not-wired`。对于依赖 CLI skill 而非 MCP 的智能体，`deja install` 会写入 `~/.agents/skills/deja-search/SKILL.md`（[`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)）。运行 `deja install --all` 可只接入 MCP 而不安装会话启动 hooks；详见[智能体接入指南](https://vshulcz.github.io/deja-vu/guide/agents.html)。

</details>

<details>
<summary>用户级规则与指导写入目标</summary>

`install` 还会为检测到的智能体写入用户级指导规则：Claude Code、Codex、opencode、Gemini CLI、Antigravity、Qwen、GigaCode CLI、Kimi Code、pi、Senpi、Copilot、VS Code Copilot Chat、Goose、OpenClaw、Hermes、Roo Code、omp、Amp、prime-agent、DeepSeek Harness、Continue、Crush、CodeBuddy Code、WorkBuddy、Zed、TRAE CLI、TRAE IDE、Muse Code、CodeWhale、ZCode 与 Junie 均写入各自的规则文件（或遵循设置的 `XDG_CONFIG_HOME`）。重复运行只会更新 deja 标记块或 skill，不改动用户的其他规则。传入 `deja install --all --no-guidance` 可跳过规则写入；Grok Build、Devin CLI 与 Ante 读取位于 `~/.agents/skills` 的共享 skill（旁边的 `~/.grok/GROK.md` 供同名社区 CLI 读取）。Cursor 没有单一用户级指令文件，因此会在 `~/.agents/skills` 获得共享 skill，并在判断相关时按需触发。Kilo Code、gajae-code、Kimchi、Command Code、Cherry Studio 与 Reasonix 写入 skill，MiniMax Code 在插件包内提供，Kiro 则从自身安装目标获得 skill 与 steering 文件。

</details>

<a id="team-memory"></a>

## 团队记忆

通过团队专属 Git 仓库共享经过验证的项目决策、避坑记录与工作交接，而不在项目工作树中添加额外文件：

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

团队成员只需在任意 Git 服务器或 bare 仓库上执行 `deja team join <git-url>` 即可接入。条目在写入前会自动脱敏（移除或拦截密钥、本地主目录路径及私有主机名），按成员分片以 JSONL 存储，并在加载时应用可信分级与 Git blob 哈希过期校验。详见[命令参考指南](https://vshulcz.github.io/deja-vu/guide/commands.html)。

在 GitHub Actions 中也可无需单独安装步骤直接调用：

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## 隐私

索引构建与全文检索完全在本地运行，不调用外部推理服务。仅当显式执行 `deja update`、`deja sync ssh`、`deja doctor` 版本检查、已配置的 `deja embed` 向量端点，以及每日一次的版本检查（设置 `DEJA_OFFLINE=1` 或 `DEJA_NO_UPDATE_NOTICE=1` 可关闭）时才会发起网络请求。

已知凭据形态（云厂商/模型 API 密钥、Bearer Token、JWT、PEM/PGP 私钥块、带认证信息的 URL、CLI 密码参数、高熵变量赋值）在建立索引时都会被替换为 `[redacted:<kind>]`，同时保留前后上下文可供检索。`deja secrets [--scrub]` 可扫描并可选清理原始会话记录中的密钥（自动备份原件）；`deja forget` 可跨越重建永久排除指定会话；`~/.config/deja/exclude` 支持按项目路径、名称或整类客户端（`harness:opencode`）过滤。详见[安全模型](../SECURITY-MODEL.md)。

## CLI 与 MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| 命令 | 用途 |
| --- | --- |
| `deja <query>` | 跨全部存储的多词 AND 与精确短语搜索；精确词未命中时自动回退词形与近似拼写（如 `code` 命中 `opencode`）。支持 `--sort date`、`--harness`、`--project`、`--since`、`--role`。 |
| `deja` | 启动交互式 TUI 搜索。 |
| `deja handoff [id]` | 从当前最近会话重构停止点（`handoff`），或导出跨智能体交接包（`--to <harness>`、`--all`）。 |
| `deja blame <path>[:line\|rev\|range]` | 列出讨论或修改过某文件的会话，结合 git 提交与编辑记录追踪代码行归属（`--attribution`、`--json`），或追溯提交来源。 |
| `deja review [rev\|range]` | 汇总工作区 diff 或提交区间涉及文件对应的历史会话与精选笔记。 |
| `deja how <tool>` | 检索本环境中曾实测通过的命令调用与参数写法。 |
| `deja fix <error>` | 检索同一报错文本之后实际成功解决问题的命令记录（绝不返回破坏性操作）。 |
| `deja team <subcommand>` | 基于 Git 的团队共享记忆（`init`、`join`、`sync`、`status`、`search`、`show`、`verify`、`retract`、`queue`、`leave`）。 |

<details>
<summary>会话查看、整理、同步与诊断命令</summary>

| 命令 | 用途 |
| --- | --- |
| `deja ctx <query>` | 输出带变更代码片段的 Markdown 上下文摘要，便于直接注入提示词。 |
| `deja recall <words>` | 与 MCP `recall` 模式一致的 ~4 KB 有界片段页（设置 `DEJA_RECALL_GLOBAL=1` 取消当前项目优先偏置）。 |
| `deja orient` | 汇总最近执行的命令、涉及的文件和反复出现的错误。使用 `--since 7d --json` 可查看过去七天的结果及对应的来源会话。 |
| `deja resume <id>` | 在原智能体中重新打开指定会话（`--app` 支持唤起 Codex 桌面端）。 |
| `deja restore <path>` | 找回被智能体覆盖但尚未提交的 `old_string` 编辑原貌（不会自动覆盖工作区文件）。 |
| `deja remember "<fact>"` | 保存持久化的本地笔记或团队记忆条目（`--scope`、`--kind`、`--topic`、`--tag`、`--project`）。 |
| `deja sync export\|import\|ssh` | 基于水位线、幂等且仅追加的跨机器记忆同步。 |
| `deja stats` | 查看存储统计与索引状态。 |
| `deja secrets [--scrub]` | 扫描或清理原始会话记录中的疑似凭据泄露。 |
| `deja rules [sync\|candidates]` | 从 `~/.config/deja/rules.md` 同步常驻规则或从纠错对话中提取候选规则。 |
| `deja doctor [--sources\|--secrets\|--json]` | 检查数据保留设置、已清理会话、可恢复片段以及 hook/MCP 接入状态。 |
| `deja doctor [--deep]` / `deja mcp` | 校验存储一致性，并启动 stdio（`--http` 启动 Streamable HTTP）MCP 服务。 |

</details>

参考文档：[CLI 命令参考](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON 输出规范](../json-output.md)。

### MCP 工具

`deja mcp` 仅注册 **1 个工具** `deja`，通过 `mode` 参数路由不同查询（每轮仅占 477 schema tokens；为兼容旧配置，`tools/call` 仍兼容原先的六工具调用名）。使用 `deja mcp --context-search` 则按 Qwen Code External Context MCP Profile v1 暴露单一 `context_search` 工具（[详情](../registry/qwen.md)）。

<details>
<summary>工具定义与模式说明</summary>

| 工具 | 参数 | 返回值 |
| --- | --- | --- |
| `deja` | `mode`、`q`、`scope?`、`kind?`、`topic?`、`body?`、`harness?`、`project?`、`since?`、`limit?`、`offset?`、`role?` | 下表各模式对应的有界响应内容。 |

| 模式 | `q` | 其他参数 | 返回值 |
| --- | --- | --- | --- |
| `recall` | 1–3 个精确词（路径、报错、参数或符号） | `harness?`、`scope?`、`limit?`、`offset?` | 限制在 4 KB 内的紧凑片段。 |
| `context` | 检索词或会话 ID | `harness?` | 长度受限的摘要，包含修改过的代码片段。 |
| `show` | 完整且准确的会话 ID | `harness` (必填)、`role?` (`user` / `assistant`)、`offset?`、`limit?` | [已索引的对话](../INTEGRATING.md#reading-a-session-over-mcp)。将 `next_offset` 的值作为下一次请求的 `offset`，直到该值为 `null`。 |
| `blame` | 文件路径（可选 `:line`）、commit 或 `rev..rev` 区间 | `harness?`、`project?`、`scope?`、`since?`、`limit?`、`all?` | 相关会话、行级归属或提交起源。 |
| `fix` | 报错原文 | `scope?`、`limit?` | 同报错之后实际执行成功的修复命令。 |
| `how` | 命令或工具名（如 `go test`） | `project?`、`scope?`、`limit?` | 在本机观测到过的真实调用与参数。 |
| `orient` | 留空或项目主题 | `project?`、`scope?`、`since?`、`limit?` | 项目中的常用命令、活跃文件和反复出现的错误。 |
| `remember` | 事实或决策 | `project?`、`scope?`、`kind?`、`topic?`、`body?`、`tags?` | 保存持久化的本地笔记或团队记忆条目。 |
| `handoff` | 会话 id、目标智能体名或留空获取当前停止点 | `harness?`、`project?`、`scope?` | 结构化任务交接包或当前项目工作停止点。 |
| `review` | 工作区、diff 或 Git 修订 | `harness?`、`project?`、`scope?`、`limit?` | 改动文件关联的历史会话与笔记。 |

</details>

<a id="supported-harnesses"></a>

## 支持的智能体

全部五十七个编程智能体共用同一份本地索引、CLI 与 MCP 服务（支持 `DEJA_*_ROOT` 与上游目录环境变量；详见[会话格式注册表](https://vshulcz.github.io/deja-vu/registry/README.html)）。TRAE IDE 的聊天库采用加密存储，因此 `deja install trae-ide` 负责接入 MCP 与 skill（在 IDE 设置启用后可通过 `trae-ide-auto` 挂载 hooks），不做库文件解析。

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>各智能体支持矩阵</summary>

| 智能体 | MCP 召回 | 自动召回 | Skill | 斜杠命令 | 恢复 | 交接 | 前置条件 |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | 粘贴 | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | 粘贴 | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 粘贴 | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 粘贴 | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | 粘贴 | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 粘贴 | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | 粘贴 | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | 粘贴 | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | 粘贴 | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | 粘贴 | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | 粘贴 | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | 粘贴 | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 粘贴 | sqlite3 |

✅ 可用 &middot; — 可实现，待补充 &middot; ✕ 工具无此机制 &middot; ⚠ 等待上游支持 &middot; ? 未测试

</details>
<!-- matrix:end -->

<details>
<summary><h3>拥有独立扩展包的客户端</h3></summary>

`deja install --auto` 会直接接好所有集成；对于偏好通过生态自身包管理器安装的用户，同样提供以下扩展并可无缝共存、不重复注册：

<!-- packages:start -->
| 智能体 / 客户端 | 扩展包 | 安装命令 |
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

**OpenClaw 可选的逐轮召回。** OpenClaw 2026.8.1 及以上版本要求为插件的 `before_prompt_build` 钩子开启 `hooks.allowConversationAccess`。该权限让 deja 将当前提示与本地会话索引匹配，并向模型提供相关历史。会话开始时的召回无需此权限。如需开启，请运行

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

独立智能体 skill（`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`、`openclaw skills install @vshulcz/deja-search`、`hermes skills install vshulcz/deja-vu/skills/deja-search`）直接驱动已安装的 `deja` 二进制。

</details>

## 语义召回（可选）

设置 `DEJA_EMBED_URL` 将 `deja embed` 指向本地 Ollama、LM Studio 或兼容 OpenAI 接口的向量端点，即可在 BM25 基础上开启混合向量重排。未配置端点或端点不可达时，词法检索与 MCP 召回仍正常运作。

<details>
<summary>端点环境变量、指令前缀与向量边车文件说明</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

当 `DEJA_EMBED_URL` 未显式设置时，除非指定 `DEJA_EMBED_OFF=1` 或 `DEJA_EMBED_URL=off`，`deja embed` 会探测 `localhost:11434` 与 `localhost:1234`。私有鉴权端点请使用 `DEJA_EMBED_KEY`（`OPENAI_API_KEY` 仅发送至 `https://api.openai.com`）。需要区分 query/passage 前缀的模型可设置 `DEJA_EMBED_QUERY_PREFIX` 与 `DEJA_EMBED_PASSAGE_PREFIX`。

向量数据保存在 `index.db` 同目录的 `.vectors.bin` 中。对于 1,024 维模型，每 1k 条消息的 float32 向量约占 4 MB。发送向量化前已完成脱敏且每条截断至 ~2k 字符以内。

</details>

## 基准评测

在 LongMemEval-S 上测得 88.9% hit@1（470 题清洗子集）——并在全部全集上达到 `88.2% hit@1`、`97.2% R@5`（全部 500 题），LoCoMo `71.9% hit@1`，重复仓库任务降低 `58%` token 消耗，进程内检索延迟 `0.7–0.8 ms`（`go run ./scripts/bench recall`）。所有可复现驱动均随仓库提供（[基准评测指南](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)）。

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">召回率<br><b>97.2% R@5</b>（LongMemEval-S）<br><sub>全部 500 题</sub></td>
<td align="center" width="33%">Token 成本<br>重复任务 <b>token 减少 58%</b><br><sub>53,558 vs 126,222 · 每轮 477 schema tokens · 0 LLM 调用</sub></td>
<td align="center" width="33%">速度<br><b>13.6 s</b> 索引 19,195 个会话<br><sub>进程内 0.7–0.8 ms · 首次回答 26 ms · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100 条中英双语排序回归门禁
go run ./scripts/bench context    # 30 条预设任务链与负样本对照
go run ./scripts/bench block      # 上下文压缩与会话启动结论留存测试
go run ./scripts/bench prompt     # 逐轮自动触发精确率与误触发套件
go run ./scripts/bench ingest     # 增量追加、重写与重命名开销测试
go run ./scripts/bench read       # SQLite 会话解析吞吐基准
```

<details>
<summary>实测数据与架构对比</summary>

- **LongMemEval-S / LoCoMo：** 仓库 [`docs/benchmarks/`](../benchmarks/) 下记录的 JSON 基准产物显示：`88.9% hit@1`（470 题清洗集）、`88.2% hit@1` / `97.2% R@5`（全部 500 题），以及 LoCoMo `71.9% hit@1`。
- **任务 token 成本（`Bench` A/B 对照）：** 无记忆时消耗 126,222 tokens，开启记忆后降至 53,558 tokens（**减少 `58%`**）；在交替进行的 11 轮对照试验中为 52,815 vs 103,443 tokens（**减少 `~49%`**）。
- **真实存储实测延迟（2,419–2,754 个会话、179k–358k 条消息、1.9–5.7 GB）：** 进程内检索中位数 0.7–0.8 ms（LongMemEval-S 长草堆约 ~15 ms），CLI 端到端（含新鲜度检查）约 `~0.2–0.25 s`，无新增变化检查约 `~50 ms`，索引空间占比约为 `4%`（5.7 GB 对应 232 MB；19k 会话压缩后 185 MB）。

| 方案形态 | 安装前已有历史 | 捕获步骤 | 运行依赖 | 文件恢复 |
| --- | --- | --- | --- | --- |
| **deja-vu**（日志原地索引） | 覆盖 57 款客户端的全部历史 | 无需 | 单文件 Go 二进制 | `deja restore <path>` |
| 向前记录型 MCP 服务 | 安装后从空开始 | 显式写入或模型观察 hook | 后台守护进程 / LLM 调用 | 不支持 |
| 原始记录 grep | 完整文本日志 | 无需 | 人工排查，噪声高 | 不支持 |

方法细节参见[对比方法说明](https://vshulcz.github.io/deja-vu/guide/compare.html)。

</details>

## 配置与常见问题

<details>
<summary><b>~/.config/deja 下的配置文件</b></summary>

- `policy.json`（`DEJA_POLICY_FILE`）：按来源配置激活策略（`local`/`imported` 在 `search`/`mcp`/`auto` 下的开关）、`ignore` 路径通配、`auto_index`、`search_only`。
- `exclude`：按行排除项目名、路径模式或整类客户端（`harness:<name>`，也可用 `DEJA_EXCLUDE_PROJECTS`、`DEJA_EXCLUDE_HARNESSES`）。
- `projects`：`<path> = <name>` 映射表，将同一仓库的多个工作树并入同一项目名。
- `rules.md`：通过 `deja rules sync` 同步到各个智能体规则文件中的常驻指令。
- Hook 注入粒度：`DEJA_RECALL=safe`（默认，上限 2 KB / 3 个会话）、`aggressive`（4 KB / 6 个会话）或 `off`。

</details>

<details>
<summary><b>多工作树合并与完全卸载</b></summary>

在 `~/.config/deja/projects` 中配置映射关系（如 `~/work/repo = work`）后运行 `deja index --rebuild`。若需彻底移除状态与所有已注入 hooks：

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## 文档

- [快速开始](https://vshulcz.github.io/deja-vu/zh/guide/getting-started.html) · [架构设计](../ARCHITECTURE.md) · [CLI 与配置参考](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [压缩上下文恢复](../compaction.md) · [安全模型](../SECURITY-MODEL.md) · [会话格式注册表](https://vshulcz.github.io/deja-vu/registry/README.html)
- [会话存储位置](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [基准评测](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## 参与贡献与支持

提交 PR 前请运行 `make build test lint`；详见 [CONTRIBUTING.md](../../CONTRIBUTING.md) 与 [ROADMAP.md](../../ROADMAP.md)。新增客户端解析器可从 [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers) 入手。

错误反馈请提交至 [GitHub Issues](https://github.com/vshulcz/deja-vu/issues)，安全问题请按 [SECURITY.md](../../SECURITY.md) 报告。

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
