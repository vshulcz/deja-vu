package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/termwidth"
)

func TestCompilerSymbolSignatureLineDedupsAndCaps(t *testing.T) {
	root := t.TempDir()
	goFile := filepath.Join(root, "pkg", "api.go")
	writeFileMkdir(t, goFile, "package pkg\n\nfunc RealTargetFn() {}\n")

	var b strings.Builder
	// Repeat the same missing symbol many times; dedup must keep it to one probe.
	for range 10 {
		b.WriteString("pkg/caller.go:1:1: undefined: MissingAlpha\n")
	}
	// Three more distinct missing symbols hit the 4-probe cap.
	b.WriteString("pkg/caller.go:2:1: undefined: MissingBravo\n")
	b.WriteString("pkg/caller.go:3:1: undefined: MissingCharlie\n")
	b.WriteString("pkg/caller.go:4:1: undefined: MissingDelta\n")
	// Fifth distinct symbol matches RealTargetFn and must stay past the cap.
	b.WriteString("pkg/caller.go:5:1: undefined: RealTargetFn\n")

	if got := compilerSymbolSignatureLine(root, b.String(), policy.Load()); got != "" {
		t.Fatalf("expected 4-probe cap to stop before RealTargetFn, got %q", got)
	}

	// Verify marker-line cap of 64 lines stops scanning even with empty symbols.
	var many strings.Builder
	for i := range 70 {
		fmt.Fprintf(&many, "pkg/x.go:%d:1: undefined: x\n", i+1)
	}
	many.WriteString("pkg/caller.go:99:1: undefined: RealTargetFn\n")
	if got := compilerSymbolSignatureLine(root, many.String(), policy.Load()); got != "" {
		t.Fatalf("expected 64-marker-line cap to stop before RealTargetFn, got %q", got)
	}

	// With dedup keeping probes under the cap, RealTargetFn is found.
	var dedup strings.Builder
	for range 10 {
		dedup.WriteString("pkg/caller.go:1:1: undefined: MissingAlpha\n")
	}
	dedup.WriteString("pkg/caller.go:2:1: undefined: RealTargetFn\n")
	if got := compilerSymbolSignatureLine(root, dedup.String(), policy.Load()); !strings.Contains(got, "func RealTargetFn()") {
		t.Fatalf("expected deduped MissingAlpha to allow RealTargetFn lookup, got %q", got)
	}
}

func TestQuoteWithinLongStringAndNarrowWidth(t *testing.T) {
	long := strings.Repeat("alpha-beta-gamma ", 40)
	for _, width := range []int{1, 2, 3, 12, 34} {
		got := quoteWithin(long, width)
		if cols := termwidth.Columns(got); cols > width && width >= termwidth.Columns(`"…"`) {
			t.Errorf("quoteWithin(long, %d) = %q (%d cols), exceeds width", width, got, cols)
		}
		if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
			t.Errorf("quoteWithin(long, %d) = %q, not quoted", width, got)
		}
	}
	if got := quoteWithin("short", 20); got != `"short"` {
		t.Errorf("quoteWithin(short, 20) = %q, want %q", got, `"short"`)
	}
}

func TestLoadBoundedHookExperienceCachesStableStore(t *testing.T) {
	idxDir, repoRoot, _, _ := buildColdRepoExperienceStore(t, false)
	clearHookExpMemo()
	t.Cleanup(clearHookExpMemo)

	projects := []string{filepath.Base(repoRoot)}
	cachePath := hookExpCachePath(idxDir, projects)
	_ = os.Remove(cachePath)

	_ = loadBoundedHookExperience(idxDir, repoRoot, policy.Load(), projects, true)
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected cache file %s written for stable store: %v", cachePath, err)
	}
}
