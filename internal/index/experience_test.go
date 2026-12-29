package index

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExperienceExtractsRustEditReversal(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)

	s1 := model.Session{
		Harness: "claude",
		ID:      "rust-rev-001122",
		Project: "rust-engine",
		Started: t0,
		Updated: t0.Add(20 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "parallelize cache shard lookups without contention", Time: t0},
			{
				Role: roleEdit,
				Text: "/workspace/rust-engine/.claude/worktrees/feat-cache/crates/engine/src/cache.rs\npub shards: HashMap<ShardId, Entry>,",
				Time: t0.Add(2 * time.Minute),
			},
			{Role: roleCommand, Text: "cargo test -p engine", Time: t0.Add(3 * time.Minute)},
			{Role: roleToolOutput, Text: "thread 'shard_lookup' panicked at deadlock detected across RwLock upgrade", Time: t0.Add(3 * time.Minute)},
			{
				Role: "assistant",
				Text: "RwLock read-to-write lock upgrade deadlocked under shard eviction; switching to Mutex.",
				Time: t0.Add(4 * time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/workspace/rust-engine/.claude/worktrees/feat-cache/crates/engine/src/cache.rs\npub shards: std::sync::RwLock<HashMap<ShardId, Entry>>,",
				Time: t0.Add(5 * time.Minute),
			},
			{Role: roleCommand, Text: "cargo test -p engine", Time: t0.Add(6 * time.Minute)},
			{Role: roleToolOutput, Text: "test result: ok. 12 passed; 0 failed", Time: t0.Add(6 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s1)

	items, err := ProjectExperience(dir, []string{"rust-engine"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var found *ExperienceItem
	for i := range items {
		if items[i].Kind == ExperienceAbandoned && items[i].Subject == "rwlock" {
			found = &items[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected abandoned RwLock experience item, got %+v", items)
	}
	if found.Display != "RwLock" {
		t.Errorf("Display = %q, want RwLock", found.Display)
	}
	if !strings.EqualFold(found.Replacement, "Mutex") {
		t.Errorf("Replacement = %q, want Mutex", found.Replacement)
	}
	if found.ShortID != "rust-rev-001" {
		t.Errorf("ShortID = %q, want rust-rev-001", found.ShortID)
	}
	if !strings.Contains(strings.ToLower(found.Why), "deadlock") && !strings.Contains(strings.ToLower(found.Why), "upgrade") {
		t.Errorf("Why = %q, expected causal deadlock reason", found.Why)
	}
	joinedFiles := strings.Join(found.Files, "\n")
	if !strings.Contains(joinedFiles, "crates/engine/src/cache.rs") || strings.Contains(joinedFiles, ".claude/worktrees") {
		t.Errorf("Files = %v, expected collapsed worktree path crates/engine/src/cache.rs", found.Files)
	}
}

func TestExperienceExtractsPackageAndProposalPivotsENRU(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

	tsSession := model.Session{
		Harness: "codex",
		ID:      "ts-pivot-aaa111",
		Project: "queue-svc",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "set up durable job retries for webhooks", Time: t0},
			{Role: roleCommand, Text: "npm install bullmq", Time: t0.Add(time.Minute)},
			{Role: roleToolOutput, Text: "added 18 packages", Time: t0.Add(time.Minute)},
			{Role: roleCommand, Text: "npm test -- webhook", Time: t0.Add(2 * time.Minute)},
			{Role: roleToolOutput, Text: "FAIL tests/webhook.test.ts: bullmq worker requires Redis eviction policy noeviction", Time: t0.Add(2 * time.Minute)},
			{Role: "assistant", Text: "Switched from bullmq to pg-boss because bullmq required dedicated Redis streams.", Time: t0.Add(3 * time.Minute)},
			{Role: roleCommand, Text: "npm uninstall bullmq && npm install pg-boss", Time: t0.Add(4 * time.Minute)},
			{Role: roleToolOutput, Text: "removed bullmq, added pg-boss", Time: t0.Add(4 * time.Minute)},
		},
	}

	pySession := model.Session{
		Harness: "claude",
		ID:      "py-pivot-bbb222",
		Project: "billing-py",
		Started: t0.Add(time.Hour),
		Updated: t0.Add(75 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "подключи асинхронный клиент Redis в воркер", Time: t0.Add(time.Hour)},
			{Role: "assistant", Text: "Отказались от `aioredis` и перешли на `redis.asyncio` из-за конфликта TimeoutError в Python 3.12.", Time: t0.Add(62 * time.Minute)},
		},
	}

	writeTestStore(t, dir, tsSession, pySession)

	tsItems, err := ProjectExperience(dir, []string{"queue-svc"})
	if err != nil {
		t.Fatalf("ProjectExperience(queue-svc): %v", err)
	}
	var gotBull bool
	for _, it := range tsItems {
		if it.Kind == ExperienceAbandoned && it.Subject == "bullmq" {
			gotBull = true
			if it.Replacement != "pg-boss" {
				t.Errorf("bullmq Replacement = %q, want pg-boss", it.Replacement)
			}
		}
	}
	if !gotBull {
		t.Fatalf("expected bullmq abandoned item in queue-svc, got %+v", tsItems)
	}

	pyItems, err := ProjectExperience(dir, []string{"billing-py"})
	if err != nil {
		t.Fatalf("ProjectExperience(billing-py): %v", err)
	}
	var gotAio bool
	for _, it := range pyItems {
		if it.Kind == ExperienceAbandoned && it.Subject == "aioredis" {
			gotAio = true
			if it.Replacement != "redis.asyncio" {
				t.Errorf("aioredis Replacement = %q, want redis.asyncio", it.Replacement)
			}
		}
	}
	if !gotAio {
		t.Fatalf("expected aioredis abandoned item in billing-py, got %+v", pyItems)
	}
}

func TestExperienceExtractsDomainConceptsCrossScriptZeroFiller(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)

	s1 := model.Session{
		Harness: "claude",
		ID:      "concept-en-111",
		Project: "multi-lang",
		Touched: []string{"src/db/fence.ts", "src/billing/recon.py", "crates/cache/gen.rs"},
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "`tenant_fence` is our row-level shard guard ensuring billing queries never cross org boundaries.", Time: t0},
			{Role: "assistant", Text: "Sounds good, let's proceed carefully! Also test_helper and ctx look clean.", Time: t0.Add(time.Minute)},
		},
	}
	s2 := model.Session{
		Harness: "codex",
		ID:      "concept-ru-ja-222",
		Project: "multi-lang",
		Touched: []string{"src/billing/recon.py", "crates/cache/gen.rs"},
		Started: t0.Add(30 * time.Minute),
		Updated: t0.Add(45 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "давай проверим витрину", Time: t0.Add(30 * time.Minute)},
			{Role: "assistant", Text: "`витрина_сверки` — это дневная витрина сверки платежей для дедупликации проводок.\n`世代番号`とはキャッシュ世代を識別する単調増加カウンタです。", Time: t0.Add(32 * time.Minute)},
			{Role: "assistant", Text: "Done! Everything passes.", Time: t0.Add(35 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s1, s2)

	items, err := ProjectExperience(dir, []string{"multi-lang"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	bySub := map[string]ExperienceItem{}
	for _, it := range items {
		if it.Kind == ExperienceConcept {
			bySub[it.Subject] = it
		}
	}
	for _, want := range []string{"tenant_fence", "витрина_сверки", "世代番号"} {
		if _, ok := bySub[want]; !ok {
			t.Errorf("missing domain concept %q in %+v", want, items)
		}
	}
	for _, noise := range []string{"sounds", "давай", "test_helper", "ctx", "done", "error", "passes"} {
		if _, ok := bySub[noise]; ok {
			t.Errorf("filler/noise token %q captured as concept: %+v", noise, bySub[noise])
		}
	}
}

func TestExperienceTemporalBeliefRevisionSupersession(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 4, 10, 0, 0, 0, time.UTC)

	earlyAbandon := model.Session{
		Harness: "claude",
		ID:      "sup-early-001",
		Project: "web-ui",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "optimize deep tree reducer updates", Time: t0},
			{Role: "assistant", Text: "Dropped `immer` because draft proxy overhead slowed deep tree updates.\n已放弃 `本地缓存`，改用 `集中缓存`，因为多实例数据不一致。", Time: t0.Add(5 * time.Minute)},
		},
	}
	laterAdopt := model.Session{
		Harness: "claude",
		ID:      "sup-late-002",
		Project: "web-ui",
		Started: t0.Add(48 * time.Hour),
		Updated: t0.Add(49 * time.Hour),
		Messages: []model.Message{
			{Role: "user", Text: "re-evaluate immutable state updates on v10", Time: t0.Add(48 * time.Hour)},
			{Role: "assistant", Text: "Switched to `immer` v10 with auto-freeze disabled and verified perf tests pass.\n单节点环境下重新采用 `本地缓存`，测试全部通过。", Time: t0.Add(48*time.Hour + 5*time.Minute)},
			{Role: roleCommand, Text: "npm install immer && npx vitest run src/state/tree.test.ts", Time: t0.Add(48*time.Hour + 6*time.Minute)},
			{Role: roleToolOutput, Text: "Test Files  4 passed (4)\nTests  24 passed (24)", Time: t0.Add(48*time.Hour + 7*time.Minute)},
		},
	}
	unrevertedAbandon := model.Session{
		Harness: "claude",
		ID:      "sup-mobx-003",
		Project: "web-ui",
		Started: t0.Add(72 * time.Hour),
		Updated: t0.Add(73 * time.Hour),
		Messages: []model.Message{
			{Role: "assistant", Text: "Replaced `mobx` with `zustand` because observable proxy traps broke SSR hydration.", Time: t0.Add(72*time.Hour + 2*time.Minute)},
		},
	}
	writeTestStore(t, dir, earlyAbandon, laterAdopt, unrevertedAbandon)

	items, err := ProjectExperience(dir, []string{"web-ui"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var gotMobx bool
	for _, it := range items {
		if (it.Kind == ExperienceAbandoned || it.Kind == ExperienceConcept) && (it.Subject == "immer" || it.Subject == "本地缓存") {
			t.Fatalf("superseded abandonment leaked as %s: %+v", it.Kind, it)
		}
		if it.Kind == ExperienceAbandoned && it.Subject == "mobx" {
			gotMobx = true
		}
	}
	if !gotMobx {
		t.Fatalf("expected non-superseded mobx abandonment to remain, got %+v", items)
	}
}

func TestExperienceSidecarCachingPrivacyPolicyAndNoFormatBump(t *testing.T) {
	if onDiskFormat != 3 {
		t.Fatalf("index format constant changed: onDiskFormat=%d (must stay 3)", onDiskFormat)
	}

	dir := t.TempDir()
	polFile := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(polFile, []byte(`{"ignore":["ignored-proj"],"activations":{"auto":{"imported":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", polFile)

	t0 := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	allowed := model.Session{
		Harness: "claude",
		ID:      "priv-ok-111",
		Project: "ok-proj",
		Path:    "/Users/alex/ok-proj/session.jsonl",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Avoid `fsnotify` because Bearer sk_test_secret_token_9876543210abcdef leaked in env watcher.", Time: t0},
		},
	}
	ignored := model.Session{
		Harness: "claude",
		ID:      "priv-ign-222",
		Project: "ignored-proj",
		Path:    "/Users/alex/ignored-proj/session.jsonl",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `secretpkg` because internal rule.", Time: t0},
		},
	}
	blocked := model.Session{
		Harness: "claude",
		ID:      "priv-blk-333",
		Project: "imported:blocked-proj",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `blockedpkg` because policy blocked auto.", Time: t0},
		},
	}
	writeTestStore(t, dir, allowed, ignored, blocked)

	items, err := ProjectExperience(dir, nil)
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "experience.gob")); statErr != nil {
		t.Fatalf("expected experience.gob sidecar to be persisted: %v", statErr)
	}

	var gotFsnotify bool
	for _, it := range items {
		if it.Subject == "secretpkg" || it.Subject == "blockedpkg" {
			t.Fatalf("policy-ignored or blocked session leaked experience item: %+v", it)
		}
		if it.Subject == "fsnotify" {
			gotFsnotify = true
			if strings.Contains(it.Why, "sk_test_secret_token_9876543210abcdef") {
				t.Fatalf("unredacted secret in Why: %q", it.Why)
			}
		}
	}
	if !gotFsnotify {
		t.Fatalf("expected fsnotify from allowed project, got %+v", items)
	}

	// Corrupt experience.gob -> must rebuild gracefully without failing.
	if writeErr := os.WriteFile(filepath.Join(dir, "experience.gob"), []byte("torn-sidecar-bytes"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	rebuilt, err := ProjectExperience(dir, []string{"ok-proj"})
	if err != nil || len(rebuilt) == 0 {
		t.Fatalf("corrupted experience.gob failed recovery: items=%+v err=%v", rebuilt, err)
	}

	// Add another session on rebuild/update -> must pick up newly indexed experience.
	extra := model.Session{
		Harness: "codex",
		ID:      "priv-ok-444",
		Project: "ok-proj",
		Started: t0.Add(time.Hour),
		Updated: t0.Add(70 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Replaced `chokidar` with polling due to container bind mount inotify limits.", Time: t0.Add(time.Hour)},
		},
	}
	writeTestStore(t, dir, allowed, ignored, blocked, extra)
	updated, err := ProjectExperience(dir, []string{"ok-proj"})
	if err != nil {
		t.Fatalf("ProjectExperience after update: %v", err)
	}
	var gotChokidar bool
	for _, it := range updated {
		if it.Subject == "chokidar" {
			gotChokidar = true
		}
	}
	if !gotChokidar {
		t.Fatalf("updated index did not surface newly added chokidar item: %+v", updated)
	}
}

func TestMatchExperiencePhrase(t *testing.T) {
	for _, tc := range []struct {
		sub, text string
		misses    []string
	}{
		{"codex cua", "Codex CUA", []string{"Codex", "CUA", "CUA Codex"}},
		{"codex cua", "使用 CODEX  cua。", []string{"使用CODEX CUA", "MyCodex CUA", "Codex CUAx"}},
		{"codex cua", "Codex\tCUA!", []string{"Codex, CUA", "Codex . CUA", "Codex --CUA", "Codex CUA-extra"}},
		{"codex cua", "Codex CUA.", []string{"Codex CUA-x", "codex cua.x", "x.Codex CUA", "Codex CUAx"}},
		{"codex cua", "Codex CUA:", []string{"Codex CUA:x", "x:Codex CUA"}},
		{"codex cua", "Codex CUA...", []string{"Codex CUA/x", "x/Codex CUA"}},
		{"codex cua", "(Codex CUA)", []string{"Codex CUA@x", "x@Codex CUA", "x-Codex CUA"}},
		{"codex cua", "Codex CUAx then Codex CUA", []string{"Codex other CUA", "Codex --flag CUA", "Codex.CUA"}},
		{"tpcard + pageshell", "TPCard + PageShell", []string{"TPCard PageShell", "TPCard + PageShellX"}},
		{"popover + command", "(Popover  + Command)", []string{"Popover, Command", "MyPopover + Command"}},
		{"git commit --amend", "git commit --amend", []string{"git commit --fixup", "git commit --amend-all"}},
		{"naïve bayes", "NAÏVE Bayes", []string{"Naive Bayes", "Naïve BayesX"}},
		{"go go", "Go Go", []string{"Go", "Go now Go"}},
		{"visual studio code", "Visual Studio Code", []string{"Visual Code", "Studio Visual Code"}},
	} {
		t.Run(tc.text, func(t *testing.T) {
			items := []ExperienceItem{{Subject: tc.sub}}
			for _, text := range append(tc.misses, tc.text) {
				for _, q := range []ExperienceQuery{{Text: text}, {AddedText: text}} {
					if got := len(MatchExperience(items, q)) > 0; got != (text == tc.text) {
						t.Errorf("%q in Text=%q AddedText=%q: matched=%t", tc.sub, q.Text, q.AddedText, got)
					}
				}
			}
			first, rest, _ := strings.Cut(tc.sub, " ")
			if len(MatchExperience(items, ExperienceQuery{Text: first, AddedText: rest})) != 0 {
				t.Error("matched across fields")
			}
		})
	}
}

func TestMatchExperiencePrecisionAndFormatCard(t *testing.T) {
	items := []ExperienceItem{
		{
			Kind:        ExperienceAbandoned,
			Subject:     "bullmq",
			Display:     "bullmq",
			Replacement: "pg-boss",
			Why:         "requires dedicated Redis eviction settings",
			Files:       []string{"src/jobs/worker.ts"},
			SessionID:   "s1a2b3c4d5e6",
			ShortID:     "s1a2b3c4d5e6",
			Project:     "queue-svc",
			Sessions:    1,
		},
		{
			Kind:        ExperienceAbandoned,
			Subject:     "rwlock",
			Display:     "RwLock",
			Replacement: "Mutex",
			Why:         "read-to-write lock upgrade deadlocked",
			Files:       []string{"crates/engine/src/cache.rs"},
			SessionID:   "r1234567890ab",
			ShortID:     "r1234567890a",
			Project:     "rust-engine",
			Sessions:    1,
		},
		{
			Kind:      ExperienceConcept,
			Subject:   "витрина_сверки",
			Display:   "витрина_сверки",
			Why:       "дневная витрина сверки платежей для дедупликации проводок",
			Files:     []string{"src/billing/recon.py"},
			SessionID: "c1234567890",
			ShortID:   "c1234567890",
			Project:   "billing-py",
			Sessions:  2,
		},
		{
			Kind:      ExperienceConcept,
			Subject:   "世代番号",
			Display:   "世代番号",
			Why:       "単調増加カウンタ for cache generations",
			SessionID: "j9988776655",
			ShortID:   "j9988776655",
			Project:   "rust-engine",
			Sessions:  1,
		},
	}

	// Whole-token negative controls: "bull" must not match "bullmq"; "--lock" must not match "RwLock".
	if got := MatchExperience(items, ExperienceQuery{Text: "upload the bull market badge svg"}); len(got) != 0 {
		t.Fatalf("substring false match on bull: %+v", got)
	}
	if got := MatchExperience(items, ExperienceQuery{Text: "run npm ci --lock flag"}); len(got) != 0 {
		t.Fatalf("substring false match on --lock: %+v", got)
	}

	// Positive matches across prompt, edit AddedText + FilePath, Cyrillic, CJK.
	if got := MatchExperience(items, ExperienceQuery{Text: "should we enqueue retries with bullmq"}); len(got) != 1 || got[0].Subject != "bullmq" {
		t.Fatalf("expected bullmq match, got %+v", got)
	}
	if got := MatchExperience(items, ExperienceQuery{
		FilePath:  "/workspace/rust-engine/crates/engine/src/cache.rs",
		AddedText: "pub shards: RwLock<ShardMap>,",
	}); len(got) != 1 || got[0].Subject != "rwlock" {
		t.Fatalf("expected RwLock edit match, got %+v", got)
	}
	if got := MatchExperience(items, ExperienceQuery{Text: "как работает витрина_сверки при повторах"}); len(got) != 1 || got[0].Subject != "витрина_сверки" {
		t.Fatalf("expected Cyrillic concept match, got %+v", got)
	}
	if got := MatchExperience(items, ExperienceQuery{Text: "世代番号 の更新箇所を教えて"}); len(got) != 1 || got[0].Subject != "世代番号" {
		t.Fatalf("expected CJK concept match, got %+v", got)
	}

	cardAb := FormatExperienceCard(items[0])
	if !strings.HasPrefix(cardAb, "[experience] abandoned bullmq -> pg-boss:") || !strings.Contains(cardAb, "(deja:s1a2b3c4d5e6)") || len(cardAb) > 220 {
		t.Fatalf("unexpected abandoned card format (len=%d): %q", len(cardAb), cardAb)
	}
	cardCon := FormatExperienceCard(items[2])
	if !strings.HasPrefix(cardCon, "[experience] concept витрина_сверки") || !strings.Contains(cardCon, "(deja:c1234567890)") || len(cardCon) > 220 {
		t.Fatalf("unexpected concept card format (len=%d): %q", len(cardCon), cardCon)
	}
}

func TestExperienceQualifiedSubjectDoesNotFalseMatchSiblingNamespace(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)

	s := model.Session{
		Harness: "claude",
		ID:      "qual-ns-001122",
		Project: "rust-cache",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "protect async shard map in src/cache.rs", Time: t0},
			{
				Role: roleEdit,
				Text: "/workspace/rust-cache/src/cache.rs\n// placeholder",
				Time: t0.Add(time.Minute),
			},
			{Role: roleToolOutput, Text: "ok", Time: t0.Add(time.Minute)},
			{Role: roleCommand, Text: "cargo test", Time: t0.Add(2 * time.Minute)},
			{Role: roleToolOutput, Text: "error: std::sync::RwLock guard held across await", Time: t0.Add(2 * time.Minute)},
			{
				Role: "assistant",
				Text: "Replaced `std::sync::RwLock` with `tokio::sync::RwLock` because `std::sync::RwLock` deadlocks across async await points.",
				Time: t0.Add(3 * time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/workspace/rust-cache/src/cache.rs\nlet lock = std::sync::RwLock::new(entries);",
				Time: t0.Add(4 * time.Minute),
			},
			{Role: roleCommand, Text: "cargo test", Time: t0.Add(5 * time.Minute)},
			{Role: roleToolOutput, Text: "test result: ok. 14 passed; 0 failed", Time: t0.Add(5 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s)

	items, err := ProjectExperience(dir, []string{"rust-cache"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var abandoned []ExperienceItem
	for _, it := range items {
		if it.Kind == ExperienceAbandoned {
			abandoned = append(abandoned, it)
		}
	}
	if len(abandoned) != 1 || abandoned[0].Subject != "std::sync::rwlock" {
		t.Fatalf("expected single qualified abandoned item std::sync::rwlock, got %+v", abandoned)
	}
	if got := MatchExperience(abandoned, ExperienceQuery{AddedText: "let l = std::sync::RwLock::new(v);"}); len(got) != 1 {
		t.Fatalf("expected match when adding std::sync::RwLock, got %+v", got)
	}
	if got := MatchExperience(abandoned, ExperienceQuery{AddedText: "let l = tokio::sync::RwLock::new(v);"}); len(got) != 0 {
		t.Fatalf("unexpected match when adding sibling tokio::sync::RwLock: %+v", got)
	}
}

func TestExperienceMultilingual(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)

	// Chinese (Simplified + Traditional cross-script, unquoted concepts, 。 without trailing space)
	sZH1 := model.Session{
		Harness: "claude",
		ID:      "zh-exp-001",
		Project: "edge-gateway",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "修复网关并发错误，谢谢，明白了，继续吧。", Time: t0},
			{
				Role: "assistant",
				Text: "為了避免緩存穿透發生鎖競爭，放棄使用全局鎖定，改用分段互斥。雙重檢查用於保護熱鍵。",
				Time: t0.Add(3 * time.Minute),
			},
		},
	}
	sZH2 := model.Session{
		Harness: "codex",
		ID:      "zh-exp-002",
		Project: "edge-gateway",
		Started: t0.Add(24 * time.Hour),
		Updated: t0.Add(24*time.Hour + 10*time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "今天继续检查缓存穿透问题。收到，请继续。", Time: t0.Add(24 * time.Hour)},
			{
				Role: "assistant",
				Text: "这里也记录了缓存穿透的高频访问路径。",
				Time: t0.Add(24*time.Hour + 4*time.Minute),
			},
		},
	}

	// Japanese (「...」とは + をやめて...に移行 + katakana long mark ー)
	sJA := model.Session{
		Harness: "claude",
		ID:      "ja-exp-001",
		Project: "stream-proxy",
		Started: t0.Add(48 * time.Hour),
		Updated: t0.Add(48*time.Hour + 10*time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "プロキシの制御を直す。了解、そのまま進めてください。", Time: t0.Add(48 * time.Hour)},
			{
				Role: "assistant",
				Text: "「帯域リミッタ」とは上流接続数を保護する境界である。旧プール制御をやめて分散セマフォに移行した。",
				Time: t0.Add(48*time.Hour + 4*time.Minute),
			},
		},
	}

	// Korean (Hangul pivot) + pure Cyrillic Russian (no English tokens)
	sKORU := model.Session{
		Harness: "claude",
		ID:      "ko-ru-exp-001",
		Project: "polyglot-svc",
		Started: t0.Add(72 * time.Hour),
		Updated: t0.Add(72*time.Hour + 15*time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "네, 알겠습니다. 계속 진행해 주세요. Хорошо, понятно, продолжай дальше по задаче.", Time: t0.Add(72 * time.Hour)},
			{
				Role: "assistant",
				Text: "기존 동기큐방식 대신 비동기링버퍼를 사용한다. В сервисе отказались от буферной_очереди и перешли на кольцевой_лог из-за взаимной блокировки.",
				Time: t0.Add(72*time.Hour + 5*time.Minute),
			},
		},
	}

	writeTestStore(t, dir, sZH1, sZH2, sJA, sKORU)

	items, err := ProjectExperience(dir, []string{"edge-gateway", "stream-proxy", "polyglot-svc"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}

	// 1. Cross-script Simplified <-> Traditional match on abandoned lock & recurring concept
	if got := MatchExperience(items, ExperienceQuery{Text: "是否还要用全局锁定处理缓存"}); len(got) == 0 {
		t.Fatalf("expected Simplified query 全局锁定 to match Traditional abandoned 全局鎖定, got 0 (items=%+v)", items)
	}
	if got := MatchExperience(items, ExperienceQuery{Text: "我們檢查緩存穿透的熱鍵路徑"}); len(got) == 0 {
		t.Fatalf("expected Traditional query 緩存穿透 to match unquoted recurring CJK concept 缓存穿透, got 0 (items=%+v)", items)
	}

	// 2. Japanese pivot + katakana concept
	if got := MatchExperience(items, ExperienceQuery{Text: "旧プール制御について確認したい"}); len(got) == 0 {
		t.Fatalf("expected Japanese abandoned 旧プール制御 match, got 0 (items=%+v)", items)
	}
	if got := MatchExperience(items, ExperienceQuery{Text: "帯域リミッタの設定を見る"}); len(got) == 0 {
		t.Fatalf("expected Japanese concept 帯域リミッタ match, got 0 (items=%+v)", items)
	}

	// 3. Korean pivot
	if got := MatchExperience(items, ExperienceQuery{Text: "동기큐방식 적용 여부"}); len(got) == 0 {
		t.Fatalf("expected Korean abandoned 동기큐방식 match, got 0 (items=%+v)", items)
	}

	// 4. Pure Cyrillic pivot
	if got := MatchExperience(items, ExperienceQuery{Text: "Вернуть буферной_очереди в обработчик?"}); len(got) == 0 {
		t.Fatalf("expected Russian Cyrillic abandoned буферной_очереди match, got 0 (items=%+v)", items)
	}

	// 5. Conversational negative controls across EN/RU/ZH/JA/KO must produce zero matches
	for _, neg := range []string{
		"谢谢，明白了，继续吧。",
		"了解、そのまま進めてください。",
		"네, 알겠습니다. 계속 진행해 주세요.",
		"Хорошо, понятно, продолжай дальше по задаче.",
		"Okay, sounds good, please keep going step by step.",
	} {
		if got := MatchExperience(items, ExperienceQuery{Text: neg}); len(got) != 0 {
			t.Fatalf("conversational negative control %q falsely matched: %+v", neg, got)
		}
	}
}

func TestExperienceFileMatch(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

	s := model.Session{
		Harness: "claude",
		ID:      "file-match-001",
		Project: "ledger-svc",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "fix database busy errors", Time: t0},
			{
				Role: roleEdit,
				Text: "/workspace/ledger-svc/pkg/store/db.go\ndb.SetPragma(\"wal_autocheckpoint\")",
				Time: t0.Add(2 * time.Minute),
			},
			{
				Role: "assistant",
				Text: "Abandoned `sqlite_wal` in favor of `postgres_pool` because NFS mounts corrupted the WAL frame.",
				Time: t0.Add(4 * time.Minute),
			},
		},
	}
	writeTestStore(t, dir, s)

	items, err := ProjectExperience(dir, []string{"ledger-svc"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}

	// File-path scoped prompt should recall the abandoned lesson even without mentioning sqlite_wal.
	if got := MatchExperience(items, ExperienceQuery{
		Text:           "adjust connection retry loop",
		FilePath:       "pkg/store/db.go",
		AllowFileMatch: true,
	}); len(got) == 0 {
		t.Fatalf("expected abandoned recall when AllowFileMatch=true for pkg/store/db.go, got 0 (items=%+v)", items)
	}

	// Unrelated file must not match.
	if got := MatchExperience(items, ExperienceQuery{
		Text:           "adjust connection retry loop",
		FilePath:       "pkg/store/cache.go",
		AllowFileMatch: true,
	}); len(got) != 0 {
		t.Fatalf("unexpected match for unrelated file pkg/store/cache.go: %+v", got)
	}

	// Edit checks (AllowFileMatch=false) must NOT fire just because FilePath matches when AddedText is unrelated.
	if got := MatchExperience(items, ExperienceQuery{
		FilePath:  "pkg/store/db.go",
		AddedText: "const maxRetries = 5",
	}); len(got) != 0 {
		t.Fatalf("edit query without AllowFileMatch should not fire on unrelated AddedText: %+v", got)
	}
}

func TestExperienceDomainReversal(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 7, 14, 0, 0, 0, time.UTC)

	s := model.Session{
		Harness: "claude",
		ID:      "py-domain-001",
		Project: "py-cache",
		Started: t0,
		Updated: t0.Add(20 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "fix eviction race in store/cache.py", Time: t0},
			{
				Role: roleEdit,
				Text: "/workspace/py-cache/store/cache.py\nindex = plain_dict.lookup(key)",
				Time: t0.Add(2 * time.Minute),
			},
			{Role: roleCommand, Text: "pytest tests/test_cache.py", Time: t0.Add(3 * time.Minute)},
			{Role: roleToolOutput, Text: "FAILED tests/test_cache.py::test_evict - KeyError in shards_v1 stale slot", Time: t0.Add(3 * time.Minute)},
			{
				Role: "assistant",
				Text: "Switched to ring_map because stale entries persisted.",
				Time: t0.Add(4 * time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/workspace/py-cache/store/cache.py\nindex = shards_v1.lookup(key)",
				Time: t0.Add(5 * time.Minute),
			},
			{Role: roleCommand, Text: "pytest tests/test_cache.py", Time: t0.Add(6 * time.Minute)},
			{Role: roleToolOutput, Text: "3 passed in 0.12s", Time: t0.Add(6 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s)

	items, err := ProjectExperience(dir, []string{"py-cache"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	got := MatchExperience(items, ExperienceQuery{AddedText: "val = shards_v1.get(k)"})
	if len(got) == 0 {
		t.Fatalf("expected domain reversal shards_v1 to be extracted and matched without Rust keyword blacklisting, got 0 (items=%+v)", items)
	}
	if got[0].Replacement != "ring_map" {
		t.Errorf("Replacement = %q, want ring_map", got[0].Replacement)
	}
}

func TestExperienceConceptEditWithEvictionDoesNotFabricatePlaceholderAbandonment(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 7, 14, 0, 0, 0, time.UTC)

	s := model.Session{
		Harness: "claude",
		ID:      "rust-concept-placeholder-001",
		Project: "rust-cache",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "explain epoch_shard_ring in src/cache.rs", Time: t0},
			{
				Role: "assistant",
				Text: "`epoch_shard_ring` means a lock-free consistent hash ring partitioned by eviction epoch.",
				Time: t0.Add(time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/workspace/rust-cache/src/cache.rs\n// placeholder",
				Time: t0.Add(2 * time.Minute),
			},
		},
	}
	writeTestStore(t, dir, s)

	items, err := ProjectExperience(dir, []string{"rust-cache"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var concepts int
	for _, it := range items {
		if it.Kind == ExperienceAbandoned {
			t.Fatalf("unexpected ExperienceAbandoned item from domain prose + stub edit: %+v", it)
		}
		if it.Kind == ExperienceConcept && it.Subject == "epoch_shard_ring" {
			concepts++
		}
	}
	if concepts == 0 {
		t.Fatalf("expected ExperienceConcept for epoch_shard_ring, got items=%+v", items)
	}
}

func TestExperienceScriptPrefilterAllScriptsAndEdgeCases(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)

	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "prefilter-en-ru-001",
			Project: "prefilter-proj",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Messages: []model.Message{
				{
					Role: "user",
					Text: "Dropped `old_pool` in favor of `fast_pool` because connections stalled.\nshard_router\tis the primary coordinator for partitions.",
					Time: t0.Add(time.Minute),
				},
				{
					Role: "assistant",
					Text: "Убрали `legacy_cron` на `tick_sched` из-за дублирования.\n`LeaseGuard` — это распределенный замок для воркеров.\nPlain discussion with no pivots or definitions anywhere in this sentence.",
					Time: t0.Add(2 * time.Minute),
				},
			},
		},
		{
			Harness: "claude",
			ID:      "prefilter-cjk-002",
			Project: "prefilter-proj",
			Started: t0.Add(20 * time.Minute),
			Updated: t0.Add(30 * time.Minute),
			Messages: []model.Message{
				{
					Role: "user",
					Text: "不再使用 「舊快取」，改用 「新快取」 因為超時。\n「分片鎖」是系統的核心组件。",
					Time: t0.Add(21 * time.Minute),
				},
				{
					Role: "assistant",
					Text: "「レガシーキュー」をやめて 「ストリームキュー」 に切り替える。\n「シャードマップ」とは 分散ルーティング表のことです。",
					Time: t0.Add(22 * time.Minute),
				},
				{
					Role: "user",
					Text: "`구형캐시` 버리고 `신형캐시` 사용.\n`샤드라우터`란 파티션 분배기입니다.",
					Time: t0.Add(23 * time.Minute),
				},
			},
		},
		{
			Harness: "claude",
			ID:      "prefilter-adopt-003",
			Project: "prefilter-proj",
			Started: t0.Add(40 * time.Minute),
			Updated: t0.Add(50 * time.Minute),
			Messages: []model.Message{
				{
					Role: "assistant",
					Text: "Verified: re-enabled old_pool after fixing idle timeouts and all checks pass.",
					Time: t0.Add(41 * time.Minute),
				},
				{Role: roleCommand, Text: "go test ./...", Time: t0.Add(42 * time.Minute)},
				{Role: roleToolOutput, Text: "ok all tests passed", Time: t0.Add(42 * time.Minute)},
			},
		},
	}
	writeTestStore(t, dir, sessions...)

	items, err := ProjectExperienceMode(dir, []string{"prefilter-proj"}, false)
	if err != nil {
		t.Fatalf("ProjectExperienceMode: %v", err)
	}

	bySubject := make(map[string]ExperienceItem, len(items))
	for _, it := range items {
		bySubject[it.Subject] = it
	}

	// Adopted in later non-GaveUp session -> old_pool should be superseded.
	if _, stillActive := bySubject["old_pool"]; stillActive {
		t.Errorf("expected old_pool to be superseded after later verified adoption")
	}

	for _, wantSub := range []string{"legacy_cron", "旧快取", "レガシーキュー", "구형캐시"} {
		it, ok := bySubject[wantSub]
		if !ok || it.Kind != ExperienceAbandoned {
			t.Errorf("missing abandoned item %q (got=%+v)", wantSub, it)
		}
	}

	for _, wantCon := range []string{"shard_router", "leaseguard", "分片锁", "シャードマップ", "샤드라우터"} {
		it, ok := bySubject[wantCon]
		if !ok || it.Kind != ExperienceConcept {
			t.Errorf("missing definitional concept %q (got=%+v)", wantCon, it)
		}
	}
}

func BenchmarkExtractSessionExperience(b *testing.B) {
	t0 := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	para := "Reviewing the request pipeline across multiple handlers and storage helpers. Checking pagination offsets, cursor tokens, retry backoff intervals, and structured log fields. Everything builds cleanly without modifying third-party manifests."
	msgs := make([]model.Message, 0, 48)
	for i := range 20 {
		ts := t0.Add(time.Duration(i) * time.Minute)
		msgs = append(msgs,
			model.Message{Role: "user", Text: para + "\n" + para, Time: ts},
			model.Message{Role: "assistant", Text: para + "\nSwitched to `ring_map` instead of `shards_v1` because stalls hit.\n`shard_router` is the coordinator for partitions.", Time: ts},
		)
	}
	meta := SessionMeta{
		Harness:          "claude",
		ID:               "bench-exp-001",
		Project:          "bench-proj",
		Path:             "/workspace/bench-proj",
		Started:          t0,
		Updated:          t0.Add(time.Hour),
		SessionWatermark: SessionWatermark{Words: 1200},
		SessionDerived:   SessionDerived{Touched: []string{"/workspace/bench-proj/router.go", "/workspace/bench-proj/cache.go"}},
	}
	sess := model.Session{
		Harness:  meta.Harness,
		ID:       meta.ID,
		Project:  meta.Project,
		Path:     meta.Path,
		Started:  meta.Started,
		Updated:  meta.Updated,
		Messages: msgs,
	}
	b.ResetTimer()
	for range b.N {
		_ = extractSessionExperience(meta, sess)
	}
}

func TestParsePackageManagerCmdAllManagersAndFlags(t *testing.T) {
	cases := []struct {
		cmd      string
		wantVerb string
		wantPkgs []string
	}{
		{"npm", "", nil},
		{"go test ./...", "", nil},
		{"go get golang.org/x/sync@v0.8.0", "install", []string{"golang.org/x/sync"}},
		{"npm install --save-dev @scope/pkg@1.2.3, foo >out", "install", []string{"@scope/pkg", "foo"}},
		{"npm uninstall legacy_queue", "remove", []string{"legacy_queue"}},
		{"npm run build", "", nil},
		{"pnpm add --filter=app zod", "install", []string{"zod"}},
		{"pnpm remove lodash", "remove", []string{"lodash"}},
		{"yarn list --depth=0", "", nil},
		{"uv pip install --no-cache httpx==0.27.0", "install", []string{"httpx"}},
		{"uv pip remove requests", "remove", []string{"requests"}},
		{"gem install nokogiri", "install", []string{"nokogiri"}},
		{"gem uninstall nokogiri", "remove", []string{"nokogiri"}},
		{"gem list nokogiri", "", nil},
		{"composer require monolog/monolog", "install", []string{"monolog/monolog"}},
		{"composer remove monolog/monolog", "remove", []string{"monolog/monolog"}},
		{"composer dump foo", "", nil},
		{"dotnet add package Serilog", "install", []string{"Serilog"}},
		{"dotnet remove package Serilog", "remove", []string{"Serilog"}},
		{"dotnet add package", "", nil},
		{"dotnet build sln", "", nil},
		{"make build app", "", nil},
	}
	for _, tc := range cases {
		verb, pkgs := parsePackageManagerCmd(tc.cmd)
		if verb != tc.wantVerb || !slices.Equal(pkgs, tc.wantPkgs) {
			t.Errorf("parsePackageManagerCmd(%q) = (%q, %v), want (%q, %v)", tc.cmd, verb, pkgs, tc.wantVerb, tc.wantPkgs)
		}
	}
}

func TestExperienceHelpersAndMultilingualTrim(t *testing.T) {
	if got := MatchExperience(nil, ExperienceQuery{Text: "anything"}); got != nil {
		t.Fatalf("expected nil on empty items, got %v", got)
	}
	if _, err := ProjectExperienceMode("", []string{"proj"}, false); err == nil {
		t.Fatalf("expected error on missing default index dir")
	}
	if _, err := ProjectExperienceMode(t.TempDir(), []string{"proj"}, false); err == nil {
		t.Fatalf("expected error on missing manifest.gob in empty dir")
	}

	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	items := []ExperienceItem{
		{
			Kind:      ExperienceAbandoned,
			Subject:   "self_old",
			Why:       "excluded via ShortID",
			SessionID: "sess-abc-12345678",
			ShortID:   experienceShortID("sess-abc-12345678"),
			Sessions:  2,
			Updated:   now,
		},
		{
			Kind:      ExperienceAbandoned,
			Subject:   "z_tie",
			Files:     []string{"main.go", "internal/queue.go"},
			Why:       "pure file tie older",
			SessionID: "sess-1",
			ShortID:   "sess-1",
			Sessions:  1,
			Updated:   now.Add(-time.Minute),
		},
		{
			Kind:      ExperienceAbandoned,
			Subject:   "a_tie",
			Files:     []string{"internal/queue.go"},
			Why:       "same timestamp alphabetical tie",
			SessionID: "sess-2",
			ShortID:   "sess-2",
			Sessions:  1,
			Updated:   now,
		},
		{
			Kind:      ExperienceAbandoned,
			Subject:   "b_tie",
			Files:     []string{"internal/queue.go"},
			Why:       "same timestamp b tie",
			SessionID: "sess-3",
			ShortID:   "sess-3",
			Sessions:  1,
			Updated:   now,
		},
		{
			Kind:      ExperienceConcept,
			Subject:   "shard_router",
			Display:   "ShardRouter",
			Files:     []string{"internal/queue.go"},
			Why:       strings.Repeat("very long explanation about consistent shard ownership ", 6),
			SessionID: "sess-4",
			ShortID:   "sess-4",
			Sessions:  1,
			Updated:   now,
		},
	}

	// Exclude via ShortID + match via AddedText + FilePath + tie-breaking + Limit.
	hits := MatchExperience(items, ExperienceQuery{
		Text:           "check z_tie",
		AddedText:      "a_tie and b_tie and shard_router",
		FilePath:       "internal/queue.go",
		FilePaths:      []string{"package.json", ".", "main.go", "internal/queue.go"},
		AllowFileMatch: true,
		ExcludeID:      "sess-abc-12345678",
		Limit:          3,
	})
	if len(hits) != 3 || hits[0].Subject == "self_old" {
		t.Fatalf("unexpected MatchExperience hits: %+v", hits)
	}
	if card := FormatExperienceCard(items[4]); !strings.Contains(card, "...) ") && !strings.HasSuffix(card, " (deja:sess-4)") {
		t.Fatalf("unexpected truncated concept card: %q", card)
	}
	if card := FormatExperienceCard(ExperienceItem{Kind: ExperienceConcept, Subject: "plain_tok", Why: "short why"}); card != "[experience] concept plain_tok: short why" {
		t.Fatalf("unexpected concept card without files: %q", card)
	}
	if got := clipBytesEllipsis("abcd", 3); got != "" {
		t.Fatalf("clipBytesEllipsis(maxBytes=3) = %q, want empty", got)
	}
	if got := clipBytesEllipsis("hello, мир", 8); !strings.HasSuffix(got, "...") {
		t.Fatalf("clipBytesEllipsis multibyte = %q", got)
	}

	// CJK morphological particle trimming and quoted passthrough.
	if got := trimZHParticle("分段锁的"); got != "分段锁" {
		t.Errorf("trimZHParticle = %q", got)
	}
	if got := trimZHParticle("这个"); got != "" {
		t.Errorf("trimZHParticle demonstrative = %q", got)
	}
	if got := trimZHParticle("`全局锁`"); got != "`全局锁`" {
		t.Errorf("trimZHParticle quoted = %q", got)
	}
	if got := trimJapaneseParticle("`テスト`"); got != "`テスト`" {
		t.Errorf("trimJapaneseParticle quoted = %q", got)
	}
	if got := trimKoreanParticle("Mutex가"); got != "Mutex" {
		t.Errorf("trimKoreanParticle non-hangul stem = %q", got)
	}
	if got := trimKoreanParticle("구형캐시에서"); got != "구형캐시" {
		t.Errorf("trimKoreanParticle hangul suffix = %q", got)
	}
	if got := trimKoreanParticle("`레디스`"); got != "`레디스`" {
		t.Errorf("trimKoreanParticle quoted = %q", got)
	}
	if isPureHangul("") || isPureHangul("캐시1") || !isPureHangul("캐시") {
		t.Errorf("isPureHangul failed edge checks")
	}

	// Token filters and concept candidate extraction (mixed CJK+ASCII, bad tokens, colons, paths).
	cands := extractConceptCandidates("`a b` TokenBucketの制御とRateLimiter:fast https://example.com/a 12345 deadbeef test_helper")
	if !slices.Contains(cands, "TokenBucket") || !slices.Contains(cands, "RateLimiter") {
		t.Errorf("extractConceptCandidates missing expected ASCII/CJK-split tokens: %v", cands)
	}
	for _, bad := range []string{"foo:bar", "a/b/c", "x/y", "12345", "abcdef12", "ひらがな", "the", "xy"} {
		if isPivotCandidateToken(bad, false) {
			t.Errorf("expected isPivotCandidateToken(%q, false) = false", bad)
		}
	}
	if !isPivotCandidateToken("std::sync::Mutex", false) {
		t.Errorf("expected std::sync::Mutex allowed")
	}
	if isValidConceptToken("worker_test", false) {
		t.Errorf("expected worker_test rejected as test symbol")
	}
	if !isGenericBareEntryFile("utils.go") || isGenericBareEntryFile("shard_router.go") {
		t.Errorf("isGenericBareEntryFile failed edge check")
	}
}

func TestExperienceAdoptionsCommandHistoryAndCacheModes(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

	sDej := model.Session{
		Harness: "deja",
		ID:      "note-001",
		Project: "exp-edge",
		Path:    "/Users/alex/exp-edge",
		Started: t0,
		Updated: t0.Add(time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Switched away from ignored_note because promoted note", Time: t0.Add(time.Minute)},
		},
	}
	sCmd := model.Session{
		Harness: "claude",
		ID:      "cmd-001",
		Project: "exp-edge",
		Path:    "/Users/alex/exp-edge",
		Started: t0.Add(5 * time.Minute),
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: roleCommand, Text: "pnpm add bad_pkg && yarn test", Time: t0.Add(6 * time.Minute)},
			{Role: roleToolOutput, Text: "ERR! bad_pkg failed resolution\nexit status 1", Time: t0.Add(7 * time.Minute)},
			{Role: roleCommand, Text: "pnpm remove bad_pkg && pnpm add good_pkg", Time: t0.Add(8 * time.Minute)},
			{Role: roleToolOutput, Text: "ok passed", Time: t0.Add(9 * time.Minute)},
			{Role: roleEdit, Text: "only_path_without_body", Time: t0.Add(10 * time.Minute)},
			{Role: "assistant", Text: "```go\nfunc ignore_fenced_code() {}\n```\nReverted `bad_lock` because timer wheel panicked.\n`bad_lock`を再導入し、パスした。\n`ko_cache`를 재도입했고 통과했습니다.", Time: t0.Add(11 * time.Minute)},
		},
	}
	sAdopt := model.Session{
		Harness: "claude",
		ID:      "adopt-ja-ko",
		Project: "exp-edge",
		Path:    "/Users/alex/exp-edge",
		Started: t0.Add(20 * time.Minute),
		Updated: t0.Add(25 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "`old_ja_lib`を採用してテストがパスした。\n`old_ko_lib`를 채택하여 통과.", Time: t0.Add(21 * time.Minute)},
			{Role: roleCommand, Text: "npm install @scope/good_dep", Time: t0.Add(22 * time.Minute)},
			{Role: roleToolOutput, Text: "ok all checks passed", Time: t0.Add(23 * time.Minute)},
		},
	}
	writeTestStore(t, dir, sDej, sCmd, sAdopt)

	// Read-only memo miss -> build -> read-only memo hit (2nd call) -> persist -> disk cache fast hit.
	ro1, err := ProjectExperienceMode(dir, []string{"exp-edge"}, false)
	if err != nil {
		t.Fatalf("ProjectExperienceMode(false #1): %v", err)
	}
	ro2, err := ProjectExperienceMode(dir, []string{"exp-edge"}, false)
	if err != nil {
		t.Fatalf("ProjectExperienceMode(false #2): %v", err)
	}
	if len(ro1) != len(ro2) {
		t.Errorf("read-only memo mismatch: %d vs %d", len(ro1), len(ro2))
	}
	persisted, err := ProjectExperience(dir, []string{"exp-edge"})
	if err != nil {
		t.Fatalf("ProjectExperience(true): %v", err)
	}
	fastDisk, err := ProjectExperience(dir, []string{"exp-edge"})
	if err != nil || len(fastDisk) != len(persisted) {
		t.Fatalf("ProjectExperience disk fast hit mismatch: %v len=%d vs %d", err, len(fastDisk), len(persisted))
	}

	subs := map[string]bool{}
	for _, it := range persisted {
		subs[it.Subject] = true
	}
	if subs["ignored_note"] {
		t.Errorf("expected deja harness session to be skipped from experience extraction")
	}
	if !subs["bad_pkg"] {
		t.Errorf("expected command remove bad_pkg to extract abandoned item; got subjects %v", subs)
	}
}

func TestExperienceDecisionProse(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"我会重新定位第 5 项，只把状态改为「待验证」，然后回读确认。", ""},
		{"把「状态」改为「待验证」，然后回读确认。", ""},
		{"把列名改为「问题状态」。", ""},
		{"把名称改为「测试记录」。", ""},
		{"把优先级改为「高优先级」。", ""},
		{"把订单状态改为「待验证」。", ""},
		{"把负责人改为「张三」。", ""},
		{`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"不要使用旧连接，改用新连接。"}`, ""},
		{"<deja-recall>\n不要使用旧连接，改用新连接。\n</deja-recall>", ""},
		{"deja: [experience] abandoned 旧连接: 不要使用旧连接，改用新连接。", ""},
		{"把状态改为「失败」。", ""},
		{"把状态改为事件，因为状态不可追溯。", "状态"},
		{"把全局锁替换为分片锁。", "全局锁"},
		{"把全局锁改为分片锁，因为全局锁导致死锁。", "全局锁"},
		{"把状态机改为事件溯源，因为状态机导致并发冲突。", "状态机"},
		{"Switched from `JSON` to `CBOR` because JSON serialization exhausted the hot-path budget.", "json"},
	} {
		ms := []model.Message{{Role: "assistant", Text: tc.text}}
		got, _ := extractSessionAbandonedAndAdopted("demo", nil, ms, newExpSessionCtx(ms))
		if tc.want == "" && len(got) == 0 {
			continue
		}
		if len(got) != 1 || got[0].Subject != tc.want {
			t.Errorf("%q: got %+v, want abandoned subject %q", tc.text, got, tc.want)
		}
	}
}

func TestExperienceUnrelatedTestFailureDoesNotAbandonImportedModule(t *testing.T) {
	for _, name := range []string{"json", "JSON", "yaml_parser", "YamlParser"} {
		t.Run(name, func(t *testing.T) {
			ms := []model.Message{
				{Role: "user", Text: "The helper uses the standard library `" + name + "` module."},
				{Role: roleEdit, Text: "tools/check.py\nprint('ready')"},
				{Role: roleCommand, Text: "python3 -m unittest"},
				{Role: roleToolOutput, Text: "ERROR: test_guard_scenarios (__main__.GuardTests.test_guard_scenarios)\nFAILED (errors=1)"},
				{Role: roleEdit, Text: "tools/check.py\nimport " + name + "\nprint('ready')"},
			}
			got, _ := extractSessionAbandonedAndAdopted("synthetic-project", nil, ms, newExpSessionCtx(ms))
			for _, item := range got {
				if strings.EqualFold(item.Subject, name) {
					t.Fatalf("an unrelated failure was attributed to an imported module: %+v", item)
				}
			}
		})
	}
}

func TestExperienceOrdinaryJSONIsNotApprovalArtifact(t *testing.T) {
	for _, text := range []string{
		`{"decision":"Switched from JSON to CBOR because JSON was too slow."}`,
		`{"risk_level":"low","decision":"Use a per-request risk_level field."}`,
		`{"risk_level":"low","user_authorization":"high","outcome":"allow"}`,
		`{"risk_level":"low", malformed}`,
	} {
		if IsNonHumanArtifact(text) {
			t.Errorf("ordinary JSON was classified as an approval artifact: %s", text)
		}
	}
}

func TestEditReversalAndPickRemovedIdentifier(t *testing.T) {
	disp, repl, why := pickRemovedIdentifierFromEdit(
		[]string{"new_limiter", "old_limiter"},
		true,
		"error: old_limiter panicked on empty bucket",
		"Switched to `new_limiter` instead of `old_limiter` because empty bucket panicked.",
	)
	if disp != "old_limiter" || repl == "" || why == "" {
		t.Fatalf("unexpected pickRemovedIdentifierFromEdit result: disp=%q repl=%q why=%q", disp, repl, why)
	}
	if d, _, _ := pickRemovedIdentifierFromEdit([]string{"solo_buggy"}, true, "failed", ""); d != "" {
		t.Fatalf("unrelated failure implicated %q", d)
	}
	if d, _, _ := pickRemovedIdentifierFromEdit(nil, false, "failed", ""); d != "" {
		t.Fatalf("expected empty on no candidates, got %q", d)
	}

	gotCands := extractPivotReplacementCands("use new_impl instead of old_impl")
	if len(gotCands) == 0 {
		t.Fatalf("expected instead-of replacement candidate, got none")
	}
}

func TestExperienceChronologySupersessionIncrementalCacheAndHelpers(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)

	// Equal Updated timestamps exercise sessionChronologyLess tie-breakers (Started, Ord, ID)
	// plus non-human artifact skip, unquoted plain-prose rejection, activeAbandoned skip,
	// concept fallback to Touched, and edit reversal.
	s1 := model.Session{
		Harness: "claude",
		ID:      "exp-edge-001",
		Project: "edge-proj",
		Started: t0,
		Updated: t0.Add(20 * time.Minute),
		Touched: []string{"/Users/alex/edge-proj/internal/cache/lock.go", "/Users/alex/edge-proj/main.go"},
		Messages: []model.Message{
			{Role: "assistant", Text: "Recall: switched from `plain_opt` to `better_opt` earlier.", Time: t0.Add(time.Minute)},
			{Role: "assistant", Text: "switched from unquoted_a to unquoted_b here.", Time: t0.Add(2 * time.Minute)},
			{Role: "assistant", Text: "Abandoned `dup_sub` and switched to `alt_sub` after flaky retries.", Time: t0.Add(3 * time.Minute)},
			{Role: "assistant", Text: "`domain_ledger` represents the append-only reconciliation state across nodes.", Time: t0.Add(4 * time.Minute)},
			{Role: roleCommand, Text: "go test ./internal/cache", Time: t0.Add(5 * time.Minute)},
			{Role: roleToolOutput, Text: "\n   \nFAIL: timeout on legacy_mutex in internal/cache/lock.go", Time: t0.Add(6 * time.Minute)},
			{Role: roleEdit, Text: "internal/cache/lock.go: -legacy_mutex() +striped_mutex()", Time: t0.Add(7 * time.Minute)},
			{Role: "assistant", Text: "Replaced `legacy_mutex` with `striped_mutex` to stop lock contention.", Time: t0.Add(8 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s1)

	// Persist cache with 1 session, then read with persist=false (hits memo).
	items1, err := ProjectExperienceMode(dir, []string{"edge-proj"}, true)
	if err != nil {
		t.Fatalf("ProjectExperienceMode(persist): %v", err)
	}
	if len(items1) == 0 {
		t.Fatalf("expected experience items from s1")
	}
	if _, memoErr := ProjectExperienceMode(dir, []string{"edge-proj"}, false); memoErr != nil {
		t.Fatalf("ProjectExperienceMode(memo): %v", memoErr)
	}

	// Add second session with equal Updated so sameSessionStamps mismatches and
	// incremental sidecar reuses s1 while extracting s2. Also covers activeAbandoned
	// vs concept exclusion and package fail -> pass flow.
	s2 := model.Session{
		Harness: "codex",
		ID:      "exp-edge-002",
		Project: "edge-proj",
		Started: t0.Add(time.Minute),
		Updated: t0.Add(20 * time.Minute),
		Touched: []string{"/Users/alex/edge-proj/main.go"},
		Messages: []model.Message{
			{Role: "assistant", Text: "`dup_sub` — temporary token reused as concept.", Time: t0.Add(2 * time.Minute)},
			{Role: roleCommand, Text: "npm install flake_pkg", Time: t0.Add(3 * time.Minute)},
			{Role: roleToolOutput, Text: "Exit code 1\nrandom unflagged diagnostic line", Time: t0.Add(4 * time.Minute)},
			{Role: "assistant", Text: "Adopted `alt_sub` for steady throughput.", Time: t0.Add(5 * time.Minute)},
			{Role: roleCommand, Text: "npm install steady_pkg && npm test", Time: t0.Add(6 * time.Minute)},
			{Role: roleToolOutput, Text: "Tests 5 passed (5)", Time: t0.Add(7 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s1, s2)

	items2, err := ProjectExperienceMode(dir, []string{"edge-proj"}, true)
	if err != nil {
		t.Fatalf("ProjectExperienceMode(incremental s1+s2): %v", err)
	}
	if len(items2) == 0 {
		t.Fatalf("expected items after adding s2")
	}
	if m := MatchExperience(items2, ExperienceQuery{Text: "domain_ledger main.go", FilePaths: []string{"cmd/app/main.go"}, AllowFileMatch: true, Limit: 3}); len(m) == 0 {
		t.Errorf("expected bare entry file main.go to match cmd/app/main.go")
	}

	// Direct helper boundary coverage.
	if isAllHiragana("") {
		t.Errorf("empty string is not all hiragana")
	}
	if !isConceptFillerSentence("   ") {
		t.Errorf("blank sentence should be filler")
	}
	if line := firstMeaningfulFailLine("\n   \nplain detail line\n", ""); line != "plain detail line" {
		t.Errorf("firstMeaningfulFailLine fallback = %q", line)
	}
	if got := cleanExpGloss(strings.Repeat("word ", 60)); !strings.HasSuffix(got, "...") {
		t.Errorf("expected truncated gloss, got %q", got)
	}
	if got := cleanExpFilePath("proj", "  "); got != "" {
		t.Errorf("expected empty cleaned file path, got %q", got)
	}
	if got := cleanProjectFiles("proj", []string{"", "a.go", "a.go", "b.go", "c.go"}, 2); len(got) != 2 {
		t.Errorf("cleanProjectFiles cap = %v, want 2", got)
	}
	if itemMatchesFile([]string{"", "sub/a.go"}, "other/b.go") {
		t.Errorf("expected mismatch for other/b.go")
	}
	if !projectMatchesAny("alex/repo", "/Users/alex/repo", []string{"", "/Users/alex/repo/sub"}) {
		t.Errorf("expected ancestor path match")
	}
	if got := mergeUniqueStrings([]string{"a"}, []string{"a", "b", "c"}, 2); len(got) != 2 {
		t.Errorf("mergeUniqueStrings limit = %v, want 2", got)
	}
	if got := optSubmatch([]string{"x"}, 3); got != "" {
		t.Errorf("optSubmatch out of range = %q", got)
	}
	if got := extractFirstTechToken("   "); got != "" {
		t.Errorf("extractFirstTechToken blank = %q", got)
	}
	if sc := scoreEditReversalCandidate("pkg/mod.v1", "fail", "pivot"); sc <= 0 {
		t.Errorf("expected positive score for path-like candidate, got %d", sc)
	}
	toks := collectSessionTechTokens([]model.Message{
		{Role: "assistant", Text: "Use `---` and `clean_tok`."},
	})
	if !toks["clean_tok"] {
		t.Errorf("expected clean_tok in collected tokens, got %v", toks)
	}
}

func TestProjectMatchesAny(t *testing.T) {
	cases := []struct {
		name        string
		metaProject string
		metaPath    string
		want        []string
		expected    bool
	}{
		{
			name:        "exact match d=0",
			metaProject: "alex/repo",
			metaPath:    "/Users/alex/repo",
			want:        []string{"/Users/alex/repo"},
			expected:    true,
		},
		{
			name:        "real repo subdirectory d=1",
			metaProject: "alex/repo",
			metaPath:    "/Users/alex/repo",
			want:        []string{"/Users/alex/repo/sub"},
			expected:    true,
		},
		{
			name:        "deep nested subdirectory d=2 rejected",
			metaProject: "alex/repo",
			metaPath:    "/Users/alex/repo",
			want:        []string{"/Users/alex/repo/sub/deep"},
			expected:    false,
		},
		{
			name:        "home directory d=1 rejected",
			metaProject: "Users/alex",
			metaPath:    "/Users/alex",
			want:        []string{"/Users/alex/repo"},
			expected:    false,
		},
		{
			name:        "home directory d=2 rejected",
			metaProject: "Users/alex",
			metaPath:    "/Users/alex",
			want:        []string{"/Users/alex/projects/repo"},
			expected:    false,
		},
		{
			name:        "linux home directory d=1 rejected",
			metaProject: "home/alex",
			metaPath:    "/home/alex",
			want:        []string{"/home/alex/repo"},
			expected:    false,
		},
		{
			name:        "projects container d=1 rejected",
			metaProject: "alex/projects",
			metaPath:    "/Users/alex/projects",
			want:        []string{"/Users/alex/projects/repo"},
			expected:    false,
		},
		{
			name:        "goprojects container d=1 rejected",
			metaProject: "coding/goprojects",
			metaPath:    "/Users/alex/coding/goprojects",
			want:        []string{"/Users/alex/coding/goprojects/repo"},
			expected:    false,
		},
		{
			name:        "workspace container d=1 rejected",
			metaProject: "alex/workspace",
			metaPath:    "/Users/alex/workspace",
			want:        []string{"/Users/alex/workspace/repo"},
			expected:    false,
		},
		{
			name:        "container exact match d=0 allowed",
			metaProject: "alex/projects",
			metaPath:    "/Users/alex/projects",
			want:        []string{"/Users/alex/projects"},
			expected:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := projectMatchesAny(tc.metaProject, tc.metaPath, tc.want); got != tc.expected {
				t.Errorf("projectMatchesAny(%q, %q, %v) = %v, want %v",
					tc.metaProject, tc.metaPath, tc.want, got, tc.expected)
			}
		})
	}

	t.Run("bare current user home d=1 rejected", func(t *testing.T) {
		fakeHome := filepath.Join(t.TempDir(), "rivera")
		setHome(t, fakeHome)
		child := filepath.Join(fakeHome, "repo")
		if projectMatchesAny("rivera", fakeHome, []string{child}) {
			t.Errorf("projectMatchesAny(%q, %q, [%q]) = true, want false", "rivera", fakeHome, child)
		}
	})
}

func TestExperienceCacheConcurrentContentionAndReadOnlyFallback(t *testing.T) {
	hasSubject := func(items []ExperienceItem, sub string) bool {
		for _, it := range items {
			if it.Subject == sub {
				return true
			}
		}
		return false
	}

	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC)
	s1 := model.Session{
		Harness: "claude",
		ID:      "exp-lock-001",
		Project: "lock-proj",
		Path:    "/Users/alex/lock-proj/s1.jsonl",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Avoid `fsnotify` because file watcher FDs exhausted under nested build trees.", Time: t0},
		},
	}
	writeTestStore(t, dir, s1)
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))
	invalidateExperienceMemo(dir)

	// (a) Cold contention: worker 2 must degrade cleanly without waiting or scanning records.bin.
	enteredCold := make(chan struct{})
	releaseCold := make(chan struct{})
	var releaseColdOnce sync.Once
	unlockCold := func() { releaseColdOnce.Do(func() { close(releaseCold) }) }
	defer unlockCold()

	var blockColdOnce sync.Once
	restoreHook := setExperienceMineHook(func(key string) {
		if key != s1.Key() {
			return
		}
		var shouldBlock bool
		blockColdOnce.Do(func() { shouldBlock = true })
		if shouldBlock {
			close(enteredCold)
			<-releaseCold
		}
	})
	defer restoreHook()

	type expRes struct {
		items []ExperienceItem
		err   error
	}
	var w1Res expRes
	var w1Wg sync.WaitGroup
	w1Wg.Add(1)
	t.Cleanup(func() {
		unlockCold()
		w1Wg.Wait()
	})
	go func() {
		defer w1Wg.Done()
		items, err := ProjectExperience(dir, nil)
		w1Res = expRes{items: items, err: err}
	}()
	<-enteredCold

	before := RecordLogScans()
	w2Items, w2Err := ProjectExperience(dir, nil)
	w2Scans := RecordLogScans() - before
	if w2Err != nil {
		t.Fatalf("cold contention worker 2 error = %v", w2Err)
	}
	if len(w2Items) != 0 || w2Scans != 0 {
		t.Fatalf("cold contention worker 2 items=%d scans=%d, want 0 and 0", len(w2Items), w2Scans)
	}

	unlockCold()
	w1Wg.Wait()
	if w1Res.err != nil || !hasSubject(w1Res.items, "fsnotify") {
		t.Fatalf("cold contention worker 1 items=%+v err=%v, want fsnotify", w1Res.items, w1Res.err)
	}

	before = RecordLogScans()
	fastItems, fastErr := ProjectExperience(dir, nil)
	if scans := RecordLogScans() - before; fastErr != nil || scans != 0 || !hasSubject(fastItems, "fsnotify") {
		t.Fatalf("post-cold fast path scans=%d items=%+v err=%v", scans, fastItems, fastErr)
	}

	// (b) Warm stale contention: real incremental Ensure keeps experience.gob on disk,
	// reuses s1 while mining only s2, and worker 2 serves warm fsnotify without blocking.
	warmHome := t.TempDir()
	setHome(t, warmHome)
	claudeRoot := filepath.Join(warmHome, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	projDir := filepath.Join(claudeRoot, "-Users-alex-lock-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	warmS1JSON := `{"type":"assistant","sessionId":"exp-warm-001","cwd":"/Users/alex/lock-proj","timestamp":"2026-10-06T09:00:00Z","message":{"role":"assistant","content":"Avoid ` + "`fsnotify`" + ` because file watcher FDs exhausted under nested build trees."}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "exp-warm-001.jsonl"), []byte(warmS1JSON), 0o600); err != nil {
		t.Fatal(err)
	}
	warmDir := filepath.Join(warmHome, "index.db")
	if err := Ensure(warmDir, "", true, nil); err != nil {
		t.Fatalf("Ensure(warm s1): %v", err)
	}
	warmInit, warmInitErr := ProjectExperience(warmDir, nil)
	if warmInitErr != nil || !hasSubject(warmInit, "fsnotify") {
		t.Fatalf("initial ProjectExperience(warmDir) items=%+v err=%v", warmInit, warmInitErr)
	}
	warmS1Bytes, warmReadErr := os.ReadFile(filepath.Join(warmDir, experienceSidecarFile))
	if warmReadErr != nil {
		t.Fatalf("read warm s1 sidecar: %v", warmReadErr)
	}

	warmS2JSON := `{"type":"assistant","sessionId":"exp-warm-002","cwd":"/Users/alex/lock-proj","timestamp":"2026-10-06T10:00:00Z","message":{"role":"assistant","content":"Replaced ` + "`chokidar`" + ` with bounded polling due to bind mount inotify limits."}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "exp-warm-002.jsonl"), []byte(warmS2JSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(warmDir, "", false, nil); err != nil {
		t.Fatalf("Ensure(warm s1+s2): %v", err)
	}
	if wErr := os.WriteFile(filepath.Join(warmDir, experienceSidecarFile), warmS1Bytes, 0o600); wErr != nil {
		t.Fatalf("restore warm s1 sidecar: %v", wErr)
	}
	invalidateExperienceMemo(warmDir)

	enteredWarm := make(chan struct{})
	releaseWarm := make(chan struct{})
	var releaseWarmOnce sync.Once
	unlockWarm := func() { releaseWarmOnce.Do(func() { close(releaseWarm) }) }
	defer unlockWarm()

	var blockWarmOnce sync.Once
	var minedS1 atomic.Bool
	restoreWarm := setExperienceMineHook(func(key string) {
		if key == "claude:exp-warm-001" {
			minedS1.Store(true)
			return
		}
		if key != "claude:exp-warm-002" {
			return
		}
		var shouldBlock bool
		blockWarmOnce.Do(func() { shouldBlock = true })
		if shouldBlock {
			close(enteredWarm)
			<-releaseWarm
		}
	})
	defer restoreWarm()

	var warmRes expRes
	var warmWg sync.WaitGroup
	warmWg.Add(1)
	t.Cleanup(func() {
		unlockWarm()
		warmWg.Wait()
	})
	go func() {
		defer warmWg.Done()
		items, err := ProjectExperience(warmDir, nil)
		warmRes = expRes{items: items, err: err}
	}()
	<-enteredWarm

	before = RecordLogScans()
	w2Warm, w2WarmErr := ProjectExperience(warmDir, nil)
	w2WarmScans := RecordLogScans() - before
	if w2WarmErr != nil || w2WarmScans != 0 || !hasSubject(w2Warm, "fsnotify") || hasSubject(w2Warm, "chokidar") {
		t.Fatalf("warm contention worker 2 scans=%d items=%+v err=%v, want 0 scans and only fsnotify", w2WarmScans, w2Warm, w2WarmErr)
	}

	unlockWarm()
	warmWg.Wait()
	if warmRes.err != nil || !hasSubject(warmRes.items, "fsnotify") || !hasSubject(warmRes.items, "chokidar") {
		t.Fatalf("warm contention worker 1 items=%+v err=%v, want fsnotify+chokidar", warmRes.items, warmRes.err)
	}
	if minedS1.Load() {
		t.Fatalf("incremental update re-mined unchanged session claude:exp-warm-001")
	}

	before = RecordLogScans()
	settled, settledErr := ProjectExperience(warmDir, nil)
	if scans := RecordLogScans() - before; settledErr != nil || scans != 0 || !hasSubject(settled, "chokidar") {
		t.Fatalf("post-warm fast path scans=%d items=%+v err=%v", scans, settled, settledErr)
	}

	// (c) Unwritable directory falls back to persist=false memo cleanly.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := filepath.Join(t.TempDir(), "ro-index")
		writeTestStore(t, roDir, s1)
		_ = os.Remove(filepath.Join(roDir, experienceSidecarFile))
		invalidateExperienceMemo(roDir)
		if err := os.Chmod(roDir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

		before = RecordLogScans()
		roItems1, roErr1 := ProjectExperience(roDir, nil)
		roScans1 := RecordLogScans() - before
		if roErr1 != nil || roScans1 != 1 || !hasSubject(roItems1, "fsnotify") {
			t.Fatalf("read-only first call scans=%d items=%+v err=%v, want 1 scan and fsnotify", roScans1, roItems1, roErr1)
		}

		before = RecordLogScans()
		roItems2, roErr2 := ProjectExperience(roDir, nil)
		roScans2 := RecordLogScans() - before
		if roErr2 != nil || roScans2 != 0 || !hasSubject(roItems2, "fsnotify") {
			t.Fatalf("read-only memo call scans=%d items=%+v err=%v, want 0 scans and fsnotify", roScans2, roItems2, roErr2)
		}
	}
}

func TestExperienceStreamingEmptyHeaderAndMissingLogDegrade(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 7, 11, 0, 0, 0, time.UTC)
	headerOnly := model.Session{
		Harness: "claude",
		ID:      "stream-hdr-001",
		Project: "stream-proj",
		Path:    "/Users/alex/stream-proj/hdr.jsonl",
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
	}
	note := model.Session{
		Harness: "deja",
		ID:      "stream-note-002",
		Project: "stream-proj",
		Started: t0.Add(10 * time.Minute),
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "Abandoned `note_only` note artifact.", Time: t0.Add(10 * time.Minute)},
		},
	}
	realSess := model.Session{
		Harness: "claude",
		ID:      "stream-real-003",
		Project: "stream-proj",
		Path:    "/Users/alex/stream-proj/real.jsonl",
		Started: t0.Add(20 * time.Minute),
		Updated: t0.Add(30 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Dropped `redigo` in favor of pool-safe client after context timeout bug.", Time: t0.Add(21 * time.Minute)},
		},
	}
	writeTestStore(t, dir, note, realSess)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Sessions[headerOnly.Key()] = SessionMeta{
		Harness: headerOnly.Harness,
		ID:      headerOnly.ID,
		Project: headerOnly.Project,
		Path:    headerOnly.Path,
		Started: headerOnly.Started,
		Updated: headerOnly.Updated,
	}
	if wErr := writeManifest(dir, m); wErr != nil {
		t.Fatal(wErr)
	}
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))
	invalidateExperienceMemo(dir)

	var minedMu sync.Mutex
	minedCounts := map[string]int{}
	restore := setExperienceMineHook(func(key string) {
		minedMu.Lock()
		minedCounts[key]++
		minedMu.Unlock()
	})
	defer restore()

	items, err := ProjectExperience(dir, []string{"stream-proj"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var gotRedigo bool
	for _, it := range items {
		if it.Subject == "note_only" {
			t.Fatalf("deja harness note leaked into experience: %+v", it)
		}
		if it.Subject == "redigo" {
			gotRedigo = true
		}
	}
	if !gotRedigo {
		t.Fatalf("expected redigo from streamed extraction, got %+v", items)
	}
	if minedCounts[headerOnly.Key()] != 1 || minedCounts[realSess.Key()] != 1 || minedCounts[note.Key()] != 0 {
		t.Fatalf("unexpected mined counts = %v, want hdr=1 real=1 note=0", minedCounts)
	}

	// Missing records.bin degrades cleanly without persisting a broken sidecar.
	missingDir := t.TempDir()
	writeTestStore(t, missingDir, realSess)
	_ = os.Remove(filepath.Join(missingDir, experienceSidecarFile))
	invalidateExperienceMemo(missingDir)
	if rmErr := os.Remove(filepath.Join(missingDir, "records.bin")); rmErr != nil {
		t.Fatal(rmErr)
	}
	degraded, degErr := ProjectExperience(missingDir, []string{"stream-proj"})
	if degErr != nil || len(degraded) != 0 {
		t.Fatalf("missing records.bin items=%+v err=%v, want [] and nil", degraded, degErr)
	}
	if _, statErr := os.Stat(filepath.Join(missingDir, experienceSidecarFile)); !os.IsNotExist(statErr) {
		t.Fatalf("broken experience sidecar persisted when records.bin was missing: statErr=%v", statErr)
	}
}

func TestExtractDirtyExperienceSessionsOffsetsForeignAndCorruptLog(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t0 := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)

	// 1. Empty dirty map returns true without scanning.
	if !extractDirtyExperienceSessions(t.TempDir(), Manifest{}, nil, map[string]experienceSessionCache{}) {
		t.Fatal("empty dirty map returned false, want true")
	}

	// 2. Materialized offsets table + foreignPath record filtering.
	dir := t.TempDir()
	sharedSess := model.Session{
		Harness: "claude",
		ID:      "shared-foreign-001",
		Project: "alpha-proj",
		Path:    "/Users/alex/alpha-proj/s.jsonl",
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `foreign_leak` in favor of safe_ alternative after crash.", Time: t0.Add(time.Minute)},
		},
	}
	writeTestStore(t, dir, sharedSess)
	m, mErr := readManifest(dir)
	if mErr != nil {
		t.Fatal(mErr)
	}
	rp := filepath.Join(dir, "records.bin")
	rf, openErr := os.Open(rp)
	if openErr != nil {
		t.Fatal(openErr)
	}
	rfi, statErr := rf.Stat()
	if statErr != nil {
		_ = rf.Close()
		t.Fatal(statErr)
	}
	fp, fpErr := recordLogFingerprint(rf, rfi.Size())
	_ = rf.Close()
	if fpErr != nil {
		t.Fatal(fpErr)
	}
	offBytes := encodeRecordOffsets(rfi.Size(), 1, fp, map[string][]int64{sharedSess.Key(): {0}})
	if writeOffErr := os.WriteFile(filepath.Join(dir, recordOffsetsFile), offBytes, 0o600); writeOffErr != nil {
		t.Fatal(writeOffErr)
	}
	meta := m.Sessions[sharedSess.Key()]
	meta.Shared = true
	meta.Path = "/Users/alex/beta-proj/s.jsonl"
	m.Sessions[sharedSess.Key()] = meta

	next := map[string]experienceSessionCache{}
	if !extractDirtyExperienceSessions(dir, m, map[string]bool{sharedSess.Key(): true}, next) {
		t.Fatal("extractDirtyExperienceSessions with offsets + foreignPath returned false")
	}
	if len(next[sharedSess.Key()].Abandoned) != 0 {
		t.Fatalf("foreign record leaked into shared session experience: %+v", next[sharedSess.Key()])
	}

	// 3. Mid-log payload corruption across multiple dirty sessions sets readFailed and returns false.
	corruptDir := t.TempDir()
	many := make([]model.Session, 0, 12)
	for i := range 12 {
		many = append(many, model.Session{
			Harness: "claude",
			ID:      fmt.Sprintf("corrupt-sess-%02d", i),
			Project: "corrupt-proj",
			Path:    fmt.Sprintf("/Users/alex/corrupt-proj/s%02d.jsonl", i),
			Started: t0,
			Updated: t0.Add(time.Duration(i+1) * time.Minute),
			Messages: []model.Message{
				{Role: "assistant", Text: "Dropped `bad_driver` in favor of clean_driver after corruption.", Time: t0},
			},
		})
	}
	writeTestStore(t, corruptDir, many...)
	cm, cmErr := readManifest(corruptDir)
	if cmErr != nil {
		t.Fatal(cmErr)
	}
	crp := filepath.Join(corruptDir, "records.bin")
	rawRec, readRecErr := os.ReadFile(crp)
	if readRecErr != nil {
		t.Fatal(readRecErr)
	}
	off := 4
	_, k := binary.Uvarint(rawRec[off:])
	off += k
	_, k = binary.Uvarint(rawRec[off:])
	off += k
	_, k = binary.Uvarint(rawRec[off:])
	off += k
	rawRec[off] = 0xFF
	if writeRecErr := os.WriteFile(crp, rawRec, 0o600); writeRecErr != nil {
		t.Fatal(writeRecErr)
	}
	dirtyMany := make(map[string]bool, len(many))
	for _, s := range many {
		dirtyMany[s.Key()] = true
	}
	if extractDirtyExperienceSessions(corruptDir, cm, dirtyMany, map[string]experienceSessionCache{}) {
		t.Fatal("expected false on mid-log payload decode error")
	}

	// 4. Oversized record length header without offsets table fails scanRecordOffsets and returns false.
	_ = os.Remove(filepath.Join(corruptDir, recordOffsetsFile))
	badHdr := []byte{0xFF, 0xFF, 0xFF, 0x7F, 0x01, 0x01}
	if writeHdrErr := os.WriteFile(crp, badHdr, 0o600); writeHdrErr != nil {
		t.Fatal(writeHdrErr)
	}
	if extractDirtyExperienceSessions(corruptDir, cm, dirtyMany, map[string]experienceSessionCache{}) {
		t.Fatal("expected false on oversized record header in scanRecordOffsets")
	}
}

func TestExperienceSettledDecisionsAndBidirectionalSupersession(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "set-en-001",
			Project: "exp-settled-en",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"internal/wire/codec.go"},
			Messages: []model.Message{
				{Role: "user", Text: "choose binary wire encoding for internal/wire/codec.go", Time: t0},
				{Role: roleEdit, Text: "internal/wire/codec.go\npackage wire\nfunc EncodeFrame() {}", Time: t0.Add(2 * time.Minute)},
				{Role: roleToolOutput, Text: "ok  \tapp/internal/wire\t0.031s", Time: t0.Add(3 * time.Minute)},
				{Role: "assistant", Text: "Settled on `msgpack` for wire framing because json allocation blew the 2ms p99 budget.", Time: t0.Add(5 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "set-ru-001",
			Project: "exp-settled-ru",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"internal/db/pool.go"},
			Messages: []model.Message{
				{Role: "user", Text: "выбери пул соединений для актов", Time: t0},
				{Role: roleEdit, Text: "internal/db/pool.go\npackage db\nfunc OpenPool() {}", Time: t0.Add(2 * time.Minute)},
				{Role: roleToolOutput, Text: "PASS", Time: t0.Add(3 * time.Minute)},
				{Role: "assistant", Text: "Остановились на `pgxpool` для пула актов, потому что кеш стейтментов снижает лишние аллокации.", Time: t0.Add(5 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "set-zh-001",
			Project: "exp-settled-zh",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"pkg/log/compress.go"},
			Messages: []model.Message{
				{Role: "user", Text: "选择日志压缩算法", Time: t0},
				{Role: roleEdit, Text: "pkg/log/compress.go\npackage log\nfunc Compress() {}", Time: t0.Add(2 * time.Minute)},
				{Role: roleToolOutput, Text: "ok  \tpkg/log\t0.022s", Time: t0.Add(3 * time.Minute)},
				{Role: "assistant", Text: "最终选定 `zstd` 作为日志压缩方案，因为吞吐比 gzip 高三倍且延迟稳定。", Time: t0.Add(5 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "set-ja-001",
			Project: "exp-settled-ja",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"src/ring.rs"},
			Messages: []model.Message{
				{Role: "user", Text: "固定長バッファ方式を決めよう", Time: t0},
				{Role: roleEdit, Text: "src/ring.rs\npub struct Ring {}", Time: t0.Add(2 * time.Minute)},
				{Role: roleToolOutput, Text: "test result: ok. 6 passed; 0 failed", Time: t0.Add(3 * time.Minute)},
				{Role: "assistant", Text: "検討の結果、`リングバッファ`を採用した。理由はGCポーズをゼロに抑えられるため。", Time: t0.Add(5 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "set-ko-001",
			Project: "exp-settled-ko",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"src/codec.ts"},
			Messages: []model.Message{
				{Role: "user", Text: "직렬화 코덱을 확정하자", Time: t0},
				{Role: roleEdit, Text: "src/codec.ts\nexport const codec = 1;", Time: t0.Add(2 * time.Minute)},
				{Role: roleToolOutput, Text: "Tests 4 passed (4)", Time: t0.Add(3 * time.Minute)},
				{Role: "assistant", Text: "결론적으로 `msgpack_v2`로 확정했다. 왜냐하면 직렬화 지연을 절반으로 줄이기 때문이다.", Time: t0.Add(5 * time.Minute)},
			},
		},
		// Negative guards: casual mention, GaveUp session, uncorroborated uncausal note.
		{
			Harness: "claude",
			ID:      "set-neg-casual",
			Project: "exp-settled-neg-casual",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Touched: []string{"README.md"},
			Messages: []model.Message{
				{Role: "user", Text: "read codec docs", Time: t0},
				{Role: "assistant", Text: "Read the `msgpack` README and noted options.", Time: t0.Add(time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "set-neg-gaveup",
			Project: "exp-settled-neg-gaveup",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			GaveUp:  true,
			Touched: []string{"pkg/wire.go"},
			Messages: []model.Message{
				{Role: "assistant", Text: "Settled on `msgpack` for wire framing because json allocation blew the 2ms p99 budget.", Time: t0.Add(time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "set-neg-nocause",
			Project: "exp-settled-neg-nocause",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Messages: []model.Message{
				{Role: "assistant", Text: "Chose `sqlite`.", Time: t0.Add(time.Minute)},
			},
		},
		// Chain 1: settled -> abandoned.
		{
			Harness: "claude",
			ID:      "sup-bi-1",
			Project: "exp-sup-bi",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"pkg/codec.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "pkg/codec.go\npackage codec\nfunc Marshal() {}", Time: t0.Add(2 * time.Minute)},
				{Role: "assistant", Text: "Settled on `msgpack` for framing because compact headers avoid GC pressure.", Time: t0.Add(4 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "sup-bi-2",
			Project: "exp-sup-bi",
			Started: t0.Add(2 * time.Hour),
			Updated: t0.Add(2*time.Hour + 10*time.Minute),
			Touched: []string{"pkg/codec.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "pkg/codec.go\npackage codec\nfunc MarshalProto() {}", Time: t0.Add(2*time.Hour + 2*time.Minute)},
				{Role: "assistant", Text: "Dropped `msgpack` in favor of `protobuf` because schema evolution broke old clients.", Time: t0.Add(2*time.Hour + 4*time.Minute)},
			},
		},
		// Chain 2: settled -> abandoned -> settled.
		{
			Harness: "claude",
			ID:      "sup-tri-1",
			Project: "exp-sup-tri",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"pkg/comp.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "pkg/comp.go\npackage comp\nfunc Zip() {}", Time: t0.Add(2 * time.Minute)},
				{Role: "assistant", Text: "Settled on `zstd` because dictionary frames keep memory flat.", Time: t0.Add(4 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "sup-tri-2",
			Project: "exp-sup-tri",
			Started: t0.Add(2 * time.Hour),
			Updated: t0.Add(2*time.Hour + 10*time.Minute),
			Touched: []string{"pkg/comp.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "pkg/comp.go\npackage comp\nfunc ZipLZ4() {}", Time: t0.Add(2*time.Hour + 2*time.Minute)},
				{Role: "assistant", Text: "Abandoned `zstd` in favor of `lz4` because unbounded dictionary growth panicked workers.", Time: t0.Add(2*time.Hour + 4*time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "sup-tri-3",
			Project: "exp-sup-tri",
			Started: t0.Add(4 * time.Hour),
			Updated: t0.Add(4*time.Hour + 10*time.Minute),
			Touched: []string{"pkg/comp.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "pkg/comp.go\npackage comp\nfunc ZipV3() {}", Time: t0.Add(4*time.Hour + 2*time.Minute)},
				{Role: roleToolOutput, Text: "ok  \tapp/pkg/comp\t0.020s", Time: t0.Add(4*time.Hour + 3*time.Minute)},
				{Role: "assistant", Text: "Standardized on `zstd` because pinning dict v3 eliminates worker panics.", Time: t0.Add(4*time.Hour + 4*time.Minute)},
			},
		},
	}

	writeTestStore(t, dir, sessions...)

	settledCases := []struct {
		project string
		subject string
	}{
		{"exp-settled-en", "msgpack"},
		{"exp-settled-ru", "pgxpool"},
		{"exp-settled-zh", "zstd"},
		{"exp-settled-ja", "リングバッファ"},
		{"exp-settled-ko", "msgpack_v2"},
	}
	for _, tc := range settledCases {
		items, err := ProjectExperience(dir, []string{tc.project})
		if err != nil {
			t.Fatalf("ProjectExperience(%s): %v", tc.project, err)
		}
		var found *ExperienceItem
		for i := range items {
			if items[i].Subject == tc.subject && string(items[i].Kind) == "settled" {
				found = &items[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("%s: want settled item for %q, got %+v", tc.project, tc.subject, items)
		}
		card := FormatExperienceCard(*found)
		if !strings.HasPrefix(card, "[experience] settled ") || len(card) > experienceCardMaxBytes {
			t.Fatalf("%s: unexpected card format/len (%d): %q", tc.project, len(card), card)
		}
	}

	for _, negProj := range []string{"exp-settled-neg-casual", "exp-settled-neg-gaveup", "exp-settled-neg-nocause"} {
		items, err := ProjectExperience(dir, []string{negProj})
		if err != nil {
			t.Fatalf("ProjectExperience(%s): %v", negProj, err)
		}
		for _, it := range items {
			if string(it.Kind) == "settled" {
				t.Fatalf("%s: unexpectedly extracted settled item %+v", negProj, it)
			}
		}
	}

	biItems, err := ProjectExperience(dir, []string{"exp-sup-bi"})
	if err != nil {
		t.Fatalf("ProjectExperience(exp-sup-bi): %v", err)
	}
	var biAbandoned, biSettled bool
	for _, it := range biItems {
		if it.Subject != "msgpack" {
			continue
		}
		switch string(it.Kind) {
		case string(ExperienceAbandoned):
			biAbandoned = true
		case "settled":
			biSettled = true
		}
	}
	if !biAbandoned || biSettled {
		t.Fatalf("exp-sup-bi (settled -> abandoned): want abandoned=true settled=false, got abandoned=%v settled=%v (%+v)", biAbandoned, biSettled, biItems)
	}

	triItems, err := ProjectExperience(dir, []string{"exp-sup-tri"})
	if err != nil {
		t.Fatalf("ProjectExperience(exp-sup-tri): %v", err)
	}
	var triAbandoned, triSettled bool
	for _, it := range triItems {
		if it.Subject != "zstd" {
			continue
		}
		switch string(it.Kind) {
		case string(ExperienceAbandoned):
			triAbandoned = true
		case "settled":
			triSettled = true
		}
	}
	if triAbandoned || !triSettled {
		t.Fatalf("exp-sup-tri (settled -> abandoned -> settled): want abandoned=false settled=true, got abandoned=%v settled=%v (%+v)", triAbandoned, triSettled, triItems)
	}
}

func TestExperienceExtractionScalesOnMarathonSessions(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)

	plainPad := strings.Repeat("alpha beta gamma delta ", 260)
	toolFiller := strings.Repeat("compiling pkg/worker step completed cleanly\n", 130) + "ok  \texample.com/pkg\t0.012s"

	sessions := make([]model.Session, 4)
	metas := make(map[string]SessionMeta, len(sessions))
	for i := range sessions {
		ts := t0.Add(time.Duration(i) * time.Hour)
		msgs := make([]model.Message, 0, 1204)
		var touched []string
		if i%2 == 1 {
			touched = []string{"worker.go"}
			msgs = append(msgs, model.Message{
				Role: roleEdit,
				Text: "/Users/alex/marathon-proj/worker.go\npackage worker\nfunc run() {}\n",
				Time: ts,
			})
		}
		for j := range 600 {
			mt := ts.Add(time.Duration(j) * time.Second)
			proseText := fmt.Sprintf("Because turn-%04d inspected output %s", j, plainPad)
			if j < 2 {
				proseText = fmt.Sprintf("Because turn-%04d inspected output alpha_token beta_value %s", j, plainPad)
			}
			msgs = append(msgs,
				model.Message{Role: "assistant", Text: proseText, Time: mt},
				model.Message{Role: roleToolOutput, Text: toolFiller, Time: mt},
			)
		}
		if i == 2 {
			end := ts.Add(15 * time.Minute)
			msgs = append(msgs,
				model.Message{
					Role: "assistant",
					Text: "We settled on `pgxpool` because connection multiplexing eliminated pool starvation under burst load.",
					Time: end,
				},
				model.Message{
					Role: roleToolOutput,
					Text: "PASS\nok  \texample.com/db\t0.015s",
					Time: end,
				},
			)
		}
		s := model.Session{
			Harness:  "claude",
			ID:       fmt.Sprintf("exp-marathon-%d", i),
			Project:  "marathon-proj",
			Path:     fmt.Sprintf("/Users/alex/marathon-proj/s%d.jsonl", i),
			Started:  ts,
			Updated:  ts.Add(20 * time.Minute),
			Messages: msgs,
		}
		sessions[i] = s
		metas[s.Key()] = SessionMeta{
			ID:             s.ID,
			Harness:        s.Harness,
			Project:        s.Project,
			Path:           s.Path,
			Started:        s.Started,
			Updated:        s.Updated,
			SessionDerived: SessionDerived{Touched: touched},
		}
	}

	m := Manifest{
		Version:    version,
		Format:     onDiskFormat,
		Generation: "exp-marathon-gen",
		Sessions:   metas,
		Files:      map[string]FileState{},
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatalf("writeManifest: %v", err)
	}

	experienceRegexEvals.Store(0)
	experienceGlossRedacts.Store(0)
	experienceRecordScans.Store(0)

	buildExperienceSidecarLocked(dir, m, sessions, nil)
	items, err := ProjectExperience(dir, []string{"marathon-proj"})
	if err != nil {
		t.Fatalf("ProjectExperience(marathon-proj): %v", err)
	}
	var foundSettled, foundAlpha, foundBeta bool
	for _, it := range items {
		switch {
		case it.Subject == "pgxpool" && it.Kind == ExperienceSettled:
			foundSettled = true
		case it.Subject == "alpha_token" && it.Kind == ExperienceConcept && it.Sessions == len(sessions):
			foundAlpha = true
		case it.Subject == "beta_value" && it.Kind == ExperienceConcept && it.Sessions == len(sessions):
			foundBeta = true
		}
	}
	if !foundSettled || !foundAlpha || !foundBeta {
		t.Fatalf("expected settled pgxpool and recurring concepts alpha_token/beta_value (sessions=%d), got %+v", len(sessions), items)
	}
	if got := experienceRegexEvals.Load(); got > 16 {
		t.Fatalf("experienceRegexEvals = %d, want <= 16", got)
	}
	if got := experienceGlossRedacts.Load(); got > 16 {
		t.Fatalf("experienceGlossRedacts = %d, want <= 16", got)
	}
	if got := experienceRecordScans.Load(); got != 0 {
		t.Fatalf("experienceRecordScans = %d, want 0", got)
	}
}

func TestExperienceSettledPromotionAndNoiseFiltering(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "promo-repl-1",
			Project: "exp-promo-repl",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Touched: []string{"internal/db/conn.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "internal/db/conn.go\npackage db\nfunc Connect() {}\n", Time: t0},
				{Role: roleToolOutput, Text: "ok  \tapp/internal/db\t0.015s", Time: t0.Add(time.Minute)},
				{Role: "assistant", Text: "Switched to `pgx` instead of `sqlx` because `sqlx` lacks binary copy protocol.", Time: t0.Add(2 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "promo-en-1",
			Project: "exp-promo-en",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Touched: []string{"internal/http/router.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "internal/http/router.go\npackage http\nfunc NewRouter() {}\n", Time: t0},
				{Role: roleToolOutput, Text: "PASS", Time: t0.Add(time.Minute)},
				{Role: "assistant", Text: "We switched to `chi` for HTTP routing because `mux` is archived and unmaintained.", Time: t0.Add(2 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "promo-went-1",
			Project: "exp-promo-went",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Touched: []string{"internal/db/queries.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "internal/db/queries.go\npackage db\nfunc Queries() {}\n", Time: t0},
				{Role: roleToolOutput, Text: "PASS", Time: t0.Add(time.Minute)},
				{Role: "assistant", Text: "Went with `sqlc` for DB queries because codegen catches schema drift at compile time.", Time: t0.Add(2 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "promo-ru-1",
			Project: "exp-promo-ru",
			Started: t0,
			Updated: t0.Add(5 * time.Minute),
			Touched: []string{"internal/log/logger.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "internal/log/logger.go\npackage log\nfunc New() {}\n", Time: t0},
				{Role: roleToolOutput, Text: "PASS", Time: t0.Add(time.Minute)},
				{Role: "assistant", Text: "Перешли на `zerolog` для логирования, потому что нужен structured JSON без аллокаций.", Time: t0.Add(2 * time.Minute)},
			},
		},
		{
			Harness: "claude",
			ID:      "noise-filter-1",
			Project: "deja-vu",
			Started: t0,
			Updated: t0.Add(10 * time.Minute),
			Touched: []string{"cmd/app/main.go"},
			Messages: []model.Message{
				{Role: roleEdit, Text: "cmd/app/main.go\npackage main\nfunc run() {}\n", Time: t0},
				{Role: "assistant", Text: "Dropped `9.4` in favor of `4.7` because version numbers confused the changelog.\nAbandoned `worktree` because temporary checkouts stalled.\nRemoved `dead` because unreachable helpers rotted.\nDropped `sessions` because stale entries accumulated.\nDropped `text` because untyped blobs broke parsing.\nDropped `DEJA` because the wrapper masked flags.\n3. a8c1d224f0 dropped `legacy_rpc` because flaky timeouts under load.", Time: t0.Add(3 * time.Minute)},
			},
		},
	}

	writeTestStore(t, dir, sessions...)

	replItems, err := ProjectExperience(dir, []string{"exp-promo-repl"})
	if err != nil {
		t.Fatalf("ProjectExperience(exp-promo-repl): %v", err)
	}
	var gotAbandoned bool
	for _, it := range replItems {
		if it.Kind == ExperienceSettled {
			t.Fatalf("exp-promo-repl: unexpected settled item alongside abandoned replacement: %+v", replItems)
		}
		if it.Kind == ExperienceAbandoned && it.Subject == "sqlx" && it.Replacement == "pgx" {
			gotAbandoned = true
		}
	}
	if !gotAbandoned {
		t.Fatalf("exp-promo-repl: want abandoned sqlx -> pgx without duplicate settled card, got %+v", replItems)
	}

	settledWant := []struct {
		project string
		subject string
	}{
		{"exp-promo-en", "chi"},
		{"exp-promo-went", "sqlc"},
		{"exp-promo-ru", "zerolog"},
	}
	for _, tc := range settledWant {
		items, pErr := ProjectExperience(dir, []string{tc.project})
		if pErr != nil {
			t.Fatalf("ProjectExperience(%s): %v", tc.project, pErr)
		}
		var found bool
		for _, it := range items {
			if it.Kind == ExperienceSettled && it.Subject == tc.subject {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s: want settled %q, got %+v", tc.project, tc.subject, items)
		}
	}

	noiseItems, err := ProjectExperience(dir, []string{"deja-vu"})
	if err != nil {
		t.Fatalf("ProjectExperience(deja-vu): %v", err)
	}
	banned := map[string]bool{
		"9.4": true, "4.7": true, "worktree": true, "dead": true,
		"sessions": true, "text": true, "deja": true,
	}
	var legacyWhy string
	var foundLegacy bool
	for _, it := range noiseItems {
		if banned[it.Subject] {
			t.Fatalf("noise-filter: banned subject %q surfaced as %+v", it.Subject, it)
		}
		if it.Kind == ExperienceAbandoned && it.Subject == "legacy_rpc" {
			foundLegacy = true
			legacyWhy = it.Why
		}
	}
	if !foundLegacy {
		t.Fatalf("expected legacy_rpc abandoned item, got %+v", noiseItems)
	}
	if strings.HasPrefix(legacyWhy, "3.") || strings.Contains(legacyWhy, "a8c1d224f0") {
		t.Fatalf("expected numbered-list and hash prefix stripped from Why, got %q", legacyWhy)
	}
}

func TestExperienceSidecarV5AndViewerOutputNoiseFiltering(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)

	sV5 := model.Session{
		Harness: "claude",
		ID:      "exp-v5-001",
		Project: "acme/exp-v5-sidecar",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Touched: []string{"pkg/cache/store.go"},
		Messages: []model.Message{
			{Role: "user", Text: "replace memcache_v1 with badger_v4 in pkg/cache/store.go", Time: t0},
			{Role: "assistant", Text: "Dropped `memcache_v1` in favor of `badger_v4` because cold reads spiked latency.", Time: t0.Add(2 * time.Minute)},
		},
	}

	sViewer := model.Session{
		Harness: "claude",
		ID:      "exp-viewer-001",
		Project: "acme/exp-viewer-noise",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Touched: []string{"pkg/store/clock.go"},
		Messages: []model.Message{
			{Role: "user", Text: "inspect clock helper test timing", Time: t0},
			{Role: roleCommand, Text: "cat pkg/store/clock.go", Time: t0.Add(time.Minute)},
			{
				Role: roleToolOutput,
				Text: "Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:01Z\nShowing lines 10-20 of 50\n12: {Role: roleToolOutput, Text: \"FAIL: timeout on legacy_lock\", Time: t0.Add(6 * time.Minute)}",
				Time: t0.Add(time.Minute),
			},
			{
				Role: roleEdit,
				Text: "pkg/store/clock.go\nTime: t0.Add(6 * time.Minute)\nCustomToken: legacy_retry",
				Time: t0.Add(2 * time.Minute),
			},
			{
				Role: roleEdit,
				Text: "pkg/store/clock.go\nTime: t0.Add(9 * time.Minute)\nCustomToken: active_retry",
				Time: t0.Add(3 * time.Minute),
			},
			{
				Role: roleToolOutput,
				Text: "14: // FAIL: timeout in comment\n15: return nil",
				Time: t0.Add(4 * time.Minute),
			},
			{
				Role: roleEdit,
				Text: "pkg/store/clock.go\nfunc Add(a int) int { return a }\n",
				Time: t0.Add(5 * time.Minute),
			},
			{
				Role: roleEdit,
				Text: "pkg/store/clock.go\nfunc Sub(a int) int { return a }\n",
				Time: t0.Add(6 * time.Minute),
			},
		},
	}

	sHyphen := model.Session{
		Harness: "claude",
		ID:      "exp-hyphen-001",
		Project: "acme/exp-hyphen-pivot",
		Started: t0,
		Updated: t0.Add(12 * time.Minute),
		Touched: []string{"pkg/bench/report.go"},
		Messages: []model.Message{
			{Role: "user", Text: "summarize timeout benchmark matrix", Time: t0},
			{Role: roleCommand, Text: "go test ./pkg/bench", Time: t0.Add(time.Minute)},
			{Role: roleToolOutput, Text: "repair latency: 42ms\nPASS", Time: t0.Add(2 * time.Minute)},
			{
				Role: "assistant",
				Text: "Summary: useful 0 -> 9 (the timeout-dropped repair), unrelated 95 -> 15.",
				Time: t0.Add(3 * time.Minute),
			},
		},
	}

	writeTestStore(t, dir, sV5, sViewer, sHyphen)

	// Part (a): v4 sidecar with stale entry must be invalidated and rebuilt as v5.
	items, err := ProjectExperience(dir, []string{"acme/exp-v5-sidecar"})
	if err != nil {
		t.Fatalf("ProjectExperience initial v5 build: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("expected initial v5 experience items, got none")
	}

	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	disk := readExperienceSidecarForTest(t, sidecarPath)
	if disk.Version != experienceSidecarVersion {
		t.Fatalf("expected persisted sidecar Version=%d, got %d", experienceSidecarVersion, disk.Version)
	}
	disk.Version = 4
	for k, entry := range disk.Sessions {
		if entry.Project == "acme/exp-v5-sidecar" {
			entry.Abandoned = append(entry.Abandoned, rawAbandonedExp{
				Subject: "stale_v4_entry",
				Display: "stale_v4_entry",
				Why:     "stale v4 item",
			})
			disk.Sessions[k] = entry
		}
	}
	if writeErr := writeExperienceSidecarAtomic(sidecarPath, disk); writeErr != nil {
		t.Fatalf("writeExperienceSidecarAtomic v4 fixture: %v", writeErr)
	}
	invalidateExperienceMemo(dir)

	rebuilt, err := ProjectExperience(dir, []string{"acme/exp-v5-sidecar"})
	if err != nil {
		t.Fatalf("ProjectExperience v4->v5 rebuild: %v", err)
	}
	var sawMemcache bool
	for _, it := range rebuilt {
		if it.Subject == "stale_v4_entry" {
			t.Fatalf("stale v4 sidecar entry survived v5 invalidation: %+v", it)
		}
		if it.Kind == ExperienceAbandoned && it.Subject == "memcache_v1" {
			sawMemcache = true
		}
	}
	if !sawMemcache {
		t.Fatalf("expected memcache_v1 after v5 rebuild, got %+v", rebuilt)
	}
	upgraded := readExperienceSidecarForTest(t, sidecarPath)
	if upgraded.Version != experienceSidecarVersion {
		t.Fatalf("expected rebuilt sidecar Version=%d, got %d", experienceSidecarVersion, upgraded.Version)
	}

	// Part (b): viewer outputs containing "FAIL: timeout" and edits to Add/Time must not mine "add".
	viewerItems, err := ProjectExperience(dir, []string{"acme/exp-viewer-noise"})
	if err != nil {
		t.Fatalf("ProjectExperience(exp-viewer-noise): %v", err)
	}
	for _, it := range viewerItems {
		if it.Kind == ExperienceAbandoned && (it.Subject == "add" || it.Subject == "legacy_retry") {
			t.Fatalf("viewer output triggered false abandoned item: %+v", it)
		}
	}

	// Part (c): hyphenated modifier "timeout-dropped repair" must not mine "repair".
	hyphenItems, err := ProjectExperience(dir, []string{"acme/exp-hyphen-pivot"})
	if err != nil {
		t.Fatalf("ProjectExperience(exp-hyphen-pivot): %v", err)
	}
	for _, it := range hyphenItems {
		if it.Subject == "repair" {
			t.Fatalf("hyphenated modifier triggered false repair item: %+v", it)
		}
	}
}

func TestExperienceSidecarV6PathSegmentsGenericNounsAndGrepReasons(t *testing.T) {
	// 1. Slash-delimited file paths must not explode directory stems ("internal", "index")
	// into whole tokens, while `::` and `@scope/pkg` still keep scoped tokens.
	pathToks := extractWholeExpTokens("read internal/index/experience.go and std::sync::RwLock with @acme/queue_v2")
	if pathToks["internal"] || pathToks["index"] {
		t.Fatalf("extractWholeExpTokens exploded filepath directory segments into tokens: %+v", pathToks)
	}
	if !pathToks["internal/index/experience.go"] {
		t.Fatalf("expected full normalized filepath token to be retained: %+v", pathToks)
	}
	if !pathToks["rwlock"] || !pathToks["sync"] || !pathToks["queue_v2"] {
		t.Fatalf("expected :: and @scope/pkg scoped sub-tokens to be retained: %+v", pathToks)
	}
	modToks := extractWholeExpTokens("go get github.com/vmihailenco/msgpack/v5 gopkg.in/yaml.v3")
	if !modToks["msgpack"] || !modToks["yaml"] {
		t.Fatalf("expected domain-qualified module package segments in tokens: %+v", modToks)
	}
	if modToks["v5"] {
		t.Fatalf("unexpected bare module major-version segment v5 in tokens: %+v", modToks)
	}
	if relPathToks := extractWholeExpTokens("go test ./internal/index"); relPathToks["internal"] || relPathToks["index"] {
		t.Fatalf("extractWholeExpTokens exploded relative path stems into tokens: %+v", relPathToks)
	}

	matchRes := MatchExperience([]ExperienceItem{
		{Kind: ExperienceAbandoned, Subject: "index", Display: "index", Files: []string{"pkg/other/file.go"}},
		{Kind: ExperienceAbandoned, Subject: "internal", Display: "internal", Files: []string{"pkg/other/file.go"}},
	}, ExperienceQuery{
		Text:           "go test ./internal/index",
		FilePath:       "internal/index/experience.go",
		AllowFileMatch: true,
	})
	if len(matchRes) != 0 {
		t.Fatalf("MatchExperience matched filepath stems as abandoned subjects: %+v", matchRes)
	}

	dir := t.TempDir()
	t0 := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	// 2. Generic structural nouns appearing in tool outputs + prose must not be mined.
	sGeneric := model.Session{
		Harness: "claude",
		ID:      "exp-v6-generic",
		Project: "acme/exp-v6-prec",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Touched: []string{"pkg/worker/run.go"},
		Messages: []model.Message{
			{Role: "user", Text: "check PR checks and inspect records index", Time: t0},
			{Role: roleCommand, Text: "gh pr checks 42 --json name,conclusion --jq '.[]'", Time: t0.Add(time.Minute)},
			{Role: roleToolOutput, Text: "name\tconclusion\ninternal/index/crash_safe_test.go:17:// A records.bin cut short by a crash\nfull summary empty nothing", Time: t0.Add(2 * time.Minute)},
			{
				Role: "assistant",
				Text: "Abandoned records approach; dropped conclusion field; abandoned nothing and full scan, replaced by legacy_worker_v1.",
				Time: t0.Add(3 * time.Minute),
			},
			{
				Role: "assistant",
				Text: "Abandoned `custom_broker_v1` and switched to `custom_broker_v2` because consumer lease expired.",
				Time: t0.Add(4 * time.Minute),
			},
		},
	}

	// 3. Failure reason picker must skip viewer/grep comment lines and git oneline log lines.
	sGrepReason := model.Session{
		Harness: "claude",
		ID:      "exp-v6-grepwhy",
		Project: "acme/exp-v6-grep",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Touched: []string{"pkg/broker/dial.go"},
		Messages: []model.Message{
			{Role: "user", Text: "fix dial_v1 retry failure", Time: t0},
			{Role: roleCommand, Text: "rg -n fail pkg/broker/", Time: t0.Add(time.Minute)},
			{Role: roleToolOutput, Text: "pkg/broker/dial_test.go:17:// panic: synthetic test failure comment\nb75a23808 fix: flaky error retry", Time: t0.Add(2 * time.Minute)},
			{Role: roleCommand, Text: "go test ./pkg/broker", Time: t0.Add(3 * time.Minute)},
			{Role: roleToolOutput, Text: "pkg/broker/dial_test.go:17:// error: comment header line\nFAIL: broker dial timeout after 5s", Time: t0.Add(4 * time.Minute)},
			{
				Role: "assistant",
				Text: "Abandoned `legacy_broker_v1` and switched to `next_broker_v2`.",
				Time: t0.Add(5 * time.Minute),
			},
		},
	}

	writeTestStore(t, dir, sGeneric, sGrepReason)

	items, err := ProjectExperience(dir, []string{"acme/exp-v6-prec"})
	if err != nil {
		t.Fatalf("ProjectExperience(v6 prec): %v", err)
	}
	for _, it := range items {
		switch it.Subject {
		case "records", "conclusion", "name", "index", "nothing", "full":
			t.Fatalf("generic prose noun mined as experience item: %+v", it)
		}
	}

	grepItems, err := ProjectExperience(dir, []string{"acme/exp-v6-grep"})
	if err != nil {
		t.Fatalf("ProjectExperience(v6 grep): %v", err)
	}
	var foundBroker bool
	for _, it := range grepItems {
		if it.Subject == "legacy_broker_v1" {
			foundBroker = true
			if strings.Contains(it.Why, "dial_test.go:17:") || strings.Contains(it.Why, "b75a23808") {
				t.Fatalf("experience Why cited grep/comment/git-log line: %q", it.Why)
			}
		}
	}
	if !foundBroker {
		t.Fatalf("expected legacy_broker_v1 item in grepItems, got %+v", grepItems)
	}

	// 4. v5 sidecar with stale entry must be invalidated and rebuilt as v6.
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	disk := readExperienceSidecarForTest(t, sidecarPath)
	if disk.Version != experienceSidecarVersion {
		t.Fatalf("expected persisted sidecar Version=%d, got %d", experienceSidecarVersion, disk.Version)
	}
	disk.Version = experienceSidecarVersion - 1
	for k, entry := range disk.Sessions {
		if entry.Project == "acme/exp-v6-prec" {
			entry.Abandoned = append(entry.Abandoned, rawAbandonedExp{
				Subject: "stale_v5_entry",
				Display: "stale_v5_entry",
				Why:     "stale v5 item",
			})
			disk.Sessions[k] = entry
		}
	}
	if writeErr := writeExperienceSidecarAtomic(sidecarPath, disk); writeErr != nil {
		t.Fatalf("writeExperienceSidecarAtomic v5 fixture: %v", writeErr)
	}
	invalidateExperienceMemo(dir)

	rebuilt, err := ProjectExperience(dir, []string{"acme/exp-v6-prec"})
	if err != nil {
		t.Fatalf("ProjectExperience v5->v6 rebuild: %v", err)
	}
	for _, it := range rebuilt {
		if it.Subject == "stale_v5_entry" {
			t.Fatalf("stale v5 sidecar entry survived v6 invalidation: %+v", it)
		}
	}
	upgraded := readExperienceSidecarForTest(t, sidecarPath)
	if upgraded.Version != experienceSidecarVersion {
		t.Fatalf("expected rebuilt sidecar Version=%d, got %d", experienceSidecarVersion, upgraded.Version)
	}
}

func TestLiveSignalHygieneRegressions(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)

	// Case A: Domain-qualified Go import path in build error must NOT mine host segment "github" or "com".
	sGithub := model.Session{
		Harness: "claude",
		ID:      "hyg-github-1",
		Project: "acme/hyg-github",
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
		Touched: []string{"internal/sources/parse.go"},
		Messages: []model.Message{
			{
				Role: roleEdit,
				Text: "/Users/alex/hyg-github/internal/sources/parse.go\n\"github.com/acme/payments/internal/sources\"",
				Time: t0,
			},
			{
				Role: roleCommand,
				Text: "go test ./internal/sources",
				Time: t0.Add(time.Minute),
			},
			{
				Role: roleToolOutput,
				Text: "FAIL\tgithub.com/acme/payments/internal/sources [build failed]",
				Time: t0.Add(2 * time.Minute),
			},
			{
				Role: "assistant",
				Text: "cutSectionPreservingConclusion signature mismatch in github.com/acme/payments/internal/sources, switching to local helper.",
				Time: t0.Add(3 * time.Minute),
			},
		},
	}

	// Case B: Passing test output whose test title contains "failed" must NOT count as a failure
	// and must NOT turn "Command" into an abandoned subject.
	sPassing := model.Session{
		Harness: "claude",
		ID:      "hyg-passing-2",
		Project: "acme/hyg-passing",
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
		Touched: []string{"pkg/hook/after.go"},
		Messages: []model.Message{
			{
				Role: roleCommand,
				Text: "bun test pkg/hook/",
				Time: t0,
			},
			{
				Role: roleToolOutput,
				Text: "✔ the after-tool hook folds the fix line into a failed command's output (0.330375ms)\n1 pass, 0 fail",
				Time: t0.Add(time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/Users/alex/hyg-passing/pkg/hook/after.go\ntype afterHook struct { Command string }",
				Time: t0.Add(2 * time.Minute),
			},
			{
				Role: "assistant",
				Text: "The failure was only in the test description; switching to clean Command helper.",
				Time: t0.Add(3 * time.Minute),
			},
		},
	}

	// Case C: Plain prose words appearing in commands/edits ("stats", "window") must not pollute
	// ctx.tech and trigger false abandonments, while explicit package-manager installs ("bullmq") still work.
	sProse := model.Session{
		Harness: "claude",
		ID:      "hyg-prose-3",
		Project: "acme/hyg-prose",
		Started: t0,
		Updated: t0.Add(8 * time.Minute),
		Touched: []string{"pkg/worker/queue.go"},
		Messages: []model.Message{
			{
				Role: roleCommand,
				Text: "deja stats && go test -count=1 ./...",
				Time: t0,
			},
			{
				Role: roleEdit,
				Text: "/Users/alex/hyg-prose/pkg/worker/queue.go\n// stats window adjustment",
				Time: t0.Add(time.Minute),
			},
			{
				Role: roleCommand,
				Text: "npm install bullmq",
				Time: t0.Add(2 * time.Minute),
			},
			{
				Role: roleToolOutput,
				Text: "added bullmq@5.1.0",
				Time: t0.Add(3 * time.Minute),
			},
			{
				Role: "assistant",
				Text: "Skip stats here and revert the window tweaks. We dropped bullmq for pg-boss because Redis eviction dropped jobs.",
				Time: t0.Add(4 * time.Minute),
			},
		},
	}

	writeTestStore(t, dir, sGithub, sPassing, sProse)
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))
	invalidateExperienceMemo(dir)

	// Assert sync.Map dot-splitting still works for qualified code identifiers without domain host leaks.
	if !hasWholeTokenIn("switched from sync.map to mutex", "sync.map") || !hasWholeTokenIn("switched from sync.map to mutex", "map") {
		t.Fatalf("expected sync.Map dot-splitting to remain intact")
	}
	if hasWholeTokenIn("fail github.com/acme/payments/internal/sources", "github") {
		t.Fatalf("domain host token github leaked from github.com/... path")
	}
	if gotFail := firstMeaningfulFailLine("✔ passing case for failed command output\n--- FAIL: TestRealBug (0.01s)", ""); gotFail != "--- FAIL: TestRealBug (0.01s)" {
		t.Fatalf("firstMeaningfulFailLine did not skip passing ✔ line: got %q", gotFail)
	}

	ghItems, err := ProjectExperience(dir, []string{"acme/hyg-github"})
	if err != nil {
		t.Fatalf("ProjectExperience(hyg-github): %v", err)
	}
	for _, it := range ghItems {
		if it.Subject == "github" || it.Subject == "com" {
			t.Fatalf("domain host token leaked as experience item: %+v", it)
		}
	}

	passItems, err := ProjectExperience(dir, []string{"acme/hyg-passing"})
	if err != nil {
		t.Fatalf("ProjectExperience(hyg-passing): %v", err)
	}
	for _, it := range passItems {
		if it.Subject == "command" || it.Subject == "commands" {
			t.Fatalf("passing test line caused false Command experience item: %+v", it)
		}
	}

	proseItems, err := ProjectExperience(dir, []string{"acme/hyg-prose"})
	if err != nil {
		t.Fatalf("ProjectExperience(hyg-prose): %v", err)
	}
	var sawBullMQ bool
	for _, it := range proseItems {
		switch it.Subject {
		case "stats", "window", "count", "tweaks":
			t.Fatalf("plain prose word leaked from command/edit tech pollution: %+v", it)
		case "bullmq":
			if it.Kind == ExperienceAbandoned && it.Replacement == "pg-boss" {
				sawBullMQ = true
			}
		}
	}
	if !sawBullMQ {
		t.Fatalf("expected real npm install pivot bullmq -> pg-boss, got %+v", proseItems)
	}
}

func TestIsPivotCandidateTokenRejectsMeasurementsAndUnitNouns(t *testing.T) {
	tests := []struct {
		tok  string
		want bool
	}{
		{"120ms", false},
		{"2.5gb", false},
		{"512kb", false},
		{"100%", false},
		{"60fps", false},
		{"24h", false},
		{"bytes", false},
		{"tokens", false},
		{"seconds", false},
		{"limit", false},
		{"chunk", false},
		{"k8s", true},
		{"RateLimiter", true},
	}
	for _, tc := range tests {
		if got := isPivotCandidateToken(tc.tok, false); got != tc.want {
			t.Errorf("isPivotCandidateToken(%q, false) = %v, want %v", tc.tok, got, tc.want)
		}
	}
}

func TestIsPivotCandidateTokenKeepsTechIdentifiers(t *testing.T) {
	for _, tok := range []string{"3d", "s3", "v8", "k8s", "ec2", "h264"} {
		if reMeasurementToken.MatchString(tok) {
			t.Errorf("reMeasurementToken matched %q", tok)
		}
	}
}

// ProjectExperienceBounded is called by hooks with digest.ProjectNameCandidates(cwd),
// which includes the checkout's bare basename ("api"). Matching by basename leaked
// experience mined from an unrelated project sharing that basename ("acme/api") into
// a session under "work/api" — the same bare-basename leak #2333 closed on the
// session list.
func TestProjectExperienceBoundedDoesNotLeakSameBasenameProject(t *testing.T) {
	base := t.TempDir()
	setHome(t, filepath.Join(base, "home"))

	acmeAPI := filepath.Join(base, "acme", "api")
	workAPI := filepath.Join(base, "work", "api")
	workAPIStore := filepath.Join(workAPI, "internal", "store")
	for _, dir := range []string{
		filepath.Join(acmeAPI, ".git"),
		filepath.Join(workAPI, ".git"),
		workAPIStore,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	idxDir := filepath.Join(base, "index.db")
	t0 := time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC)

	workSession := model.Session{
		Harness: "claude",
		ID:      "exp-work-api-001",
		Project: "work/api",
		Path:    filepath.Join(workAPI, "exp-work-api-001.jsonl"),
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "explain work_ledger_ring in internal/store", Time: t0},
			{Role: "assistant", Text: "`work_ledger_ring` is the append-only journal buffer for work API retries.", Time: t0.Add(2 * time.Minute)},
		},
	}
	acmeSession := model.Session{
		Harness: "claude",
		ID:      "exp-acme-api-001",
		Project: "acme/api",
		Path:    filepath.Join(acmeAPI, "exp-acme-api-001.jsonl"),
		Started: t0.Add(time.Hour),
		Updated: t0.Add(70 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "explain acme_quota_gate in the billing gateway", Time: t0.Add(time.Hour)},
			{Role: "assistant", Text: "`acme_quota_gate` is the per-tenant rate limiter for Acme invoice webhooks.", Time: t0.Add(62 * time.Minute)},
		},
	}
	writeTestStore(t, idxDir, workSession, acmeSession)

	cases := []struct {
		name        string
		projects    []string
		wantPresent []string
		wantAbsent  []string
	}{
		{
			name:        "work/api",
			projects:    digest.ProjectNameCandidates(workAPI),
			wantPresent: []string{"work_ledger_ring"},
			wantAbsent:  []string{"acme_quota_gate"},
		},
		{
			name:        "acme/api",
			projects:    digest.ProjectNameCandidates(acmeAPI),
			wantPresent: []string{"acme_quota_gate"},
			wantAbsent:  []string{"work_ledger_ring"},
		},
		{
			name:        "work/api subdirectory",
			projects:    digest.ProjectNameCandidates(workAPIStore),
			wantPresent: []string{"work_ledger_ring"},
			wantAbsent:  []string{"acme_quota_gate"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, _, err := ProjectExperienceBounded(idxDir, tc.projects, false, 0)
			if err != nil {
				t.Fatalf("ProjectExperienceBounded(%v): %v", tc.projects, err)
			}
			bySubject := make(map[string]ExperienceItem, len(items))
			for _, it := range items {
				if it.Kind == ExperienceConcept {
					bySubject[it.Subject] = it
				}
			}
			for _, want := range tc.wantPresent {
				if _, ok := bySubject[want]; !ok {
					t.Errorf("ProjectExperienceBounded(%v) missing expected concept %q; got %+v", tc.projects, want, items)
				}
			}
			for _, forbid := range tc.wantAbsent {
				if it, ok := bySubject[forbid]; ok {
					t.Errorf("ProjectExperienceBounded(%v) leaked foreign concept %q from project %q (#2333): %+v", tc.projects, forbid, it.Project, it)
				}
			}
		})
	}
}

func TestExperienceMinerSkipsGitPlumbingAndStashDrops(t *testing.T) {
	idxDir := filepath.Join(t.TempDir(), "index.db")
	t0 := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	s := model.Session{
		Harness: "claude",
		ID:      "exp-plumbing-001",
		Project: "alpha",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "clean up workspace and swap store", Time: t0},
			{Role: "command", Text: "git stash push -m temp\n[exit 0]", Time: t0.Add(30 * time.Second)},
			{Role: "assistant", Text: "Dropped `stash@{0}` (0123456789abcdef). Also dropped `tag` and removed `temp`.", Time: t0.Add(time.Minute)},
			{Role: "assistant", Text: "We replaced memcache_v1 with badger_v4 because memcache_v1 stalled on restarts.", Time: t0.Add(2 * time.Minute)},
		},
	}
	writeTestStore(t, idxDir, s)
	items, _, err := ProjectExperienceBounded(idxDir, []string{"alpha"}, false, 0)
	if err != nil {
		t.Fatalf("ProjectExperienceBounded: %v", err)
	}
	foundMemcache := false
	for _, it := range items {
		if it.Kind != ExperienceAbandoned {
			continue
		}
		switch it.Subject {
		case "stash", "stash@", "tag", "temp":
			t.Errorf("unexpected git-plumbing abandoned item: %+v", it)
		case "memcache_v1":
			if it.Replacement == "badger_v4" {
				foundMemcache = true
			}
		}
	}
	if !foundMemcache {
		t.Fatalf("expected memcache_v1 -> badger_v4 abandoned item, got %+v", items)
	}
}

func TestProjectExperienceByProjectSinceExcludesOldMetadata(t *testing.T) {
	idxDir := filepath.Join(t.TempDir(), "index.db")
	oldAt := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	newAt := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	sOld := model.Session{
		Harness: "claude",
		ID:      "exp-since-old",
		Project: "alpha",
		Started: oldAt,
		Updated: oldAt.Add(time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "replace pool", Time: oldAt},
			{Role: "assistant", Text: "We replaced legacy_pool_x with old_pool_repl because old_pool_reason.", Time: oldAt.Add(time.Minute)},
		},
	}
	sNew := model.Session{
		Harness: "claude",
		ID:      "exp-since-new",
		Project: "alpha",
		Started: newAt,
		Updated: newAt.Add(time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "replace pool again", Time: newAt},
			{Role: "assistant", Text: "We replaced legacy_pool_x with new_pool_repl because new_pool_reason.", Time: newAt.Add(time.Minute)},
		},
	}
	writeTestStore(t, idxDir, sOld, sNew)
	byProj, err := ProjectExperienceByProjectSince(idxDir, []string{"alpha"}, newAt.Add(-time.Hour), nil)
	if err != nil {
		t.Fatalf("ProjectExperienceByProjectSince: %v", err)
	}
	items := byProj["alpha"]
	if len(items) == 0 {
		t.Fatalf("expected in-window alpha item, got %+v", byProj)
	}
	found := false
	for _, it := range items {
		if it.Subject == "legacy_pool_x" {
			found = true
			if it.Sessions != 1 || it.Replacement != "new_pool_repl" || strings.Contains(it.Why, "old_pool_reason") {
				t.Fatalf("pre-cutoff session polluted item: %+v", it)
			}
		}
	}
	if !found {
		t.Fatalf("missing legacy_pool_x item: %+v", items)
	}
}

func TestProjectExperienceSkipsAuditBugProseAndMetaCritique(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	s := model.Session{
		Harness: "claude",
		ID:      "exp-audit-meta-001",
		Project: "acme/webapp",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Touched: []string{"internal/worker/queue.go"},
		Messages: []model.Message{
			{Role: "user", Text: "review findings and swap router", Time: t0},
			{Role: "assistant", Text: "Medium — Failed close commands remove still-open carry in compaction_carry.go.", Time: t0.Add(time.Minute)},
			{Role: "assistant", Text: "High — stale workers drop in-memory state on timeout.", Time: t0.Add(2 * time.Minute)},
			{Role: "assistant", Text: "Low — background tasks remove stale_marker on exit.", Time: t0.Add(3 * time.Minute)},
			{Role: "assistant", Text: "Active constraints refresh: we dropped retry_guard because it repeats prompt.", Time: t0.Add(4 * time.Minute)},
			{Role: "assistant", Text: "likely target: always use stale_router because it points to wrong files.", Time: t0.Add(5 * time.Minute)},
			{Role: "assistant", Text: "recall radar: removed bad_widget because it injected unrelated card.", Time: t0.Add(6 * time.Minute)},
			{Role: "assistant", Text: "Active project invariants:\n- active: foo_bar (replaces old_widget — noise)\n- settled: bar_baz (deja:abc123)", Time: t0.Add(6*time.Minute + 10*time.Second)},
			{Role: "assistant", Text: "We replaced user with admin_role because permissions were flat.", Time: t0.Add(6*time.Minute + 20*time.Second)},
			{Role: "assistant", Text: "We replaced assistant with worker_agent because replies stalled.", Time: t0.Add(6*time.Minute + 30*time.Second)},
			{Role: "assistant", Text: "We replaced system with kernel_role because hooks ran early.", Time: t0.Add(6*time.Minute + 40*time.Second)},
			{Role: "assistant", Text: "Заменили old_parser на чтение потому что так проще.", Time: t0.Add(6*time.Minute + 50*time.Second)},
			{Role: "assistant", Text: "We dropped legacy_cache for anything an abandoned parse_frame reports.", Time: t0.Add(6*time.Minute + 55*time.Second)},
			{Role: "assistant", Text: "It checks every bigram of a removed cjk_bigram message before pruning.", Time: t0.Add(6*time.Minute + 58*time.Second)},
			{Role: "assistant", Text: "For the fail-before check I temporarily reverted guard_fix and will restore it.", Time: t0.Add(6*time.Minute + 59*time.Second)},
			{Role: "assistant", Text: "Для проверки временно убрали retry_patch и верну обратно.", Time: t0.Add(6*time.Minute + 59*time.Second)},
			{Role: "assistant", Text: "We removed legacy_router in favor of chi_router because subrouter middleware panicked.", Time: t0.Add(7 * time.Minute)},
			{Role: "assistant", Text: "Switched to pgxpool instead of pq_driver because prepared statements deadlocked.", Time: t0.Add(8 * time.Minute)},
		},
	}

	writeTestStore(t, dir, s)
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))
	invalidateExperienceMemo(dir)

	items, err := ProjectExperience(dir, []string{"acme/webapp"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	banned := map[string]bool{
		"still-open":   true,
		"in-memory":    true,
		"stale_marker": true,
		"retry_guard":  true,
		"stale_router": true,
		"bad_widget":   true,
		"old_widget":   true,
		"user":         true,
		"assistant":    true,
		"system":       true,
		"parse_frame":  true,
		"cjk_bigram":   true,
		"guard_fix":    true,
		"retry_patch":  true,
	}
	var gotLegacy, gotPQ bool
	for _, it := range items {
		if banned[it.Subject] {
			t.Errorf("audit/meta sentence mined as experience item: %+v", it)
		}
		if it.Subject == "old_parser" && it.Replacement != "" {
			t.Errorf("expected unquoted prose replacement cleared for old_parser, got %+v", it)
		}
		if it.Kind == ExperienceAbandoned && it.Subject == "legacy_router" && it.Replacement == "chi_router" {
			gotLegacy = true
		}
		if it.Kind == ExperienceAbandoned && it.Subject == "pq_driver" && it.Replacement == "pgxpool" {
			gotPQ = true
		}
	}
	if !gotLegacy || !gotPQ {
		t.Fatalf("expected legacy_router->chi_router and pq_driver->pgxpool, got %+v", items)
	}
}
