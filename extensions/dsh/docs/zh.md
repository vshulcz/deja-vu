# dsh-deja

[![#1 Go Repository Of The Day](https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go)](https://trendshift.io/repositories/83640) [![GitHub Stars](https://img.shields.io/github/stars/vshulcz/deja-vu?style=social)](https://github.com/vshulcz/deja-vu)

<!-- ext-lang-switcher:start -->
[English](../README.md) | 简体中文 | [日本語](ja.md) | [한국어](ko.md) | [Русский](ru.md)
<!-- ext-lang-switcher:end -->

**[★ vshulcz/deja-vu](https://github.com/vshulcz/deja-vu)** 扩展 · [中文主文档](../../../docs/readme/README.zh.md) · [在线文档](https://vshulcz.github.io/deja-vu/zh/) · [在线演示](https://vshulcz.github.io/deja-vu/view/) · [评测](https://vshulcz.github.io/deja-vu/guide/benchmarks.html) · [与同类对比](https://vshulcz.github.io/deja-vu/guide/compare.html)

面向 DeepSeek Harness（`dsh`）与 DSH Desktop（`anywhere-labs/dsh-desktop`）的 `session-query` 插件。除了 DSH 自身的对话历史，deja 还索引 Claude Code、Codex、Cursor、opencode、Antigravity、Grok Build、Kimi、Cline、Zed 等其他五十四个智能体本来就写在磁盘上的会话文件。不需要提前录制：历史已经在那里，包括安装 deja 之前的那些月份。如果你上周才转到 dsh，上周之前做过的事仍然可以在 dsh 里查到（全部由本地单文件 Go 二进制 `deja` 与 BM25 索引完成，无 LLM，可用 `DEJA_OFFLINE=1` 关闭每日检查）。

![deja-vu 演示](https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif)

## 安装

通过 npm 或 GitHub 源码直接安装到 `web` profile（必须携带 `--profile`）：

```sh
dsh plugin --profile web add dsh-deja
# 或直接从仓库路径安装开发版：
dsh plugin --profile web add github:vshulcz/deja-vu#path:extensions/dsh
```

若系统未预先安装 `deja`，请配置 `DEJA_BIN`，或使用安装脚本 / Homebrew 一并完成全机 53 款智能体与 `$DSH_HOME/plugins/deja/` 的配置：

```sh
NPM_CONFIG_REGISTRY=https://registry.npmmirror.com npx @vshulcz/deja-vu install --auto
brew install deja-vu && deja install --auto
winget install vshulcz.deja-vu
curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh && deja install --auto
npx @vshulcz/deja-vu doctor --sources
```

常用终端命令：

```sh
deja "jwt refresh token"             # 检索过往跨智能体会话历史
deja handoff --to codex              # 在智能体之间交接目标、决策与待办
deja sync ssh devbox                 # 通过 SSH 在多台机器间同步加密会话与记忆
deja blame internal/auth/jwt.go:42   # 追踪代码行来源会话
```

## 插件内容

### 六个智能体工具

| 工具 | 作用 |
|---|---|
| `deja_recall` | 按错误信息、主题或标志词搜索跨智能体会话历史 |
| `deja_session` | 拉取命中片段前后的完整对话轮次 |
| `deja_blame` | 查找修改过指定文件或 `path:line` 的历史会话 |
| `deja_fix` | 查找上次修通同类错误所使用的命令 |
| `deja_how` | 查看此项目里实际运行过的构建与测试参数 |
| `deja_remember` | 记录不再反复推导的项目约定 |

- **`/deja <...>` 命令**：在聊天输入框中直接带过滤条件检索历史。
- **独立挂载与界面**：运行 `deja install dsh-auto` 或安装后，`dsh web`（以及 `tui`、`headless`、`sdk` 模式）会加载侧边栏与查询接口；若要关闭自动注入可在 YAML 配置设 `autoRecall: false`（可同时设 `autoFileNotes: true` / `autoFailureNotes: true` 保留文件与失败命令提示）。

## 搜索快捷键与面板控制

在 `Settings → Deja` 中可查看或自定义全部交互控制：

- **Mod+F**（或 **Mod+Alt+F** / macOS 上的 **Cmd+Option+F**）：打开当前对话工作区的检索框；生成注入指令时可写 `/deja --session <bare session UUID> -- <your draft>` 将范围限定到单次会话。
- **Mod+Shift+K**（macOS **Cmd+Shift+K**）：打开全工作区跨智能体快速检索。
- **Mod+K**：唤醒面板并在开启 **DSH conversations only** 开关后只查 DSH 会话（单次最多返回 20 条命中）。
- **Linux 浏览器快捷键冲突规避**：部分 Linux 桌面浏览器占用上述组合时，可使用备用快捷键 **`Mod+/`**、**`Mod+Shift+,`**、**`Mod+Shift+.`**（对应配置键 `shortcuts.open`）。

## 自定义快捷键

在 `Settings → Deja` 里点击 **`session.search`** 旁的 **Change shortcut** 即可录制新按键，**Restore default** 恢复默认值，**Remove** 解绑该快捷键。底层面板由 **dsh-deja package host plugin** 提供路由 `/api/deja-search`；请求 `/api/deja-search?probe=1` 返回 `{"ok": true, "plugin": "dsh-deja"}` 即表示与本地 `deja search` 后端打通。

## 实现接入细节

- **对话上下文钩子**：通过 `ctx.systemPrompt.context` 与 `agent/pre-step`（支持 `dsh 0.1.1-rc.2` 及以上）写入 `additionalContext` / `systemMessage`。
- **HTTP 与 CLI 接口**：插件暴露 `/api/deja-notes`（底层调用 `--plain`）供 `client.js` 读取；`GET /api/deja-search` 转调 `deja search --harness deepseek --json --limit 20 -- <query>`，设置 20 秒超时、2 MiB 输出上限与 500 字符查询上限。
- **侧边栏挂载槽位**：基于 `data-slot="sidebar.workspaces"`、`aria-expanded` 与 `_listArea` 实现可折叠侧边栏卡片（针对 DSH `0.2.1-rc.5` 优化兼容）。

## 测试搜索控件

```sh
node --test extensions/dsh/test/*.test.js
```

无构建环境下的浏览器交互测试页面位于 `extensions/dsh/test/search-browser.html`（通过 React 18 CDN 直接打开运行）。

## 基准评测

| 召回率 | Token 用量 | 索引与检索耗时 |
|---|---|---|
| LongMemEval-S **97.2% R@5**（470 题清洗后测得 88.9% hit@1） | **token 减少 58%**（同一仓储重复任务） | **13.6 秒**索引 19,195 个历史会话 / 跨越 53 个编程智能体的检索仅 **0.7 ms** |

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
| **deja-vu** | **有** — 53 款智能体（`36/100` hit@5） | **无需**（`$0`） | **477 tokens**（1 个工具） | **13.6 秒**（中位 `97 ms`） | **18.6 MB** Go 二进制，无常驻进程 |
| [claude-mem](https://github.com/thedotmack/claude-mem) | 无 — 从零记录（`0/100`） | 需要（模型观察器） | 2,307 tokens（15 个工具） | —（仅向后记录） | Bun 进程 + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | 需执行 `mine`（`20/100` hit@5） | 本地嵌入模型 | 8,183 tokens（45 个工具） | 约 3 小时（中位 `2.6 s`） | 312 MB + 168 MB 模型 + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | 导入 Claude JSONL（`34/100`） | 可选（无密钥 BM25） | 745 tokens（7 个工具） | 95 秒（中位 `145 ms`） | 689 MB npm + 28 MB 引擎，4 端口 |
| [Mem0](https://github.com/mem0ai/mem0) | 无 — 仅向后记录 | 需要（`gpt-5-mini` / API） | 托管 / Docker / SDK | —（仅向后记录） | 云端 API 或 Docker 服务 |

<sub>[★ vshulcz/deja-vu](https://github.com/vshulcz/deja-vu) · [第零天基准评测](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [完整对比](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval 与 LoCoMo 运行记录](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)</sub>

## 仓库记忆与跨智能体接力

通过独立的团队 Git 仓库共享已验证的决策、踩坑与交接记录（`deja team init --remote <url>`、`deja remember --scope team`、`deja team sync`）。条目在写入前自动脱敏，保存在 `~/.config/deja/teams/` 下的按成员分片 JSONL 中（在信任策略中配置 `{"activations":{"auto":{"team":false}}}` 可关闭 hook 注入）。[了解更多](https://vshulcz.github.io/deja-vu/zh/guide/repo-memory.html)。

开发到一半需要切换工具？运行 `deja handoff --to <agent>`（或通过 MCP 调用 `handoff`），即可将当前会话的目标、已定决策、修改过的文件、通过的检查与待办工作直接交给另一个编程智能体。

## 不会做什么

索引严格留在 `~/.cache/deja/index.db`（可通过 `DEJA_INDEX_DIR` 移动），除非你显式运行 `deja embed`，否则不会发送任何数据给外部嵌入模型或云服务。`sk-*`、`ghp_*`、`AKIA*` 与 `Bearer` 密钥会在建立索引时自动清除，且从不改写原始会话文件。

## 许可证

[deja-vu](https://github.com/vshulcz/deja-vu) 生态组件。MIT 协议。

<!-- source-sha256: b78b0a989c16935a -->
