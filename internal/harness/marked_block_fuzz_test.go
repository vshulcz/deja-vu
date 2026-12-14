package harness_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/harness"
)

const (
	mbFuzzStart = "# deja:start"
	mbFuzzEnd   = "# deja:end"
)

func newFuzzSpec(tb testing.TB, path string) *harness.MarkedBlockSpec {
	tb.Helper()
	return &harness.MarkedBlockSpec{
		HarnessName: "fuzz",
		Path:        path,
		StartMarker: mbFuzzStart,
		EndMarker:   mbFuzzEnd,
		Block:       mbFuzzStart + "\nentry: yes\n" + mbFuzzEnd,
	}
}

// TestCheckMarkersDuplicateDetection verifies that CheckMarkers errors on
// duplicate start or end markers and that Patch and Probe propagate the error.
func TestCheckMarkersDuplicateDetection(t *testing.T) {
	spec := newFuzzSpec(t, filepath.Join(t.TempDir(), "dup.yml"))

	t.Run("duplicate start markers", func(t *testing.T) {
		doc := mbFuzzStart + "\nfirst\n" + mbFuzzEnd + "\n" +
			mbFuzzStart + "\nsecond\n" + mbFuzzEnd + "\n"
		err := spec.CheckMarkers(doc)
		if err == nil || !strings.Contains(err.Error(), "duplicate start") {
			t.Fatalf("CheckMarkers(dup start) = %v, want duplicate start error", err)
		}
		// Patch must propagate the error.
		if _, perr := spec.Patch(doc, spec.Block); perr == nil || !strings.Contains(perr.Error(), "duplicate start") {
			t.Fatalf("Patch(dup start) = %v, want duplicate start error", perr)
		}
	})

	t.Run("duplicate end markers", func(t *testing.T) {
		doc := mbFuzzStart + "\ncontent\n" + mbFuzzEnd + "\n" + mbFuzzEnd + "\n"
		err := spec.CheckMarkers(doc)
		if err == nil || !strings.Contains(err.Error(), "duplicate end") {
			t.Fatalf("CheckMarkers(dup end) = %v, want duplicate end error", err)
		}
	})

	t.Run("single valid pair passes", func(t *testing.T) {
		doc := "preamble\n" + mbFuzzStart + "\ncontent\n" + mbFuzzEnd + "\n"
		if err := spec.CheckMarkers(doc); err != nil {
			t.Fatalf("CheckMarkers(valid pair) = %v, want nil", err)
		}
	})

	t.Run("no markers passes", func(t *testing.T) {
		if err := spec.CheckMarkers("no markers here\n"); err != nil {
			t.Fatalf("CheckMarkers(none) = %v, want nil", err)
		}
	})

	t.Run("Probe and Wire reject duplicate markers", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "dup.yml")
		doc := mbFuzzStart + "\nfirst\n" + mbFuzzEnd + "\n" +
			mbFuzzStart + "\nsecond\n" + mbFuzzEnd + "\n"
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		s := newFuzzSpec(t, path)
		if _, err := s.Probe(); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("Probe(dup) = %v, want duplicate error", err)
		}
		if _, err := s.Wire(); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("Wire(dup) = %v, want duplicate error", err)
		}
		if _, err := s.Unwire(); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("Unwire(dup) = %v, want duplicate error", err)
		}
	})
}

// TestRespectDocEndPlacement verifies that Patch inserts the block before the
// YAML document-end marker even when the original block sat after it.
func TestRespectDocEndPlacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cordis.patch.yml")

	const start = "# deja mcp:start"
	const end = "# deja mcp:end"
	spec := &harness.MarkedBlockSpec{
		HarnessName:   "dsh",
		Path:          path,
		StartMarker:   start,
		EndMarker:     end,
		RespectDocEnd: true,
		Block:         start + "\n- id: mcp\n" + end,
	}

	// Block originally sits after ...: Wire must relocate it before ...
	doc := "- id: user\n...\n" + start + "\n- id: old\n" + end + "\n"
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := spec.Wire(); err != nil {
		t.Fatalf("Wire(block after ...) = %v", err)
	}
	wired, _ := os.ReadFile(path)
	startIdx := bytes.Index(wired, []byte(start))
	docEndIdx := bytes.Index(wired, []byte("..."))
	if startIdx < 0 || docEndIdx < 0 || startIdx >= docEndIdx {
		t.Fatalf("block not placed before ...: startIdx=%d docEndIdx=%d\n%s", startIdx, docEndIdx, wired)
	}

	// New insertion (no prior block) with doc-end present goes before ...
	doc2 := "- id: user\n...\n"
	if err := os.WriteFile(path, []byte(doc2), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := spec.Wire(); err != nil {
		t.Fatalf("Wire(no block, has ...) = %v", err)
	}
	wired2, _ := os.ReadFile(path)
	startIdx2 := bytes.Index(wired2, []byte(start))
	docEndIdx2 := bytes.Index(wired2, []byte("..."))
	if startIdx2 < 0 || docEndIdx2 < 0 || startIdx2 >= docEndIdx2 {
		t.Fatalf("new block not placed before ...: startIdx=%d docEndIdx=%d\n%s", startIdx2, docEndIdx2, wired2)
	}
}

// TestStripLinesEmptyOutput verifies that StripLines returns "" for a document
// that consists entirely of line-marker blocks, not a stray "\n".
func TestStripLinesEmptyOutput(t *testing.T) {
	const marker = "# deja hook"
	// Use StopPrefixes that do NOT match the block content so the entire
	// document is consumed by StripLines, leaving an empty output.
	spec := &harness.MarkedBlockSpec{
		HarnessName:  "kimi",
		Path:         filepath.Join(t.TempDir(), "hooks.toml"),
		LineMarker:   marker,
		StopPrefixes: []string{"[STOP]"},
		Block:        marker + "\n[[hooks]]\nevent = \"End\"\n",
	}

	// A document consisting only of the managed block (no stop prefix) strips to "".
	doc := marker + "\n[[hooks]]\nevent = \"End\"\n"
	got := spec.StripLines(doc)
	if got != "" {
		t.Fatalf("StripLines(only-marker doc) = %q, want %q", got, "")
	}

	// An empty document strips to "".
	if got2 := spec.StripLines(""); got2 != "" {
		t.Fatalf("StripLines(\"\") = %q, want %q", got2, "")
	}
}

// TestWireUnwireCycleIdempotent verifies that repeated Wire/Unwire calls on
// paired-fence and line-marker specs are idempotent and do not accumulate blocks.
func TestWireUnwireCycleIdempotent(t *testing.T) {
	t.Run("paired-fence mode", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "cordis.patch.yml")
		if err := os.WriteFile(path, []byte("- id: user\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := newFuzzSpec(t, path)

		for i := range 3 {
			if _, err := spec.Wire(); err != nil {
				t.Fatalf("Wire round %d: %v", i, err)
			}
		}
		wired, _ := os.ReadFile(path)
		count := strings.Count(string(wired), mbFuzzStart)
		if count != 1 {
			t.Fatalf("expected 1 start marker after 3 Wires, got %d:\n%s", count, wired)
		}

		for i := range 3 {
			if _, err := spec.Unwire(); err != nil {
				t.Fatalf("Unwire round %d: %v", i, err)
			}
		}
		unwired, _ := os.ReadFile(path)
		if strings.Contains(string(unwired), mbFuzzStart) {
			t.Fatalf("start marker still present after 3 Unwires:\n%s", unwired)
		}
	})

	t.Run("line-marker mode", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "hooks.toml")
		if err := os.WriteFile(path, []byte("[other]\nx = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		const marker = "# deja hook"
		spec := &harness.MarkedBlockSpec{
			HarnessName:  "kimi",
			Path:         path,
			LineMarker:   marker,
			StopPrefixes: []string{"[other]"},
			Block:        marker + "\n[[hooks]]\nevent = \"End\"\n",
		}

		for i := range 3 {
			if _, err := spec.Wire(); err != nil {
				t.Fatalf("Wire round %d: %v", i, err)
			}
		}
		wired, _ := os.ReadFile(path)
		if strings.Count(string(wired), marker) != 1 {
			t.Fatalf("expected 1 marker after 3 Wires:\n%s", wired)
		}

		for i := range 3 {
			if _, err := spec.Unwire(); err != nil {
				t.Fatalf("Unwire round %d: %v", i, err)
			}
		}
		unwired, _ := os.ReadFile(path)
		if strings.Contains(string(unwired), marker) {
			t.Fatalf("marker still present after 3 Unwires:\n%s", unwired)
		}
	})
}

// TestPatchUnmatchedMarkers verifies CheckMarkers error messages for each
// missing/inverted case.
func TestPatchUnmatchedMarkers(t *testing.T) {
	spec := newFuzzSpec(t, filepath.Join(t.TempDir(), "x.yml"))

	for _, tc := range []struct {
		name    string
		doc     string
		wantMsg string
	}{
		{
			name:    "only end marker",
			doc:     mbFuzzEnd + "\n",
			wantMsg: "has no start marker —",
		},
		{
			name:    "only start marker",
			doc:     mbFuzzStart + "\ncontent\n",
			wantMsg: "has no end marker —",
		},
		{
			name:    "end above start",
			doc:     mbFuzzEnd + "\n" + mbFuzzStart + "\n",
			wantMsg: "end marker above its start marker —",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := spec.CheckMarkers(tc.doc)
			if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("CheckMarkers(%q) = %v, want %q", tc.name, err, tc.wantMsg)
			}
		})
	}
}

// TestPlanWireAndPlanUnwire verifies PlanWire/PlanUnwire return consistent
// results without touching disk.
func TestPlanWireAndPlanUnwire(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.yml")
	initial := "- id: user\n"
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := newFuzzSpec(t, path)

	old, next, _, err := spec.PlanWire()
	if err != nil {
		t.Fatalf("PlanWire: %v", err)
	}
	if string(old) != initial {
		t.Fatalf("PlanWire old = %q, want %q", old, initial)
	}
	if !strings.Contains(string(next), mbFuzzStart) {
		t.Fatalf("PlanWire next missing start marker: %q", next)
	}
	// Disk must be unchanged.
	onDisk, _ := os.ReadFile(path)
	if string(onDisk) != initial {
		t.Fatalf("PlanWire mutated disk: %q", onDisk)
	}

	// Now actually wire, then test PlanUnwire.
	if _, werr := spec.Wire(); werr != nil {
		t.Fatal(werr)
	}
	wiredBytes, _ := os.ReadFile(path)
	old2, next2, changed, err := spec.PlanUnwire()
	if err != nil {
		t.Fatalf("PlanUnwire: %v", err)
	}
	if !bytes.Equal(old2, wiredBytes) {
		t.Fatalf("PlanUnwire old mismatch")
	}
	if !changed {
		t.Fatalf("PlanUnwire changed = false, want true")
	}
	if strings.Contains(string(next2), mbFuzzStart) {
		t.Fatalf("PlanUnwire next still has start marker: %q", next2)
	}
}

// FuzzMarkedBlock is a fuzz target that exercises CheckMarkers, Patch,
// StripLines, and the full Probe/PlanWire/PlanUnwire/Wire/Unwire lifecycle
// under arbitrary CRLF/LF inputs.
func FuzzMarkedBlock(f *testing.F) {
	// Seed corpus: empty, only markers, duplicate markers, CRLF variants, doc-end.
	f.Add("", false)
	f.Add(mbFuzzStart+"\nentry: yes\n"+mbFuzzEnd+"\n", false)
	f.Add(mbFuzzStart+"\r\nentry: yes\r\n"+mbFuzzEnd+"\r\n", false)
	f.Add("preamble\n"+mbFuzzStart+"\nentry: yes\n"+mbFuzzEnd+"\npostamble\n", false)
	f.Add("---\ncontent\n...\n", true)
	f.Add("---\ncontent\n...\n"+mbFuzzStart+"\nentry: yes\n"+mbFuzzEnd+"\n", true)
	f.Add(mbFuzzStart+"\nfirst\n"+mbFuzzEnd+"\n"+mbFuzzStart+"\nsecond\n"+mbFuzzEnd+"\n", false)
	f.Add(mbFuzzEnd+"\n"+mbFuzzStart+"\nentry\n", false)
	f.Add("", true)

	f.Fuzz(func(t *testing.T, doc string, respectDocEnd bool) {
		// Guard: only valid UTF-8 inputs.
		if !utf8.ValidString(doc) {
			t.Skip()
		}

		dir := t.TempDir()
		path := filepath.Join(dir, "fuzz.yml")

		spec := &harness.MarkedBlockSpec{
			HarnessName:   "fuzz",
			Path:          path,
			StartMarker:   mbFuzzStart,
			EndMarker:     mbFuzzEnd,
			Block:         mbFuzzStart + "\nentry: yes\n" + mbFuzzEnd,
			RespectDocEnd: respectDocEnd,
		}

		// CheckMarkers must not panic.
		_ = spec.CheckMarkers(doc)

		// Patch must not panic; on success the result must contain the block.
		if patched, err := spec.Patch(doc, spec.Block); err == nil {
			if !strings.Contains(patched, mbFuzzStart) {
				t.Errorf("Patch result missing start marker")
			}
			// A non-empty patch result must end with exactly one newline.
			if patched != "" && !strings.HasSuffix(patched, "\n") {
				t.Errorf("Patch result does not end with newline: %q", patched)
			}
		}

		// StripLines must not panic; result must not end with "\n" when it
		// would otherwise be empty.
		stripped := spec.StripLines(doc)
		if stripped == "\n" {
			t.Errorf("StripLines returned stray newline for doc %q", doc)
		}

		// Full lifecycle via disk: Probe/PlanWire/Wire/PlanUnwire/Unwire.
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _ = spec.Probe()
		_, _, _, _ = spec.PlanWire()
		if _, err := spec.Wire(); err == nil {
			wired, _ := os.ReadFile(path)
			wiredDoc := string(wired)
			// After a successful Wire the output must contain a proper start
			// marker line (not just a substring inside another token).
			startLinePresent := false
			for ln := range strings.SplitSeq(wiredDoc, "\n") {
				if strings.TrimSpace(ln) == mbFuzzStart ||
					strings.HasPrefix(strings.TrimSpace(ln), mbFuzzStart) {
					startLinePresent = true
					break
				}
			}
			if !startLinePresent {
				t.Errorf("Wire produced doc without start-marker line:\n%s", wiredDoc)
			}
			_, _, _, _ = spec.PlanUnwire()
			if _, err2 := spec.Unwire(); err2 == nil {
				// After Unwire, no proper start-marker line must remain.
				after, _ := os.ReadFile(path)
				afterDoc := string(after)
				for ln := range strings.SplitSeq(afterDoc, "\n") {
					tl := strings.TrimSpace(ln)
					if tl == mbFuzzStart || strings.HasPrefix(tl, mbFuzzStart) {
						t.Errorf("Unwire left start-marker line in doc:\n%s", afterDoc)
						break
					}
				}
			}
		}
	})
}
