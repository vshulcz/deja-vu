package index

import (
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestCommandsStateStreamRoundTripAndCorruption(t *testing.T) {
	dir := t.TempDir()
	recData := make([]byte, 2048)
	if err := os.WriteFile(filepath.Join(dir, "records.bin"), recData, 0o600); err != nil {
		t.Fatal(err)
	}

	const (
		gen      = "gen-stream-1"
		pAlpha   = "/Users/alex/alpha/s1.jsonl"
		pAlpha2  = "/Users/alex/alpha/s1-b.jsonl"
		pForeign = "/Users/alex/other/s1.jsonl"
		pBeta    = "/Users/alex/beta/s2.jsonl"
	)
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	longCmd := "$ go test -run TestLong " + strings.Repeat("pkg/", 60) + "end"

	m := Manifest{
		Version:       version,
		Generation:    gen,
		RecordsSize:   int64(len(recData)),
		RecordStrings: []string{"", pAlpha, pAlpha2, pForeign, pBeta},
		Sessions: map[string]SessionMeta{
			"claude:s1": {Harness: "claude", ID: "s1", Project: "alpha", Path: pAlpha, Shared: true, Updated: base},
			"claude:s2": {Harness: "claude", ID: "s2", Project: "beta", Path: pBeta, Updated: base.Add(time.Hour)},
		},
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}

	st := newCommandsState()
	st.Generation = gen
	st.Size = int64(len(recData))
	st.Dead = 0
	st.Facts = -1

	// Recurring command (appears in s1 and s2 -> shared dict).
	st.add("claude:s1", 1, "$ Go Test ./...", base, 10)
	st.add("claude:s1", 2, "$ Go Test ./...  → exit 2", base.Add(time.Minute), 20)
	st.add("claude:s1", 2, "$ Go Test ./...  → exit 1", base.Add(2*time.Minute), 30)
	// Foreign path copy on shared session must be ignored during merge.
	st.add("claude:s1", 3, "$ echo foreign-only", base.Add(3*time.Minute), 40)
	// Single-use long (>200B) command in s1 (inline).
	st.add("claude:s1", 1, longCmd, time.Time{}, 50)
	// Recurring command in s2 plus undated failure.
	st.add("claude:s2", 4, "$ Go Test ./...", base.Add(4*time.Minute), 60)
	st.add("claude:s2", 4, "$ make lint  → exit 3", time.Time{}, 70)

	if err := writeCommandsStateFile(dir, st); err != nil {
		t.Fatal(err)
	}
	if gotGen, gotSize, ok := commandsStateHead(dir); !ok || gotGen != gen || gotSize != int64(len(recData)) {
		t.Fatalf("commandsStateHead = (%q, %d, %v), want (%q, %d, true)", gotGen, gotSize, ok, gen, len(recData))
	}

	// Full readCommandsStateFile round-trip.
	gotState, ok := readCommandsStateFile(dir)
	if !ok {
		t.Fatal("readCommandsStateFile returned false")
	}
	if gotState.Generation != gen || gotState.Size != int64(len(recData)) || len(gotState.Sessions) != 2 {
		t.Fatalf("unexpected header/sessions: %+v", gotState)
	}
	s1 := gotState.Sessions["claude:s1"]
	if s1 == nil || len(s1.Paths) != 3 {
		t.Fatalf("expected 3 paths on claude:s1, got %+v", s1)
	}
	longLow := howCommandKey(longCmd)
	if r := s1.Runs[0][longLow]; r == nil || r.Cmd != longCmd || r.Flags&cmdRunUndated == 0 {
		t.Fatalf("long inline run mismatch: %+v", r)
	}

	// Streaming EachCachedSessionCommand with keepSession filter.
	gotAlpha := map[string]SessionCommandRun{}
	used, err := EachCachedSessionCommand(dir, func(meta SessionMeta) bool {
		return meta.Project == "alpha"
	}, func(meta SessionMeta, run SessionCommandRun) {
		if meta.Project != "alpha" {
			t.Fatalf("keepSession leaked project %q", meta.Project)
		}
		gotAlpha[run.Low] = run
	})
	if err != nil || !used {
		t.Fatalf("EachCachedSessionCommand(alpha) = (%v, %v), want (true, nil)", used, err)
	}
	if _, leaked := gotAlpha["echo foreign-only"]; leaked {
		t.Fatalf("foreign path command leaked into merged output: %+v", gotAlpha["echo foreign-only"])
	}
	goRun, ok := gotAlpha["go test ./..."]
	if !ok || goRun.Runs != 3 || goRun.Outcomes != 2 || goRun.Failures != 2 || !goRun.MixedExit || goRun.ExitCode != 1 || goRun.First != 10 {
		t.Fatalf("merged go test run mismatch: %+v (ok=%v)", goRun, ok)
	}
	lRun, ok := gotAlpha[longLow]
	if !ok || lRun.Cmd != longCmd || !lRun.Undated {
		t.Fatalf("long inline run mismatch: %+v (ok=%v)", lRun, ok)
	}

	// Keep only beta (fast path: single non-foreign path).
	gotBeta := map[string]SessionCommandRun{}
	used, err = EachCachedSessionCommand(dir, func(meta SessionMeta) bool {
		return meta.Project == "beta"
	}, func(_ SessionMeta, run SessionCommandRun) {
		gotBeta[run.Low] = run
	})
	if err != nil || !used {
		t.Fatalf("EachCachedSessionCommand(beta) = (%v, %v), want (true, nil)", used, err)
	}
	if lintRun := gotBeta["make lint"]; lintRun.Failures != 1 || !lintRun.Undated || !lintRun.UndatedFail || lintRun.ExitCode != 3 {
		t.Fatalf("beta lint run mismatch: %+v", lintRun)
	}

	// Truncation and mid-file corruption must fall back atomically with zero fn calls.
	orig, err := os.ReadFile(commandsStatePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
	}{
		{name: "tail-truncated", data: orig[:len(orig)-1]},
		{name: "trailing-garbage", data: append(append([]byte{}, orig...), 0xff)},
		{name: "corrupt-middle", data: func() []byte {
			cp := append([]byte{}, orig...)
			cp[len(cp)-10] ^= 0xff
			return cp
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(commandsStatePath(dir), tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			called := 0
			used, err := EachCachedSessionCommand(dir, func(meta SessionMeta) bool {
				return meta.Project == "alpha"
			}, func(SessionMeta, SessionCommandRun) {
				called++
			})
			if err != nil || used || called != 0 {
				t.Fatalf("%s: got (used=%v, err=%v, called=%d), want (false, nil, 0)", tc.name, used, err, called)
			}
			if _, ok := readCommandsStateFile(dir); ok {
				t.Fatalf("%s: readCommandsStateFile accepted corrupt state", tc.name)
			}
		})
	}
}

func TestCommandsStateStreamEdgeCases(t *testing.T) {
	dir := t.TempDir()
	recPath := filepath.Join(dir, "records.bin")
	recData := make([]byte, 1024)
	if err := os.WriteFile(recPath, recData, 0o600); err != nil {
		t.Fatal(err)
	}

	const (
		gen      = "gen-edge-1"
		pAlpha   = "/Users/alex/alpha/s1.jsonl"
		pAlpha2  = "/Users/alex/alpha/s1-b.jsonl"
		pForeign = "/Users/alex/other/s2.jsonl"
		pBeta    = "/Users/alex/beta/s2.jsonl"
	)
	base := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	longCmd := "$ go test -run TestOnlyLong " + strings.Repeat("mod/", 60) + "done"

	m := Manifest{
		Version:       version,
		Generation:    gen,
		RecordsSize:   int64(len(recData)),
		RecordStrings: []string{"", pAlpha, pAlpha2, pForeign, pBeta},
		Sessions: map[string]SessionMeta{
			"claude:s1": {Harness: "claude", ID: "s1", Project: "alpha", Path: pAlpha, Shared: true, Updated: base},
			"claude:s2": {Harness: "claude", ID: "s2", Project: "beta", Path: pBeta, Shared: true, Updated: base.Add(time.Hour)},
		},
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}

	// Single-use long command only (empty shared text dictionary: nt == 0, tbLen == 0).
	emptyDict := newCommandsState()
	emptyDict.Generation = gen
	emptyDict.Size = int64(len(recData))
	emptyDict.Facts = -1
	emptyDict.add("claude:s1", 1, longCmd, base, 12)
	if err := writeCommandsStateFile(dir, emptyDict); err != nil {
		t.Fatal(err)
	}
	gotEmptyDict, ok := readCommandsStateFile(dir)
	if !ok || len(gotEmptyDict.Sessions) != 1 {
		t.Fatalf("readCommandsStateFile(empty dict) = (%+v, %v)", gotEmptyDict, ok)
	}
	var streamed []SessionCommandRun
	used, err := EachCachedSessionCommand(dir, nil, func(_ SessionMeta, run SessionCommandRun) {
		streamed = append(streamed, run)
	})
	if err != nil || !used || len(streamed) != 1 || streamed[0].Cmd != longCmd {
		t.Fatalf("empty-dict stream = (used=%v, err=%v, runs=%+v)", used, err, streamed)
	}

	// Zero-kept filter returns used=true with zero emissions.
	called := 0
	used, err = EachCachedSessionCommand(dir, func(SessionMeta) bool {
		return false
	}, func(SessionMeta, SessionCommandRun) {
		called++
	})
	if err != nil || !used || called != 0 {
		t.Fatalf("zero-kept stream = (used=%v, err=%v, called=%d), want (true, nil, 0)", used, err, called)
	}

	// Single foreign path on s2 and multi-path merge edge cases on s1.
	st := newCommandsState()
	st.Generation = gen
	st.Size = int64(len(recData))
	st.Facts = -1
	st.add("claude:s2", 3, "$ echo foreign-only", base, 8)
	st.add("claude:s1", 1, "$ make build", base, 50)
	st.add("claude:s1", 2, "$ make build  → exit 2", time.Time{}, 5)
	st.add("claude:s1", 2, "$ make build  → exit 3", base.Add(2*time.Minute), 15)
	st.add("claude:s1", 1, "$ make test  → exit 4", base, 20)
	st.add("claude:s1", 2, "$ make test  → exit 5", base.Add(time.Minute), 30)
	if err = writeCommandsStateFile(dir, st); err != nil {
		t.Fatal(err)
	}

	gotBeta := 0
	used, err = EachCachedSessionCommand(dir, func(meta SessionMeta) bool {
		return meta.Project == "beta"
	}, func(SessionMeta, SessionCommandRun) {
		gotBeta++
	})
	if err != nil || !used || gotBeta != 0 {
		t.Fatalf("single-foreign-path stream = (used=%v, err=%v, count=%d), want (true, nil, 0)", used, err, gotBeta)
	}

	gotAlpha := map[string]SessionCommandRun{}
	used, err = EachCachedSessionCommand(dir, func(meta SessionMeta) bool {
		return meta.Project == "alpha"
	}, func(_ SessionMeta, run SessionCommandRun) {
		gotAlpha[run.Low] = run
	})
	if err != nil || !used {
		t.Fatalf("alpha merge stream = (used=%v, err=%v), want (true, nil)", used, err)
	}
	buildRun := gotAlpha["make build"]
	if buildRun.First != 5 || buildRun.Runs != 3 || buildRun.Outcomes != 2 || buildRun.Failures != 2 || !buildRun.MixedExit || !buildRun.UndatedFail || buildRun.ExitCode != 3 {
		t.Fatalf("merged make build run mismatch: %+v", buildRun)
	}
	testRun := gotAlpha["make test"]
	if testRun.Failures != 2 || !testRun.MixedExit || testRun.ExitCode != 5 {
		t.Fatalf("merged make test run mismatch: %+v", testRun)
	}

	// Exercise writeCommandsState, factsStamp, table, and malformed commandsStateHead headers.
	writeCommandsState(dir, st, Manifest{})
	writeCommandsState(filepath.Join(dir, "no-such-dir"), st, m)
	if err = os.WriteFile(sessionFactsPath(dir), []byte("facts"), 0o600); err != nil {
		t.Fatal(err)
	}
	st.add("claude:s2", 4, "$ make build", base.Add(3*time.Minute), 60)
	writeCommandsState(dir, st, m)
	if uses := st.table(m); len(uses) == 0 || howCommandKey(uses[0].Command) != "make build" {
		t.Fatalf("st.table(m) = %+v, want make build", uses)
	}
	badHeadDir := t.TempDir()
	if _, _, headOK := commandsStateHead(badHeadDir); headOK {
		t.Fatal("commandsStateHead succeeded on missing file")
	}
	for _, badHead := range [][]byte{
		[]byte("BADMAGIC"),
		append(append([]byte{}, commandsStateMagic[:]...), 0x80),
		append(append([]byte{}, commandsStateMagic[:]...), 10, 'a'),
		append(append([]byte{}, commandsStateMagic[:]...), 1, 'g'),
	} {
		if err = os.WriteFile(commandsStatePath(badHeadDir), badHead, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, headOK := commandsStateHead(badHeadDir); headOK {
			t.Fatalf("commandsStateHead accepted malformed header %x", badHead)
		}
	}

	// Header and manifest mismatch fallbacks.
	if err = os.WriteFile(recPath, make([]byte, len(recData)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	used, err = EachCachedSessionCommand(dir, nil, func(SessionMeta, SessionCommandRun) {})
	if err != nil || used {
		t.Fatalf("wrong records.bin size = (used=%v, err=%v), want (false, nil)", used, err)
	}
	if err = os.Remove(recPath); err != nil {
		t.Fatal(err)
	}
	used, err = EachCachedSessionCommand(dir, nil, func(SessionMeta, SessionCommandRun) {})
	if err != nil || used {
		t.Fatalf("missing records.bin = (used=%v, err=%v), want (false, nil)", used, err)
	}
	m.Generation = ""
	if err = writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	used, err = EachCachedSessionCommand(dir, nil, func(SessionMeta, SessionCommandRun) {})
	if err != nil || used {
		t.Fatalf("empty generation = (used=%v, err=%v), want (false, nil)", used, err)
	}

	// Nested TightenGCForBuild: outer non-detached, inner detached applies memory limit.
	t.Run("nested non-detached then detached gc tighten", func(t *testing.T) {
		t.Setenv("GOGC", "")
		t.Setenv("GOMEMLIMIT", "")
		t.Setenv("DEJA_WARMUP_SENTINEL", "")
		t.Setenv("DEJA_HOOK_REFRESH", "")

		prevLimit := debug.SetMemoryLimit(math.MaxInt64)
		defer debug.SetMemoryLimit(prevLimit)
		prevGC := debug.SetGCPercent(100)
		defer debug.SetGCPercent(prevGC)

		outer := TightenGCForBuild()
		if got := debug.SetGCPercent(-1); got != buildGCPercent {
			t.Fatalf("outer GC percent = %d, want %d", got, buildGCPercent)
		}
		if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
			t.Fatalf("outer non-detached limit changed to %d", got)
		}

		t.Setenv("DEJA_HOOK_REFRESH", "1")
		inner := TightenGCForBuild()
		if got := debug.SetMemoryLimit(-1); got != buildMemoryLimit {
			t.Fatalf("inner detached memory limit = %d, want %d", got, buildMemoryLimit)
		}
		inner()
		if got := debug.SetMemoryLimit(-1); got != buildMemoryLimit {
			t.Fatalf("memory limit released before outer finished: %d", got)
		}
		outer()
		if got := debug.SetGCPercent(-1); got != 100 {
			t.Fatalf("GC percent after release = %d, want 100", got)
		}
		if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
			t.Fatalf("memory limit after release = %d, want %d", got, int64(math.MaxInt64))
		}
	})
}
