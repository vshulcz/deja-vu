package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompactionPlanQoderIncludesQoderWorkRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_QODER_ROOT", "")

	workProj := filepath.Join(home, ".qoderwork", "projects")
	if err := os.MkdirAll(workProj, 0o755); err != nil {
		t.Fatal(err)
	}
	const id = "184b4595-216f-4525-b648-6b888ce9ee3a"

	plan := compactionPlanQoder(id, true)
	wantDirect := filepath.Join(home, ".qoderwork", id+".jsonl")
	if !slices.Contains(plan.direct, wantDirect) {
		t.Errorf("direct = %v, want %q included", plan.direct, wantDirect)
	}
	hasShallow := slices.ContainsFunc(plan.shallow, func(s compactionShallowSpec) bool {
		return s.dir == workProj && slices.Equal(s.rels, []string{id + ".jsonl"})
	})
	if !hasShallow {
		t.Errorf("shallow = %+v, want dir %q with rel %q", plan.shallow, workProj, id+".jsonl")
	}
	if unsafe := compactionPlanQoder("../x", false); len(unsafe.direct)+len(unsafe.shallow) != 0 {
		t.Errorf("unsafe id returned non-empty plan: %+v", unsafe)
	}

	// Explicit DEJA_QODER_ROOT stays isolated from ~/.qoderwork.
	pinned := filepath.Join(t.TempDir(), "pinned-qoder")
	t.Setenv("DEJA_QODER_ROOT", pinned)
	pinnedPlan := compactionPlanQoder(id, true)
	if slices.Contains(pinnedPlan.direct, wantDirect) {
		t.Errorf("pinned direct unexpectedly included QoderWork: %v", pinnedPlan.direct)
	}
	if len(pinnedPlan.shallow) != 1 || pinnedPlan.shallow[0].dir != filepath.Join(pinned, "projects") {
		t.Errorf("pinned shallow = %+v, want only %s", pinnedPlan.shallow, filepath.Join(pinned, "projects"))
	}
}
