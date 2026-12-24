package model

import "testing"

func TestSpawnedKind(t *testing.T) {
	for kind, want := range map[string]bool{"sidechain": true, "subagent": true, "subagent_fork": true, "fork": false, "headless": false, "": false} {
		if got := SpawnedKind(kind); got != want {
			t.Errorf("SpawnedKind(%q) = %v, want %v", kind, got, want)
		}
	}
}

func TestHeadlessKind(t *testing.T) {
	for kind, want := range map[string]bool{
		KindHeadless:     true,
		KindSubagent:     false,
		KindSidechain:    false,
		KindSubagentFork: false,
		KindFork:         false,
		"cron":           false,
		"":               false,
	} {
		if got := HeadlessKind(kind); got != want {
			t.Errorf("HeadlessKind(%q) = %v, want %v", kind, got, want)
		}
	}
	if !(&Session{Kind: KindHeadless}).IsHeadless() {
		t.Fatal("Session{Kind: KindHeadless}.IsHeadless() = false, want true")
	}
	if (&Session{Kind: KindSubagent}).IsHeadless() {
		t.Fatal("Session{Kind: KindSubagent}.IsHeadless() = true, want false")
	}
	for kind, want := range map[string]bool{
		KindHeadless:     false,
		KindSubagent:     true,
		KindSidechain:    true,
		KindSubagentFork: true,
		KindFork:         true,
		"cron":           true,
		"":               false,
	} {
		if got := LineageKind(kind); got != want {
			t.Errorf("LineageKind(%q) = %v, want %v", kind, got, want)
		}
	}
}
