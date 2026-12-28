<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52개)를 위한 즉각적인 로컬 메모리 — 디스크에 이미 남아 있는 세션 로그를 바로 읽습니다.</b><br>
에이전트 간 작업 인계 &middot; 암호화된 머신 간 SSH 동기화 &middot; LLM 호출 <b>0</b>회, API 비용 <b>$0</b> &middot; 로컬 역인덱스 &middot; 단일 Go 바이너리.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | 한국어 | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">웹사이트</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">라이브 데모</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">문서</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">벤치마크</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">비교</a> &middot; <a href="../ARCHITECTURE.md">아키텍처</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="이전 세션 기록에서 질문에 답하는 deja-vu"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # 감지된 에이전트 설치 및 자동 연결 (약 10초)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Homebrew, Scoop / winget 및 Claude Code, Codex, Gemini CLI, opencode 네이티브 플러그인도 지원 — <a href="#install">설치</a> 참고.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # 57개 코딩 에이전트 통합 어휘·구조 검색
$ deja handoff --to codex              # 목표·결정 사항·남은 작업을 다른 에이전트로 인계
$ deja sync ssh devbox                 # SSH로 머신 간 암호화된 세션 및 메모리 동기화
$ deja restore internal/auth/jwt.go    # git commit 전에 덮어쓴 편집 스팬 복원
$ deja blame internal/auth/jwt.go:42   # 해당 줄을 작성·수정한 에이전트 세션 추적
```

## 개요

코딩 에이전트는 이미 대화 내역을 로컬 JSONL 및 SQLite(`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes 및 나머지 지원 하네스)에 기록합니다. `deja`는 이 기록을 제자리에서 인덱싱해 `~/.cache/deja` 아래의 추가 전용(append-only) 역인덱스로 저장하고 터미널 TUI, CLI, MCP 서버, 수명주기 훅으로 제공합니다.

- **첫날부터 과거 기록까지 소급 검색.** 백그라운드 캡처 데몬이나 API 키 없이도 전체 [57개 에이전트](#supported-harnesses)의 기존 세션을 즉시 검색할 수 있습니다.
- **`/compact` 및 컨텍스트 초기화 이후에도 맥락 유지.** 압축 시작 시 진행 작업, 확정 결정, 수정 파일, 검증 명령을 추출해 다음 턴에 크기 제한이 있는 복구 패킷으로 다시 주입합니다([세부 정보](../compaction.md)).
- **에이전트 간 작업 인계(`deja handoff`).** 목표, 상시 규칙, 수정 파일, 통과한 검증, 미완료 작업을 다른 에이전트로 넘깁니다.
- **머신 간 암호화 SSH 동기화(`deja sync ssh`).** SSH 명령 하나로 로컬 워크스테이션과 원격 개발 서버 사이에 암호화된 세션 델타, 고정 메모리, 삭제 마커를 동기화합니다.
- **코드 복구 및 추적(`deja restore`, `deja blame`).** 편집 스팬, 열었던 파일, 종료 코드가 기록된 셸 명령을 인덱싱해 커밋 전 덮어쓴 변경을 복구하고 커밋이나 특정 줄을 원본 세션과 연결합니다.
- **결정 수명주기 및 노후 경고.** `deja remember ... --tag rejected`는 철회된 접근법을 이후 검색 결과에 경고로 표시하며, 세션 이후 워크스페이스 파일이 바뀌면 검색 시 알려줍니다.
- **격리된 Git 팀 메모리.** `deja team init`과 `deja team sync`로 시크릿을 마스킹한 `summary + body` 카드(`decision`, `gotcha`, `fix`, `topic`, `handoff`)를 작업 트리와 분리된 팀 Git 저장소에 샤딩 저장하고 파일 블롭 기준으로 노후를 감지합니다([세부 정보](#team-memory)).
- **증분 인덱싱과 자격 증명 마스킹.** 추가 전용 `records.bin`, 토큰 버킷 오버레이, 워터마크 `manifest.gob` 덕분에 반복 신선도 검사는 ~50 ms, 다중 GB 저장소 대비 인덱스 크기는 ~4% 수준을 유지하며 알려진 시크릿은 인덱싱 시 마스킹됩니다([아키텍처](../ARCHITECTURE.md), [개인정보 보호](#privacy)).

<!-- compare:start -->
### 타 도구 비교

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| 도구 | 기존 기록 (첫날부터) | LLM / 키 필요 여부 | MCP 스키마 부담 / 턴 | 19,195개 세션 색인 | 런타임 구성 |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **지원** — 57개 에이전트 (`36/100` hit@5) | **불필요** (`$0`) | **477 tokens** (도구 1개) | **13.6 s** (`97 ms` p50) | **18.6 MB** Go 단일 바이너리, 데몬 없음 |
| [claude-mem](https://github.com/thedotmack/claude-mem) | 미지원 — 빈 상태에서 시작 (`0/100`) | 필요 (모델 옵저버) | 2,307 tokens (도구 15개) | — (앞으로만 기록) | Bun 워커 + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | `mine` 실행 필요 (`20/100` hit@5) | 로컬 임베딩 | 8,183 tokens (도구 45개) | ≈3 h (`2.6 s` p50) | 312 MB + 168 MB 모델 + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Claude JSONL 가져오기 (`34/100`) | 선택 (키 없는 BM25) | 745 tokens (도구 7개) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB 엔진, 포트 4개 |
| [Mem0](https://github.com/mem0ai/mem0) | 미지원 — 이후 기록만 | 필요 (`gpt-5-mini` / API) | 호스팅 / Docker / SDK | — (앞으로만 기록) | 클라우드 API 또는 Docker 서버 |

<sub>모든 드라이버, 코퍼스, `tools/list` 토큰 카운터(`tiktoken o200k_base`)가 저장소에 포함되어 있습니다 — [첫날 벤치마크](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [전체 비교](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval &amp; LoCoMo 결과](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## 대화형 검색

인수 없이 `deja`를 실행하면 커밋되지 않은 변경 사항과 연관된 세션 및 프로젝트 최근 기록을 우선 정렬해 주는 터미널 검색 화면이 열립니다(`deja orient`는 활성 프로젝트, 최근 명령, 확정된 개인·팀 노트를 요약합니다).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="대화형 터미널 검색 및 크로스 에이전트 인계"></p>

- **탐색:** `↑↓` 세션 선택, `↵` 일치 위치 열기, `/` 세션 내 검색, `]` / `[` 턴 이동, `^s` 관련도/날짜 정렬 전환(`deja search --sort date`).
- **필터:** 에이전트 접두사(`codex:`), 기간(`today`, `yesterday`, `week`, `month`), 프로젝트(`in:<project>`) 필터링.
- **실행:** `r` 원래 에이전트에서 재개, `o` 다른 에이전트로 인계, `tab`으로 현재 프로젝트·전체 프로젝트·**Deleted**(원본에서 삭제됐지만 인덱스에 남은 세션) 전환(`R` 복원, `D` 삭제, `?` 단축키 도움말).

<a id="install"></a>

## 설치

`install.sh`는 바이너리를 `~/.local/bin`에 설치하며, `deja install --auto`는 감지된 에이전트에 MCP와 훅을 연결하고 초기 인덱스를 구축합니다(약 10초).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="첫 실행 인덱스 요약 및 검색 예"></p>

<details>
<summary><b>패키지 관리자, Windows(Scoop / winget), 네이티브 플러그인 및 바이너리 단독 설정</b></summary>

추가 설치 방법: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest`, 또는 설치 없이 `npx @vshulcz/deja-vu "query"` 실행. 데스크톱 MCP 클라이언트는 [최신 릴리스](https://github.com/vshulcz/deja-vu/releases/latest)에서 서명된 `.mcpb` 번들을 사용할 수 있습니다.

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen, OpenClaw는 각 마켓플레이스/레지스트리를 통한 직접 설치도 지원합니다(Cursor용 [`cursor-plugin/`](../../cursor-plugin/) 및 Antigravity용 [`antigravity-plugin/`](../../antigravity-plugin/) 병행; Copilot CLI는 번들에서 스킬만 설치하므로 훅과 MCP에는 `deja install copilot-auto`를 실행하세요):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh`는 macOS와 Linux 전용이므로 Windows에서는 `unsupported OS`로 종료됩니다. Windows에서는 Scoop 또는 winget으로 설치하거나 [최신 릴리스](https://github.com/vshulcz/deja-vu/releases/latest)에서 `deja-vu_<version>_windows_amd64.zip`을 받아 `PATH`에 추가하세요:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

하네스를 연결하지 않고 바이너리만 단독으로 사용해도 `deja index`, 검색, `show`, `ctx`, `blame`이 모두 동작하며 `deja install`을 통한 MCP·훅 설정은 선택 사항입니다. 연결 전 `deja doctor`는 감지된 MCP 대상을 `config missing` 또는 `not-wired`로 표시합니다. MCP 대신 CLI 스킬을 쓰는 에이전트에는 `deja install`이 `~/.agents/skills/deja-search/SKILL.md`([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md))를 설치하며, `deja install --all`은 세션 시작 훅 없이 MCP만 구성합니다([에이전트 설정 가이드](https://vshulcz.github.io/deja-vu/guide/agents.html)).

</details>

<details>
<summary>사용자 수준 지침 파일 대상</summary>

`install`은 감지된 에이전트에 사용자 수준 지침도 함께 기록합니다: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode, Junie는 각자의 규칙 파일(또는 `XDG_CONFIG_HOME` 기준 경로)에 기록됩니다. 재실행 시 주변 사용자 내용은 건드리지 않고 deja 스킬이나 마커 블록만 갱신합니다. 제외하려면 `deja install --all --no-guidance`를 사용하세요. Grok Build, Devin CLI, Ante는 `~/.agents/skills`의 공용 스킬을 읽습니다(함께 생성되는 `~/.grok/GROK.md`는 별도 커뮤니티 CLI용입니다). Cursor는 사용자 전역 지침 파일이 없으므로 `~/.agents/skills`에 공용 스킬을 받아 관련 있을 때만 참조합니다. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio, Reasonix는 스킬을, MiniMax Code는 플러그인 내부 번들을, Kiro는 자체 설치 대상에서 스킬과 steering 파일을 함께 받습니다.

</details>

<a id="team-memory"></a>

## 팀 메모리

코드 작업 트리를 어지럽히지 않고 별도의 Git 저장소(`~/.local/share/deja/teams/` 아래 사용자별 샤드 JSONL)로 팀의 결정 사항, 주의점, 해결책, 주제 노트, 인계 카드를 공유할 수 있습니다:

```text
$ deja team init --remote https://git.example.internal/acme/deja-team.git
$ deja remember "지터 재시도가 전송자 재서명으로 인해 멱등성을 깨뜨렸음" --scope team --kind gotcha
$ deja team search idempotency
4cd7e7bb9c [gotcha, verified] 지터 재시도가 전송자 재서명으로 인해 멱등성을 깨뜨렸음
$ deja team verify 4cd7e7bb9c
```

기록 및 자동 추출 시 시크릿, `$HOME`, 로컬 경로, 비공개 IP를 마스킹하며(자격 증명 패턴이 남아 있으면 거부), 파일 블롭 SHA로 코드 변경 후 노후화된 카드를 표시합니다. GitHub Actions에서도 별도 설치 단계 없이 실행할 수 있습니다:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## 개인정보 보호

인덱싱과 검색은 원격 추론 없이 전적으로 로컬에서 실행됩니다. 네트워크 통신은 사용자가 명시적으로 실행한 `deja update`, `deja sync ssh`, `deja doctor` 버전 확인, 직접 설정한 `deja embed` 엔드포인트, 그리고 일일 1회 릴리스 버전 확인(`DEJA_OFFLINE=1` 또는 `DEJA_NO_UPDATE_NOTICE=1`로 비활성화)에서만 발생합니다.

알려진 자격 증명 형태(클라우드/공급자 키, Bearer 토큰, JWT, PEM/PGP 키 블록, 인증 정보 포함 URL, CLI 비밀번호 플래그, 고엔트로피 할당문)는 인덱싱 시 `[redacted:<kind>]`로 치환되어 주변 맥락만 검색 가능하게 남습니다. `deja secrets [--scrub]`는 원본 로그 내 시크릿을 검사하거나 백업 후 제거하며, `deja forget`은 재구축 후에도 특정 세션을 영구 제외하고, `~/.config/deja/exclude`는 프로젝트나 전체 하네스(`harness:opencode`)를 필터링합니다. 자세한 내용은 [보안 모델](../SECURITY-MODEL.md)을 참고하세요.

## CLI 및 MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| 명령 | 용도 |
| --- | --- |
| `deja <query>` | 모든 저장소 대상 다중 단어 AND 및 따옴표 구문 검색. 정확 일치가 없으면 단어형 및 유사 철자로 대체(`code`로 `opencode` 검색). `--sort date`, `--harness`, `--project`, `--since`, `--role` 지원. |
| `deja` | 대화형 TUI 검색 화면을 실행합니다. |
| `deja orient` | 최근 실행한 명령, 관련 파일, 반복되는 오류를 보여 줍니다. `--since 7d --json`을 사용하면 지난 7일간의 결과와 관련 세션 참조를 함께 볼 수 있습니다. |
| `deja handoff` | 다음 세션이나 다른 에이전트로 이어서 작업할 구조화된 인계 패킷과 중단 지점을 생성합니다(`--to`, `--exec`, `--scope`, `--json`). |
| `deja blame <path\|rev\|range>` | 파일을 수정·언급한 세션을 조회하거나 줄 기원(`<path>:<line> --attribution --json`) 및 커밋/범위 원본 세션을 추적합니다(`--scope`). |
| `deja review [rev\|range]` | 작업 트리 diff 또는 커밋 범위에서 변경된 파일의 과거 세션 및 확정된 개인·팀 노트를 조회합니다(`--scope`). |
| `deja how <what>` | 이 프로젝트나 머신에서 과거에 실제로 실행된 명령 호출과 플래그를 확인합니다(`--all-projects`, `--scope`). |
| `deja fix <error>` | 동일한 오류 출력 이후 실제로 성공한 후속 명령을 조회합니다(`--scope`). |
| `deja doctor [--sources\|--secrets\|--json]` | 저장소, 삭제된 세션, 복구 가능 스팬, 시크릿 검사(`--fail-on-secrets`) 및 훅/MCP 연결을 점검합니다(`--deep`, `--verify`). |

<details>
<summary>세션 조회, 큐레이션, 팀 동기화 및 진단 명령</summary>

| 명령 | 용도 |
| --- | --- |
| `deja ctx <query\|id>` | 프롬프트 주입에 맞춘 변경 코드 스팬 포함 Markdown 요약(`--scope all\|personal\|team`). |
| `deja recall <words>` | MCP `recall` 모드와 동일한 약 4 KB 범위 제한 스니펫 페이지(`DEJA_RECALL_GLOBAL=1`, `--scope`). |
| `deja show <id>` / `deja last [n]` | 한 세션을 메시지 단위로 읽거나 최신 세션을 나열합니다. |
| `deja resume <id>` | 원래 에이전트에서 세션을 다시 엽니다(`--exec`, `--write-back`, `--app`). |
| `deja restore <path>` | 에이전트가 덮어쓴 미커밋 `old_string` 편집 스팬을 자동 덮어쓰기 없이 복구합니다. |
| `deja remember "<text>"` | 검색 우선 노트를 저장합니다(`--tag rejected\|gotcha`, `--scope personal\|team\|auto`, `--kind`, `--topic`, `--body`, `--team`). |
| `deja team <subcommand>` | 격리된 Git 저장소로 팀 카드를 공유합니다(`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`, `import-repo`). |
| `deja sync [export\|import\|ssh]` | 워터마크 기반 멱등 추가 전용 머신 간 이력 동기화. |
| `deja stats [--json]` | 저장소 통계, 마스킹 현황 및 활동을 점검합니다(`--redaction`, `--no-index`). |
| `deja secrets [--scrub]` | 원본 세션 로그의 시크릿 패턴을 보고하거나 정리합니다. |
| `deja rules [sync\|candidates]` | `~/.config/deja/rules.md`의 상시 규칙을 동기화하거나 교정 턴 후보를 추출합니다. |
| `deja index` / `deja embed` / `deja mcp` | 세션을 인덱싱하거나 시맨틱 사이드카를 빌드하고 MCP 서버(`--http`, `--unix-socket`, `--connect`)를 실행합니다. |

</details>

참고: [CLI 명령어 레퍼런스](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON 출력 스키마](../json-output.md).

### MCP 도구

`deja mcp`는 `mode`로 다중화된 **단일 도구** `deja`만 노출합니다(턴당 477 schema tokens; 기존 설정 호환을 위해 이전 6개 도구 호출도 `tools/call`에서 지원). `deja mcp --context-search`는 Qwen Code External Context MCP Profile v1용 단일 `context_search` 도구를 제공합니다([세부 정보](../registry/qwen.md)).

<details>
<summary>도구 스키마 및 모드</summary>

| 도구 | 인수 | 반환값 |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | 아래 각 모드에 정의된 크기 제한 페이로드. |

| 모드 | `q` | 기타 인수 | 반환값 |
| --- | --- | --- | --- |
| `recall` | 1–3개 정확 검색어(경로, 오류, 플래그, 심볼) | `scope?`, `harness?`, `limit?`, `offset?` | 4 KB 상한의 간결한 개인·팀 스니펫. |
| `context` | 검색어, 세션 ID 또는 `team:<id>` | `scope?`, `harness?` | 수정된 코드 조각이 포함된 길이 제한 요약 또는 팀 카드 전체 본문. |
| `show` | 정확한 세션 ID | `harness` (필수), `role?` (`user` / `assistant`), `offset?`, `limit?` | [색인된 대화](../INTEGRATING.md#reading-a-session-over-mcp). `next_offset`이 `null`이 될 때까지 해당 값을 다음 요청의 `offset`으로 전달합니다. |
| `blame` | 파일 경로(선택 `:line`) 또는 커밋/범위 | `scope?`, `harness?`, `project?`, `since?`, `limit?`, `all?` | 해당 파일·줄·커밋과 관련된 세션 및 결정. |
| `fix` | 오류 출력 원문 | `scope?`, `limit?` | 동일 오류 이후 성공적으로 실행된 명령 및 팀 해결책. |
| `how` | 명령어 또는 도구명(예: `go test`) | `scope?`, `project?`, `limit?` | 현재 환경에서 관측된 호출 및 플래그. |
| `orient` | 빈 값 또는 프로젝트 주제 | `project?`, `scope?`, `since?`, `limit?` | 프로젝트에서 자주 쓰는 명령, 활성 파일 및 반복되는 오류. |
| `remember` | 사실 또는 결정 사항 | `scope?`, `kind?`, `topic?`, `body?`, `project?`, `tags?` | 개인 노트 저장 또는 `scope:"team"` / `scope:"auto"`로 팀 카드 공유. |
| `handoff` | 세션 id, 대상 에이전트명, 또는 빈 값(현재 프로젝트) | `scope?`, `project?`, `harness?` | 다른 에이전트에서 이어서 작업하기 위한 구조화된 인계 패킷. |
| `review` | 워킹 트리, diff 또는 리비전 | `scope?`, `harness?`, `project?`, `limit?` | 변경된 파일과 관련된 과거 세션 및 확정된 개인·팀 노트. |

</details>

<a id="supported-harnesses"></a>

## 지원 하네스

지원하는 57개 코딩 에이전트가 모두 하나의 인덱스, CLI, MCP 서버를 공유합니다(`DEJA_*_ROOT` 및 업스트림 경로 환경 변수 지원, [세션 형식 레지스트리](https://vshulcz.github.io/deja-vu/registry/README.html)). TRAE IDE 로그는 암호화된 DB에 저장되므로 `deja install trae-ide`는 로그 수집 없이 MCP와 스킬(`trae-ide-auto`로 훅 추가 가능)을 연결합니다.

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>에이전트별 지원 기능</summary>

| 에이전트 | MCP 검색 | 자동 회상 | Skill | 명령 | 재개 | 인계 | 필수 요구 |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | 붙여넣기 | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | 붙여넣기 | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 붙여넣기 | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 붙여넣기 | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | 붙여넣기 | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 붙여넣기 | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | 붙여넣기 | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | 붙여넣기 | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | 붙여넣기 | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | 붙여넣기 | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | 붙여넣기 | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | 붙여넣기 | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | 붙여넣기 | sqlite3 |

✅ 동작 &middot; — 가능하나 미구현 &middot; ✕ 에이전트에 해당 기능 없음 &middot; ⚠ 상위 도구 대기 &middot; ? 미조사

</details>
<!-- matrix:end -->

<details>
<summary><h3>전용 패키지를 제공하는 하네스</h3></summary>

`deja install --auto`가 모든 통합을 직접 연결하며, 생태계 네이티브 패키지도 함께 제공되어 중복 등록 없이 연동됩니다:

<!-- packages:start -->
| 에이전트 / 클라이언트 | 패키지 | 설치 명령 |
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

**OpenClaw용 선택적 턴별 회상.** OpenClaw 2026.8.1 이상에서는 플러그인의 `before_prompt_build` 훅에 `hooks.allowConversationAccess`가 필요합니다. 이 권한으로 deja는 현재 프롬프트를 로컬 세션 인덱스와 대조해 관련 기록을 모델에 제공합니다. 세션 시작 회상은 이 권한 없이도 동작합니다. 사용하려면 다음을 실행하세요.

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

독립 에이전트 스킬(`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`)은 설치된 `deja` 바이너리를 호출합니다.

</details>

## 시맨틱 회상 (선택 사항)

`DEJA_EMBED_URL`로 `deja embed`를 로컬 Ollama, LM Studio 또는 OpenAI 호환 임베딩 엔드포인트에 연결하면 BM25 위에 하이브리드 벡터 재정렬을 활성화할 수 있습니다. 엔드포인트가 미설정이거나 연결되지 않아도 어휘 검색과 MCP 회상은 정상 작동합니다.

<details>
<summary>엔드포인트 환경 변수, 접두사 및 사이드카 저장소</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

`DEJA_EMBED_URL`이 비어 있으면 `DEJA_EMBED_OFF=1` 또는 `DEJA_EMBED_URL=off`가 아닌 경우 `localhost:11434`와 `localhost:1234`를 탐색합니다. 사용자 지정 인증 엔드포인트는 `DEJA_EMBED_KEY`를 사용하세요(`OPENAI_API_KEY`는 `https://api.openai.com`으로만 전송됨). 접두사가 필요한 모델은 `DEJA_EMBED_QUERY_PREFIX`와 `DEJA_EMBED_PASSAGE_PREFIX`를 지원합니다.

벡터는 `index.db` 옆의 `.vectors.bin`에 저장되며 1,024차원 float32 기준 메시지 1k개당 약 4 MB를 차지합니다. 마스킹 처리 후 ~2k 자 이내로 자른 텍스트만 임베딩 요청에 포함됩니다.

</details>

## 벤치마크

470문항 LongMemEval-S 정제 세트에서 88.9% hit@1(전체 500문항 기준 `88.2% hit@1`, `97.2% R@5`), LoCoMo `71.9% hit@1`, 반복 저장소 작업 토큰 `58%` 절감, 인프로세스 조회 `0.7–0.8 ms`(`go run ./scripts/bench recall`). 재현 가능한 드라이버가 저장소에 포함되어 있습니다([벤치마크 가이드](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">재현율 (Recall)<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>전체 500문항</sub></td>
<td align="center" width="33%">토큰 비용<br>반복 작업 <b>토큰 58% 절감</b><br><sub>53,558 vs 126,222 · 턴당 477 스키마 토큰 · LLM 호출 0회</sub></td>
<td align="center" width="33%">속도<br>19,195개 세션 <b>13.6 s</b> 색인<br><sub>인프로세스 0.7–0.8 ms · 첫 응답 26 ms · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100개 이중 언어 순위 회귀 게이트
go run ./scripts/bench context    # 30개 작업 체인 + 부정 대조군
go run ./scripts/bench block      # 압축 및 세션 시작 결론 생존 테스트
go run ./scripts/bench prompt     # 턴별 자동 트리거 정밀도/오탐 테스트
go run ./scripts/bench ingest     # 증분 추가, 덮어쓰기, 이름 변경 비용
go run ./scripts/bench read       # SQLite 스토어 파서 확장성 벤치마크
```

<details>
<summary>측정 수치 및 아키텍처 비교</summary>

- **LongMemEval-S / LoCoMo:** [`docs/benchmarks/`](../benchmarks/)에 커밋된 JSON 아티팩트는 88.9% hit@1(470문항), 88.2% hit@1 / 97.2% R@5(500문항), LoCoMo `71.9% hit@1`을 기록하고 있습니다.
- **작업 토큰 비용(`Bench` A/B):** 메모리 미사용 126,222 tokens 대비 53,558 tokens(**`58%` 토큰 절감**), 교차 11회 실행에서는 52,815 vs 103,443 tokens(**`~49%` 토큰 절감**).
- **실측 저장소 지연(2,419–2,754개 세션, 179k–358k개 메시지, 1.9–5.7 GB):** 인프로세스 조회 중앙값 0.7–0.8 ms(LongMemEval-S 대형 데이터셋 ~15 ms), CLI 종단 간(신선도 확인 포함) `~0.2–0.25 s`, 변경 없음 확인 `~50 ms`, 인덱스 점유율 `4%`(5.7 GB 기준 232 MB, 19k 세션 압축 시 185 MB).

| 모델 | 설치 전 기존 이력 | 캡처 단계 | 런타임 종속성 | 파일 복구 |
| --- | --- | --- | --- | --- |
| **deja-vu** (세션 로그 인덱스) | 57개 하네스 전체 기록 | 없음 | 단일 Go 바이너리 | `deja restore <path>` |
| 순방향 기록 MCP 서버 | 설치 시 빈 상태 | 명시적 쓰기 / 옵저버 훅 | 백그라운드 워커 / LLM 호출 | 불가 |
| 원본 로그 grep | 전체 로그 | 없음 | 수동 검색, 높은 노이즈 | 불가 |

방법론 세부 사항은 [비교 방법론](https://vshulcz.github.io/deja-vu/guide/compare.html)을 확인하세요.

</details>

## 설정 및 FAQ

<details>
<summary><b>~/.config/deja 아래 설정 파일</b></summary>

- `policy.json`(`DEJA_POLICY_FILE`): 출처별 활성화 규칙(`local` / `imported`의 `search` / `mcp` / `auto`), `ignore` 경로 글롭, `auto_index`, `search_only`.
- `exclude`: 줄별 제외할 프로젝트명, 경로 패턴 또는 `harness:<name>`(`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects`: `<path> = <name>` 매핑으로 여러 worktree를 하나의 프로젝트로 묶음.
- `rules.md`: `deja rules sync`로 설치된 에이전트 규칙 파일들에 동기화되는 상시 지침.
- 훅 출력량: `DEJA_RECALL=safe`(기본값, 2 KB / 3개 세션), `aggressive`(4 KB / 6개 세션), 또는 `off`.

</details>

<details>
<summary><b>다중 체크아웃 통합 및 완전 제거</b></summary>

`~/.config/deja/projects`에서 체크아웃 경로를 묶고(`~/work/repo = work`) `deja index --rebuild`를 실행하세요. 모든 상태와 훅을 완전히 제거하려면 다음을 실행하세요:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## 문서

- [시작 가이드](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [아키텍처](../ARCHITECTURE.md) · [CLI 및 설정 레퍼런스](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [압축 복구](../compaction.md) · [보안 모델](../SECURITY-MODEL.md) · [세션 형식 레지스트리](https://vshulcz.github.io/deja-vu/registry/README.html)
- [세션 저장 경로 목록](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [벤치마크](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## 기여 및 지원

PR을 열기 전에 `make build test lint`를 실행하세요. 자세한 내용은 [CONTRIBUTING.md](../../CONTRIBUTING.md) 및 [ROADMAP.md](../../ROADMAP.md)를 참고하세요. 새 하네스 추가는 [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers)에서 시작합니다.

버그는 [GitHub Issues](https://github.com/vshulcz/deja-vu/issues)에, 보안 취약점은 [SECURITY.md](../../SECURITY.md) 절차에 따라 제보해 주세요.

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
