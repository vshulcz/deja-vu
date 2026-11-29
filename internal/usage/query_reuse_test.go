package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestWornSessionsForQueryIsolatesTopicsAndKeepsGlobalCounts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")

	RecordServedQueryFromInto(dir, KindRecall, "jwt refresh token rotation", "digest-jwt", "agent-1", 2, 2000, []string{"s-jwt", "s-marathon"}, []string{"api"}, "local-only")
	RecordServedQueryFromInto(dir, KindRecall, "postgres connection pool timeout", "digest-pg", "agent-1", 1, 1000, []string{"s-pg"}, []string{"db"}, "local-only")
	RecordServedQueryFromInto(dir, KindRecall, "fix jwt bug", "digest-jwt-fix", "agent-1", 1, 500, []string{"s-fix-jwt"}, []string{"api"}, "local-only")
	RecordServedQueryFromInto(dir, KindRecall, "build error", "digest-build-err", "agent-1", 1, 500, []string{"s-build-err"}, []string{"api"}, "local-only")
	// Legacy untagged recall must still count globally, never under query-scoped lookup.
	RecordServedSessions(dir, KindRecall, 300, 1, false, 600, []string{"s-legacy"})

	jwtWorn := WornSessionsForQuery(dir, "jwt refresh")
	if jwtWorn["s-jwt"] != 1 || jwtWorn["s-marathon"] != 1 {
		t.Fatalf("jwt worn = %v, want s-jwt=1 and s-marathon=1", jwtWorn)
	}
	if jwtWorn["s-fix-jwt"] != 1 {
		t.Fatalf("jwt worn for 'fix jwt bug' = %d, want 1", jwtWorn["s-fix-jwt"])
	}
	if jwtWorn["s-pg"] != 0 || jwtWorn["s-legacy"] != 0 || jwtWorn["s-build-err"] != 0 {
		t.Fatalf("jwt worn leaked across topics or legacy records: %v", jwtWorn)
	}

	pgWorn := WornSessionsForQuery(dir, "postgres pool")
	if pgWorn["s-pg"] != 1 {
		t.Fatalf("pg worn = %v, want s-pg=1", pgWorn)
	}
	if pgWorn["s-jwt"] != 0 || pgWorn["s-marathon"] != 0 || pgWorn["s-fix-jwt"] != 0 || pgWorn["s-legacy"] != 0 {
		t.Fatalf("pg worn leaked across topics: %v", pgWorn)
	}

	// Task-framing filler alone must not cross-contaminate distinct topics.
	if fixPG := WornSessionsForQuery(dir, "fix postgres bug"); fixPG["s-fix-jwt"] != 0 || fixPG["s-pg"] != 1 {
		t.Fatalf("fix postgres bug worn = %v, want s-fix-jwt=0 and s-pg=1", fixPG)
	}

	// An all-framing query still keeps its framing terms rather than collapsing to nil.
	if buildErr := WornSessionsForQuery(dir, "build error"); buildErr["s-build-err"] != 1 || buildErr["s-jwt"] != 0 {
		t.Fatalf("build error worn = %v, want s-build-err=1 and s-jwt=0", buildErr)
	}

	globalWorn := WornSessions(dir)
	for _, id := range []string{"s-jwt", "s-marathon", "s-pg", "s-fix-jwt", "s-build-err", "s-legacy"} {
		if globalWorn[id] != 1 {
			t.Fatalf("global WornSessions[%q] = %d, want 1", id, globalWorn[id])
		}
	}

	RecordServedQueryFromInto(dir, KindRecall, "jwt refresh", "digest-jwt-2", "agent-1", 1, 1000, []string{"s-jwt"}, []string{"api"}, "local-only")
	impact := Impact(dir)
	if impact.Recalls != 6 {
		t.Fatalf("Impact.Recalls = %d, want 6", impact.Recalls)
	}
	if impact.ReusedTwice != 1 {
		t.Fatalf("Impact.ReusedTwice = %d, want 1", impact.ReusedTwice)
	}
}

func TestWornSessionsForQueryInheritsRecallTopicOnIDContext(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")

	RecordServedQueryFromInto(dir, KindRecall, "redis sentinel failover", "digest-redis", "agent-1", 1, 1000, []string{"s-redis"}, []string{"cache"}, "local-only")
	RecordServedQueryFromInto(dir, KindContext, "", "digest-ctx-by-id", "agent-1", 1, 2000, []string{"s-redis"}, []string{"cache"}, "local-only")
	RecordServedQueryFromInto(dir, KindContext, "", "digest-orphan-ctx", "agent-1", 1, 800, []string{"s-orphan"}, []string{"cache"}, "local-only")

	worn := WornSessionsForQuery(dir, "redis failover")
	if worn["s-redis"] != 2 {
		t.Fatalf("redis failover worn[s-redis] = %d, want 2 (recall + id context)", worn["s-redis"])
	}
	if worn["s-orphan"] != 0 {
		t.Fatalf("orphan id context without prior recall leaked: %d", worn["s-orphan"])
	}
	if other := WornSessionsForQuery(dir, "sqlite wal checkpoint"); other != nil {
		t.Fatalf("unrelated query returned %v, want nil", other)
	}
	for _, blank := range []string{"", "   ", "the and or"} {
		if got := WornSessionsForQuery(dir, blank); got != nil {
			t.Fatalf("blank/stopword query %q returned %v, want nil", blank, got)
		}
	}

	// Verify WornSessionsForQuerySince inherits lastTags from an older recall
	// while only counting the post-since ID context event.
	sinceDir := filepath.Join(t.TempDir(), "since.db")
	now := time.Now().UTC()
	oldRecall := Event{
		Time:       now.Add(-2 * time.Hour),
		Kind:       KindRecall,
		Bytes:      100,
		Sessions:   1,
		SessionIDs: []string{"s-redis"},
		QueryTags:  queryTags(sinceDir, "redis sentinel failover"),
	}
	newCtx := Event{
		Time:       now.Add(-10 * time.Minute),
		Kind:       KindContext,
		Bytes:      500,
		Sessions:   1,
		SessionIDs: []string{"s-redis"},
	}
	var lines []byte
	for _, ev := range []Event{oldRecall, newCtx} {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, b...)
		lines = append(lines, '\n')
	}
	if err := os.WriteFile(Path(sinceDir), lines, 0o600); err != nil {
		t.Fatal(err)
	}
	recent := WornSessionsForQuerySince(sinceDir, "redis failover", now.Add(-1*time.Hour))
	if recent["s-redis"] != 1 {
		t.Fatalf("WornSessionsForQuerySince[s-redis] = %d, want 1", recent["s-redis"])
	}
}

func TestWornSessionsForQueryMatchesBlamePathToModuleQuery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")

	RecordServedQueryFromInto(dir, KindBlame, "cmd/deja/mcp_recall.go:624", "blame-1", "agent-1", 1, 0, []string{"s-blame"}, []string{"deja-vu"}, "local-only")
	RecordServedQueryFromInto(dir, KindBlame, `pkg\worker\pool.ts#L10-L25`, "blame-2", "agent-1", 1, 0, []string{"s-win"}, []string{"worker"}, "local-only")
	RecordServedQueryFromInto(dir, KindRecall, "ci", "digest-ci", "agent-1", 1, 200, []string{"s-ci"}, []string{"ops"}, "local-only")
	RecordServedQueryFromInto(dir, KindRecall, "release 0.25.2 checklist", "digest-rel", "agent-1", 1, 200, []string{"s-rel"}, []string{"ops"}, "local-only")
	RecordServedQueryFromInto(dir, KindRecall, "数据库连接池超时", "digest-cjk", "agent-1", 1, 300, []string{"s-cjk"}, []string{"db"}, "local-only")

	for _, q := range []string{"mcp_recall", "mcp_recall.go", "cmd/deja/mcp_recall.go", "cmd/deja/mcp_recall.go:10-20"} {
		worn := WornSessionsForQuery(dir, q)
		if worn["s-blame"] != 1 {
			t.Fatalf("query %q worn[s-blame] = %d, want 1", q, worn["s-blame"])
		}
		if worn["s-win"] != 0 {
			t.Fatalf("query %q leaked to s-win: %v", q, worn)
		}
	}
	if worn := WornSessionsForQuery(dir, "cmd/deja/search_cli.go"); worn["s-blame"] != 0 {
		t.Fatalf("different file path worn = %v, want 0", worn)
	}
	if worn := WornSessionsForQuery(dir, "worker/pool.ts#L15"); worn["s-win"] != 1 {
		t.Fatalf("windows #L range query worn[s-win] = %d, want 1", worn["s-win"])
	}
	if ci := WornSessionsForQuery(dir, "ci"); ci["s-ci"] != 1 {
		t.Fatalf("2-letter fallback ci = %v, want s-ci=1", ci)
	}
	if db := WornSessionsForQuery(dir, "db"); db["s-ci"] != 0 {
		t.Fatalf("2-letter fallback db leaked: %v", db)
	}
	if rel := WornSessionsForQuery(dir, "0.25.2"); rel["s-rel"] != 1 {
		t.Fatalf("version query 0.25.2 worn = %v, want s-rel=1", rel)
	}
	if cjk := WornSessionsForQuery(dir, "连接池"); cjk["s-cjk"] != 1 {
		t.Fatalf("CJK query worn = %v, want s-cjk=1", cjk)
	}
	if cjkOther := WornSessionsForQuery(dir, "身份验证令牌"); cjkOther["s-cjk"] != 0 {
		t.Fatalf("unrelated CJK query leaked: %v", cjkOther)
	}
}

func TestQueryTagsNeverLeakPlaintextStayUnderEventRoomAndUseVaultHMAC(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	longQuery := "ultraviolet xylophone quasar nebulous permafrost labyrinth cobalt tungsten vanadium molybdenum bismuth tellurium ruthenium rhodium palladium iridium osmium platinum titanium zirconium hafnium niobium tantalum rhenium technetium"
	RecordServedQueryFromInto(dir, KindRecall, longQuery, "digest-long", "agent-1", 2, 4000, []string{"s-1", "s-2"}, []string{"proj"}, "local-only")

	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	rawText := string(raw)
	for _, canary := range []string{"ultraviolet", "xylophone", "quasar", "nebulous"} {
		if strings.Contains(rawText, canary) {
			t.Fatalf("plaintext query token %q leaked into %s: %s", canary, Path(dir), rawText)
		}
	}
	line := strings.TrimSpace(rawText)
	if len(line) >= EventRoom {
		t.Fatalf("event line length = %d, want < EventRoom (%d)", len(line), EventRoom)
	}
	events := Events(dir, 10)
	if len(events) != 1 || len(events[0].QueryTags) != maxQueryTags {
		t.Fatalf("events = %+v, want 1 event with %d qtags", events, maxQueryTags)
	}
	plainTags := slices.Clone(events[0].QueryTags)

	// Under vault encryption, tags must be keyed with the DEK via HMAC-SHA256
	// and fail closed when the vault is locked.
	vdir := withAccessVaultEnv(t)
	if _, err := vault.Init(vdir, "test-passphrase-123", time.Hour); err != nil {
		t.Fatal(err)
	}
	RecordServedQueryFromInto(vdir, KindRecall, longQuery, "digest-vault", "agent-1", 1, 1000, []string{"s-v"}, []string{"proj"}, "local-only")
	vEvents := Events(vdir, 10)
	if len(vEvents) != 1 || len(vEvents[0].QueryTags) != maxQueryTags {
		t.Fatalf("vault events = %+v, want 1 event with %d qtags", vEvents, maxQueryTags)
	}
	if slices.Equal(plainTags, vEvents[0].QueryTags) {
		t.Fatalf("vault qtags matched unencrypted SHA-256 tags: %v", vEvents[0].QueryTags)
	}
	if worn := WornSessionsForQuery(vdir, "ultraviolet"); worn["s-v"] != 1 {
		t.Fatalf("unlocked vault WornSessionsForQuery = %v, want s-v=1", worn)
	}

	t.Setenv(vault.EnvVaultPassphrase, "")
	if err := vault.Lock(vdir, "test-passphrase-123"); err != nil {
		t.Fatal(err)
	}
	if worn := WornSessionsForQuery(vdir, "ultraviolet"); worn != nil {
		t.Fatalf("locked vault WornSessionsForQuery = %v, want nil", worn)
	}
	RecordServedQueryFromInto(vdir, KindRecall, "permafrost cobalt", "digest-locked", "agent-1", 1, 500, []string{"s-locked"}, []string{"proj"}, "local-only")
	afterLock := Events(vdir, 10)
	if len(afterLock) != 2 || len(afterLock[0].QueryTags) != 0 {
		t.Fatalf("locked vault event must omit qtags, got %+v", afterLock)
	}
}
