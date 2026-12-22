package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const (
	midSessionRefreshBytes      = 256 << 10
	midSessionRefreshTools      = 90
	midSessionRefreshFailStreak = 3
	midSessionRefreshMaxBytes   = 280
	midSessionTailProbeBytes    = 512 << 10
)

func currentCoordFailStreak(dir, sessionID, cwd string) int {
	if dir == "" {
		return 0
	}
	key := coordStreakStampKey(sessionID, cwd)
	if key == "" {
		return 0
	}
	return hookengine.NewCoordStore(dir).FailStreak(coordNow(), key)
}

func maybeMidSessionRefresh(dir, cwd, sessionID, transcriptPath string, failStreak int) (string, string) {
	sessionID = strings.TrimSpace(sessionID)
	if dir == "" || sessionID == "" || recallIsOff() || liveRulesDisabled() {
		return "", ""
	}
	bucket := midSessionRefreshBucket(transcriptPath, failStreak)
	if bucket == "" {
		return "", ""
	}
	if loadSeen(dir).injected(sessionID)[bucket] {
		return "", ""
	}
	rules := activeMidSessionRules(dir, cwd, sessionID, 2)
	if len(rules) == 0 && failStreak < midSessionRefreshFailStreak {
		return "", ""
	}
	goal := activeMidSessionGoal(dir, cwd, sessionID)
	header := "Active constraints refresh:"
	if failStreak >= midSessionRefreshFailStreak {
		header = fmt.Sprintf("Active constraints refresh (fail streak %d):", failStreak)
	}
	var lines []string
	lines = append(lines, header)
	if goal != "" {
		lines = append(lines, "- Goal: "+utf8cut.Bytes(goal, 96))
	}
	for _, r := range rules {
		lines = append(lines, "- Rule: "+utf8cut.Bytes(r, 96))
	}
	if len(lines) == 1 && failStreak < midSessionRefreshFailStreak {
		return "", ""
	}
	out := fitMidSessionRefresh(lines, midSessionRefreshMaxBytes)
	if out == "" {
		return "", ""
	}
	return out, bucket
}

func midSessionRefreshBucket(transcriptPath string, failStreak int) string {
	if failStreak >= midSessionRefreshFailStreak {
		return fmt.Sprintf("midrefresh:fail:%d", failStreak/midSessionRefreshFailStreak)
	}
	transcriptPath = strings.TrimSpace(transcriptPath)
	if transcriptPath == "" {
		return ""
	}
	fi, err := os.Stat(transcriptPath)
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		return ""
	}
	if fi.Size() >= midSessionRefreshBytes {
		return fmt.Sprintf("midrefresh:sz:%d", fi.Size()/midSessionRefreshBytes)
	}
	if calls := countTranscriptToolCalls(transcriptPath, fi.Size()); calls >= midSessionRefreshTools {
		return fmt.Sprintf("midrefresh:tc:%d", calls/midSessionRefreshTools)
	}
	return ""
}

func countTranscriptToolCalls(path string, size int64) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	readLen := min(size, midSessionTailProbeBytes)
	if size > readLen {
		if _, seekErr := f.Seek(size-readLen, io.SeekStart); seekErr != nil {
			return 0
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, readLen))
	if err != nil {
		return 0
	}
	return bytes.Count(buf, []byte(`"tool_calls"`)) + bytes.Count(buf, []byte(`"tool_use"`))
}

func activeMidSessionRules(dir, cwd, sessionID string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	repoKey := liveRuleRepoKey(cwd)
	var out []string
	seen := map[string]bool{}
	for _, p := range liveRuleStorePaths(dir) {
		for _, rec := range slices.Backward(readLiveRuleRecords(p)) {
			text := strings.TrimSpace(rec.Text)
			if text == "" || isMalformedStandingRuleText(text) {
				continue
			}
			sameSession := sessionID != "" && rec.From == sessionID
			sameRepo := repoKey != "" && rec.Repo != "" && sameLiveRuleRepo(rec.Repo, repoKey)
			if !sameSession && !sameRepo {
				continue
			}
			norm := strings.ToLower(strings.Join(strings.Fields(text), " "))
			if seen[norm] {
				continue
			}
			seen[norm] = true
			out = append(out, strings.Join(strings.Fields(text), " "))
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func activeMidSessionGoal(dir, cwd, sessionID string) string {
	state, found, err := index.Compaction(dir, sessionID, cwd)
	if err != nil || !found {
		return ""
	}
	goal := strings.TrimSpace(state.Data.Objective.Text)
	if goal == "" {
		goal = strings.TrimSpace(state.Data.Goal.Text)
	}
	return strings.Join(strings.Fields(goal), " ")
}

func fitMidSessionRefresh(lines []string, limit int) string {
	if len(lines) == 0 || limit <= 0 {
		return ""
	}
	var kept []string
	used := 0
	for _, line := range lines {
		need := len(line)
		if len(kept) > 0 {
			need++
		}
		if used+need > limit {
			if len(kept) == 0 {
				return utf8cut.Bytes(line, limit)
			}
			break
		}
		kept = append(kept, line)
		used += need
	}
	return strings.Join(kept, "\n")
}
