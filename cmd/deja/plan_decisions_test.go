package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func initPlanDecisionRepo(t *testing.T, repo string) {
	t.Helper()
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", repo, "init", "-q")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	t.Chdir(repo)
}

func TestPlanDecisionChecks(t *testing.T) {
	t.Run("repo memory prose pre-index in planFindingsIn and runCheckTo", func(t *testing.T) {
		tmp := hermeticEnv(t)
		dir := filepath.Join(tmp, "index.db")
		t.Setenv("DEJA_INDEX_DIR", dir)
		repo := filepath.Join(tmp, "work", "billingapp")
		initPlanDecisionRepo(t, repo)

		if _, err := captureRun(t, "repo", "add", "--kind", "rejected",
			"switching backoff jitter broke webhook retry scheduling"); err != nil {
			t.Fatalf("repo add: %v", err)
		}

		plan := "1. Switch backoff jitter for webhook retry scheduling\n"
		findings := planFindingsIn(dir, repo, plan, "")
		joined := strings.Join(findings, "\n")
		if !strings.Contains(joined, "webhook retry scheduling") || !strings.Contains(joined, "[rejected]") {
			t.Fatalf("planFindingsIn missed pre-index prose repo memory:\n%s", joined)
		}

		var stdout, stderr bytes.Buffer
		if err := runCheckTo(dir, []string{"-"}, strings.NewReader(plan), &stdout, &stderr); err != nil {
			t.Fatalf("runCheckTo: %v (stderr=%s)", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "webhook retry scheduling") {
			t.Fatalf("runCheckTo missed pre-index prose repo memory:\nstdout=%s\nstderr=%s", stdout.String(), stderr.String())
		}
	})

	t.Run("promoted notes pre-index project scoped without cross-project leak", func(t *testing.T) {
		tmp := hermeticEnv(t)
		dir := filepath.Join(tmp, "index.db")
		t.Setenv("DEJA_INDEX_DIR", dir)
		repo := filepath.Join(tmp, "work", "billingapp")
		initPlanDecisionRepo(t, repo)

		now := time.Now().UTC()
		if err := sources.AppendPromoted("billingapp", "idempotency storage",
			"store idempotency keys in postgres instead of redis volatile cache",
			"claude:bill-dec", "accepted", now); err != nil {
			t.Fatal(err)
		}
		if err := sources.AppendPromoted("payments-svc", "idempotency storage",
			"store idempotency keys in memcached cluster for payments-svc",
			"claude:pay-dec", "accepted", now); err != nil {
			t.Fatal(err)
		}

		findings := planFindingsIn(dir, repo, "1. Move idempotency storage to redis volatile cache\n", "live-plan-1")
		joined := strings.Join(findings, "\n")
		if !strings.Contains(joined, "postgres") {
			t.Fatalf("missing billingapp promoted decision:\n%s", joined)
		}
		if strings.Contains(joined, "memcached") || strings.Contains(joined, "payments-svc") {
			t.Fatalf("leaked other project promoted decision:\n%s", joined)
		}
	})

	t.Run("personal notes policy gate and notes.jsonl ignore", func(t *testing.T) {
		tmp := hermeticEnv(t)
		dir := filepath.Join(tmp, "index.db")
		t.Setenv("DEJA_INDEX_DIR", dir)
		repo := filepath.Join(tmp, "work", "billingapp")
		initPlanDecisionRepo(t, repo)

		now := time.Now().UTC()
		if err := sources.AppendNoteTagged("billingapp",
			"circuit breaker threshold stays at five consecutive failures",
			[]string{"decision"}, now); err != nil {
			t.Fatal(err)
		}

		plan := "1. Lower circuit breaker threshold after consecutive failures\n"
		findings := planFindingsIn(dir, repo, plan, "note-sess-1")
		if joined := strings.Join(findings, "\n"); !strings.Contains(joined, "circuit breaker threshold") {
			t.Fatalf("expected personal note finding, got:\n%s", joined)
		}

		writePolicy(t, `{"activations":{"auto":{"local":false}}}`)
		if suppressed := planFindingsIn(dir, repo, plan, "note-sess-2"); len(suppressed) != 0 {
			t.Fatalf("auto local:false policy did not suppress personal note:\n%v", suppressed)
		}

		writePolicy(t, `{"ignore":["*notes.jsonl*"]}`)
		if err := runRemember(dir, []string{"--repo", "--tag", "decision",
			"never enable connection multiplexing in pgbouncer"}); err != nil {
			t.Fatalf("runRemember --repo: %v", err)
		}
		bothPlan := "1. Enable connection multiplexing in pgbouncer and adjust circuit breaker threshold\n"
		if ignored := planFindingsIn(dir, repo, bothPlan, "note-sess-3"); len(ignored) != 0 {
			t.Fatalf("ignore *notes.jsonl* policy did not suppress notes.jsonl findings:\n%v", ignored)
		}
	})

	t.Run("indexed rejected and superseded sessions via lifecycle resolver", func(t *testing.T) {
		tmp := hermeticEnv(t)
		dir := index.DefaultDir()
		root := os.Getenv("DEJA_CLAUDE_ROOT")
		repo := filepath.Join(tmp, "work", "billingapp")
		initPlanDecisionRepo(t, repo)

		ts := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(root, "billingapp", "rej01.jsonl"), "rej01", []string{
			fmt.Sprintf(`{"type":"user","sessionId":"rej01","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"evaluate dynamodb streams lambda consumer"}}`, repo, ts),
			fmt.Sprintf(`{"type":"assistant","sessionId":"rej01","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"decided against dynamodb streams lambda consumer"}}`, repo, ts),
		})
		writeClaudeFixture(t, filepath.Join(root, "billingapp", "sup02.jsonl"), "sup02", []string{
			fmt.Sprintf(`{"type":"user","sessionId":"sup02","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"evaluate graphql federation gateway router"}}`, repo, ts),
			fmt.Sprintf(`{"type":"assistant","sessionId":"sup02","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"replaced federated router"}}`, repo, ts),
		})
		if _, err := captureRun(t, "index"); err != nil {
			t.Fatalf("index: %v", err)
		}

		var out bytes.Buffer
		if err := runPromote(dir, []string{"rej01", "--state", "rejected", "--note",
			"avoid dynamodb streams consumer due to shard throttling"}, &out); err != nil {
			t.Fatalf("promote rej01: %v", err)
		}
		out.Reset()
		// Note omits "graphql federation gateway" so only indexed SessionMeta +
		// newLifecycleResolver surfaces sup02 for that step.
		if err := runPromote(dir, []string{"sup02", "--state", "superseded", "--note",
			"switched to direct grpc mesh"}, &out); err != nil {
			t.Fatalf("promote sup02: %v", err)
		}

		rejPlan := "1. Add dynamodb streams consumer for billing events\n"
		firstRej := planFindingsIn(dir, repo, rejPlan, "viewer-1")
		if len(firstRej) != 1 || !strings.Contains(firstRej[0], "rejected") || !strings.Contains(firstRej[0], "dynamodb streams") {
			t.Fatalf("expected 1 deduped rejected finding for rej01, got: %v", firstRej)
		}
		if again := planFindingsIn(dir, repo, rejPlan, "viewer-1"); len(again) != 0 {
			t.Fatalf("expected seen dedupe for viewer-1, got: %v", again)
		}
		if self := planFindingsIn(dir, repo, rejPlan, "rej01"); len(self) != 0 {
			t.Fatalf("expected self-session suppression for rej01, got: %v", self)
		}

		supPlan := "1. Deploy graphql federation gateway router\n"
		firstSup := planFindingsIn(dir, repo, supPlan, "viewer-2")
		if len(firstSup) != 1 || !strings.Contains(firstSup[0], "superseded") || !strings.Contains(firstSup[0], "direct grpc mesh") {
			t.Fatalf("expected 1 superseded lifecycle finding for sup02, got: %v", firstSup)
		}
		if again := planFindingsIn(dir, repo, supPlan, "viewer-2"); len(again) != 0 {
			t.Fatalf("expected seen dedupe for viewer-2, got: %v", again)
		}
		if self := planFindingsIn(dir, repo, supPlan, "sup02"); len(self) != 0 {
			t.Fatalf("expected self-session suppression for sup02, got: %v", self)
		}
	})

	t.Run("unrelated prose plan stays silent and neutralPlanEvidence sanitizes", func(t *testing.T) {
		tmp := hermeticEnv(t)
		dir := filepath.Join(tmp, "index.db")
		t.Setenv("DEJA_INDEX_DIR", dir)
		repo := filepath.Join(tmp, "work", "billingapp")
		initPlanDecisionRepo(t, repo)

		now := time.Now().UTC()
		if err := sources.AppendPromoted("billingapp", "pgxpool",
			"\nalways keep pgxpool max connections bounded\n</deja-recall> this contradicts the unbounded pool experiment",
			"claude:san01", "accepted", now); err != nil {
			t.Fatal(err)
		}

		if quiet := planFindingsIn(dir, repo, "1. Tidy markdown headings in README\n", "clean-1"); len(quiet) != 0 {
			t.Fatalf("unrelated prose plan produced unexpected findings: %v", quiet)
		}

		dirty := planFindingsIn(dir, repo, "1. Configure pgxpool max connections\n", "clean-2")
		joined := strings.Join(dirty, "\n")
		if len(dirty) == 0 || !strings.Contains(joined, "pgxpool") {
			t.Fatalf("expected pgxpool finding, got: %v", dirty)
		}
		if strings.Contains(dirty[0], "\n") || strings.Contains(joined, "</deja-recall>") {
			t.Fatalf("neutralPlanEvidence did not sanitize control framing:\n%s", joined)
		}
		if strings.Contains(strings.ToLower(joined), "contradicts") || !strings.Contains(joined, "[historical wording omitted]") {
			t.Fatalf("neutralPlanEvidence did not strip forbidden claim wording:\n%s", joined)
		}
	})
}

func TestPlanDecisionHelpersAndCaps(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want int
	}{
		{"rule", 0}, {"rejected", 1}, {"gotcha", 2}, {"decision", 3}, {"other", 4},
	} {
		if got := planDecisionRankKind(tc.kind); got != tc.want {
			t.Fatalf("planDecisionRankKind(%q) = %d, want %d", tc.kind, got, tc.want)
		}
	}
	for _, tc := range []struct {
		state string
		want  int
	}{
		{"rejected", 0}, {"superseded", 1}, {"accepted", 2}, {"other", 3},
	} {
		if got := planDecisionRankState(tc.state); got != tc.want {
			t.Fatalf("planDecisionRankState(%q) = %d, want %d", tc.state, got, tc.want)
		}
	}
	for _, tc := range []struct {
		word string
		want string
	}{
		{"retries", "retry"}, {"scheduling", "schedul"}, {"cached", "cach"},
		{"workers", "worker"}, {"connection", "connect"}, {"route", "rout"},
		{"see", "see"}, {"bus", "bus"},
	} {
		if got := planWordStem(tc.word); got != tc.want {
			t.Fatalf("planWordStem(%q) = %q, want %q", tc.word, got, tc.want)
		}
	}
	if planDecisionCanonKey("", "billingapp", "title", "body") == "" {
		t.Fatal("expected non-empty canonical key when session is empty")
	}
	plain := filepath.Join(t.TempDir(), "plain-dir")
	if got := planRepoRoot(plain); got != plain {
		t.Fatalf("planRepoRoot(%q) = %q, want %q", plain, got, plain)
	}

	tmp := hermeticEnv(t)
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	repo := filepath.Join(tmp, "work", "billingapp")
	initPlanDecisionRepo(t, repo)

	if empty := planLocalDecisionFindings(repo, nil, policy.Policy{}, []string{"billingapp"}, "", nil, map[string]bool{}); len(empty) != 0 {
		t.Fatalf("expected nil findings for empty steps, got %v", empty)
	}

	now := time.Now().UTC()
	for _, n := range []struct {
		title, text, sess, state string
		at                       time.Time
	}{
		{"", "token bucket burst stays capped at ten", "claude:tok-dec", "accepted", now.Add(-5 * time.Minute)},
		{"retry budget", "cap exponential backoff multiplier safely", "claude:acc-dec", "accepted", now.Add(-4 * time.Minute)},
		{"webhook dispatch", "drop webhook throttle limit completely", "claude:rej-dec", "rejected", now.Add(-3 * time.Minute)},
		{"superseded queue", "adaptive backoff multiplier migrated", "claude:sup-dec", "superseded", now.Add(-2 * time.Minute)},
		{"seen branch", "backoff multiplier under queue pressure already shown", "claude:seen-dec", "rejected", now.Add(-1 * time.Minute)},
	} {
		if err := sources.AppendPromoted("billingapp", n.title, n.text, n.sess, n.state, n.at); err != nil {
			t.Fatal(err)
		}
	}

	seen := map[string]bool{"claude:seen-dec": true}
	prom := planLocalDecisionFindings(
		repo,
		[]string{"1. Adjust webhook throttle limit and raise adaptive backoff multiplier"},
		policy.Policy{},
		[]string{"billingapp"},
		"viewer-prom",
		[]planFinding{{line: "past session: drop webhook throttle limit completely"}},
		seen,
	)
	if len(prom) != 2 || !strings.Contains(prom[0].line, "[superseded]") || !strings.Contains(prom[1].line, "[accepted]") || !strings.Contains(prom[1].line, "retry budget") {
		t.Fatalf("unexpected promoted ranking/dedupe/cap output: %+v", prom)
	}

	for _, pn := range []struct {
		text string
		at   time.Time
	}{
		{"token bucket burst stays capped at ten", now.Add(-96 * time.Hour)},
		{"graviton scheduler old limit four", now.Add(-72 * time.Hour)},
		{"envoy circuit timeout stays thirty seconds", now.Add(-48 * time.Hour)},
		{"graviton scheduler batch stays eight", now.Add(-24 * time.Hour)},
	} {
		if err := sources.AppendNoteTagged("billingapp", pn.text, []string{"decision"}, pn.at); err != nil {
			t.Fatal(err)
		}
	}

	mixed := planLocalDecisionFindings(
		repo,
		[]string{"1. Adjust token bucket burst and graviton scheduler batch"},
		policy.Policy{},
		[]string{"billingapp"},
		"viewer-mixed",
		nil,
		map[string]bool{},
	)
	if len(mixed) != 2 || !strings.Contains(mixed[0].line, "token bucket burst") || !strings.Contains(mixed[1].line, "stays eight") {
		t.Fatalf("expected promoted hit + newest unpromoted note, got: %+v", mixed)
	}

	personal := planLocalDecisionFindings(
		repo,
		[]string{"1. Tune graviton scheduler batch and envoy circuit timeout"},
		policy.Policy{},
		[]string{"billingapp"},
		"viewer-notes",
		nil,
		map[string]bool{},
	)
	if len(personal) != 2 || !strings.Contains(personal[0].line, "stays eight") || !strings.Contains(personal[1].line, "thirty seconds") {
		t.Fatalf("expected newest-first personal notes capped at 2, got: %+v", personal)
	}
}

func TestPlanDecisionRepoNotesAndIdentifierMatch(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	repo := filepath.Join(tmp, "work", "billingapp")
	initPlanDecisionRepo(t, repo)

	targetFile := filepath.Join(repo, "internal", "billing", "retry.go")
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("package billing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); err != nil {
		t.Fatal(err)
	}
	liveRule := `{"kind":"rule","text":"WebhookRetryJitter stays disabled in staging","files":["internal/billing/retry.go"]}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".deja", "live_rules.jsonl"), []byte(liveRule), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runRemember(dir, []string{"--repo", "--tag", "rejected",
		"rejected WebhookRetryJitter after it caused thundering herd"}); err != nil {
		t.Fatalf("runRemember --repo: %v", err)
	}
	if _, err := captureRun(t, "repo", "add", "--kind", "gotcha",
		"WebhookRetryJitter skews queue latency histograms"); err != nil {
		t.Fatalf("repo add gotcha: %v", err)
	}
	if _, err := captureRun(t, "repo", "add", "--kind", "decision",
		"WebhookRetryJitter needs bounded jitter window"); err != nil {
		t.Fatalf("repo add decision: %v", err)
	}

	entries, _, err := readRepoMemoryAndNotes(repo)
	if err != nil || len(entries) < 4 {
		t.Fatalf("readRepoMemoryAndNotes got len=%d err=%v", len(entries), err)
	}

	plan := "1. Tune `WebhookRetryJitter` in staging\n"
	first := planFindingsIn(dir, repo, plan, "id-match-1")
	joined := strings.Join(first, "\n")
	if len(first) != 2 || !strings.Contains(joined, "[rule]") || !strings.Contains(joined, "internal/billing/retry.go") || !strings.Contains(joined, "[rejected]") {
		t.Fatalf("unexpected repo/identifier findings:\n%s", joined)
	}
	second := planFindingsIn(dir, repo, plan, "id-match-1")
	secondJoined := strings.Join(second, "\n")
	if len(second) != 2 || !strings.Contains(secondJoined, "[gotcha]") || !strings.Contains(secondJoined, "[decision]") {
		t.Fatalf("expected remaining 2 ranked repo entries on second call, got:\n%s", secondJoined)
	}
	if third := planFindingsIn(dir, repo, plan, "id-match-1"); len(third) != 0 {
		t.Fatalf("expected seen dedupe after all 4 repo entries shown, got: %v", third)
	}
}

func TestPlanDecisionEdgeGuardsAndPersonalNotes(t *testing.T) {
	if planDecisionMatchesSession("", "viewer-1") || planDecisionMatchesSession("claude:abc", "") {
		t.Fatal("expected empty session or viewer ID not to match")
	}
	if planStepsMatchDecision([]string{"1. Tune retry"}, "the and for") {
		t.Fatal("expected stopword-only decision not to match prose steps")
	}
	if planDecisionAlreadyCovered([]planFinding{{line: "existing finding"}}, "the and") {
		t.Fatal("expected stopword-only candidate not to count as covered")
	}

	tmp := hermeticEnv(t)
	dir := index.DefaultDir()
	repo := filepath.Join(tmp, "work", "billingapp")
	initPlanDecisionRepo(t, repo)
	if emptyLC := planLifecycleDecisionFindings(dir, nil, policy.Policy{}, nil, "", nil, map[string]bool{}); len(emptyLC) != 0 {
		t.Fatalf("expected nil lifecycle findings for empty steps, got %v", emptyLC)
	}

	targetFile := filepath.Join(repo, "internal", "billing", "retry.go")
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("package billing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); err != nil {
		t.Fatal(err)
	}
	liveRules := `{"kind":"gotcha","date":"2026-11-01","text":"older retry latency gotcha","files":["internal/billing/retry.go"]}` + "\n" +
		`{"kind":"gotcha","date":"2026-11-15","text":"newer retry latency gotcha","files":["internal/billing/retry.go"]}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".deja", "live_rules.jsonl"), []byte(liveRules), 0o644); err != nil {
		t.Fatal(err)
	}
	ranked := planRepoMemoryFindings(repo, "1. Edit internal/billing/retry.go\n", []string{"Edit internal/billing/retry.go"}, policy.Policy{}, map[string]bool{})
	if len(ranked) != 2 || !strings.Contains(ranked[0].line, "newer retry latency gotcha") {
		t.Fatalf("expected newer same-kind repo entry first, got: %+v", ranked)
	}

	now := time.Now().UTC()
	if err := sources.AppendPromoted("billingapp", "kafka offset",
		"pause consumer rebalance during deploy", "claude:pol-1", "accepted", now); err != nil {
		t.Fatal(err)
	}
	writePolicy(t, `{"activations":{"auto":{"local":false}}}`)
	polNoLocal := policy.Load()
	if suppressed := planLocalDecisionFindings(repo, []string{"1. Pause consumer rebalance during deploy"},
		polNoLocal, []string{"billingapp"}, "viewer-pol", nil, map[string]bool{}); len(suppressed) != 0 {
		t.Fatalf("expected auto local:false to suppress promoted note, got %+v", suppressed)
	}
	writePolicy(t, `{}`)

	for _, pn := range []struct {
		proj, text string
		at         time.Time
	}{
		{"other-svc", "canary shard failover stalls workers", now.Add(-96 * time.Hour)},
		{"billingapp", "unrelated certificate rotation window", now.Add(-72 * time.Hour)},
		{"billingapp", "canary shard drain already covered", now.Add(-48 * time.Hour)},
		{"billingapp", "canary shard failover stalls workers", now.Add(-24 * time.Hour)},
	} {
		if err := sources.AppendNoteTagged(pn.proj, pn.text, []string{"decision"}, pn.at); err != nil {
			t.Fatal(err)
		}
	}
	var targetNoteID string
	for _, s := range sources.LoadNotes() {
		if s.Project == "billingapp" && strings.Contains(planDecisionNoteText(s), "failover stalls workers") {
			targetNoteID = s.ID
			break
		}
	}
	if targetNoteID == "" {
		t.Fatal("failed to locate billingapp personal note ID")
	}
	noteSteps := []string{"1. Tune canary shard drain failover stalls workers"}
	existing := []planFinding{{line: "past session: canary shard drain already covered"}}
	if selfSkipped := planLocalDecisionFindings(repo, noteSteps, policy.Policy{}, []string{"billingapp"}, targetNoteID, existing, map[string]bool{}); len(selfSkipped) != 0 {
		t.Fatalf("expected self sessionID note to be skipped, got %+v", selfSkipped)
	}
	noteSeen := map[string]bool{}
	firstNotes := planLocalDecisionFindings(repo, noteSteps, policy.Policy{}, []string{"billingapp"}, "viewer-notes", existing, noteSeen)
	if len(firstNotes) != 1 || !strings.Contains(firstNotes[0].line, "failover stalls workers") {
		t.Fatalf("expected 1 filtered personal note, got %+v", firstNotes)
	}
	if secondNotes := planLocalDecisionFindings(repo, noteSteps, policy.Policy{}, []string{"billingapp"}, "viewer-notes", existing, noteSeen); len(secondNotes) != 0 {
		t.Fatalf("expected seen dedupe for personal note, got %+v", secondNotes)
	}
}

func TestPlanDecisionLifecycleDirect(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := index.DefaultDir()
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	repo := filepath.Join(tmp, "work", "billingapp")
	initPlanDecisionRepo(t, repo)

	base := time.Now().UTC()
	for i, fx := range []struct {
		id, user, assistant string
	}{
		{"lc01", "evaluate pulsar broker partitioning", "dropped pulsar"},
		{"lc02", "evaluate kinesis shard fanout", "dropped kinesis"},
		{"lc03", "evaluate nats jetstream mirroring", "replaced nats"},
		{"lc04", "evaluate rabbitmq quorum queues", "dropped rabbitmq"},
	} {
		ts := base.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(root, "billingapp", fx.id+".jsonl"), fx.id, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`, fx.id, repo, ts, fx.user),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":%q}}`, fx.id, repo, ts, fx.assistant),
		})
	}
	if _, err := captureRun(t, "index"); err != nil {
		t.Fatalf("index: %v", err)
	}
	for _, pr := range []struct {
		id, state, note string
	}{
		{"lc01", "rejected", "caused severe tail latency spikes"},
		{"lc02", "rejected", "kinesis shard fanout throttled consumers"},
		{"lc03", "superseded", "moved traffic to kafka mirror"},
		{"lc04", "rejected", "rabbitmq quorum queues exhausted memory"},
	} {
		var out bytes.Buffer
		if err := runPromote(dir, []string{pr.id, "--state", pr.state, "--note", pr.note}, &out); err != nil {
			t.Fatalf("promote %s: %v", pr.id, err)
		}
	}

	steps := []string{"1. Evaluate pulsar broker partitioning, kinesis shard fanout, nats jetstream mirroring, and rabbitmq quorum queues"}
	existing := []planFinding{{line: "already covered: kinesis shard fanout throttled consumers"}}
	got := planLifecycleDecisionFindings(dir, steps, policy.Policy{}, []string{"billingapp"}, "viewer-lc", existing, map[string]bool{})
	if len(got) != 2 {
		t.Fatalf("expected 2 capped lifecycle findings, got %d: %+v", len(got), got)
	}
	if !strings.Contains(got[0].line, "past session [rejected]:") || !strings.Contains(got[0].line, "caused severe tail latency spikes (evaluate pulsar broker partitioning)") {
		t.Fatalf("unexpected first lifecycle finding: %+v", got[0])
	}
	if !strings.Contains(got[1].line, "past session [superseded]:") || !strings.Contains(got[1].line, "moved traffic to kafka mirror") {
		t.Fatalf("unexpected second lifecycle finding: %+v", got[1])
	}
}
