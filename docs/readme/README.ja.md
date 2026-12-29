<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Claude Code、Codex、Cursor、OpenCode、Gemini CLI（他 52 種）のためのローカル永続メモリ — ディスク上の既存セッション履歴をそのまま参照。</b><br>
エージェント間引き継ぎ &middot; 暗号化 SSH マシン間同期 &middot; LLM 呼び出し <b>0</b> 回、API コスト <b>$0</b> &middot; ローカル転置インデックス &middot; 単一 Go バイナリ。</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | 日本語 | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">公式サイト</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">ブラウザデモ</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">ドキュメント</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">ベンチマーク</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">比較</a> &middot; <a href="../ARCHITECTURE.md">アーキテクチャ</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="過去のセッション履歴から質問に回答する deja-vu"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # 検出されたエージェントをインストールして自動接続（約 10 秒）
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Homebrew、Scoop / winget、および Claude Code・Codex・Gemini CLI・opencode のネイティブプラグインにも対応 — 詳細は <a href="#install">インストール</a>。</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # 57 のコーディングエージェントを横断する語彙＋構造検索
$ deja handoff --to codex              # 目標・合意事項・残タスクを別エージェントへ引き継ぎ
$ deja sync ssh devbox                 # 暗号化されたセッション履歴と記憶を SSH でマシン間同期
$ deja restore internal/auth/jwt.go    # git commit 前に上書きされた編集スパンを復元
$ deja blame internal/auth/jwt.go:42   # 該当行を記述・変更したセッションを特定
```

## 概要

コーディングエージェントはすでにローカルの JSONL や SQLite（`~/.claude`、`~/.codex`、Cursor `state.vscdb`、OpenCode、Gemini CLI、Hermes ほか対応エージェント）へ会話ログを書き出しています。`deja` はそれらをそのまま索引化して `~/.cache/deja` 配下の追記型転置インデックスへ格納し、ターミナル TUI、CLI、MCP サーバー、ライフサイクルフックから瞬時に引き出せるようにします。

- **初日から過去履歴を遡及検索。** 常駐キャプチャデーモンも API キーも不要で、全 [57 のコーディングエージェント](#supported-harnesses) の既存セッションを即座に検索できます。
- **`/compact` やコンテキスト初期化後も文脈を維持。** コンパクション開始時にタスク・決定事項・変更ファイル・検証コマンドを記録し、次のターンで境界付きの復旧パケットを再注入します（[詳細](../compaction.md)）。
- **エージェント間ハンドオフ（`deja handoff`）。** 目標・制約・変更ファイル・通過済みチェック・未完了作業を別ツールへ引き継ぎます。
- **マシン間暗号化 SSH 同期（`deja sync ssh`）。** 1 つの SSH コマンドで手元の開発環境とリモート機の間で暗号化セッション差分・固定メモリ・削除マーカーを同期します。
- **変更の復元と帰属追跡（`deja restore`・`deja blame`）。** 記録済みの編集スパン、開いたファイル、終了コード付きコマンドを索引化し、未コミットの上書きを復元してコミットや行を元セッションへ紐付けます。
- **意思決定のライフサイクルと鮮度検知。** チーム知識のトピックカードは `deja remember --scope team --topic <key>` で更新、または `deja team retract <id>` で取り消しできます。参照ファイルがセッション後に更新された場合も検索結果で通知します。
- **Git によるチームメモリ。** `deja remember --scope team` でマスク済みの決定事項や落とし穴をチーム専用の Git リポジトリに保存し、プロダクト側コードツリーにファイルを追加しません（[詳細](#team-memory)）。
- **増分インデックスと認証情報のマスク。** 追記型 `records.bin`・トークンバケット・ウォーターマーク付き `manifest.gob` により再検査は ~50 ms、複数 GB ストアに対してインデックス容量は約 ~4% に抑えられ、既知の秘密情報はインデックス時にマスクされます（[アーキテクチャ](../ARCHITECTURE.md)、[プライバシー](#privacy)）。

<!-- compare:start -->
### 他ツールとの比較

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| ツール | 既存履歴（初日から） | LLM / API キー | MCP スキーマ負荷 / ターン | 19,195 セッション構築 | ランタイム構成 |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **対応** — 57 エージェント (`36/100` hit@5) | **不要** (`$0`) | **477 tokens** (1 ツール) | **13.6 s** (`97 ms` p50) | **18.6 MB** Go 単一バイナリ、デーモン不要 |
| [claude-mem](https://github.com/thedotmack/claude-mem) | 非対応 — 空から記録 (`0/100`) | 必須 (モデルオブザーバ) | 2,307 tokens (15 ツール) | — (追記のみ) | Bun ワーカー + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | `mine` 経由 (`20/100` hit@5) | ローカル埋め込み | 8,183 tokens (45 ツール) | 約 3 h (`2.6 s` p50) | 312 MB + 168 MB モデル + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Claude JSONL 取込 (`34/100`) | 任意 (キー不要 BM25) | 745 tokens (7 ツール) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB エンジン, 4 ポート |
| [Mem0](https://github.com/mem0ai/mem0) | 非対応 — 追記のみ | 必須 (`gpt-5-mini` / API) | Hosted / Docker / SDK | — (追記のみ) | クラウド API または Docker サーバー |

<sub>計測ドライバ、コーパス、`tools/list` トークン計算 (`tiktoken o200k_base`) は本リポジトリに含まれています — [初日ベンチマーク](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [詳細比較](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval &amp; LoCoMo 計測結果](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)。</sub>
<!-- compare:end -->

## 対話検索

引数なしで `deja` を起動するとターミナル検索 UI が開き、未コミット変更に関わるセッションと直近の履歴を先頭に表示します。

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="対話式ターミナル検索とクロスエージェント引き継ぎ"></p>

- **移動と検索：** `↑↓` でセッション選択、`↵` で一致箇所を開く、`/` でスレッド内検索、`]` / `[` でターン移動、`^s` で関連度順／日付順を切り替え（`deja search --sort date`）。
- **絞り込み：** エージェント名（`codex:`）、期間（`today`、`yesterday`、`week`、`month`）、プロジェクト（`in:<project>`）でフィルタ。
- **アクション：** `r` で元のエージェントで再開、`o` で別エージェントへ引き継ぎ、`tab` で現プロジェクト・全プロジェクト・**Deleted**（削除済みだがインデックスに保持されたセッション）を切り替え（`R` で復元、`D` で削除、`?` でキー一覧）。

<a id="install"></a>

## インストール

`install.sh` はバイナリを `~/.local/bin` へ配置します。`deja install --auto` は検出されたエージェントへ MCP とフックを接続し、初回インデックスを作成します（約 10 秒）。

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="初回インデックスのサマリーとクエリ例"></p>

<details>
<summary><b>パッケージマネージャ・Windows（Scoop / winget）・ネイティブプラグイン・バイナリ単体利用</b></summary>

その他の導入手段：`brew install deja-vu`、`mise use -g aqua:vshulcz/deja-vu`、`nix run github:numtide/llm-agents.nix#deja-vu`、`go install github.com/vshulcz/deja-vu/cmd/deja@latest`、または `npx @vshulcz/deja-vu "query"` でインストールせず実行。デスクトップ MCP クライアントには[最新リリース](https://github.com/vshulcz/deja-vu/releases/latest)の署名済み `.mcpb` バンドルも用意されています。

Codex CLI、opencode、Claude Code、Gemini CLI、Qwen、OpenClaw は各マーケットプレイス／レジストリからの直接導入にも対応しています（Cursor 向け [`cursor-plugin/`](../../cursor-plugin/)、Antigravity 向け [`antigravity-plugin/`](../../antigravity-plugin/) を含む。Copilot CLI はバンドルからスキルのみを導入するため、フックと MCP には `deja install copilot-auto` を実行してください）：

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` は macOS と Linux 向けのため Windows では `unsupported OS` で終了します。Windows では Scoop または winget を使うか、[最新リリース](https://github.com/vshulcz/deja-vu/releases/latest)の `deja-vu_<version>_windows_amd64.zip` を展開して `PATH` に配置してください：

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

バイナリ単体でもインデックス構築・検索・`show`・`ctx`・`blame` が動作し、`deja install` による MCP／フック接続は任意です。未接続のターゲットは `deja doctor` 上で `config missing` または `not-wired` と表示されます。MCP ではなく CLI スキルを使うエージェント向けに `deja install` は `~/.agents/skills/deja-search/SKILL.md`（[`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)）を配置します。`deja install --all` は起動フックを入れず MCP のみを設定します（[エージェント設定ガイド](https://vshulcz.github.io/deja-vu/guide/agents.html)）。

</details>

<details>
<summary>ユーザーレベル指示ファイルの出力先</summary>

`install` は検出したエージェントへユーザーレベルの指示も出力します：Claude Code、Codex、opencode、Gemini CLI、Antigravity、Qwen、GigaCode CLI、Kimi Code、pi、Senpi、Copilot、VS Code Copilot Chat、Goose、OpenClaw、Hermes、Roo Code、omp、Amp、prime-agent、DeepSeek Harness、Continue、Crush、CodeBuddy Code、WorkBuddy、Zed、TRAE CLI、TRAE IDE、Muse Code、CodeWhale、ZCode、Junie にはそれぞれの設定ファイル（または `XDG_CONFIG_HOME` 配下）へ書き込みます。再実行時は周囲を保ったまま deja のスキルまたはマーク済みブロックのみを更新します。無効化する場合は `deja install --all --no-guidance` を指定します。Grok Build、Devin CLI、Ante は `~/.agents/skills` の共有スキルを読み込みます（併記の `~/.grok/GROK.md` は同名コミュニティ CLI 用です）。Cursor にはユーザー共通の指示ファイルがないため `~/.agents/skills` にスキルを配置し、関連時のみ参照されます。Kilo Code、gajae-code、Kimchi、Command Code、Cherry Studio、Reasonix にはスキルを、MiniMax Code にはプラグイン内パッケージを、Kiro にはスキルとステアリングファイルを各自のインストール先に配置します。

</details>

<a id="team-memory"></a>

## チームメモリ

プロダクト側のソースツリーにファイルを追加せず、チーム専用の Git リポジトリ経由で検証済みの決定事項・落とし穴・引き継ぎを共有できます：

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

メンバーは任意の Git ホストまたは bare リポジトリに対して `deja team join <git-url>` を実行するだけで接続できます。エントリは書き込み前にサニタイズされ（秘密情報・ローカルホームパス・プライベートホスト名をマスクまたは拒否）、メンバー別シャードの JSONL として保存され、信頼階層と Git blob ハッシュによる鮮度検査付きで読み込まれます。詳細は[コマンドガイド](https://vshulcz.github.io/deja-vu/guide/commands.html)を参照してください。

GitHub Actions 上でも別途インストールなしで実行できます：

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## プライバシー

インデックス構築と検索はすべてローカルで完結し、外部推論 API は呼び出しません。ネットワーク通信が発生するのは明示的な `deja update`／`deja sync ssh`、`deja doctor` のバージョン確認、設定された `deja embed` エンドポイント、および日次リリース確認（`DEJA_OFFLINE=1` または `DEJA_NO_UPDATE_NOTICE=1` で無効化可）のみです。

既知の認証情報パターン（クラウド・プロバイダ API キー、Bearer トークン、JWT、PEM/PGP 鍵ブロック、資格情報付き URL、CLI パスワード引数、高エントロピー代入）はインデックス化時に `[redacted:<kind>]` へ置換され、前後の文脈のみ検索可能に残ります。`deja secrets [--scrub]` で元ログの検査・書き換え（バックアップ付き）ができ、`deja forget` は再構築後も特定セッションを除外、`~/.config/deja/exclude` はプロジェクトやハーネス単位（`harness:opencode`）を除外します。詳細は [セキュリティモデル](../SECURITY-MODEL.md) をご覧ください。

## CLI と MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| コマンド | 用途 |
| --- | --- |
| `deja <query>` | 全ストア横断の複数語 AND およびフレーズ検索。完全一致がない場合は語形や類似スペルへフォールバック（例：`code` で `opencode` を検出）。`--sort date`・`--harness`・`--project`・`--since`・`--role` 対応。 |
| `deja` | 対話型 TUI 検索を起動。 |
| `deja handoff [id]` | 作業中の停止点（`handoff`）を再構成、またはクロスエージェント引き継ぎパケットを出力（`--to <harness>`・`--all`）。 |
| `deja blame <path>[:line\|rev\|range]` | ファイルに関するセッション一覧、git コミットと編集履歴による行単位の帰属追跡（`--attribution`・`--json`）、またはコミット元の特定。 |
| `deja review [rev\|range]` | 作業ツリーの差分またはコミット範囲で触れたファイルに対する過去セッションとメモを表示。 |
| `deja how <tool>` | この環境で過去に観測されたコマンド呼び出しとフラグを確認。 |
| `deja fix <error>` | 同一のエラー出力後に成功した修復コマンド履歴を表示（破壊的操作は除外）。 |
| `deja team <subcommand>` | Git 経由のチーム共有ナレッジ管理（`init`・`join`・`sync`・`status`・`search`・`show`・`verify`・`retract`・`queue`・`leave`）。 |

<details>
<summary>セッション詳細・整理・同期・診断コマンド</summary>

| コマンド | 用途 |
| --- | --- |
| `deja ctx <query>` | 変更コードスパン付きの Markdown 要約を生成（プロンプト注入向け）。 |
| `deja recall <words>` | MCP の `recall` モードと同じ約 4 KB 上限のスニペット出力（`DEJA_RECALL_GLOBAL=1` でプロジェクト優先を解除）。 |
| `deja orient` | 最近実行したコマンド、関連するファイル、繰り返し発生するエラーを表示。`--since 7d --json` を指定すると、過去 7 日間の結果に該当するセッションへの参照が付きます。 |
| `deja resume <id>` | 元のエージェントでセッションを再開（`--app` で Codex デスクトップを起動）。 |
| `deja restore <path>` | エージェントに上書きされた未コミットの `old_string` 編集スパンを自動上書きせず復元。 |
| `deja remember "<fact>"` | 永続的なローカルメモまたはチームカードを記録（`--scope`・`--kind`・`--topic`・`--tag`・`--project`）。 |
| `deja sync export\|import\|ssh` | ウォーターマーク付き・冪等・追記型のマシン間履歴同期。 |
| `deja stats` | ストア統計とインデックス状態を表示。 |
| `deja secrets [--scrub]` | 元セッションログ内の秘密情報パターンを検出・除去。 |
| `deja rules [sync\|candidates]` | `~/.config/deja/rules.md` から常駐ルールを同期、または訂正ターン候補を確認。 |
| `deja doctor [--sources\|--secrets\|--json]` | 保持設定・削除済みセッション・復元可能スパン・フック／MCP 接続状況を監査。 |
| `deja doctor [--deep]` / `deja mcp` | ストア整合性を検証し、stdio（`--http` で Streamable HTTP）MCP サーバーを起動。 |

</details>

リファレンス：[CLI コマンド一覧](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON スキーマ](../json-output.md)。

### MCP ツール

`deja mcp` は **1 ツールのみ**（`deja`）を `mode` 引数で多重化して公開します（1 ターンあたり 477 schema tokens。旧 6 ツールの `tools/call` 呼び出しも後方互換で受け付けます）。`deja mcp --context-search` は Qwen Code External Context MCP Profile v1 向けに単一 `context_search` ツールを提供します（[詳細](../registry/qwen.md)）。

<details>
<summary>ツールスキーマとモード一覧</summary>

| ツール | 引数 | 戻り値 |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | 下表の各モードに応じたサイズ制限付き応答。 |

| モード | `q` | その他の引数 | 戻り値 |
| --- | --- | --- | --- |
| `recall` | 1–3 個の厳密語（パス、エラー、フラグ、シンボル） | `harness?`, `scope?`, `limit?`, `offset?` | 上限 4 KB のコンパクトスニペット。 |
| `context` | 検索語またはセッション ID | `harness?` | 変更したコード片を含む長さ制限付きの要約。 |
| `show` | 正確なセッション ID | `harness` (必須), `role?` (`user` / `assistant`), `offset?`, `limit?` | [インデックス済みの対話](../INTEGRATING.md#reading-a-session-over-mcp)。`next_offset` が `null` になるまで、その値を次の `offset` に指定します。 |
| `blame` | ファイルパス（任意 `:line`）、コミット、または `rev..rev` 範囲 | `harness?`, `project?`, `scope?`, `since?`, `limit?`, `all?` | 関連セッション・行帰属・コミット起源。 |
| `fix` | エラー出力原文 | `scope?`, `limit?` | 同じエラーの後に成功したコマンド履歴。 |
| `how` | コマンドやツール名（例：`go test`） | `project?`, `scope?`, `limit?` | この環境で観測された実際の引数とフラグ。 |
| `orient` | 空文字またはプロジェクト主題 | `project?`, `scope?`, `since?`, `limit?` | プロジェクトでよく使うコマンド、アクティブなファイル、繰り返し発生するエラー。 |
| `remember` | 知見や決定事項 | `project?`, `scope?`, `kind?`, `topic?`, `body?`, `tags?` | ローカルノートまたはチームメモリカードを保存。 |
| `handoff` | セッション id、エージェント名、または空文字で現在の停止点 | `harness?`, `project?`, `scope?` | 引き継ぎ用構造化パケットまたは作業停止点。 |
| `review` | 作業ツリー、差分、またはリビジョン | `harness?`, `project?`, `scope?`, `limit?` | 変更ファイルに関する過去セッションとノート。 |

</details>

<a id="supported-harnesses"></a>

## 対応エージェント

全 57 のコーディングエージェントが同一のインデックス・CLI・MCP サーバーを共有します（`DEJA_*_ROOT` や各ツール独自の環境変数を尊重、[セッション形式レジストリ](https://vshulcz.github.io/deja-vu/registry/README.html)）。TRAE IDE のログは暗号化 DB にあるため、`deja install trae-ide` は会話ログを読み込まず MCP とスキル（IDE 設定後に `trae-ide-auto` でフック）を配線します。

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>各エージェントの対応機能</summary>

| エージェント | MCP 検索 | 自動想起 | Skill | コマンド | 再開 | 引き継ぎ | 依存関係 |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | 貼り付け | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | 貼り付け | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼り付け | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼り付け | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | 貼り付け | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼り付け | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | 貼り付け | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | 貼り付け | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | 貼り付け | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | 貼り付け | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | 貼り付け | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | 貼り付け | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 貼り付け | sqlite3 |

✅ 動作 &middot; — 対応可能（未実装） &middot; ✕ 仕組みなし &middot; ⚠ 上流対応待ち &middot; ? 未調査

</details>
<!-- matrix:end -->

<details>
<summary><h3>専用パッケージを持つエージェント</h3></summary>

`deja install --auto` ですべて直接配線されますが、エコシステムごとのネイティブパッケージも公開されており、二重登録を起こさず共存します：

<!-- packages:start -->
| エージェント / クライアント | パッケージ | インストール |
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

**OpenClaw 向けのターンごとの想起（任意）。** OpenClaw 2026.8.1 以降では、プラグインの `before_prompt_build` フックに `hooks.allowConversationAccess` が必要です。この権限により、deja は現在のプロンプトをローカルのセッションインデックスと照合し、関連する履歴をモデルに渡せます。セッション開始時の想起はこの権限なしで動作します。有効にするには次を実行します。

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

単体スキル（`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`、`openclaw skills install @vshulcz/deja-search`、`hermes skills install vshulcz/deja-vu/skills/deja-search`）は導入済みの `deja` バイナリを呼び出します。

</details>

## セマンティック検索（任意）

`DEJA_EMBED_URL` で `deja embed` をローカルの Ollama、LM Studio、または OpenAI 互換埋め込みエンドポイントへ向けると、BM25 上にハイブリッドベクトル再順位付けを追加できます。エンドポイント未設定・到達不能時も語彙検索と MCP 想起は通常通り動作します。

<details>
<summary>環境変数・クエリプレフィックス・サイドカーファイル</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

`DEJA_EMBED_URL` 未指定時は `DEJA_EMBED_OFF=1` または `DEJA_EMBED_URL=off` がない限り `localhost:11434` と `localhost:1234` を探索します。独自認証エンドポイントには `DEJA_EMBED_KEY` を使ってください（`OPENAI_API_KEY` は `https://api.openai.com` にのみ送信されます）。プレフィックス付きモデルには `DEJA_EMBED_QUERY_PREFIX` と `DEJA_EMBED_PASSAGE_PREFIX` を指定できます。

ベクトルデータは `index.db` 隣の `.vectors.bin` に保存され、1,024 次元 float32 で 1,000 メッセージあたり約 4 MB です。マスク済み・最大 ~2k 文字のテキストのみが送信されます。

</details>

## ベンチマーク

470 問の LongMemEval-S クリーンセットで 88.9% hit@1（全 500 問で `88.2% hit@1`、`97.2% R@5`）、LoCoMo で `71.9% hit@1`、反復タスクでトークン `58%` 削減、プロセス内検索 `0.7–0.8 ms`（`go run ./scripts/bench recall`）。再現ドライバはリポジトリに含まれます（[ベンチマークガイド](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)）。

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">再現率 (Recall)<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>全 500 問</sub></td>
<td align="center" width="33%">トークンコスト<br>反復タスクで <b>58% トークン削減</b><br><sub>53,558 vs 126,222 · 477 schema tokens/turn · LLM 呼び出し 0 回</sub></td>
<td align="center" width="33%">速度<br>19,195 セッションを <b>13.6 s</b> で索引化<br><sub>プロセス内 0.7–0.8 ms · 初回応答 26 ms · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100 クエリバイリンガル順位回帰テスト
go run ./scripts/bench context    # 30 タスクチェーン＋負例対照
go run ./scripts/bench block      # コンパクション＆セッション開始結論維持率
go run ./scripts/bench prompt     # ターン毎トリガ精度・誤検出テスト
go run ./scripts/bench ingest     # 追記・書き換え・リネーム取り込みコスト
go run ./scripts/bench read       # SQLite ストアパーサスケーリング計測
```

<details>
<summary>実測結果と方式比較</summary>

- **LongMemEval-S / LoCoMo：** [`docs/benchmarks/`](../benchmarks/) のチェックイン済み JSON 結果で、88.9% hit@1（470 問）、88.2% hit@1 / 97.2% R@5（500 問）、LoCoMo `71.9% hit@1` を記録。
- **タスク別トークンコスト（`Bench` A/B）：** メモリなし 126,222 tokens に対し 53,558 tokens（**`58%` 削減**）、交互 11 試行では 52,815 vs 103,443 tokens（**`~49%` 削減**）。
- **実測ストア遅延（2,419–2,754 セッション・179k–358k メッセージ・1.9–5.7 GB）：** プロセス内検索中央値 0.7–0.8 ms（LongMemEval-S 長大コーパスで約 ~15 ms）、CLI 全体（鮮度確認込み）`~0.2–0.25 s`、差分なし鮮度確認 `~50 ms`、インデックス容量比 `4%`（5.7 GB に対し 232 MB、19k セッション圧縮後 185 MB）。

| アーキテクチャ | 導入前の既存履歴 | キャプチャ処理 | ランタイム依存 | ファイル復元 |
| --- | --- | --- | --- | --- |
| **deja-vu**（ログ直接索引） | 57 のコーディングエージェント全履歴 | 不要 | 単一 Go バイナリ | `deja restore <path>` |
| 追記記録型 MCP サーバー | 導入時は空から開始 | 明示書き込み／モデル監視フック | 常駐ワーカー／LLM 呼び出し | 不可 |
| 生ログ grep | 全ログ対象 | 不要 | 手動検索・高ノイズ | 不可 |

比較手法の詳細は[比較ガイド](https://vshulcz.github.io/deja-vu/guide/compare.html)を参照してください。

</details>

## 設定と FAQ

<details>
<summary><b>~/.config/deja 配下の設定ファイル</b></summary>

- `policy.json`（`DEJA_POLICY_FILE`）：ソース種別ごとの有効化ルール（`local` / `imported` 別の `search` / `mcp` / `auto`）、`ignore` パスグロブ、`auto_index`、`search_only`。
- `exclude`：除外するプロジェクト名、パスパターン、または `harness:<name>` ストア（`DEJA_EXCLUDE_PROJECTS`、`DEJA_EXCLUDE_HARNESSES`）。
- `projects`：`<path> = <name>` マッピングで複数 worktree を 1 プロジェクトへ統合。
- `rules.md`：`deja rules sync` で各エージェントのルールファイルへ同期される常駐ルール。
- フック詳細度：`DEJA_RECALL=safe`（既定、2 KB / 3 セッション）、`aggressive`（4 KB / 6 セッション）、または `off`。

</details>

<details>
<summary><b>複数ワークツリー統合と完全アンインストール</b></summary>

`~/.config/deja/projects` でチェックアウト先を紐付け（`~/work/repo = work`）て `deja index --rebuild` を実行します。すべての状態とフックを削除するには以下を実行してください：

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## ドキュメント

- [クイックスタート](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [アーキテクチャ](../ARCHITECTURE.md) · [CLI・設定リファレンス](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [コンパクション復旧](../compaction.md) · [セキュリティモデル](../SECURITY-MODEL.md) · [セッション形式レジストリ](https://vshulcz.github.io/deja-vu/registry/README.html)
- [セッション保存場所一覧](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [ベンチマーク](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## コントリビュートとサポート

PR 作成前に `make build test lint` を実行してください。詳細は [CONTRIBUTING.md](../../CONTRIBUTING.md) と [ROADMAP.md](../../ROADMAP.md) を参照してください。新しいエージェントパーサーの追加は [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers) から始められます。

バグ報告は [GitHub Issues](https://github.com/vshulcz/deja-vu/issues)、セキュリティ上の報告は [SECURITY.md](../../SECURITY.md) をご利用ください。

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
