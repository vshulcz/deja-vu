package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/vault"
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

func TestCaptureAndAutoEvolveRepoMemorySingleScan(t *testing.T) {
	tmp := hermeticEnv(t)
	oldRoots := candidateTempRoots
	candidateTempRoots = func() []string { return nil }
	t.Cleanup(func() { candidateTempRoots = oldRoots })

	repoDir := filepath.Join(tmp, "work", "org", "svc")
	for _, d := range []string{filepath.Join(repoDir, ".git"), filepath.Join(repoDir, "pkg", "worker")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	poolFile := filepath.Join(repoDir, "pkg", "worker", "pool.go")
	if err := os.WriteFile(poolFile, []byte("package worker\n\nfunc PoolSize(n int) int { return n + 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Opt this repository into auto-evolving .deja/memory.jsonl.
	memPath := sources.RepoMemoryPath(repoDir)
	if err := os.MkdirAll(filepath.Dir(memPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	enc := claudeTestProjectDir(repoDir)
	for i := range 2 {
		sid := fmt.Sprintf("svc-sess-%d", i)
		ts := fmt.Sprintf("2026-08-1%d", i+1)
		writeClaudeFixture(t, filepath.Join(claudeRoot, enc, sid+".jsonl"), sid, []string{
			`{"type":"user","entrypoint":"cli","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"` + ts + `T10:00:00Z","message":{"role":"user","content":"Always run go test -tags=workerfix ./pkg/worker before merging pkg/worker/pool.go"}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"` + ts + `T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"go test ./pkg/worker"}}]}}`,
			`{"type":"user","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"` + ts + `T10:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","is_error":true,"content":"./pkg/worker/pool.go:14: cannot find package workerfix_shim in build context"}]}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"` + ts + `T10:03:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"c2","name":"Bash","input":{"command":"go test -tags=workerfix ./pkg/worker"}}]}}`,
			`{"type":"user","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"` + ts + `T10:04:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","is_error":false,"content":"ok example/svc/pkg/worker 0.01s"}]}}`,
		})
	}
	otherDir := filepath.Join(tmp, "work", "org", "other")
	if err := os.MkdirAll(filepath.Join(otherDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherEnc := claudeTestProjectDir(otherDir)
	for i := range 8 {
		sid := fmt.Sprintf("other-sess-%d", i)
		writeClaudeFixture(t, filepath.Join(claudeRoot, otherEnc, sid+".jsonl"), sid, []string{
			`{"type":"user","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(otherDir) + `,"timestamp":"2026-08-18T10:00:00Z","message":{"role":"user","content":"noop"}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(sid) + `,"cwd":` + strconv.Quote(otherDir) + `,"timestamp":"2026-08-18T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		})
	}

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	// 2 of 10 sessions are in scope (<= 1/4), so the single shared
	// EachRecordForKeysInRoles pass routes through the keyed offset reader once.
	scansBefore := index.RecordLogScans()
	captureAndAutoEvolveRepoMemory(dir, repoDir)
	if delta := index.RecordLogScans() - scansBefore; delta != 1 {
		t.Fatalf("captureAndAutoEvolveRepoMemory keyed passes = %d, want 1", delta)
	}

	rawSidecar, err := vault.ReadSealedFile(dir, rememberCandidatesPath(dir), vault.DomainSidecar)
	if err != nil || !strings.Contains(string(rawSidecar), "workerfix_shim") {
		t.Fatalf("remember_candidates.jsonl missing confirmed fix: err=%v sidecar=%s", err, rawSidecar)
	}
	entries, bad, err := sources.ReadRepoMemory(memPath)
	if err != nil || bad != 0 || len(entries) == 0 {
		t.Fatalf("evolved .deja/memory.jsonl empty/bad: err=%v bad=%d entries=%+v", err, bad, entries)
	}
	var sawRule bool
	for _, e := range entries {
		if strings.Contains(e.Text, "Always run go test -tags=workerfix") && slices.Contains(e.Files, "pkg/worker/pool.go") {
			sawRule = true
		}
	}
	if !sawRule {
		t.Fatalf(".deja/memory.jsonl missing evolved rule with file attribution: %+v", entries)
	}
}
