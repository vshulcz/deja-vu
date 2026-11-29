package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func TestMCPAndCLIRecallReuseStaysScopedToMatchedTopic(t *testing.T) {
	cwd := fixtureEnv(t)
	t.Chdir(cwd)

	ts := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	ts1 := time.Now().Add(-24*time.Hour + time.Minute).UTC().Format(time.RFC3339)
	ts2 := time.Now().Add(-24*time.Hour + 2*time.Minute).UTC().Format(time.RFC3339)
	sessions := map[string][]string{
		"anemfocus1": {
			fixtureRow("anemfocus1", "user", ts, cwd, "review subsystem latency notes"),
			fixtureRow("anemfocus1", "assistant", ts1, cwd, "anemometer calibration drift requires zero-offset recalibration before sampling"),
			fixtureRow("anemfocus1", "assistant", ts2, cwd, "sensor buffer notes and staging checklist alignment"),
		},
		"pgfocused1": {
			fixtureRow("pgfocused1", "user", ts, cwd, "review subsystem latency notes"),
			fixtureRow("pgfocused1", "assistant", ts1, cwd, "pgbouncer transaction pooling needs explicit server_reset_query configuration"),
			fixtureRow("pgfocused1", "assistant", ts2, cwd, "worker readiness probe notes and queue draining check"),
		},
		"marathon01": {
			fixtureRow("marathon01", "user", ts, cwd, "review subsystem latency notes"),
			fixtureRow("marathon01", "assistant", ts1, cwd, "internal/sensor/anemometer.go calibration drift skew during worker staging checklist"),
			fixtureRow("marathon01", "assistant", ts2, cwd, "pgbouncer transaction pooling needs explicit server_reset_query plus release changelog formatting"),
		},
	}
	fixtureStore(t, sessions)
	dir := index.DefaultDir()

	searchOrder := func(q string) (ids []string, reusedByID map[string]int) {
		t.Helper()
		out, err := captureRun(t, "search", q, "--json")
		if err != nil {
			t.Fatalf("deja search %q --json: %v", q, err)
		}
		var env struct {
			Hits []struct {
				Session struct {
					ID string `json:"id"`
				} `json:"session"`
				Reused int `json:"reused"`
			} `json:"hits"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("unmarshal search output: %v\n%s", err, out)
		}
		reusedByID = make(map[string]int, len(env.Hits))
		for _, h := range env.Hits {
			ids = append(ids, h.Session.ID)
			reusedByID[h.Session.ID] = h.Reused
		}
		return ids, reusedByID
	}

	// Baseline: focused single-topic sessions rank first before reuse accumulates.
	if ids, _ := searchOrder("anemometer calibration drift"); len(ids) < 2 || ids[0] != "anemfocus1" {
		t.Fatalf("baseline anemometer order = %v, want anemfocus1 first", ids)
	}
	if ids, _ := searchOrder("pgbouncer transaction pooling"); len(ids) < 2 || ids[0] != "pgfocused1" {
		t.Fatalf("baseline pgbouncer order = %v, want pgfocused1 first", ids)
	}

	// Agent recalls anemometer calibration drift, opens marathon01 by session ID
	// repeatedly (inheriting the recall topic), and runs blame on anemometer.go.
	recallArg := []byte(`{"mode":"recall","q":"anemometer calibration drift"}`)
	if _, err := callMCPTool(dir, "deja", recallArg); err != nil {
		t.Fatalf("mcp recall: %v", err)
	}
	ctxIDArg := []byte(`{"mode":"context","q":"marathon01"}`)
	for range 5 {
		if _, err := callMCPTool(dir, "deja", ctxIDArg); err != nil {
			t.Fatalf("mcp context by id: %v", err)
		}
	}
	blameArg := []byte(`{"mode":"blame","path":"internal/sensor/anemometer.go"}`)
	if _, err := callMCPTool(dir, "deja", blameArg); err != nil {
		t.Fatalf("mcp blame: %v", err)
	}

	// Matching topic: marathon01 now leads both CLI search and MCP recall.
	anemIDs, anemReused := searchOrder("anemometer calibration drift")
	if len(anemIDs) < 2 || anemIDs[0] != "marathon01" || anemReused["marathon01"] < 6 {
		t.Fatalf("post-reuse anemometer search = %v (reused=%v), want marathon01 first with >=6", anemIDs, anemReused)
	}
	mcpAnem, err := callMCPTool(dir, "deja", recallArg)
	if err != nil {
		t.Fatalf("post-reuse mcp recall anemometer: %v", err)
	}
	if iM, iF := strings.Index(mcpAnem, "marathon01"), strings.Index(mcpAnem, "anemfocus1"); iM < 0 || (iF >= 0 && iM > iF) {
		t.Fatalf("MCP recall anemometer did not rank marathon01 ahead of anemfocus1:\n%s", mcpAnem)
	}

	// Unrelated topic on the same marathon session: pgfocused1 stays #1 and
	// marathon01 receives zero reuse credit on pgbouncer.
	pgIDs, pgReused := searchOrder("pgbouncer transaction pooling")
	if len(pgIDs) < 2 || pgIDs[0] != "pgfocused1" || pgReused["marathon01"] != 0 {
		t.Fatalf("post-reuse pgbouncer search = %v (reused=%v), want pgfocused1 first and marathon01 reused=0", pgIDs, pgReused)
	}
	pgRecallArg := []byte(`{"mode":"recall","q":"pgbouncer transaction pooling"}`)
	mcpPG, err := callMCPTool(dir, "deja", pgRecallArg)
	if err != nil {
		t.Fatalf("post-reuse mcp recall pgbouncer: %v", err)
	}
	if iF, iM := strings.Index(mcpPG, "pgfocused1"), strings.Index(mcpPG, "marathon01"); iF < 0 || (iM >= 0 && iF > iM) {
		t.Fatalf("MCP recall pgbouncer did not keep pgfocused1 ahead of marathon01:\n%s", mcpPG)
	}
	ctxPG, err := captureRun(t, "ctx", "pgbouncer transaction pooling")
	if err != nil {
		t.Fatalf("post-reuse deja ctx pgbouncer: %v", err)
	}
	if !strings.Contains(ctxPG, "pgfocused1") || strings.Contains(ctxPG, "changelog formatting") {
		t.Fatalf("deja ctx pgbouncer did not stay on pgfocused1:\n%s", ctxPG)
	}

	// Usage log carries KindBlame session IDs and hashed qtags without plaintext queries.
	raw, err := os.ReadFile(usage.Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	rawText := string(raw)
	for _, secret := range []string{"anemometer", "calibration", "pgbouncer", "pooling"} {
		if strings.Contains(rawText, secret) {
			t.Fatalf("plaintext query term %q leaked into %s:\n%s", secret, usage.Path(dir), rawText)
		}
	}
	events := usage.Events(dir, 20)
	sawBlameWithTags := false
	for _, e := range events {
		if e.Kind == usage.KindBlame && slices.Contains(e.SessionIDs, "marathon01") && len(e.QueryTags) > 0 {
			sawBlameWithTags = true
			break
		}
	}
	if !sawBlameWithTags {
		t.Fatalf("expected KindBlame event with marathon01 ID and qtags, got %+v", events)
	}
}
