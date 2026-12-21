//go:build dejabench

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBenchExperienceJSONAndGates(t *testing.T) {
	hermeticEnv(t)
	t.Chdir(t.TempDir())
	t.Setenv("DEJA_EMBED", "off")

	out, err := captureRun(t, "bench", "experience", "--json")
	if err != nil {
		t.Fatalf("bench experience --json: %v", err)
	}
	var report experienceReport
	if unmarshalErr := json.Unmarshal([]byte(out), &report); unmarshalErr != nil {
		t.Fatalf("invalid experience benchmark JSON %q: %v", out, unmarshalErr)
	}
	if len(report.CorpusHash) != 64 {
		t.Errorf("expected 64-char corpus_hash, got %q", report.CorpusHash)
	}
	if report.ColdRepos != 7 || report.Sessions < 20 {
		t.Errorf("expected 7 cold repos and >= 20 sessions, got repos=%d sessions=%d", report.ColdRepos, report.Sessions)
	}
	if report.ColdRepoAbandonedRecall.Rate != 1.0 || report.ColdRepoAbandonedRecall.Cases < 9 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("abandoned failures: %v", rep.Failures)
		}
		t.Errorf("cold_repo_abandoned_recall gate failed: %+v", report.ColdRepoAbandonedRecall)
	}
	if report.DomainConceptRetention.Rate != 1.0 || report.DomainConceptRetention.Cases < 5 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("concept failures: %v", rep.Failures)
		}
		t.Errorf("domain_concept_retention gate failed: %+v", report.DomainConceptRetention)
	}
	if report.MultilingualCrossScript.Rate != 1.0 || report.MultilingualCrossScript.Cases < 6 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("multilingual failures: %v", rep.Failures)
		}
		t.Errorf("multilingual_cross_script_recall gate failed: %+v", report.MultilingualCrossScript)
	}
	if report.SettledDecisionRecall.Rate != 1.0 || report.SettledDecisionRecall.Cases < 5 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("settled decision failures: %v", rep.Failures)
		}
		t.Errorf("settled_decision_recall gate failed: %+v", report.SettledDecisionRecall)
	}
	if report.MidTurnTrajectoryRecall.Rate != 1.0 || report.MidTurnTrajectoryRecall.Cases < 5 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("mid-turn trajectory failures: %v", rep.Failures)
		}
		t.Errorf("mid_turn_trajectory_recall gate failed: %+v", report.MidTurnTrajectoryRecall)
	}
	if report.PeripheralRadarCoverage.Rate != 1.0 || report.PeripheralRadarCoverage.Cases != 7 {
		t.Errorf("peripheral_radar_coverage gate failed: %+v", report.PeripheralRadarCoverage)
	}
	if report.MaxRadarBytes <= 0 || report.MaxRadarBytes > experienceRadarMaxBytes {
		t.Errorf("max_radar_bytes out of bounds: %d", report.MaxRadarBytes)
	}
	if report.CompactionRadarRetention.Rate != 1.0 || report.CompactionRadarRetention.Cases < 3 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("compaction radar failures: %v", rep.Failures)
		}
		t.Errorf("compaction_radar_retention gate failed: %+v", report.CompactionRadarRetention)
	}
	if report.BeliefRevisionSupersession.Rate != 1.0 || report.BeliefRevisionSupersession.Cases < 7 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("supersession failures: %v", rep.Failures)
		}
		t.Errorf("belief_revision_supersession gate failed: %+v", report.BeliefRevisionSupersession)
	}
	if report.ViewerFixRejection.Rate != 1.0 || report.ViewerFixRejection.Cases < 3 {
		t.Errorf("viewer_fix_rejection gate failed: %+v", report.ViewerFixRejection)
	}
	if report.NegativeControls.FalseFires != 0 || report.NegativeControls.FalseFireRate != 0 || report.NegativeControls.Cases < 26 {
		if rep, rerr := measureExperience(1); rerr == nil && len(rep.Failures) > 0 {
			t.Logf("negative failures: %v", rep.Failures)
		}
		t.Errorf("negative_controls_false_fires gate failed: %+v", report.NegativeControls)
	}
	if report.MedianHookMS <= 0 {
		t.Errorf("expected positive median_hook_ms, got %v", report.MedianHookMS)
	}

	textOut, err := captureRun(t, "bench", "experience")
	if err != nil {
		t.Fatalf("bench experience text: %v", err)
	}
	for _, want := range []string{"deja bench experience", "cold_repo_abandoned_recall:", "mid_turn_trajectory_recall:", "multilingual_cross_script_recall:", "belief_revision_supersession:"} {
		if !strings.Contains(textOut, want) {
			t.Errorf("human-readable output missing %q:\n%s", want, textOut)
		}
	}
}

func TestBenchExperienceHelpersAndArgErrors(t *testing.T) {
	if m, p := expLatencyStats(nil); m != 0 || p != 0 {
		t.Errorf("expLatencyStats(nil) = (%v, %v), want (0, 0)", m, p)
	}
	if m, p := expLatencyStats([]float64{10, 20, 30, 40}); m != 25 || p != 40 {
		t.Errorf("expLatencyStats(even) = (%v, %v), want (25, 40)", m, p)
	}
	if got := runBenchExperience([]string{"--unknown-bench-flag"}); got == nil {
		t.Errorf("expected error for unknown flag in runBenchExperience")
	}
}
