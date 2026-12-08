package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestStructuralRepoCandidateAndStandingCorrectionFiltering(t *testing.T) {
	noisy := []string{
		"Implemented retry backoff and rebuilt the local binary after green tests.",
		"PR #418 (alice) fixed 12 flaky shards across staging clusters and updated metrics.",
		"Before: p95 420ms -> After: p95 85ms across all integration suites.",
		"Added 4 unit tests, ran gofmt and linter, 0 errors remaining.",
		"Реализован новый модуль, локальный бинарник пересобран, все проверки зеленые.",
		"Добавил три теста, прогнал линтер, 0 ошибок.",
		"Now I will inspect pkg/store/db.go and patch the connection pool.",
		"## Summary | Metric | Before | After |",
		"- Updated handler wiring - Re-ran suite and pushed branch",
		"Fixed in commit abcdef12, pushed branch to origin.",
		"已完成重試機制並重新編譯本地二進位檔，測試全部通過。",
		"単体テストを4件追加してリンターを実行し、エラー0件になった。",
		"이제 pkg/store/db.go를 확인하고 연결 풀을 수정하겠습니다.",
	}
	for _, s := range noisy {
		if usableRepoCandidateLine(s) {
			t.Errorf("usableRepoCandidateLine(%q) = true, want false (ephemeral progress/status recap)", s)
		}
	}

	valid := []string{
		"Never share SQLite connections across goroutines without WAL mode enabled in pkg/store/db.go.",
		"Rate limiter state must use atomic Lua scripts in internal/ratelimit/redis.go to prevent race conditions.",
		"When CGO_ENABLED=0 is set, sqlite driver initialization fails unless pure-Go modernc driver is imported.",
		"Все записи в index.db должны проходить через WAL write-lock, иначе параллельные воркеры ловят SQLITE_BUSY.",
		"絕對不要在沒有啟用 WAL 模式的情況下跨 goroutine 共享 pkg/store/db.go 的連線。",
		"分散キャッシングでは必ずロック順序を固定しないと pkg/cache/shard.go でデッドロックが発生する。",
		"프로덕션 DB 마이그레이션은 반드시 pkg/store/db.go 락 검증 후에만 실행해야 한다。",
	}
	for _, s := range valid {
		if !usableRepoCandidateLine(s) {
			t.Errorf("usableRepoCandidateLine(%q) = false, want true (concrete technical invariant)", s)
		}
	}

	situational := []string{
		"ok, hold off on quoting everything for now",
		"sounds good, let's proceed step by step",
		"ок, пока давай без миграций на этом шаге",
		"好的，这一步先不要执行数据库迁移",
		"今はテストをスキップして次に進みましょう",
	}
	for _, s := range situational {
		if isStandingCorrection(s) {
			t.Errorf("isStandingCorrection(%q) = true, want false (situational chat)", s)
		}
	}

	standing := []string{
		"never commit generated protobuf fixtures in api/gen/",
		"не запускай миграции напрямую в prod без staging проверки",
		"always pass --race when running package storage tests in pkg/store/db_test.go",
		"绝对不要提交 api/gen/ 下自动生成的 protobuf 代码",
		"本番環境でマイグレーションを直接実行しないでください",
		"스테이징 검증 없이 프로덕션 마이그레이션을 절대 실행하지 마세요",
	}
	for _, s := range standing {
		if !isStandingCorrection(s) {
			t.Errorf("isStandingCorrection(%q) = false, want true (standing engineering constraint)", s)
		}
	}
}

func TestEnrichRepoCandidateDoesNotInflateSessionCountFromHubFile(t *testing.T) {
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	root := filepath.Join(base, "alex", "hubsvc")
	repoGit(t, base, "init", "-q", root)

	hubFile := filepath.Join(root, "internal", "shared", "hub.go")
	if err := os.MkdirAll(filepath.Dir(hubFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hubFile, []byte("package shared\nfunc Hub() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repoGit(t, root, "add", "internal/shared/hub.go")
	repoGit(t, root, "commit", "-qm", "init hub")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), root)
	cwdJSON := testJSONQuote(t, root)
	hubJSON := testJSONQuote(t, hubFile)
	writeEdit := func(sid, ts, text string) {
		lines := []string{
			`{"type":"user","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"` + ts + `","message":{"role":"user","content":"update hub"}}`,
			`{"type":"assistant","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":` + hubJSON + `,"old_string":"func Hub() {}","new_string":"func Hub() {}"}}]}}`,
			`{"type":"user","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"` + ts + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"e1","content":"ok"}]}}`,
			`{"type":"assistant","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}`,
		}
		writeClaudeFixture(t, filepath.Join(folder, sid+".jsonl"), sid, lines)
	}
	writeEdit("s-dec", "2026-08-01T10:00:00Z", "Reverted optimistic lock in internal/shared/hub.go because nested retries deadlocked.")
	for i, sid := range []string{"s-noise1", "s-noise2", "s-noise3", "s-noise4"} {
		writeEdit(sid, "2026-08-0"+string(rune('2'+i))+"T10:00:00Z", "Added logging statement.")
	}

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	cands := []repoCandidate{{
		Kind:     "decision",
		Text:     "Reverted optimistic lock in internal/shared/hub.go because nested retries deadlocked.",
		Files:    []string{"internal/shared/hub.go"},
		Sessions: 1,
		tier:     0,
	}}
	enrichRepoCandidateFilesAndCommits(dir, root, cands)
	if cands[0].Sessions != 1 {
		t.Fatalf("cands[0].Sessions inflated from 1 to %d via hubFile fileSessions", cands[0].Sessions)
	}
}

// A bare word is not a flag: `repo candidates extra` used to be refused as
// unknown flag "extra" (#6427); the flag refusal with its near miss is kept
// for tokens starting with a dash.
func TestRepoCandidatesNamesAPositionalArgumentAnArgument(t *testing.T) {
	for _, tc := range []struct{ arg, want string }{
		{"extra", `repo candidates: unexpected argument "extra" — ` + "`deja repo candidates --help` lists its flags"},
		{"--bogus", `repo candidates: unknown flag "--bogus" — ` + "`deja repo --help` lists its flags"},
	} {
		err := runRepoCandidates(t.TempDir(), io.Discard, []string{tc.arg})
		if err == nil || err.Error() != tc.want {
			t.Errorf("runRepoCandidates(%q) = %v, want %q", tc.arg, err, tc.want)
		}
	}
}
