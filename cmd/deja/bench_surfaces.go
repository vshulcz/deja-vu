package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

type surfaceBenchReport struct {
	Surface          string                   `json:"surface"`
	CorpusHash       string                   `json:"corpus_hash"`
	Seed             int64                    `json:"seed"`
	Cases            int                      `json:"cases"`
	HitsAt1          int                      `json:"hits_at_1"`
	HitAt1Rate       float64                  `json:"hit_at_1_rate"`
	MRR              float64                  `json:"mrr"`
	MedianLatencyMS  float64                  `json:"median_latency_ms"`
	P95LatencyMS     float64                  `json:"p95_latency_ms"`
	NegativeControls experienceNegativeMetric `json:"negative_controls"`
	Failures         []string                 `json:"failures,omitempty"`
}

type surfaceBenchEnv struct {
	surface    string
	indexDir   string
	repos      map[string]string
	baseTime   time.Time
	rng        *benchExpRNG
	addSession func(repoKey, tag string, msgs []expFixtureMsg) (string, error)
}

func runBenchBlame(args []string) error { return runSurfaceBench("blame", args, measureBlameBench) }
func runBenchHow(args []string) error   { return runSurfaceBench("how", args, measureHowBench) }
func runBenchFix(args []string) error   { return runSurfaceBench("fix", args, measureFixBench) }

func runSurfaceBench(surface string, args []string, measure func(int64) (surfaceBenchReport, error)) error {
	jsonOutput, seed, err := parseBenchArgs(surface, args)
	if err != nil {
		return err
	}
	report, err := measure(seed)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	printSurfaceBenchReport(os.Stdout, report)
	return nil
}

func printSurfaceBenchReport(w io.Writer, r surfaceBenchReport) {
	_, _ = fmt.Fprintf(w, "deja bench %s (synthetic benchmark)\n", r.Surface)
	_, _ = fmt.Fprintf(w, "  corpus: %s  seed: %d\n", r.CorpusHash[:min(12, len(r.CorpusHash))], r.Seed)
	_, _ = fmt.Fprintf(w, "  cases: %d  hit@1: %.2f (%d/%d)  MRR: %.3f\n",
		r.Cases, r.HitAt1Rate, r.HitsAt1, r.Cases, r.MRR)
	_, _ = fmt.Fprintf(w, "  latency: median %.2f ms  p95 %.2f ms\n",
		r.MedianLatencyMS, r.P95LatencyMS)
	_, _ = fmt.Fprintf(w, "  negative controls: %d cases  false_fire: %.3f (%d/%d)\n",
		r.NegativeControls.Cases, r.NegativeControls.FalseFireRate,
		r.NegativeControls.FalseFires, r.NegativeControls.Cases)
	for _, f := range r.Failures {
		_, _ = fmt.Fprintf(w, "  failure: %s\n", f)
	}
}

func runSurfaceBenchEnv(surface string, seed int64, repoFiles map[string][]string, run func(*surfaceBenchEnv) (ranks []int, latencies []float64, neg experienceNegativeMetric, failures []string, err error)) (surfaceBenchReport, error) {
	root, cleanup, err := experienceBenchTempDir()
	if err != nil {
		return surfaceBenchReport{}, err
	}
	defer cleanup()

	claudeRoot := filepath.Join(root, "claude")
	indexDir := filepath.Join(root, "index")
	wsRoot := filepath.Join(root, "ws")
	for _, dir := range []string{claudeRoot, indexDir, wsRoot} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return surfaceBenchReport{}, err
		}
	}

	restoreEnv := isolateBenchEnv(root, claudeRoot, indexDir)
	defer restoreEnv()
	restoreEmbed := pushTempEnv(map[string]string{
		"DEJA_EMBED":     "off",
		"DEJA_EMBED_URL": "http://127.0.0.1:1",
	})
	defer restoreEmbed()

	repos := make(map[string]string, len(repoFiles))
	repoNames := make([]string, 0, len(repoFiles))
	for name := range repoFiles {
		repoNames = append(repoNames, name)
	}
	slices.Sort(repoNames)
	for _, name := range repoNames {
		p, err := initColdRepoDir(wsRoot, name, repoFiles[name])
		if err != nil {
			return surfaceBenchReport{}, err
		}
		repos[name] = p
	}

	rootJSONBytes, err := json.Marshal(root)
	if err != nil {
		return surfaceBenchReport{}, err
	}
	canonRootPattern := strings.Trim(string(rootJSONBytes), `"`)
	rng := newBenchExpRNG(seed)
	hasher := sha256.New()
	baseTime := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC).Add(-time.Duration(rng.intn(72)) * time.Hour)

	env := &surfaceBenchEnv{
		surface:  surface,
		indexDir: indexDir,
		repos:    repos,
		baseTime: baseTime,
		rng:      rng,
		addSession: func(repoKey, tag string, msgs []expFixtureMsg) (string, error) {
			sid := fmt.Sprintf("bench-%s-%s-%08x", surface, tag, rng.uint32())
			if err := writeExpClaudeSession(hasher, canonRootPattern, claudeRoot, repos[repoKey], sid, msgs); err != nil {
				return "", err
			}
			return sid, nil
		},
	}

	ranks, latencies, neg, failures, err := run(env)
	if err != nil {
		return surfaceBenchReport{}, err
	}
	report := surfaceBenchReport{
		Surface:          surface,
		CorpusHash:       hex.EncodeToString(hasher.Sum(nil)),
		Seed:             seed,
		NegativeControls: neg,
		Failures:         failures,
	}
	finalizeSurfaceReport(&report, ranks, latencies)
	return report, nil
}

func finalizeSurfaceReport(r *surfaceBenchReport, ranks []int, latencies []float64) {
	r.Cases = len(ranks)
	var mrrSum float64
	for _, rank := range ranks {
		if rank == 1 {
			r.HitsAt1++
		}
		if rank > 0 {
			mrrSum += 1.0 / float64(rank)
		}
	}
	if r.Cases > 0 {
		r.HitAt1Rate = float64(r.HitsAt1) / float64(r.Cases)
		r.MRR = mrrSum / float64(r.Cases)
	}
	if r.NegativeControls.Cases > 0 {
		r.NegativeControls.FalseFireRate = float64(r.NegativeControls.FalseFires) / float64(r.NegativeControls.Cases)
	}
	r.MedianLatencyMS, r.P95LatencyMS = expLatencyStats(latencies)
}

func evaluateRanks[T any](items []T, match func(T) bool) int {
	for i, item := range items {
		if match(item) {
			return i + 1
		}
	}
	return 0
}

func bashTurn(t0 time.Time, id, cmd string, isErr bool, out string) []expFixtureMsg {
	return []expFixtureMsg{
		{
			Role:      "assistant",
			Timestamp: t0,
			ToolUses: []expFixtureToolUse{
				{ID: id, Name: "Bash", Input: map[string]any{"command": cmd}},
			},
		},
		{
			Role:      "user",
			Timestamp: t0.Add(time.Minute),
			Results: []expFixtureToolResult{
				{ToolUseID: id, IsError: isErr, Content: out},
			},
		},
	}
}

func surfaceRepoFiles() map[string][]string {
	return map[string][]string{
		"payments-api": {
			"go.mod",
			"internal/ledger/reconcile.go",
			"internal/ledger/settlement.go",
			"pkg/gateway/webhook.go",
			"pkg/gateway/idempotency.go",
			"internal/legacy/reconcile.go",
			"internal/never_touched_alpha.go",
			"pkg/unseen_beta.go",
		},
		"worker-queue": {
			"go.mod",
			"pkg/queue/retry.go",
			"pkg/queue/backoff.go",
			"internal/deadletter/drain.go",
			"cmd/phantom_gamma.go",
			"docs/nonexistent_delta.md",
		},
		"cli-portal": {
			"go.mod",
			"cmd/portal/serve.go",
			"internal/auth/token.go",
			"internal/config/flags.go",
			"scripts/absent_epsilon.sh",
		},
	}
}

func measureBlameBench(seed int64) (surfaceBenchReport, error) {
	return runSurfaceBenchEnv("blame", seed, surfaceRepoFiles(), func(env *surfaceBenchEnv) ([]int, []float64, experienceNegativeMetric, []string, error) {
		type blameCase struct {
			repo    string
			relPath string
			wantSID string
		}
		cases := []blameCase{
			{repo: "payments-api", relPath: "internal/ledger/reconcile.go"},
			{repo: "payments-api", relPath: "internal/ledger/settlement.go"},
			{repo: "payments-api", relPath: "pkg/gateway/webhook.go"},
			{repo: "payments-api", relPath: "pkg/gateway/idempotency.go"},
			{repo: "worker-queue", relPath: "pkg/queue/retry.go"},
			{repo: "worker-queue", relPath: "pkg/queue/backoff.go"},
			{repo: "worker-queue", relPath: "internal/deadletter/drain.go"},
			{repo: "cli-portal", relPath: "cmd/portal/serve.go"},
			{repo: "cli-portal", relPath: "internal/auth/token.go"},
			{repo: "cli-portal", relPath: "internal/config/flags.go"},
		}
		for i := range cases {
			c := &cases[i]
			repoDir := env.repos[c.repo]
			absFile := filepath.Join(repoDir, c.relPath)
			tEdit := env.baseTime.Add(time.Duration(i*2) * time.Hour)
			sid, err := env.addSession(c.repo, fmt.Sprintf("edit-%02d", i), []expFixtureMsg{
				{Role: "user", Timestamp: tEdit, Text: fmt.Sprintf("update %s logic", c.relPath)},
				{Role: "assistant", Timestamp: tEdit.Add(time.Minute), ToolUses: []expFixtureToolUse{
					{ID: fmt.Sprintf("ed%d", i), Name: "Edit", Input: map[string]any{
						"file_path":  absFile,
						"old_string": "// placeholder",
						"new_string": "// updated",
					}},
				}},
				{Role: "user", Timestamp: tEdit.Add(2 * time.Minute), Results: []expFixtureToolResult{
					{ToolUseID: fmt.Sprintf("ed%d", i), Content: "ok"},
				}},
			})
			if err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
			c.wantSID = sid

			// Distractor runs later, only reads/mentions the file or basename without editing.
			tDist := env.baseTime.Add(time.Duration(48+i) * time.Hour)
			base := filepath.Base(c.relPath)
			if _, err := env.addSession(c.repo, fmt.Sprintf("dist-%02d", i), []expFixtureMsg{
				{Role: "user", Timestamp: tDist, Text: fmt.Sprintf("check status of %s before deploy", base)},
				{Role: "assistant", Timestamp: tDist.Add(time.Minute), ToolUses: []expFixtureToolUse{
					{ID: fmt.Sprintf("rd%d", i), Name: "Read", Input: map[string]any{"file_path": absFile}},
				}},
				{Role: "user", Timestamp: tDist.Add(2 * time.Minute), Results: []expFixtureToolResult{
					{ToolUseID: fmt.Sprintf("rd%d", i), Content: "// file contents"},
				}},
			}); err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
		}

		if err := index.Ensure(env.indexDir, "", true, io.Discard); err != nil {
			return nil, nil, experienceNegativeMetric{}, nil, err
		}

		queryBlame := func(repoKey, relPath string) ([]search.BlameHit, time.Duration, error) {
			repoDir := env.repos[repoKey]
			start := time.Now()
			target, err := search.ResolveBlamePathIn(repoDir, relPath)
			if err != nil {
				return nil, 0, err
			}
			scope := blameScope(repoDir, target, "", false)
			hits, _, _, err := findBlameHits(env.indexDir, target, search.BlameOptions{All: true}, policy.ActivationSearch, io.Discard)
			if err != nil {
				return nil, 0, err
			}
			filtered := search.CapBlame(app.FilterBlameByScope(hits, scope).Filtered, search.BlameOptions{})
			return filtered, time.Since(start), nil
		}

		ranks := make([]int, 0, len(cases))
		latencies := make([]float64, 0, len(cases))
		var failures []string
		for _, c := range cases {
			hits, elapsed, err := queryBlame(c.repo, c.relPath)
			if err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
			latencies = append(latencies, float64(elapsed.Microseconds())/1000.0)
			rank := evaluateRanks(hits, func(h search.BlameHit) bool {
				return h.Session.ID == c.wantSID
			})
			ranks = append(ranks, rank)
			if rank != 1 {
				topID := "<none>"
				if len(hits) > 0 {
					topID = hits[0].Session.ID
				}
				failures = append(failures, fmt.Sprintf("blame %s:%s rank=%d top=%s want=%s", c.repo, c.relPath, rank, topID, c.wantSID))
			}
		}

		negatives := []struct{ repo, relPath string }{
			{repo: "payments-api", relPath: "internal/never_touched_alpha.go"},
			{repo: "payments-api", relPath: "pkg/unseen_beta.go"},
			{repo: "worker-queue", relPath: "cmd/phantom_gamma.go"},
			{repo: "worker-queue", relPath: "docs/nonexistent_delta.md"},
			{repo: "cli-portal", relPath: "scripts/absent_epsilon.sh"},
		}
		neg := experienceNegativeMetric{Cases: len(negatives)}
		for _, n := range negatives {
			hits, _, err := queryBlame(n.repo, n.relPath)
			if err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
			if len(hits) > 0 {
				neg.FalseFires++
				failures = append(failures, fmt.Sprintf("blame negative %s:%s returned %d hits", n.repo, n.relPath, len(hits)))
			}
		}
		return ranks, latencies, neg, failures, nil
	})
}

func measureHowBench(seed int64) (surfaceBenchReport, error) {
	return runSurfaceBenchEnv("how", seed, surfaceRepoFiles(), func(env *surfaceBenchEnv) ([]int, []float64, experienceNegativeMetric, []string, error) {
		type howCase struct {
			repo       string
			terms      []string
			wantCmd    string
			distractor string
		}
		cases := []howCase{
			{repo: "payments-api", terms: []string{"ledger"}, wantCmd: "go test -race ./internal/ledger/...", distractor: "go vet ./internal/ledger/..."},
			{repo: "payments-api", terms: []string{"settlement"}, wantCmd: "go test -race ./internal/settlement/...", distractor: "go run ./cmd/settlement-audit --dry-run"},
			{repo: "payments-api", terms: []string{"webhook"}, wantCmd: "pytest tests/test_webhook_signature.py -q", distractor: "pytest tests/test_webhook_legacy.py"},
			{repo: "payments-api", terms: []string{"idempotency"}, wantCmd: "psql -f migrations/004_idempotency.sql", distractor: "psql -c 'select count(*) from idempotency_keys'"},
			{repo: "worker-queue", terms: []string{"retry"}, wantCmd: "cargo test --package retry_engine --lib", distractor: "cargo check --package retry_engine"},
			{repo: "worker-queue", terms: []string{"backoff"}, wantCmd: "go test -race ./pkg/backoff/...", distractor: "go build -o bin/backoff ./pkg/backoff"},
			{repo: "worker-queue", terms: []string{"deadletter"}, wantCmd: "make deadletter-replay BATCH=100", distractor: "make --dry-run deadletter-check"},
			{repo: "cli-portal", terms: []string{"portal"}, wantCmd: "npm run build:portal -- --production", distractor: "npm test -- portal_smoke"},
			{repo: "cli-portal", terms: []string{"token"}, wantCmd: "uv run pytest tests/auth/test_token_ttl.py", distractor: "python3 -m unittest tests.auth.test_token_old"},
			{repo: "cli-portal", terms: []string{"flags"}, wantCmd: "go generate ./internal/config/flags.go", distractor: "golangci-lint run ./internal/config/flags.go"},
		}

		for i, c := range cases {
			for s := range 2 {
				tRun := env.baseTime.Add(time.Duration(i*3+s) * time.Hour)
				msgs := []expFixtureMsg{{Role: "user", Timestamp: tRun, Text: fmt.Sprintf("run %s workflow", c.terms[0])}}
				msgs = append(msgs, bashTurn(tRun.Add(time.Minute), fmt.Sprintf("h%d-%d", i, s), c.wantCmd, false, "ok")...)
				if _, err := env.addSession(c.repo, fmt.Sprintf("pos-%02d-%d", i, s), msgs); err != nil {
					return nil, nil, experienceNegativeMetric{}, nil, err
				}
			}

			// Single newer session distractor so recency alone loses to recurring usage & direct match.
			tDist := env.baseTime.Add(time.Duration(72+i) * time.Hour)
			msgs := []expFixtureMsg{{Role: "user", Timestamp: tDist, Text: fmt.Sprintf("one-off %s probe", c.terms[0])}}
			msgs = append(msgs, bashTurn(tDist.Add(time.Minute), fmt.Sprintf("hd%d", i), c.distractor, true, "exit status 1")...)
			if _, err := env.addSession(c.repo, fmt.Sprintf("dist-%02d", i), msgs); err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
		}

		if err := index.Ensure(env.indexDir, "", true, io.Discard); err != nil {
			return nil, nil, experienceNegativeMetric{}, nil, err
		}

		queryHow := func(repoKey string, terms []string) ([]howEntry, time.Duration, error) {
			start := time.Now()
			scope, err := resolveQueryScope(QueryScopeInput{
				IndexDir:   env.indexDir,
				CWD:        env.repos[repoKey],
				Activation: policy.ActivationSearch,
			})
			if err != nil {
				return nil, 0, err
			}
			entries, _, _, _, err := howEntriesWithFallback(env.indexDir, terms, scope.Projects, true, policy.ActivationSearch)
			if err != nil {
				return nil, 0, err
			}
			return entries, time.Since(start), nil
		}

		ranks := make([]int, 0, len(cases))
		latencies := make([]float64, 0, len(cases))
		var failures []string
		for _, c := range cases {
			entries, elapsed, err := queryHow(c.repo, c.terms)
			if err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
			latencies = append(latencies, float64(elapsed.Microseconds())/1000.0)
			if len(entries) < 2 {
				failures = append(failures, fmt.Sprintf("how %v returned %d entries (<2; distractor not ranked)", c.terms, len(entries)))
			}
			rank := evaluateRanks(entries, func(e howEntry) bool {
				return index.BareCommand(e.Command) == c.wantCmd
			})
			ranks = append(ranks, rank)
			if rank != 1 {
				topCmd := "<none>"
				if len(entries) > 0 {
					topCmd = entries[0].Command
				}
				failures = append(failures, fmt.Sprintf("how %v rank=%d top=%q want=%q", c.terms, rank, topCmd, c.wantCmd))
			}
		}

		negTerms := []struct {
			repo  string
			terms []string
		}{
			{repo: "payments-api", terms: []string{"terraform"}},
			{repo: "payments-api", terms: []string{"kubectl"}},
			{repo: "worker-queue", terms: []string{"bazel"}},
			{repo: "worker-queue", terms: []string{"helm"}},
			{repo: "cli-portal", terms: []string{"latexmk"}},
		}
		neg := experienceNegativeMetric{Cases: len(negTerms)}
		for _, n := range negTerms {
			entries, _, err := queryHow(n.repo, n.terms)
			if err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
			if len(entries) > 0 {
				neg.FalseFires++
				failures = append(failures, fmt.Sprintf("how negative %v returned %d entries (%q)", n.terms, len(entries), entries[0].Command))
			}
		}
		return ranks, latencies, neg, failures, nil
	})
}

func measureFixBench(seed int64) (surfaceBenchReport, error) {
	return runSurfaceBenchEnv("fix", seed, surfaceRepoFiles(), func(env *surfaceBenchEnv) ([]int, []float64, experienceNegativeMetric, []string, error) {
		type fixCase struct {
			repo       string
			failedCmd  string
			errLine    string
			wantCmd    string
			distractor string
		}
		cases := []fixCase{
			{
				repo:       "payments-api",
				failedCmd:  "go generate ./...",
				errLine:    "zsh:1: command not found: sqlc_gen_alpha",
				wantCmd:    "go install ./cmd/sqlc_gen_alpha",
				distractor: "make clean",
			},
			{
				repo:       "payments-api",
				failedCmd:  "psql -f migrations/009_ledger_lock.sql",
				errLine:    "ERROR: relation \"ledger_entries_v2\" does not exist",
				wantCmd:    "psql -v target=ledger_entries_v2 -f migrations/008_up.sql",
				distractor: "make clean",
			},
			{
				repo:       "payments-api",
				failedCmd:  "pytest tests/ledger",
				errLine:    "ModuleNotFoundError: No module named 'ledger_codec'",
				wantCmd:    "pip install -e ./packages/ledger_codec",
				distractor: "npm cache verify",
			},
			{
				repo:       "payments-api",
				failedCmd:  "psql -h 203.0.113.12 -c 'select 1'",
				errLine:    "Error: access denied for user 'app_migrator'@'203.0.113.12'",
				wantCmd:    "psql -f scripts/grant_app_migrator.sql",
				distractor: "cargo clean",
			},
			{
				repo:       "worker-queue",
				failedCmd:  "go run ./cmd/worker",
				errLine:    "dial tcp 203.0.113.20:6379: connect: connection refused",
				wantCmd:    "docker compose up -d redis",
				distractor: "yarn cache clean",
			},
			{
				repo:       "worker-queue",
				failedCmd:  "cargo build --locked",
				errLine:    "listen tcp 203.0.113.21:8091: bind: address already in use",
				wantCmd:    "systemctl restart worker_queue_8091",
				distractor: "mvn validate",
			},
			{
				repo:       "worker-queue",
				failedCmd:  "go build ./...",
				errLine:    "go: go.mod file not found in current directory or any parent directory",
				wantCmd:    "go mod init example.invalid/worker-queue",
				distractor: "gradle help",
			},
			{
				repo:       "cli-portal",
				failedCmd:  "npm start",
				errLine:    "Error: Cannot find module './dist/portal_schema.json'",
				wantCmd:    "npm run build:portal_schema",
				distractor: "dotnet --info",
			},
			{
				repo:       "cli-portal",
				failedCmd:  "pytest tests/portal",
				errLine:    "sqlite3.OperationalError: no such table: portal_sessions",
				wantCmd:    "python3 -m alembic upgrade head",
				distractor: "zig version",
			},
			{
				repo:       "cli-portal",
				failedCmd:  "make release-bundle",
				errLine:    "zsh:1: command not found: proto_pack_beta",
				wantCmd:    "cargo install --locked proto_pack_beta",
				distractor: "rustc --version",
			},
		}

		for i, c := range cases {
			for s := range 2 {
				tRun := env.baseTime.Add(time.Duration(i*3+s) * time.Hour)
				msgs := []expFixtureMsg{{Role: "user", Timestamp: tRun, Text: "resolve tool failure"}}
				msgs = append(msgs, bashTurn(tRun.Add(time.Minute), fmt.Sprintf("fe%d-%d", i, s), c.failedCmd, true, c.errLine)...)
				msgs = append(msgs, bashTurn(tRun.Add(3*time.Minute), fmt.Sprintf("fr%d-%d", i, s), c.wantCmd, false, "ok")...)
				if _, err := env.addSession(c.repo, fmt.Sprintf("pos-%02d-%d", i, s), msgs); err != nil {
					return nil, nil, experienceNegativeMetric{}, nil, err
				}
			}

			// Single newer session distractor shares no remedy terms and lacks multi-session confirmation.
			tDist := env.baseTime.Add(time.Duration(96+i) * time.Hour)
			msgs := []expFixtureMsg{{Role: "user", Timestamp: tDist, Text: "investigate error"}}
			msgs = append(msgs, bashTurn(tDist.Add(time.Minute), fmt.Sprintf("fde%d", i), c.failedCmd, true, c.errLine)...)
			msgs = append(msgs, bashTurn(tDist.Add(3*time.Minute), fmt.Sprintf("fdr%d", i), c.distractor, false, "ok")...)
			if _, err := env.addSession(c.repo, fmt.Sprintf("dist-%02d", i), msgs); err != nil {
				return nil, nil, experienceNegativeMetric{}, nil, err
			}
		}

		// Viewer-only and irreversible-only errors repeated across 2 sessions must still be filtered out.
		viewerNegs := []struct {
			repo      string
			failedCmd string
			errLine   string
			cmd       string
		}{
			{repo: "payments-api", failedCmd: "npm run build", errLine: "Error: Cannot find module './dist/viewer_only_alpha.json'", cmd: "git diff ./dist/viewer_only_alpha.json"},
			{repo: "worker-queue", failedCmd: "pytest tests/worker", errLine: "ImportError: cannot import name 'viewer_only_beta' from 'worker_queue'", cmd: "git status"},
		}
		irrevNegs := []struct {
			repo      string
			failedCmd string
			errLine   string
			cmd       string
		}{
			{repo: "payments-api", failedCmd: "npm run build", errLine: "Error: Cannot find module './dist/irrev_only_alpha.json'", cmd: "git reset --hard HEAD~1"},
			{repo: "cli-portal", failedCmd: "git fetch origin", errLine: "fatal: repository 'https://example.invalid/irrev_only_beta.git' not found", cmd: "git push --force origin irrev_only_beta"},
		}
		for i, vn := range viewerNegs {
			for s := range 2 {
				tRun := env.baseTime.Add(time.Duration(140+i*2+s) * time.Hour)
				msgs := []expFixtureMsg{{Role: "user", Timestamp: tRun, Text: "inspect viewer failure"}}
				msgs = append(msgs, bashTurn(tRun.Add(time.Minute), fmt.Sprintf("vne%d-%d", i, s), vn.failedCmd, true, vn.errLine)...)
				msgs = append(msgs, bashTurn(tRun.Add(3*time.Minute), fmt.Sprintf("vnr%d-%d", i, s), vn.cmd, false, "ok")...)
				if _, err := env.addSession(vn.repo, fmt.Sprintf("neg-view-%d-%d", i, s), msgs); err != nil {
					return nil, nil, experienceNegativeMetric{}, nil, err
				}
			}
		}
		for i, in := range irrevNegs {
			for s := range 2 {
				tRun := env.baseTime.Add(time.Duration(160+i*2+s) * time.Hour)
				msgs := []expFixtureMsg{{Role: "user", Timestamp: tRun, Text: "inspect destructive retry"}}
				msgs = append(msgs, bashTurn(tRun.Add(time.Minute), fmt.Sprintf("ine%d-%d", i, s), in.failedCmd, true, in.errLine)...)
				msgs = append(msgs, bashTurn(tRun.Add(3*time.Minute), fmt.Sprintf("inr%d-%d", i, s), in.cmd, false, "ok")...)
				if _, err := env.addSession(in.repo, fmt.Sprintf("neg-irrev-%d-%d", i, s), msgs); err != nil {
					return nil, nil, experienceNegativeMetric{}, nil, err
				}
			}
		}

		if err := index.Ensure(env.indexDir, "", true, io.Discard); err != nil {
			return nil, nil, experienceNegativeMetric{}, nil, err
		}

		queryFix := func(errLine string) ([]index.FixPair, time.Duration) {
			start := time.Now()
			pairs := index.FixesFor(env.indexDir, errLine, 5, nil)
			return pairs, time.Since(start)
		}

		ranks := make([]int, 0, len(cases))
		latencies := make([]float64, 0, len(cases))
		var failures []string
		for _, c := range cases {
			pairs, elapsed := queryFix(c.errLine)
			latencies = append(latencies, float64(elapsed.Microseconds())/1000.0)
			rank := evaluateRanks(pairs, func(p index.FixPair) bool {
				return index.BareCommand(p.Command) == c.wantCmd
			})
			ranks = append(ranks, rank)
			if rank != 1 {
				topCmd := "<none>"
				if len(pairs) > 0 {
					topCmd = pairs[0].Command
				}
				failures = append(failures, fmt.Sprintf("fix %q rank=%d top=%q want=%q", c.errLine, rank, topCmd, c.wantCmd))
			}
		}

		negErrors := []string{
			viewerNegs[0].errLine,
			viewerNegs[1].errLine,
			irrevNegs[0].errLine,
			irrevNegs[1].errLine,
			"zsh:1: command not found: phantom_unseen_tool_alpha",
			"fatal: repository 'https://example.invalid/never_seen_beta.git' not found",
		}
		neg := experienceNegativeMetric{Cases: len(negErrors)}
		for _, errLine := range negErrors {
			pairs, _ := queryFix(errLine)
			if len(pairs) > 0 {
				neg.FalseFires++
				failures = append(failures, fmt.Sprintf("fix negative %q returned %d pairs (%q)", errLine, len(pairs), pairs[0].Command))
			}
		}
		return ranks, latencies, neg, failures, nil
	})
}
