package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestCollectRuleCandidatesPreservesStandsAndUsesSelectiveWalk(t *testing.T) {
	hermeticEnv(t)
	standDir := "/tmp/throwaway-stand"
	oldRoots := candidateTempRoots
	candidateTempRoots = func() []string { return []string{standDir} }
	t.Cleanup(func() { candidateTempRoots = oldRoots })

	repoCWD := "/home/alex/work/org/svc"
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	for i := range 10 {
		otherCWD := fmt.Sprintf("/home/alex/work/other-%02d", i)
		enc := claudeTestProjectDir(otherCWD)
		sid := fmt.Sprintf("other-%02d", i)
		writeClaudeFixture(t, filepath.Join(claudeRoot, enc, sid+".jsonl"), sid, []string{
			`{"type":"user","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(otherCWD) + `,"timestamp":"2026-08-10T10:00:00Z","message":{"role":"user","content":"check status"}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(otherCWD) + `,"timestamp":"2026-08-10T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"checked status"}]}}`,
		})
	}
	standEnc := claudeTestProjectDir(standDir)
	for i := range 2 {
		sid := fmt.Sprintf("stand-%d", i)
		writeClaudeFixture(t, filepath.Join(claudeRoot, standEnc, sid+".jsonl"), sid, []string{
			`{"type":"user","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(standDir) + `,"timestamp":"2026-08-11T10:00:00Z","message":{"role":"user","content":"try scratch thing"}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(standDir) + `,"timestamp":"2026-08-11T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		})
	}
	targetEnc := claudeTestProjectDir(repoCWD)
	writeClaudeFixture(t, filepath.Join(claudeRoot, targetEnc, "target-rule.jsonl"), "target-rule", []string{
		`{"type":"user","sessionId":"target-rule","cwd":` + strconv.Quote(repoCWD) + `,"timestamp":"2026-08-12T10:00:00Z","message":{"role":"user","content":"update lock helper"}}`,
		`{"type":"assistant","sessionId":"target-rule","cwd":` + strconv.Quote(repoCWD) + `,"timestamp":"2026-08-12T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"running build without lock flag"}]}}`,
		`{"type":"user","sessionId":"target-rule","cwd":` + strconv.Quote(repoCWD) + `,"timestamp":"2026-08-12T10:02:00Z","message":{"role":"user","content":"No, wrong helper, don't retry synchronously without the lock flag."}}`,
	})

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	scansBefore := index.RecordLogScans()
	cands, stands, err := collectRuleCandidates(dir, 0, 20, []string{sources.ClaudeProjectName(repoCWD)})
	if err != nil {
		t.Fatalf("collectRuleCandidates: %v", err)
	}
	if stands != 2 {
		t.Fatalf("stands = %d, want 2", stands)
	}
	if len(cands) != 1 || !strings.Contains(cands[0].Correction, "wrong helper") {
		t.Fatalf("cands = %+v, want 1 correction from target-rule", cands)
	}
	if delta := index.RecordLogScans() - scansBefore; delta != 1 {
		t.Fatalf("collectRuleCandidates keyed-offset pass delta = %d, want 1", delta)
	}
}
