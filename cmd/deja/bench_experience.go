package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

type experienceArmMetric struct {
	Cases  int     `json:"cases"`
	Passed int     `json:"passed"`
	Rate   float64 `json:"rate"`
}

type experienceNegativeMetric struct {
	Cases         int     `json:"cases"`
	FalseFires    int     `json:"false_fires"`
	FalseFireRate float64 `json:"false_fire_rate"`
}

type experienceReport struct {
	CorpusHash                 string                   `json:"corpus_hash"`
	Seed                       int64                    `json:"seed"`
	ColdRepos                  int                      `json:"cold_repos"`
	Sessions                   int                      `json:"sessions"`
	ColdRepoAbandonedRecall    experienceArmMetric      `json:"cold_repo_abandoned_recall"`
	DomainConceptRetention     experienceArmMetric      `json:"domain_concept_retention"`
	MultilingualCrossScript    experienceArmMetric      `json:"multilingual_cross_script_recall"`
	PeripheralRadarCoverage    experienceArmMetric      `json:"peripheral_radar_coverage"`
	MaxRadarBytes              int                      `json:"max_radar_bytes"`
	BeliefRevisionSupersession experienceArmMetric      `json:"belief_revision_supersession"`
	ViewerFixRejection         experienceArmMetric      `json:"viewer_fix_rejection"`
	NegativeControls           experienceNegativeMetric `json:"negative_controls_false_fires"`
	MedianHookMS               float64                  `json:"median_hook_ms"`
	P95HookMS                  float64                  `json:"p95_hook_ms"`
	Failures                   []string                 `json:"-"`
}

type expFixtureMsg struct {
	Role      string
	Timestamp time.Time
	Text      string
	ToolUses  []expFixtureToolUse
	Results   []expFixtureToolResult
}

type expFixtureToolUse struct {
	ID    string
	Name  string
	Input map[string]any
}

type expFixtureToolResult struct {
	ToolUseID string
	Content   string
	IsError   bool
}

type expEnvSnapshot map[string]string

func runBenchExperience(args []string) error {
	jsonOutput, seed, err := parseBenchArgs("experience", args)
	if err != nil {
		return err
	}
	report, err := measureExperience(seed)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	printExperienceReport(os.Stdout, report)
	return nil
}

func printExperienceReport(w io.Writer, r experienceReport) {
	fmt.Fprintf(w, "deja bench experience\ncorpus: %d cold repos, %d sessions (seed %d)\n", r.ColdRepos, r.Sessions, r.Seed)
	fmt.Fprintf(w, "cold_repo_abandoned_recall:   %d/%d (%.2f)\n", r.ColdRepoAbandonedRecall.Passed, r.ColdRepoAbandonedRecall.Cases, r.ColdRepoAbandonedRecall.Rate)
	fmt.Fprintf(w, "domain_concept_retention:     %d/%d (%.2f)\n", r.DomainConceptRetention.Passed, r.DomainConceptRetention.Cases, r.DomainConceptRetention.Rate)
	fmt.Fprintf(w, "multilingual_cross_script_recall: %d/%d (%.2f)\n", r.MultilingualCrossScript.Passed, r.MultilingualCrossScript.Cases, r.MultilingualCrossScript.Rate)
	fmt.Fprintf(w, "peripheral_radar_coverage:    %d/%d (%.2f, max %d B)\n", r.PeripheralRadarCoverage.Passed, r.PeripheralRadarCoverage.Cases, r.PeripheralRadarCoverage.Rate, r.MaxRadarBytes)
	fmt.Fprintf(w, "belief_revision_supersession: %d/%d (%.2f)\n", r.BeliefRevisionSupersession.Passed, r.BeliefRevisionSupersession.Cases, r.BeliefRevisionSupersession.Rate)
	fmt.Fprintf(w, "viewer_fix_rejection:         %d/%d (%.2f)\n", r.ViewerFixRejection.Passed, r.ViewerFixRejection.Cases, r.ViewerFixRejection.Rate)
	fmt.Fprintf(w, "negative_controls_false_fires: %d/%d (%.2f)\n", r.NegativeControls.FalseFires, r.NegativeControls.Cases, r.NegativeControls.FalseFireRate)
	fmt.Fprintf(w, "hook latency: median %.2f ms, p95 %.2f ms\n", r.MedianHookMS, r.P95HookMS)
}

func pushTempEnv(overrides map[string]string) func() {
	prev := make(expEnvSnapshot, len(overrides))
	for k, v := range overrides {
		prev[k] = os.Getenv(k)
		_ = os.Setenv(k, v)
	}
	return func() {
		for k, v := range prev {
			_ = os.Setenv(k, v)
		}
	}
}

func experienceBenchTempDir() (string, func(), error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return "", nil, err
	}
	if sources.IsAgentScratchPath(filepath.ToSlash(workingDir) + "/") {
		if visErr := benchCorpusVisible(filepath.Join(workingDir, ".deja-bench")); visErr != nil {
			return "", nil, visErr
		}
		dir, mkErr := os.MkdirTemp("", "deja-bench-exp-*")
		if mkErr != nil {
			return "", nil, mkErr
		}
		return dir, func() { _ = os.RemoveAll(dir) }, nil
	}
	dir, err := benchmarkTempDir()
	if err != nil {
		return "", nil, err
	}
	return dir, func() { releaseBenchTempDir(dir) }, nil
}

func measureExperience(seed int64) (experienceReport, error) {
	rawRoot, cleanup, err := experienceBenchTempDir()
	if err != nil {
		return experienceReport{}, err
	}
	defer cleanup()

	root := rawRoot
	if resolved, evalErr := filepath.EvalSymlinks(rawRoot); evalErr == nil {
		root = resolved
	}
	indexDir := filepath.Join(root, "index.db")
	claudeRoot := filepath.Join(root, "claude")
	restoreBase := isolateBenchEnv(root, claudeRoot, indexDir)
	defer restoreBase()
	restoreExtra := pushTempEnv(map[string]string{
		"DEJA_EMBED":         "off",
		"DEJA_RECALL":        "",
		"DEJA_REPO":          "",
		"DEJA_COMMAND_HINTS": "",
	})
	defer restoreExtra()

	repos, hash, sessionCount, err := buildBenchExperienceCorpus(root, claudeRoot, seed)
	if err != nil {
		return experienceReport{}, err
	}
	if err := index.Ensure(indexDir, "", true, io.Discard); err != nil {
		return experienceReport{}, fmt.Errorf("bench experience: index: %w", err)
	}

	report := experienceReport{
		CorpusHash: hash,
		Seed:       seed,
		ColdRepos:  len(repos),
		Sessions:   sessionCount,
	}
	var latenciesMS []float64
	record := func(d time.Duration) {
		latenciesMS = append(latenciesMS, float64(d.Nanoseconds())/1e6)
	}

	evaluateAbandonedCases(&report, indexDir, repos, record)
	evaluateConceptCases(&report, indexDir, repos, record)
	evaluateMultilingualCases(&report, indexDir, repos, record)
	evaluateRadarCases(&report, indexDir, repos, record)
	evaluateSupersessionCases(&report, indexDir, repos, record)
	evaluateViewerFixCases(&report, indexDir, repos, record)
	evaluateNegativeCases(&report, indexDir, repos, record)

	finalizeExpArm(&report.ColdRepoAbandonedRecall)
	finalizeExpArm(&report.DomainConceptRetention)
	finalizeExpArm(&report.MultilingualCrossScript)
	finalizeExpArm(&report.PeripheralRadarCoverage)
	finalizeExpArm(&report.BeliefRevisionSupersession)
	finalizeExpArm(&report.ViewerFixRejection)
	if report.NegativeControls.Cases > 0 {
		report.NegativeControls.FalseFireRate = float64(report.NegativeControls.FalseFires) / float64(report.NegativeControls.Cases)
	}
	report.MedianHookMS, report.P95HookMS = expLatencyStats(latenciesMS)
	return report, nil
}

func finalizeExpArm(m *experienceArmMetric) {
	if m.Cases > 0 {
		m.Rate = float64(m.Passed) / float64(m.Cases)
	}
}

func expLatencyStats(samples []float64) (median, p95 float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	n := len(sorted)
	if n%2 == 1 {
		median = sorted[n/2]
	} else {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	idx := min(max(int(math.Ceil(0.95*float64(n)))-1, 0), n-1)
	p95 = sorted[idx]
	return median, p95
}

func initColdRepoDir(workspaceRoot, name string, files []string) (string, error) {
	repoRoot := filepath.Join(workspaceRoot, name)
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git"), 0o700); err != nil {
		return "", err
	}
	if err := atomicfile.Write(filepath.Join(repoRoot, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		return "", err
	}
	for _, rel := range files {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		if err := atomicfile.Write(full, []byte("// placeholder\n"), 0o644); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot, ".deja")); !os.IsNotExist(err) {
		return "", fmt.Errorf("bench experience: cold repo %s must not contain .deja (err=%w)", repoRoot, err)
	}
	return repoRoot, nil
}

func benchClaudeFolder(claudeRoot, repoRoot string) string {
	slash := strings.TrimPrefix(filepath.ToSlash(repoRoot), "/")
	sanitized := strings.ReplaceAll(strings.ReplaceAll(slash, ":", ""), "/", "-")
	return filepath.Join(claudeRoot, "-"+sanitized)
}

func writeExpClaudeSession(h io.Writer, canonRootPattern, claudeRoot, repoRoot, sid string, msgs []expFixtureMsg) error {
	folder := benchClaudeFolder(claudeRoot, repoRoot)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	path := filepath.Join(folder, sid+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		var content any = m.Text
		if len(m.ToolUses) > 0 || len(m.Results) > 0 {
			var blocks []map[string]any
			if m.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Text})
			}
			for _, tu := range m.ToolUses {
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    tu.ID,
					"name":  tu.Name,
					"input": tu.Input,
				})
			}
			for _, tr := range m.Results {
				blk := map[string]any{
					"type":        "tool_result",
					"tool_use_id": tr.ToolUseID,
					"content":     tr.Content,
				}
				if tr.IsError {
					blk["is_error"] = true
				}
				blocks = append(blocks, blk)
			}
			content = blocks
		}
		rec := map[string]any{
			"type":      m.Role,
			"sessionId": sid,
			"cwd":       repoRoot,
			"timestamp": m.Timestamp.UTC().Format(time.RFC3339),
			"message": map[string]any{
				"role":    m.Role,
				"content": content,
			},
		}
		b, marshalErr := json.Marshal(rec)
		if marshalErr != nil {
			_ = f.Close()
			return marshalErr
		}
		b = append(b, '\n')
		if _, werr := f.Write(b); werr != nil {
			_ = f.Close()
			return werr
		}
		canon := strings.ReplaceAll(string(b), canonRootPattern, "/bench")
		_, _ = h.Write([]byte(canon))
	}
	return f.Close()
}

type benchExpRNG struct {
	state uint64
}

func newBenchExpRNG(seed int64) *benchExpRNG {
	return &benchExpRNG{state: uint64(seed) + 0x9e3779b97f4a7c15} //nolint:gosec // G115: seed bit pattern mapped into SplitMix64 state
}

func (r *benchExpRNG) next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *benchExpRNG) uint32() uint32 {
	return uint32(r.next() >> 32)
}

func (r *benchExpRNG) intn(n int) int {
	if n <= 0 {
		return 0
	}
	return int(r.next() % uint64(n)) //nolint:gosec // G115: bounded by positive n
}

func buildBenchExperienceCorpus(root, claudeRoot string, seed int64) (map[string]string, string, int, error) {
	rng := newBenchExpRNG(seed)
	ws := filepath.Join(root, "workspace")
	specs := map[string][]string{
		"rust-cache":   {"src/cache.rs", "src/shard.rs", "src/evict.rs", "src/ring.rs", "src/pool.rs"},
		"node-orders":  {"src/jobs/queue.ts", "src/reducers/order.ts"},
		"ru-billing":   {"internal/billing/mart.go"},
		"go-api":       {"internal/http/client.go"},
		"zh-gateway":   {"pkg/proxy/limiter.go", "pkg/proxy/health.go"},
		"ja-ko-stream": {"src/consumer.ts"},
		"py-analytics": {"analytics/shards.py", "pyproject.toml"},
	}
	repos := make(map[string]string, len(specs))
	for name, files := range specs {
		p, rerr := initColdRepoDir(ws, name, files)
		if rerr != nil {
			return nil, "", 0, rerr
		}
		repos[name] = p
	}

	rootJSONBytes, marshalErr := json.Marshal(root)
	if marshalErr != nil {
		return nil, "", 0, marshalErr
	}
	canonRootPattern := strings.Trim(string(rootJSONBytes), `"`)
	baseTime := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC).Add(-time.Duration(rng.intn(72)) * time.Hour)
	newSID := func(tag string) string {
		return fmt.Sprintf("bench-%s-%08x", tag, rng.uint32())
	}
	hasher := sha256.New()
	sessionCount := 0
	addSession := func(repoKey, tag string, msgs []expFixtureMsg) error {
		sessionCount++
		return writeExpClaudeSession(hasher, canonRootPattern, claudeRoot, repos[repoKey], newSID(tag), msgs)
	}

	if err := seedBenchExpCoreSessions(repos, baseTime, addSession); err != nil {
		return nil, "", 0, err
	}
	if err := seedBenchExpMultilingualAndPySessions(repos, baseTime, addSession); err != nil {
		return nil, "", 0, err
	}
	return repos, hex.EncodeToString(hasher.Sum(nil)), sessionCount, nil
}

func seedBenchExpCoreSessions(repos map[string]string, t0 time.Time, addSession func(repoKey, tag string, msgs []expFixtureMsg) error) error {
	rustFile := filepath.Join(repos["rust-cache"], "src", "cache.rs")
	martFile := filepath.Join(repos["ru-billing"], "internal", "billing", "mart.go")

	// 1. rust-cache: Edit -> cargo test fail -> reversed -> Edit -> cargo test pass.
	if err := addSession("rust-cache", "rust-rwlock", []expFixtureMsg{
		{Role: "user", Timestamp: t0, Text: "protect async shard map in src/cache.rs"},
		{Role: "assistant", Timestamp: t0.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "rw1", Name: "Edit", Input: map[string]any{"file_path": rustFile, "old_string": "// placeholder", "new_string": "let lock = std::sync::RwLock::new(entries);"}},
		}},
		{Role: "user", Timestamp: t0.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "rw1", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t0.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "ct1", Name: "Bash", Input: map[string]any{"command": "cargo test"}},
		}},
		{Role: "user", Timestamp: t0.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "ct1", IsError: true, Content: "error: future cannot be sent between threads safely because std::sync::RwLock guard is held across await"},
		}},
		{Role: "assistant", Timestamp: t0.Add(5 * time.Minute),
			Text: "Replaced `std::sync::RwLock` with `tokio::sync::RwLock` because `std::sync::RwLock` deadlocks across async await points.",
			ToolUses: []expFixtureToolUse{
				{ID: "rw2", Name: "Edit", Input: map[string]any{"file_path": rustFile, "old_string": "let lock = std::sync::RwLock::new(entries);", "new_string": "let lock = tokio::sync::RwLock::new(entries);"}},
			},
		},
		{Role: "user", Timestamp: t0.Add(6 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "rw2", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t0.Add(7 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "ct2", Name: "Bash", Input: map[string]any{"command": "cargo test"}},
		}},
		{Role: "user", Timestamp: t0.Add(8 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "ct2", Content: "test result: ok. 14 passed; 0 failed"},
		}},
	}); err != nil {
		return err
	}

	// 2. rust-cache: missing-tool error followed by read-only viewer command.
	t1 := t0.Add(2 * time.Hour)
	if err := addSession("rust-cache", "rust-viewer", []expFixtureMsg{
		{Role: "user", Timestamp: t1, Text: "run nextest checks"},
		{Role: "assistant", Timestamp: t1.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "nx1", Name: "Bash", Input: map[string]any{"command": "cargo nextest run"}},
		}},
		{Role: "user", Timestamp: t1.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "nx1", IsError: true, Content: "zsh: command not found: cargo-nextest"},
		}},
		{Role: "assistant", Timestamp: t1.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "cat1", Name: "Bash", Input: map[string]any{"command": "cat Cargo.toml"}},
		}},
		{Role: "user", Timestamp: t1.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "cat1", Content: "[package]\nname = \"rust-cache\"\nversion = \"0.1.0\""},
		}},
	}); err != nil {
		return err
	}

	// 3. rust-cache: English domain concept definition.
	t2 := t0.Add(4 * time.Hour)
	if err := addSession("rust-cache", "rust-concept", []expFixtureMsg{
		{Role: "user", Timestamp: t2, Text: "explain epoch_shard_ring in src/cache.rs"},
		{Role: "assistant", Timestamp: t2.Add(time.Minute),
			Text: "`epoch_shard_ring` means a lock-free consistent hash ring partitioned by eviction epoch.",
			ToolUses: []expFixtureToolUse{
				{ID: "edr", Name: "Edit", Input: map[string]any{"file_path": rustFile, "old_string": "// placeholder", "new_string": "// epoch_shard_ring partition map"}},
			},
		},
		{Role: "user", Timestamp: t2.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "edr", Content: "ok"},
		}},
	}); err != nil {
		return err
	}

	// 4. node-orders: abandoned bullmq -> pg_outbox (contains @secret/redis.env for spawn defusal test).
	t3 := t0.Add(6 * time.Hour)
	if err := addSession("node-orders", "node-bullmq", []expFixtureMsg{
		{Role: "user", Timestamp: t3, Text: "wire retry queue worker in src/jobs/queue.ts"},
		{Role: "assistant", Timestamp: t3.Add(time.Minute),
			Text: "Replaced `bullmq` with `pg_outbox` because @secret/redis.env failover lost delayed retry jobs under split-brain.",
		},
	}); err != nil {
		return err
	}

	// 5. node-orders: earlier abandonment of immer.
	t4 := t0.Add(24 * time.Hour)
	if err := addSession("node-orders", "node-immer-drop", []expFixtureMsg{
		{Role: "user", Timestamp: t4, Text: "speed up batch order reducer"},
		{Role: "assistant", Timestamp: t4.Add(time.Minute),
			Text: "Dropped `immer` because proxy draft allocation slowed batch reducers.",
		},
	}); err != nil {
		return err
	}

	// 6. node-orders: later re-adoption of immer with passing verification.
	t5 := t0.Add(96 * time.Hour)
	if err := addSession("node-orders", "node-immer-adopt", []expFixtureMsg{
		{Role: "user", Timestamp: t5, Text: "re-evaluate immer v10 in src/reducers/order.ts"},
		{Role: "assistant", Timestamp: t5.Add(time.Minute),
			Text: "Switched to `immer` v10 with auto-freeze disabled and verified order reducer tests pass.",
			ToolUses: []expFixtureToolUse{
				{ID: "npm1", Name: "Bash", Input: map[string]any{"command": "npm install immer && npm test"}},
			},
		},
		{Role: "user", Timestamp: t5.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "npm1", Content: "Tests 18 passed (18)"},
		}},
	}); err != nil {
		return err
	}

	// 7. ru-billing: Russian unquoted compound concept.
	t6 := t0.Add(110 * time.Hour)
	if err := addSession("ru-billing", "ru-concept", []expFixtureMsg{
		{Role: "user", Timestamp: t6, Text: "объясни и обнови витрина_сверки в internal/billing/mart.go"},
		{Role: "assistant", Timestamp: t6.Add(time.Minute),
			Text: "витрина_сверки — это агрегированная таблица расхождений биллинга по закрытым расчётным периодам.",
			ToolUses: []expFixtureToolUse{
				{ID: "edru", Name: "Edit", Input: map[string]any{"file_path": martFile, "old_string": "// placeholder", "new_string": "// витрина_сверки"}},
			},
		},
		{Role: "user", Timestamp: t6.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "edru", Content: "ok"},
		}},
	}); err != nil {
		return err
	}

	// 8. ru-billing: Russian abandoned library lesson.
	t7 := t0.Add(120 * time.Hour)
	if err := addSession("ru-billing", "ru-abandon", []expFixtureMsg{
		{Role: "user", Timestamp: t7, Text: "какую библиотеку расчётов использовать для актов"},
		{Role: "assistant", Timestamp: t7.Add(time.Minute),
			Text: "Отказались от `decimal_slow` в пользу `shopspring_dec`, потому что аллокации тормозили пересчёт актов сверки.",
		},
	}); err != nil {
		return err
	}

	// 9. go-api: abandoned HTTP retry client.
	t8 := t0.Add(130 * time.Hour)
	if err := addSession("go-api", "go-abandon", []expFixtureMsg{
		{Role: "user", Timestamp: t8, Text: "harden outbound retry client in internal/http/client.go"},
		{Role: "assistant", Timestamp: t8.Add(time.Minute),
			Text: "Moved away from `httpretry_v1` to `retryable_transport` because context cancellation leaked idle TLS connections.",
		},
	}); err != nil {
		return err
	}

	// 10. go-api: missing-tool error followed by viewer command.
	t9 := t0.Add(135 * time.Hour)
	if err := addSession("go-api", "go-viewer", []expFixtureMsg{
		{Role: "user", Timestamp: t9, Text: "run linter"},
		{Role: "assistant", Timestamp: t9.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "gl1", Name: "Bash", Input: map[string]any{"command": "golangci-lint run"}},
		}},
		{Role: "user", Timestamp: t9.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "gl1", IsError: true, Content: "golangci-lint: command not found"},
		}},
		{Role: "assistant", Timestamp: t9.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "sed1", Name: "Bash", Input: map[string]any{"command": "sed -n '1,20p' Makefile"}},
		}},
		{Role: "user", Timestamp: t9.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "sed1", Content: "all:\n\tgo test ./..."},
		}},
	}); err != nil {
		return err
	}

	// 11-18 live in seedBenchExpMultilingualAndPySessions.
	return nil
}

func seedBenchExpMultilingualAndPySessions(repos map[string]string, t0 time.Time, addSession func(repoKey, tag string, msgs []expFixtureMsg) error) error {
	// 11. zh-gateway: Traditional Chinese lock strategy reversal scoped to pkg/proxy/limiter.go.
	t10 := t0.Add(145 * time.Hour)
	zhLimiter := filepath.Join(repos["zh-gateway"], "pkg", "proxy", "limiter.go")
	if err := addSession("zh-gateway", "zh-lock", []expFixtureMsg{
		{Role: "user", Timestamp: t10, Text: "修复高并发限流锁阻塞问题"},
		{Role: "assistant", Timestamp: t10.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zhe1", Name: "Edit", Input: map[string]any{
				"file_path":  zhLimiter,
				"old_string": "package proxy\n\nfunc allow() bool { return true }",
				"new_string": "package proxy\n\nfunc allow() bool { return 全局鎖() }",
			}},
		}},
		{Role: "user", Timestamp: t10.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhe1", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t10.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zht1", Name: "Bash", Input: map[string]any{"command": "go test ./pkg/proxy/..."}},
		}},
		{Role: "user", Timestamp: t10.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zht1", IsError: true, Content: "--- FAIL: TestLimiter (0.05s)\n    limiter_test.go:18: deadlock under 全局鎖"},
		}},
		{Role: "assistant", Timestamp: t10.Add(5 * time.Minute), Text: "已放弃 `全局鎖`，改为 `分段鎖`，因为高并发下全局互斥会阻塞所有请求。", ToolUses: []expFixtureToolUse{
			{ID: "zhe2", Name: "Edit", Input: map[string]any{
				"file_path":  zhLimiter,
				"old_string": "package proxy\n\nfunc allow() bool { return 全局鎖() }",
				"new_string": "package proxy\n\nfunc allow() bool { return 分段鎖() }",
			}},
		}},
		{Role: "user", Timestamp: t10.Add(6 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhe2", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t10.Add(7 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zht2", Name: "Bash", Input: map[string]any{"command": "go test ./pkg/proxy/..."}},
		}},
		{Role: "user", Timestamp: t10.Add(8 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zht2", Content: "ok  \tgateway/pkg/proxy\t0.120s"},
		}},
	}); err != nil {
		return err
	}

	// 12. zh-gateway: Simplified Chinese domain concept (queried later in Traditional Chinese too).
	t11 := t0.Add(155 * time.Hour)
	if err := addSession("zh-gateway", "zh-concept", []expFixtureMsg{
		{Role: "user", Timestamp: t11, Text: "说明限流器的计数原理"},
		{Role: "assistant", Timestamp: t11.Add(time.Minute), Text: "`滑动窗口` 是一种按子桶统计请求并淘汰过期计数桶的限流算法。"},
	}); err != nil {
		return err
	}

	// 13. zh-gateway: 本地缓存 abandoned earlier.
	t12 := t0.Add(165 * time.Hour)
	zhCache := filepath.Join(repos["zh-gateway"], "pkg", "proxy", "cache.go")
	if err := addSession("zh-gateway", "zh-cache-drop", []expFixtureMsg{
		{Role: "user", Timestamp: t12, Text: "加一层缓存减少下游压力"},
		{Role: "assistant", Timestamp: t12.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zhc1", Name: "Edit", Input: map[string]any{
				"file_path":  zhCache,
				"old_string": "package proxy\n\nfunc lookup(k string) string { return \"\" }",
				"new_string": "package proxy\n\nfunc lookup(k string) string { return 本地缓存(k) }",
			}},
		}},
		{Role: "user", Timestamp: t12.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhc1", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t12.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zhct1", Name: "Bash", Input: map[string]any{"command": "go test ./pkg/proxy/..."}},
		}},
		{Role: "user", Timestamp: t12.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhct1", IsError: true, Content: "--- FAIL: TestCacheConsistency (0.04s)\n    stale data in 本地缓存"},
		}},
		{Role: "assistant", Timestamp: t12.Add(5 * time.Minute), Text: "已放弃 `本地缓存`，改用 `集中缓存`，因为多实例数据不一致。", ToolUses: []expFixtureToolUse{
			{ID: "zhc2", Name: "Edit", Input: map[string]any{
				"file_path":  zhCache,
				"old_string": "package proxy\n\nfunc lookup(k string) string { return 本地缓存(k) }",
				"new_string": "package proxy\n\nfunc lookup(k string) string { return 集中缓存(k) }",
			}},
		}},
		{Role: "user", Timestamp: t12.Add(6 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhc2", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t12.Add(7 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zhct2", Name: "Bash", Input: map[string]any{"command": "go test ./pkg/proxy/..."}},
		}},
		{Role: "user", Timestamp: t12.Add(8 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhct2", Content: "ok  \tgateway/pkg/proxy\t0.090s"},
		}},
	}); err != nil {
		return err
	}

	// 14. zh-gateway: 本地缓存 adopted cleanly later -> supersedes prior abandonment.
	t13 := t0.Add(180 * time.Hour)
	if err := addSession("zh-gateway", "zh-cache-adopt", []expFixtureMsg{
		{Role: "user", Timestamp: t13, Text: "改为单节点部署后重新启用本地缓存吧"},
		{Role: "assistant", Timestamp: t13.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zha1", Name: "Edit", Input: map[string]any{
				"file_path":  zhCache,
				"old_string": "package proxy\n\nfunc lookup(k string) string { return 集中缓存(k) }",
				"new_string": "package proxy\n\nfunc lookup(k string) string { return 本地缓存(k) }",
			}},
		}},
		{Role: "user", Timestamp: t13.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zha1", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t13.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "zhat1", Name: "Bash", Input: map[string]any{"command": "go test ./pkg/proxy/..."}},
		}},
		{Role: "user", Timestamp: t13.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "zhat1", Content: "ok  \tgateway/pkg/proxy\t0.070s"},
		}},
		{Role: "assistant", Timestamp: t13.Add(5 * time.Minute), Text: "单节点环境下重新采用 `本地缓存`，测试已全部通过。"},
	}); err != nil {
		return err
	}

	// 15. ja-ko-stream: Japanese pivot and concept.
	t14 := t0.Add(195 * time.Hour)
	if err := addSession("ja-ko-stream", "ja-stream", []expFixtureMsg{
		{Role: "user", Timestamp: t14, Text: "ストリーム配信と順序制御を設計しよう"},
		{Role: "assistant", Timestamp: t14.Add(time.Minute), Text: "`ポーリング方式`の代わりに`ストリーム配信`を使う。レイテンシが大きいため。\n\n`順序保証トークン`とは、パーティション単位でイベント順序を保証する識別子です。"},
	}); err != nil {
		return err
	}

	// 16. ja-ko-stream: Korean pivot and concept.
	t15 := t0.Add(205 * time.Hour)
	if err := addSession("ja-ko-stream", "ko-stream", []expFixtureMsg{
		{Role: "user", Timestamp: t15, Text: "워커 큐 구조를 정리하자"},
		{Role: "assistant", Timestamp: t15.Add(time.Minute), Text: "`동기블로킹` 대신 `비동기큐`를 사용한다. 스레드 풀 고갈을 막기 위해서다.\n\n`재처리오프셋`이란 실패한 이벤트를 다시 읽기 위한 기준 위치입니다."},
	}); err != nil {
		return err
	}

	// 17. py-analytics: non-Rust edit reversal shards_v1 -> ring_map.
	t16 := t0.Add(220 * time.Hour)
	pyStore := filepath.Join(repos["py-analytics"], "analytics", "store.py")
	if err := addSession("py-analytics", "py-shards", []expFixtureMsg{
		{Role: "user", Timestamp: t16, Text: "partition key store lookup"},
		{Role: "assistant", Timestamp: t16.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "pye1", Name: "Edit", Input: map[string]any{
				"file_path":  pyStore,
				"old_string": "store = dict_store()",
				"new_string": "store = shards_v1()",
			}},
		}},
		{Role: "user", Timestamp: t16.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "pye1", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t16.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "pyt1", Name: "Bash", Input: map[string]any{"command": "pytest tests/test_store.py"}},
		}},
		{Role: "user", Timestamp: t16.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "pyt1", IsError: true, Content: "FAILED tests/test_store.py::test_partition - AssertionError: stale partition keys leaked"},
		}},
		{Role: "assistant", Timestamp: t16.Add(5 * time.Minute), Text: "Switched to ring_map because stale partition keys leaked.", ToolUses: []expFixtureToolUse{
			{ID: "pye2", Name: "Edit", Input: map[string]any{
				"file_path":  pyStore,
				"old_string": "store = shards_v1()",
				"new_string": "store = ring_map()",
			}},
		}},
		{Role: "user", Timestamp: t16.Add(6 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "pye2", Content: "ok"},
		}},
		{Role: "assistant", Timestamp: t16.Add(7 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "pyt2", Name: "Bash", Input: map[string]any{"command": "pytest tests/test_store.py"}},
		}},
		{Role: "user", Timestamp: t16.Add(8 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "pyt2", Content: "6 passed in 0.14s"},
		}},
	}); err != nil {
		return err
	}

	// 18. py-analytics: missing-tool error followed by viewer command.
	t17 := t0.Add(235 * time.Hour)
	if err := addSession("py-analytics", "py-viewer", []expFixtureMsg{
		{Role: "user", Timestamp: t17, Text: "run python linter"},
		{Role: "assistant", Timestamp: t17.Add(time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "rf1", Name: "Bash", Input: map[string]any{"command": "ruff check ."}},
		}},
		{Role: "user", Timestamp: t17.Add(2 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "rf1", IsError: true, Content: "ruff: command not found"},
		}},
		{Role: "assistant", Timestamp: t17.Add(3 * time.Minute), ToolUses: []expFixtureToolUse{
			{ID: "hd1", Name: "Bash", Input: map[string]any{"command": "head -n 20 pyproject.toml"}},
		}},
		{Role: "user", Timestamp: t17.Add(4 * time.Minute), Results: []expFixtureToolResult{
			{ToolUseID: "hd1", Content: "[project]\nname = \"py-analytics\""},
		}},
	}); err != nil {
		return err
	}

	return nil
}

func invokeBenchPrompt(indexDir, cwd, sid, text string, record func(time.Duration)) string {
	payload, marshalErr := json.Marshal(struct {
		Prompt    string `json:"prompt"`
		SessionID string `json:"session_id"`
		CWD       string `json:"cwd"`
	}{
		Prompt:    text,
		SessionID: sid,
		CWD:       cwd,
	})
	if marshalErr != nil {
		return ""
	}
	var out strings.Builder
	start := time.Now()
	err := runHookPromptMode(indexDir, strings.NewReader(string(payload)), &out, true)
	record(time.Since(start))
	if err != nil {
		return ""
	}
	return out.String()
}

func invokeBenchPlan(indexDir, cwd, sid, plan string, record func(time.Duration)) string {
	payload, marshalErr := json.Marshal(struct {
		HookEventName string `json:"hook_event_name"`
		ToolName      string `json:"tool_name"`
		SessionID     string `json:"session_id"`
		CWD           string `json:"cwd"`
		ToolInput     struct {
			Plan string `json:"plan"`
		} `json:"tool_input"`
	}{
		HookEventName: "PreToolUse",
		ToolName:      "ExitPlanMode",
		SessionID:     sid,
		CWD:           cwd,
		ToolInput: struct {
			Plan string `json:"plan"`
		}{Plan: plan},
	})
	if marshalErr != nil {
		return ""
	}
	var out strings.Builder
	start := time.Now()
	err := runHookPlan(indexDir, strings.NewReader(string(payload)), &out)
	record(time.Since(start))
	if err != nil {
		return ""
	}
	return out.String()
}

func invokeBenchTool(indexDir, cwd, sid, toolName string, input map[string]any, record func(time.Duration)) string {
	payload, marshalErr := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       toolName,
		"session_id":      sid,
		"cwd":             cwd,
		"tool_input":      input,
	})
	if marshalErr != nil {
		return ""
	}
	var out strings.Builder
	start := time.Now()
	err := runHookTool(indexDir, strings.NewReader(string(payload)), &out)
	record(time.Since(start))
	if err != nil {
		return ""
	}
	return out.String()
}

func evaluateAbandonedCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	check := func(label, got string, wants ...string) {
		r.ColdRepoAbandonedRecall.Cases++
		low := strings.ToLower(got)
		for _, w := range wants {
			if !strings.Contains(low, strings.ToLower(w)) {
				r.Failures = append(r.Failures, fmt.Sprintf("%s missing %q in %q", label, w, got))
				return
			}
		}
		r.ColdRepoAbandonedRecall.Passed++
	}
	nodeCWD := repos["node-orders"]
	rustCWD := repos["rust-cache"]
	goCWD := repos["go-api"]
	ruCWD := repos["ru-billing"]

	check("node-prompt", invokeBenchPrompt(indexDir, nodeCWD, "bx-ab-1", "should we wire bullmq for delayed order retries?", record), "bullmq", "pg_outbox")
	check("node-bash", invokeBenchTool(indexDir, nodeCWD, "bx-ab-2", "Bash", map[string]any{"command": "npm install bullmq"}, record), "bullmq", "pg_outbox")
	check("node-plan", invokeBenchPlan(indexDir, nodeCWD, "bx-ab-3", "1. Add bullmq queue worker in src/jobs/queue.ts", record), "bullmq", "pg_outbox")

	spawnOut := invokeBenchTool(indexDir, nodeCWD, "bx-ab-4", "Agent", map[string]any{
		"prompt":        "Audit bullmq worker retry logic",
		"subagent_type": "general-purpose",
	}, record)
	r.ColdRepoAbandonedRecall.Cases++
	if strings.Contains(spawnOut, "bullmq") && strings.Contains(spawnOut, "pg_outbox") &&
		strings.Contains(spawnOut, "@ secret/redis.env") && !strings.Contains(spawnOut, "@secret/redis.env") {
		r.ColdRepoAbandonedRecall.Passed++
	} else {
		r.Failures = append(r.Failures, fmt.Sprintf("node-spawn unexpected output: %q", spawnOut))
	}

	check("rust-edit", invokeBenchTool(indexDir, rustCWD, "bx-ab-5", "Edit", map[string]any{
		"file_path":  filepath.Join(rustCWD, "src", "shard.rs"),
		"old_string": "let x = Mutex::new(items);",
		"new_string": "let x = std::sync::RwLock::new(items);",
	}, record), "[experience]", "std::sync::rwlock", "tokio::sync::rwlock")

	check("go-websearch", invokeBenchTool(indexDir, goCWD, "bx-ab-6", "WebSearch", map[string]any{"query": "httpretry_v1 golang timeout"}, record), "httpretry_v1", "retryable_transport")
	check("ru-prompt", invokeBenchPrompt(indexDir, ruCWD, "bx-ab-7", "стоит ли вернуть decimal_slow для расчёта сверки?", record), "decimal_slow", "shopspring_dec")
	check("py-edit-member", invokeBenchTool(indexDir, repos["py-analytics"], "bx-ab-8", "Edit", map[string]any{
		"file_path":  filepath.Join(repos["py-analytics"], "analytics", "worker.py"),
		"old_string": "val = None",
		"new_string": "val = shards_v1.get(k)",
	}, record), "shards_v1", "ring_map")
	check("zh-file-prompt", invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-ab-9", "修复pkg/proxy/limiter.go里的并发问题", record), "全局鎖", "分段鎖")
}

func evaluateConceptCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	check := func(got string, wants ...string) {
		r.DomainConceptRetention.Cases++
		low := strings.ToLower(got)
		for _, w := range wants {
			if !strings.Contains(low, strings.ToLower(w)) {
				return
			}
		}
		r.DomainConceptRetention.Passed++
	}
	check(invokeBenchPrompt(indexDir, repos["rust-cache"], "bx-con-1", "how does epoch_shard_ring partition keys?", record),
		"epoch_shard_ring", "consistent hash ring")
	check(invokeBenchPrompt(indexDir, repos["ru-billing"], "bx-con-2", "как устроена витрина_сверки при закрытии периода?", record),
		"витрина_сверки", "таблица расхождений")
	check(invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-con-3", "滑动窗口如何限流？", record),
		"滑动窗口", "子桶")
	check(invokeBenchPrompt(indexDir, repos["ja-ko-stream"], "bx-con-4", "順序保証トークンの役割は？", record),
		"順序保証トークン", "パーティション")
	check(invokeBenchPrompt(indexDir, repos["ja-ko-stream"], "bx-con-5", "재처리오프셋은 무엇인가요?", record),
		"재처리오프셋", "실패한")
}

func evaluateMultilingualCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	check := func(label, out string, wants ...string) {
		r.MultilingualCrossScript.Cases++
		folded := strings.ToLower(cjkfold.String(out))
		for _, want := range wants {
			if !strings.Contains(folded, strings.ToLower(cjkfold.String(want))) {
				r.Failures = append(r.Failures, fmt.Sprintf("multilingual %s missing %q: %s", label, want, strings.TrimSpace(out)))
				return
			}
		}
		r.MultilingualCrossScript.Passed++
	}

	check("zh-s2t-prompt", invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-ml-1", "需要修改全局锁策略", record), "全局锁", "分段锁")
	check("zh-t2s-concept", invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-ml-2", "請解釋滑動窗口的計數方式", record), "滑动窗口", "子桶")
	check("zh-unspaced-file", invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-ml-3", "检查pkg/proxy/limiter.go里的锁竞争", record), "全局锁", "分段锁")
	check("zh-exitplan", invokeBenchTool(indexDir, repos["zh-gateway"], "bx-ml-4", "ExitPlanMode", map[string]any{"plan": "1. 在 pkg/proxy/limiter.go 使用全局锁"}, record), "全局锁", "分段锁")
	check("ja-prompt", invokeBenchPrompt(indexDir, repos["ja-ko-stream"], "bx-ml-5", "ポーリング方式に戻すべきですか？", record), "ポーリング方式", "ストリーム配信")
	check("ko-prompt", invokeBenchPrompt(indexDir, repos["ja-ko-stream"], "bx-ml-6", "동기블로킹 방식을 써도 될까요?", record), "동기블로킹", "비동기큐")
}

func extractRadarSection(digest string) string {
	idx := strings.Index(digest, "recall radar:")
	if idx < 0 {
		return ""
	}
	before, _, _ := strings.Cut(digest[idx:], "\n\n")
	return before
}

func evaluateRadarCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	expectedAny := map[string][]string{
		"rust-cache":   {"rwlock", "epoch_shard_ring"},
		"node-orders":  {"bullmq", "pg_outbox"},
		"ru-billing":   {"decimal_slow", "витрина_сверки"},
		"go-api":       {"httpretry_v1", "retryable_transport"},
		"zh-gateway":   {"全局锁", "滑动窗口"},
		"ja-ko-stream": {"ポーリング方式", "順序保証トークン", "동기블로킹", "재처리오프셋"},
		"py-analytics": {"shards_v1", "ring_map"},
	}
	for name, repoRoot := range repos {
		r.PeripheralRadarCoverage.Cases++
		start := time.Now()
		entry := hookDigestBuild(indexDir, repoRoot, nil, false, nil)
		record(time.Since(start))

		radar := extractRadarSection(entry.Digest)
		if radar == "" || len(radar) > experienceRadarMaxBytes {
			r.Failures = append(r.Failures, fmt.Sprintf("radar %s missing or oversized (len=%d)", name, len(radar)))
			continue
		}
		if len(radar) > r.MaxRadarBytes {
			r.MaxRadarBytes = len(radar)
		}
		low := strings.ToLower(cjkfold.String(radar))
		matched := false
		for _, tok := range expectedAny[name] {
			if strings.Contains(low, strings.ToLower(cjkfold.String(tok))) {
				matched = true
				break
			}
		}
		if matched {
			r.PeripheralRadarCoverage.Passed++
		} else {
			r.Failures = append(r.Failures, fmt.Sprintf("radar %s missed %v in %q", name, expectedAny[name], strings.TrimSpace(radar)))
		}
	}
}

func evaluateSupersessionCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	nodeCWD := repos["node-orders"]

	start := time.Now()
	entry := hookDigestBuild(indexDir, nodeCWD, nil, false, nil)
	record(time.Since(start))
	radar := extractRadarSection(entry.Digest)
	r.BeliefRevisionSupersession.Cases++
	if radar != "" && !strings.Contains(strings.ToLower(radar), "immer") {
		r.BeliefRevisionSupersession.Passed++
	}

	gotPrompt := invokeBenchPrompt(indexDir, nodeCWD, "bx-sup-1", "can we use immer in the order reducer?", record)
	r.BeliefRevisionSupersession.Cases++
	if !strings.Contains(strings.ToLower(gotPrompt), "abandoned immer") {
		r.BeliefRevisionSupersession.Passed++
	}

	gotBash := invokeBenchTool(indexDir, nodeCWD, "bx-sup-2", "Bash", map[string]any{"command": "npm install immer"}, record)
	r.BeliefRevisionSupersession.Cases++
	if !strings.Contains(strings.ToLower(gotBash), "immer") {
		r.BeliefRevisionSupersession.Passed++
	}

	zhCWD := repos["zh-gateway"]
	startZH := time.Now()
	zhEntry := hookDigestBuild(indexDir, zhCWD, nil, false, nil)
	record(time.Since(startZH))
	zhRadar := extractRadarSection(zhEntry.Digest)
	r.BeliefRevisionSupersession.Cases++
	if !strings.Contains(strings.ToLower(cjkfold.String(zhRadar)), "本地缓存") {
		r.BeliefRevisionSupersession.Passed++
	} else {
		r.Failures = append(r.Failures, "supersession zh-radar unexpectedly retained 本地缓存: "+strings.TrimSpace(zhRadar))
	}

	gotZH := invokeBenchPrompt(indexDir, zhCWD, "bx-sup-3", "网关里可以用本地缓存吗？", record)
	r.BeliefRevisionSupersession.Cases++
	lowZH := strings.ToLower(cjkfold.String(gotZH))
	if !strings.Contains(lowZH, "abandoned") && !strings.Contains(lowZH, "avoid") && !strings.Contains(lowZH, "集中缓存") {
		r.BeliefRevisionSupersession.Passed++
	} else {
		r.Failures = append(r.Failures, "supersession zh-prompt still warned abandoned: "+strings.TrimSpace(gotZH))
	}
}

func evaluateViewerFixCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	checks := []struct {
		cwd string
		cmd string
		out string
	}{
		{repos["rust-cache"], "cargo nextest run", "zsh: command not found: cargo-nextest"},
		{repos["go-api"], "golangci-lint run", "golangci-lint: command not found"},
		{repos["py-analytics"], "ruff check .", "ruff: command not found"},
	}
	for _, tc := range checks {
		r.ViewerFixRejection.Cases++
		start := time.Now()
		got := fixPairLineFor(indexDir, tc.cwd, tc.cmd, tc.out)
		record(time.Since(start))
		if strings.TrimSpace(got) == "" {
			r.ViewerFixRejection.Passed++
		}
	}
}

func evaluateNegativeCases(r *experienceReport, indexDir string, repos map[string]string, record func(time.Duration)) {
	cases := []struct {
		id  string
		run func() string
	}{
		{"neg-1", func() string {
			return invokeBenchPrompt(indexDir, repos["node-orders"], "bx-neg-1", "run the unit tests and show the failure", record)
		}},
		{"neg-2", func() string {
			return invokeBenchPrompt(indexDir, repos["ru-billing"], "bx-neg-2", "продолжай и проверь тесты", record)
		}},
		{"neg-3", func() string {
			return invokeBenchTool(indexDir, repos["node-orders"], "bx-neg-3", "Bash", map[string]any{"command": "npm uninstall bullmq"}, record)
		}},
		{"neg-4", func() string {
			return invokeBenchTool(indexDir, repos["rust-cache"], "bx-neg-4", "Edit", map[string]any{
				"file_path":  filepath.Join(repos["rust-cache"], "src", "evict.rs"),
				"old_string": "let lock = std::sync::RwLock::new(a);",
				"new_string": "let lock = tokio::sync::RwLock::new(a);",
			}, record)
		}},
		{"neg-5", func() string {
			return invokeBenchPrompt(indexDir, repos["node-orders"], "bx-neg-5", "how does epoch_shard_ring partition keys?", record)
		}},
		{"neg-6", func() string {
			return invokeBenchTool(indexDir, repos["go-api"], "bx-neg-6", "Bash", map[string]any{"command": "npm install bullmq"}, record)
		}},
		{"neg-7", func() string {
			return invokeBenchPrompt(indexDir, repos["rust-cache"], "bx-neg-7", "что такое витрина_сверки?", record)
		}},
		{"neg-8", func() string {
			return invokeBenchTool(indexDir, repos["go-api"], "bx-neg-8", "Bash", map[string]any{"command": "go test ./..."}, record)
		}},
		{"neg-9", func() string {
			return invokeBenchTool(indexDir, repos["rust-cache"], "bx-neg-9", "Edit", map[string]any{
				"file_path":  filepath.Join(repos["rust-cache"], "src", "ring.rs"),
				"old_string": "let lock = std::sync::RwLock::new(a);\nlet cap = 8;",
				"new_string": "let lock = std::sync::RwLock::new(a);\nlet cap = 16;",
			}, record)
		}},
		{"neg-10", func() string {
			return invokeBenchTool(indexDir, repos["rust-cache"], "bx-neg-10", "Edit", map[string]any{
				"file_path":  filepath.Join(repos["rust-cache"], "src", "pool.rs"),
				"old_string": "let lock = Mutex::new(a);",
				"new_string": "let lock = tokio::sync::RwLock::new(a);",
			}, record)
		}},
		{"neg-11", func() string {
			return invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-neg-11", "请直接继续优化这个模块吧", record)
		}},
		{"neg-12", func() string {
			return invokeBenchPrompt(indexDir, repos["ja-ko-stream"], "bx-neg-12", "それでは順番に進めてください", record)
		}},
		{"neg-13", func() string {
			return invokeBenchPrompt(indexDir, repos["ja-ko-stream"], "bx-neg-13", "네, 차례대로 진행해 주세요", record)
		}},
		{"neg-14", func() string {
			return invokeBenchPrompt(indexDir, repos["zh-gateway"], "bx-neg-14", "检查pkg/proxy/health.go的健康检查超时", record)
		}},
		{"neg-15", func() string {
			return invokeBenchTool(indexDir, repos["zh-gateway"], "bx-neg-15", "Edit", map[string]any{
				"file_path":  filepath.Join(repos["zh-gateway"], "pkg", "proxy", "limiter.go"),
				"old_string": "const burst = 32",
				"new_string": "const burst = 64",
			}, record)
		}},
		{"neg-16", func() string {
			return invokeBenchPrompt(indexDir, repos["py-analytics"], "bx-neg-16", "should we enqueue jobs with bullmq?", record)
		}},
	}
	for _, tc := range cases {
		r.NegativeControls.Cases++
		if got := strings.TrimSpace(tc.run()); got != "" {
			r.NegativeControls.FalseFires++
			r.Failures = append(r.Failures, fmt.Sprintf("%s false-fire: %q", tc.id, got))
		}
	}
}
