# `@vshulcz/magpie-deja` — deja-vu 的 Magpie 网关钩子

<!-- ext-lang-switcher:start -->
[English](../README.md) | 简体中文 | [日本語](ja.md) | [한국어](ko.md) | [Русский](ru.md)
<!-- ext-lang-switcher:end -->

[![#1 Go Repository Of The Day](https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go)](https://trendshift.io/repositories/83640) [![GitHub Stars](https://img.shields.io/github/stars/vshulcz/deja-vu?style=social)](https://github.com/vshulcz/deja-vu)

**[★ vshulcz/deja-vu](https://github.com/vshulcz/deja-vu)** 扩展 · [中文主文档](../../../docs/readme/README.zh.md) · [在线文档](https://vshulcz.github.io/deja-vu/zh/) · [在线演示](https://vshulcz.github.io/deja-vu/view/) · [评测](https://vshulcz.github.io/deja-vu/guide/benchmarks.html) · [与同类对比](https://vshulcz.github.io/deja-vu/guide/compare.html)

> 面向 Claude Code、Codex、Cursor、Gemini CLI、OpenClaw、Hermes 及其他五十六个智能体的本机跨工具会话记忆索引（零大模型依赖、单 Go 二进制）。

![deja-vu 演示](https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif)

> 在所有通过 [Magpie](https://github.com/yetone/magpie) 发往上游模型的对话请求里，自动附带来自本地 56 款其他编程智能体（Claude Code、Codex、Cursor、Gemini CLI、OpenClaw、Hermes 等）的跨智能体历史记忆。

基于单文件 Go 二进制 `deja` 与本地 BM25 全文索引运行，支持 OpenAI（`chat`、`responses`）、Anthropic（`anthropic`）和 Gemini（`gemini`）协议的 Magpie 请求路径，不启用任何额外大模型与云端向量库；除明确运行的命令以及可通过 `DEJA_OFFLINE=1` 关闭的每日版本检查外，扩展自身不产生外发连接。

## 安装

```sh
magpie plugin add @vshulcz/magpie-deja
```

`@vshulcz/magpie-deja` 依赖 `@vshulcz/deja-vu`，若本机 `PATH` 中尚未安装 `deja`，安装插件时会自动拉取对应平台的二进制。首次使用前可执行一次 `deja index` 建立本地会话索引，或运行 `deja install --auto` 为本机支持原生集成的编程工具配置 MCP 工具（`recall`、`fix`、`blame`、`how`、`orient`、`context`、`remember`、`handoff`）与生命周期钩子；当客户端自身已通过 `deja install` 注入记忆时，网关钩子会自动让步，不会重复注入。

```sh
# 国内 npm 镜像 / Homebrew / Windows winget / 安装脚本
NPM_CONFIG_REGISTRY=https://registry.npmmirror.com npx @vshulcz/deja-vu install --auto
brew install deja-vu && deja install --auto
winget install vshulcz.deja-vu
curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh && deja install --auto
```

常用终端命令：

```sh
deja "jwt refresh token"             # 检索过往跨智能体会话历史
deja handoff --to codex              # 在智能体之间交接目标、决策与待办
deja sync ssh devbox                 # 通过 SSH 在多台机器间同步加密会话与记忆
deja blame internal/auth/jwt.go:42   # 追踪代码行来源会话
```

若请求消息中已经包含 `<deja-memory>` 或 `<deja-recall>` 上下文，网关钩子会自动跳过，避免与终端智能体自身已注入的回忆叠写两次。

## 工作机制与数据边界

1. **`onRequest` 调用 `deja hook-prompt --plain`**：直接读取 `~/.cache/deja/index.db`（可通过 `DEJA_INDEX_DIR` 覆写），默认超过 `800ms` 超时直接放行，命中后在用户消息中插入 `<deja-memory>` 区块。**出站请求提示**：注入的历史片段会随这次网关请求发送给上游 LLM 提供方。
2. **严格按项目目录隔离**：默认读取 `ctx.cwd` 作为项目作用域（`allowUnscoped: false`），绝不错误回落到网关进程自己的 `process.cwd()`，仅将该路径传给 `deja hook-prompt`。对于未提供显式工作目录、来自本机所有者的 PI-Desktop 请求，可以从本地项目目录数据库中以只读方式解析已知会话所属的项目；缺失、无效或已删除的会话将被跳过。检索时还会排除 PI-Desktop 单独附加的插件参考内容，但不会修改原始消息。
3. **默认仅限本机来源**：`recallRemote` 默认为 `false`，只在 `ctx.origin === "local"` 或 `ctx.origin === "magpie-key"` 时触发回忆。
4. **双层密钥脱敏**：构建索引时清理一次，插件注入前还通过与 `deja.hooks.mjs` 同源的 `maskSecrets` 再过滤一遍 `sk-*`、`ghp_*`、`github_pat_*`、`AKIA*`、`Bearer`、`PRIVATE KEY`、URL 凭据与 `api_key=...`。
5. **防环路与前缀缓存友好**：检测到 `<deja-memory`、`<deja-recall>` 或 `[deja —` 时不再嵌套注入，且修改放在用户请求消息末尾，不破坏系统提示词的前缀缓存（prompt prefix cache）。

## 配置项

| 选项 | 默认值 | 说明 |
|---|---|---|
| `gatewayTimeoutMs` | `2000` | Magpie 网关自身的 hook 超时（`100`–`30000` 毫秒）。插件会把 `requestTimeoutMs` 限制在该预算之内，避免网关以「gateway request hook failed or timed out」中止 hook。 |
| `requestTimeoutMs` | `800` | 调用 `deja` 子进程的超时时间（允许范围 `50`–`5000` 毫秒，且不超过 `gatewayTimeoutMs` − `150`） |
| `maxBytes` | `4000` | 单次注入记忆的最大字节数（允许范围 `256`–`32768`） |
| `recallRemote` | `false` | 是否对非本地来源的网关请求启用召回 |
| `allowUnscoped` | `false` | 缺少 `ctx.cwd` 时是否仍允许跨全局索引查询 |
| `cwd` | `""` | 显式覆盖当前请求的工作目录 |
| `skipAgents` | `[]` | 跳过网关重复注入的来源列表（例如 `["claude-code"]`） |
| `bin` | `""` | 指定 `deja` 可执行文件的绝对路径 |

## 基准评测

| 召回率 | Token 用量 | 索引与检索耗时 |
|---|---|---|
| LongMemEval-S **97.2% R@5**（470 题清洗后测得 88.9% hit@1） | **token 减少 58%**（同一仓储重复任务） | **13.6 秒**索引 19,195 个历史会话 / 跨越 56 个编程智能体的检索仅 **0.7 ms** |

### 与同类对比

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="第零天召回率、冷启动索引耗时、MCP schema 开销与重复任务 token 消耗对比" width="100%">
    </picture>
  </a>
</p>

| 工具 | 已有历史（第零天） | 需要 LLM / 密钥 | MCP 工具定义开销 / 轮 | 索引 19,195 个会话 | 运行体积 |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **有** — 57 款智能体（`36/100` hit@5） | **无需**（`$0`） | **477 tokens**（1 个工具） | **13.6 秒**（中位 `97 ms`） | **18.6 MB** Go 二进制，无常驻进程 |
| [claude-mem](https://github.com/thedotmack/claude-mem) | 无 — 从零记录（`0/100`） | 需要（模型观察器） | 2,307 tokens（15 个工具） | —（仅向后记录） | Bun 进程 + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | 需执行 `mine`（`20/100` hit@5） | 本地嵌入模型 | 8,183 tokens（45 个工具） | 约 3 小时（中位 `2.6 s`） | 312 MB + 168 MB 模型 + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | 导入 Claude JSONL（`34/100`） | 可选（无密钥 BM25） | 745 tokens（7 个工具） | 95 秒（中位 `145 ms`） | 689 MB npm + 28 MB 引擎，4 端口 |
| [Mem0](https://github.com/mem0ai/mem0) | 无 — 仅向后记录 | 需要（`gpt-5-mini` / API） | 托管 / Docker / SDK | —（仅向后记录） | 云端 API 或 Docker 服务 |

<sub>[★ vshulcz/deja-vu](https://github.com/vshulcz/deja-vu) · [第零天基准评测](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [完整对比](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval 与 LoCoMo 运行记录](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)</sub>

## 仓库记忆与跨智能体接力

通过独立的团队 Git 仓库共享已验证的决策、踩坑与交接记录（`deja team init --remote <url>`、`deja remember --scope team`、`deja team sync`）。条目在写入前自动脱敏，保存在 `~/.config/deja/teams/` 下的按成员分片 JSONL 中（在信任策略中配置 `{"activations":{"auto":{"team":false}}}` 可关闭 hook 注入）。[了解更多](https://vshulcz.github.io/deja-vu/zh/guide/repo-memory.html)。

开发到一半需要切换工具？运行 `deja handoff --to <agent>`（或通过 MCP 调用 `handoff`），即可将当前会话的目标、已定决策、修改过的文件、通过的检查与待办工作直接交给另一个编程智能体。

## 许可证

[deja-vu](https://github.com/vshulcz/deja-vu) 生态组件。MIT 协议。

<!-- source-sha256: db23bec4da11f344 -->
