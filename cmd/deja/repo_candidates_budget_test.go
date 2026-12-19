package main

import (
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestReleaseCachesClearsHookExpMemo(t *testing.T) {
	storeHookExpMemo("memo-key", []index.ExperienceItem{{Subject: "x"}}, false)
	releaseCaches()

	hookExpMemoMu.Lock()
	remainingMemo := len(hookExpMemo)
	hookExpMemoMu.Unlock()
	if remainingMemo != 0 {
		t.Fatalf("expected releaseCaches to clear hookExpMemo, got %d entries", remainingMemo)
	}
}
