package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/bench"
)

func TestBenchSurfaces(t *testing.T) {
	hermeticEnv(t)
	t.Chdir(t.TempDir())
	t.Setenv("DEJA_EMBED", "off")
	t.Setenv("DEJA_EMBED_URL", "http://127.0.0.1:1")

	type surfaceJSON struct {
		Surface          string                   `json:"surface"`
		CorpusHash       string                   `json:"corpus_hash"`
		Seed             int64                    `json:"seed"`
		Cases            int                      `json:"cases"`
		HitAt1Rate       float64                  `json:"hit_at_1_rate"`
		MRR              float64                  `json:"mrr"`
		MedianLatencyMS  float64                  `json:"median_latency_ms"`
		P95LatencyMS     float64                  `json:"p95_latency_ms"`
		NegativeControls experienceNegativeMetric `json:"negative_controls"`
		Failures         []string                 `json:"failures,omitempty"`
	}

	wantNegCases := map[string]int{"blame": 5, "how": 5, "fix": 6}
	for _, sub := range []string{"blame", "how", "fix"} {
		t.Run(sub, func(t *testing.T) {
			out, err := captureRun(t, "bench", sub, "--json")
			if err != nil {
				t.Fatalf("bench %s --json: %v", sub, err)
			}
			var got surfaceJSON
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("bench %s invalid JSON %q: %v", sub, out, err)
			}
			if got.Surface != sub {
				t.Errorf("surface = %q, want %q", got.Surface, sub)
			}
			if len(got.CorpusHash) != 64 {
				t.Errorf("corpus_hash length = %d, want 64 (%q)", len(got.CorpusHash), got.CorpusHash)
			}
			if got.Seed != bench.Seed {
				t.Errorf("seed = %d, want %d", got.Seed, bench.Seed)
			}
			if got.Cases != 10 {
				t.Errorf("cases = %d, want 10", got.Cases)
			}
			if got.HitAt1Rate < 0.90 {
				t.Errorf("hit_at_1_rate = %.3f, want >= 0.90", got.HitAt1Rate)
			}
			if got.MRR < 0.90 {
				t.Errorf("mrr = %.3f, want >= 0.90", got.MRR)
			}
			if got.MedianLatencyMS < 0 || got.P95LatencyMS < 0 {
				t.Errorf("negative latency: median=%.3f p95=%.3f", got.MedianLatencyMS, got.P95LatencyMS)
			}
			if got.NegativeControls.Cases != wantNegCases[sub] {
				t.Errorf("negative_controls.cases = %d, want %d", got.NegativeControls.Cases, wantNegCases[sub])
			}
			if got.NegativeControls.FalseFires != 0 || got.NegativeControls.FalseFireRate != 0 {
				t.Errorf("negative_controls false fires = %+v, want 0", got.NegativeControls)
			}
			if len(got.Failures) != 0 {
				t.Errorf("unexpected failures: %v", got.Failures)
			}

			// Same explicit seed is deterministic; different seed alters the corpus hash.
			s42a := benchCorpusHash(t, sub, "--json", "--seed", "42")
			s42b := benchCorpusHash(t, sub, "--json", "--seed", "42")
			if s42a != s42b {
				t.Errorf("seed 42 not deterministic: %q != %q", s42a, s42b)
			}

			human, err := captureRun(t, "bench", sub)
			if err != nil {
				t.Fatalf("bench %s human output: %v", sub, err)
			}
			for _, want := range []string{sub, "hit@1", "MRR", "negative controls", "corpus"} {
				if !strings.Contains(human, want) {
					t.Errorf("bench %s human output missing %q:\n%s", sub, want, human)
				}
			}

			if _, err := captureRun(t, "bench", sub, "--nope"); err == nil || !strings.Contains(err.Error(), "--seed") {
				t.Errorf("bench %s --nope error = %v, want usage naming --seed", sub, err)
			}
			if _, err := captureRun(t, "bench", sub, "--seed", "abc"); err == nil || !strings.Contains(err.Error(), `--seed needs a whole number, got "abc"`) {
				t.Errorf("bench %s --seed abc error = %v", sub, err)
			}
		})
	}

	if _, err := captureRun(t, "bench", "unknown-surface"); err == nil {
		t.Fatal("unknown bench subcommand succeeded")
	} else {
		for _, want := range []string{"blame", "how", "fix"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("bench usage error %q missing %q", err.Error(), want)
			}
		}
	}

	helpOut, err := captureRun(t, "help", "bench")
	if err != nil {
		t.Fatalf("help bench: %v", err)
	}
	for _, want := range []string{"blame", "how", "fix"} {
		if !strings.Contains(helpOut, want) {
			t.Errorf("help bench missing %q:\n%s", want, helpOut)
		}
	}

	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		compOut, err := captureRun(t, "completion", shell)
		if err != nil {
			t.Fatalf("completion %s: %v", shell, err)
		}
		for _, want := range []string{"blame", "how", "fix"} {
			if !strings.Contains(compOut, want) {
				t.Errorf("completion %s missing %q", shell, want)
			}
		}
	}
}
