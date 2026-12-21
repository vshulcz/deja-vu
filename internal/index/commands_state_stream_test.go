package index

import (
	"os"
	"path/filepath"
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
	}, func(meta SessionMeta, run SessionCommandRun) {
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
