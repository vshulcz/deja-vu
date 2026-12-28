package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/search"
)

func TestResolveQueryScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	tildeDir := filepath.Join(home, "work", "sample-repo")
	if err := os.MkdirAll(tildeDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", tildeDir, err)
	}

	t.Run("global env widens only when respected and project empty", func(t *testing.T) {
		t.Setenv("DEJA_RECALL_GLOBAL", "1")
		cwd := filepath.Join(t.TempDir(), "proj-a")

		globalScope, err := ResolveQueryScope(QueryScopeInput{
			CWD:              cwd,
			RespectGlobalEnv: true,
		})
		if err != nil {
			t.Fatalf("ResolveQueryScope global: %v", err)
		}
		if !globalScope.Global || len(globalScope.Projects) != 0 {
			t.Fatalf("got Global=%v Projects=%v, want Global=true Projects=nil", globalScope.Global, globalScope.Projects)
		}
		if globalScope.CanWidenToMachine() {
			t.Fatal("global scope should not report CanWidenToMachine=true")
		}

		scopedNoEnv, err := ResolveQueryScope(QueryScopeInput{
			CWD:              cwd,
			RespectGlobalEnv: false,
		})
		if err != nil {
			t.Fatalf("ResolveQueryScope no RespectGlobalEnv: %v", err)
		}
		if scopedNoEnv.Global || !scopedNoEnv.CanWidenToMachine() || scopedNoEnv.Name() == "" {
			t.Fatalf("expected project scope when RespectGlobalEnv=false, got %+v", scopedNoEnv)
		}

		explicitWithEnv, err := ResolveQueryScope(QueryScopeInput{
			CWD:              cwd,
			Project:          "sample",
			RespectGlobalEnv: true,
		})
		if err != nil {
			t.Fatalf("ResolveQueryScope explicit project with env: %v", err)
		}
		if explicitWithEnv.Global || explicitWithEnv.CanWidenToMachine() {
			t.Fatalf("expected explicit project to override DEJA_RECALL_GLOBAL, got %+v", explicitWithEnv)
		}
	})

	t.Run("all projects widens to global with empty projects", func(t *testing.T) {
		scope, err := ResolveQueryScope(QueryScopeInput{
			CWD:         filepath.Join(t.TempDir(), "proj-b"),
			Project:     "ignored",
			AllProjects: true,
		})
		if err != nil {
			t.Fatalf("ResolveQueryScope AllProjects: %v", err)
		}
		if !scope.Global || len(scope.Projects) != 0 || scope.Name() != "" {
			t.Fatalf("expected global empty scope, got %+v", scope)
		}
		if !scope.MatchesProject("anything/at/all") {
			t.Fatal("empty project scope should match every record project")
		}
	})

	t.Run("explicit project forms", func(t *testing.T) {
		posixScope, err := ResolveQueryScope(QueryScopeInput{Project: "/Users/alex/work/sample-repo"})
		if err != nil {
			t.Fatalf("posix path: %v", err)
		}
		if !strings.HasSuffix(filepath.ToSlash(posixScope.ProjectDir), "/Users/alex/work/sample-repo") {
			t.Fatalf("posix ProjectDir = %q", posixScope.ProjectDir)
		}
		if !posixScope.MatchesProject("work/sample-repo") {
			t.Fatalf("posix Projects = %v, want match for work/sample-repo", posixScope.Projects)
		}

		tildeScope, err := ResolveQueryScope(QueryScopeInput{Project: "~/work/sample-repo"})
		if err != nil {
			t.Fatalf("tilde path: %v", err)
		}
		if tildeScope.ProjectDir != filepath.Clean(tildeDir) {
			t.Fatalf("tilde ProjectDir = %q, want %q", tildeScope.ProjectDir, filepath.Clean(tildeDir))
		}
		if !tildeScope.MatchesProject("work/sample-repo") {
			t.Fatalf("tilde Projects = %v, want match for work/sample-repo", tildeScope.Projects)
		}

		winScope, err := ResolveQueryScope(QueryScopeInput{Project: `C:\work\team-a\atlas`})
		if err != nil {
			t.Fatalf("windows drive path: %v", err)
		}
		if !slices.Contains(winScope.Projects, "team-a/atlas") || !slices.Contains(winScope.Projects, "atlas") {
			t.Fatalf("windows drive Projects = %v, want team-a/atlas and atlas", winScope.Projects)
		}
		if !winScope.MatchesProject("team-a/atlas") || !winScope.MatchesProject("atlas") {
			t.Fatalf("windows drive scope should match team-a/atlas and bare atlas, got Projects=%v", winScope.Projects)
		}
		if winScope.MatchesProject("team-b/atlas") || winScope.MatchesProject("team-a/atlas-demo") {
			t.Fatalf("windows drive scope leaked into conflicting owner or hyphenated sibling, Projects=%v", winScope.Projects)
		}

		subScope, err := ResolveQueryScope(QueryScopeInput{Project: "sample"})
		if err != nil {
			t.Fatalf("substring project: %v", err)
		}
		if subScope.ProjectDir != "" || !slices.Equal(subScope.Projects, []string{"sample"}) {
			t.Fatalf("substring scope = %+v, want empty dir and [sample]", subScope)
		}
		if !subScope.MatchesProject("org/SAMPLE") || subScope.MatchesProject("org/SAMPLE-repo") || subScope.MatchesProject("org/other") {
			t.Fatalf("unexpected MatchesProject behavior for %+v", subScope)
		}
	})

	t.Run("live lineage callback and ApplyToSearch", func(t *testing.T) {
		cutAt := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
		idxDir := t.TempDir()
		calls := 0
		scope, err := ResolveQueryScope(QueryScopeInput{
			IndexDir:           idxDir,
			Project:            "sample",
			Harness:            "notes",
			IncludeLiveLineage: true,
			LiveLineageCut: func(indexDir string) (map[string]bool, map[string]time.Time) {
				calls++
				if indexDir != idxDir {
					t.Errorf("LiveLineageCut indexDir = %q, want %q", indexDir, idxDir)
				}
				return map[string]bool{"live-1": true}, map[string]time.Time{"fork-1": cutAt}
			},
		})
		if err != nil {
			t.Fatalf("ResolveQueryScope live: %v", err)
		}
		if calls != 1 {
			t.Fatalf("LiveLineageCut calls = %d, want 1", calls)
		}
		if scope.Harness != "deja" {
			t.Fatalf("Harness = %q, want deja", scope.Harness)
		}

		var opts search.Options
		scope.ApplyToSearch(&opts)
		if opts.Harness != "deja" || !slices.Equal(opts.Projects, []string{"sample"}) {
			t.Fatalf("ApplyToSearch options mismatch: %+v", opts)
		}
		if !opts.ExcludeSessions["live-1"] || !opts.ExcludeUpTo["fork-1"].Equal(cutAt) {
			t.Fatalf("ApplyToSearch exclusions mismatch: %+v", opts)
		}
		// Mutating opts.Projects must not mutate scope.Projects.
		opts.Projects[0] = "changed"
		if scope.Projects[0] != "sample" {
			t.Fatalf("ApplyToSearch aliased scope.Projects: %v", scope.Projects)
		}
		scope.ApplyToSearch(nil)
	})
}

func TestCheckHarnessAndRole(t *testing.T) {
	h := "notes"
	if err := CheckHarness(&h); err != nil || h != "deja" {
		t.Fatalf("CheckHarness(notes) = (%q, %v), want (deja, nil)", h, err)
	}
	empty := ""
	if err := CheckHarness(&empty); err != nil {
		t.Fatalf("CheckHarness empty: %v", err)
	}
	claude := "claude"
	if err := CheckHarness(&claude); err != nil {
		t.Fatalf("CheckHarness claude: %v", err)
	}
	bad := "no-such-harness"
	if err := CheckHarness(&bad); err == nil {
		t.Fatal("CheckHarness accepted unknown harness")
	}

	if err := CheckRole(""); err != nil {
		t.Fatalf("CheckRole empty: %v", err)
	}
	roles := KnownRoles()
	if len(roles) < 5 {
		t.Fatalf("KnownRoles returned %d items, want >= 5", len(roles))
	}
	for _, r := range roles {
		if err := CheckRole(r); err != nil {
			t.Fatalf("CheckRole(%q) failed: %v", r, err)
		}
	}
	if err := CheckRole("toool"); err == nil {
		t.Fatal("CheckRole accepted unknown role")
	}
	// Mutating the returned slice must not alter KnownRoles() or CheckRole().
	saved := roles[0]
	roles[0] = "corrupted-role"
	if err := CheckRole(saved); err != nil {
		t.Fatalf("KnownRoles slice mutation corrupted validation for %q: %v", saved, err)
	}
	if slices.Contains(KnownRoles(), "corrupted-role") {
		t.Fatal("KnownRoles returned an uncloned internal slice")
	}
}

func TestFilterSliceByLive(t *testing.T) {
	type item struct {
		id      string
		updated time.Time
	}
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	items := []item{
		{id: "live", updated: t0.Add(time.Hour)},
		{id: "fork-before", updated: t0.Add(-time.Minute)},
		{id: "fork-equal", updated: t0},
		{id: "fork-newer", updated: t0.Add(time.Second)},
		{id: "other", updated: t0},
	}
	meta := func(it item) (string, time.Time) { return it.id, it.updated }

	unchanged := FilterSliceByLive(slices.Clone(items), nil, nil, meta)
	if len(unchanged) != len(items) {
		t.Fatalf("empty filters len = %d, want %d", len(unchanged), len(items))
	}

	got := FilterSliceByLive(
		slices.Clone(items),
		map[string]bool{"live": true},
		map[string]time.Time{
			"fork-before": t0,
			"fork-equal":  t0,
			"fork-newer":  t0,
		},
		meta,
	)
	ids := make([]string, 0, len(got))
	for _, it := range got {
		ids = append(ids, it.id)
	}
	if !slices.Equal(ids, []string{"fork-newer", "other"}) {
		t.Fatalf("filtered ids = %v, want [fork-newer other]", ids)
	}
}

func TestScopeEdgeCases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if err := CheckHarness(nil); err != nil {
		t.Fatalf("CheckHarness(nil) = %v, want nil", err)
	}
	if got := ProjectNamesForDir(""); got != nil {
		t.Fatalf("ProjectNamesForDir(\"\") = %v, want nil", got)
	}
	if got := NormalizeProjectName("", ""); got != "" {
		t.Fatalf("NormalizeProjectName(\"\", \"\") = %q, want \"\"", got)
	}
	if got := NormalizeProjectName("plain-label", ""); got != "plain-label" {
		t.Fatalf("NormalizeProjectName(\"plain-label\", \"\") = %q, want \"plain-label\"", got)
	}

	cwd := t.TempDir()
	sub := filepath.Join(cwd, "sub", "child")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	if got := NormalizeProjectName(sub, ""); got == "" || got == sub {
		t.Fatalf("NormalizeProjectName(%q, \"\") = %q, want canonical project label", sub, got)
	}

	if dir, names := ResolveProjectInput("", ""); dir != "" || names != nil {
		t.Fatalf("ResolveProjectInput(\"\", \"\") = (%q, %v), want (\"\", nil)", dir, names)
	}
	if dir, _ := ResolveProjectInput("~", ""); dir != home {
		t.Fatalf("ResolveProjectInput(\"~\", \"\") = %q, want %q", dir, home)
	}
	if dir, names := ResolveProjectInput(".", cwd); dir != filepath.Clean(cwd) || len(names) == 0 {
		t.Fatalf("ResolveProjectInput(\".\", %q) = (%q, %v), want clean cwd with names", cwd, dir, names)
	}
	if dir, _ := ResolveProjectInput("sub/child", cwd); dir != sub {
		t.Fatalf("ResolveProjectInput(\"sub/child\", %q) = %q, want %q", cwd, dir, sub)
	}
	if _, names := ResolveProjectInput("C:/work/sample", ""); !slices.Contains(names, "work/sample") || !slices.Contains(names, "sample") {
		t.Fatalf("ResolveProjectInput(\"C:/work/sample\", \"\") names = %v, want work/sample and sample", names)
	}
}

func TestResolveQueryScopeCompactedCutoff(t *testing.T) {
	cutoff := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	sc, err := ResolveQueryScope(QueryScopeInput{
		IndexDir:           t.TempDir(),
		CWD:                filepath.Join(t.TempDir(), "proj-c"),
		IncludeLiveLineage: true,
		LiveLineageCut: func(string) (map[string]bool, map[string]time.Time) {
			return map[string]bool{
				"live-compacted": true,
				"live-fresh":     true,
				"live-zero":      true,
			}, nil
		},
		CompactedCutoff: func(_ string, id string) (time.Time, bool) {
			switch id {
			case "live-compacted":
				return cutoff, true
			case "live-zero":
				return time.Time{}, true
			default:
				return time.Time{}, false
			}
		},
	})
	if err != nil {
		t.Fatalf("ResolveQueryScope: %v", err)
	}
	if sc.ExcludeIDs["live-compacted"] || !sc.ExcludeIDs["live-fresh"] || !sc.ExcludeIDs["live-zero"] {
		t.Fatalf("ExcludeIDs = %v, want live-fresh and live-zero only", sc.ExcludeIDs)
	}
	if !sc.ExcludeFrom["live-compacted"].Equal(cutoff) {
		t.Fatalf("ExcludeFrom = %v, want live-compacted at %v", sc.ExcludeFrom, cutoff)
	}
	var opts search.Options
	sc.ApplyToSearch(&opts)
	if !opts.ExcludeSessions["live-fresh"] || !opts.ExcludeFrom["live-compacted"].Equal(cutoff) {
		t.Fatalf("ApplyToSearch ExcludeSessions=%v ExcludeFrom=%v", opts.ExcludeSessions, opts.ExcludeFrom)
	}
}
