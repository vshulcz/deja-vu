//go:build dejabench

package main

import (
	"testing"
)

func TestRunBenchTeamJSON(t *testing.T) {
	if err := runBench([]string{"team", "--json"}); err != nil {
		t.Fatalf("runBench team --json: %v", err)
	}
	rep, err := measureTeamBench()
	if err != nil {
		t.Fatalf("measureTeamBench: %v", err)
	}
	if rep.Cards != 50 || rep.Shards != 3 || rep.Queries != 10 {
		t.Fatalf("unexpected bench counts: %+v", rep)
	}
	if rep.MedianLookupMS >= 50 {
		t.Fatalf("unexpected median lookup latency: %+v", rep)
	}
}
