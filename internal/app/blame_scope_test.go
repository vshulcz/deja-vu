package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestTargetInsideCheckout(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "repo")
	sibling := cwd + "-other"

	cases := []struct {
		name     string
		cwd      string
		fullPath string
		want     bool
	}{
		{name: "empty cwd", cwd: "", fullPath: filepath.Join(cwd, "a.go"), want: false},
		{name: "empty fullPath", cwd: cwd, fullPath: "", want: false},
		{name: "whitespace cwd", cwd: "   ", fullPath: filepath.Join(cwd, "a.go"), want: false},
		{name: "equal path", cwd: cwd, fullPath: cwd, want: true},
		{name: "nested child", cwd: cwd, fullPath: filepath.Join(cwd, "sub", "file.go"), want: true},
		{name: "parent directory", cwd: cwd, fullPath: filepath.Dir(cwd), want: false},
		{name: "sibling prefix trap", cwd: cwd, fullPath: filepath.Join(sibling, "file.go"), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TargetInsideCheckout(tc.cwd, tc.fullPath); got != tc.want {
				t.Fatalf("TargetInsideCheckout(%q, %q) = %v, want %v", tc.cwd, tc.fullPath, got, tc.want)
			}
		})
	}
}

func TestFilterBlameByScope(t *testing.T) {
	hit := func(id, project string) search.BlameHit {
		return search.BlameHit{Session: model.Session{ID: id, Project: project}}
	}
	hitIDs := func(hits []search.BlameHit) []string {
		out := make([]string, 0, len(hits))
		for _, h := range hits {
			out = append(out, h.Session.ID)
		}
		return out
	}

	t.Run("empty scope passes hits through unchanged", func(t *testing.T) {
		hits := []search.BlameHit{hit("s1", "/work/repo"), hit("s2", "/work/other")}
		got := FilterBlameByScope(hits, nil)
		if !slices.Equal(hitIDs(got.Filtered), []string{"s1", "s2"}) {
			t.Fatalf("Filtered = %v, want [s1 s2]", hitIDs(got.Filtered))
		}
		if got.Elsewhere != 0 || got.OnlyElsewhere {
			t.Fatalf("got Elsewhere=%d OnlyElsewhere=%v, want 0, false", got.Elsewhere, got.OnlyElsewhere)
		}
	})

	t.Run("empty hits with non-empty scope", func(t *testing.T) {
		got := FilterBlameByScope(nil, []string{"/work/repo"})
		if len(got.Filtered) != 0 {
			t.Fatalf("Filtered = %v, want empty", got.Filtered)
		}
		if got.Elsewhere != 0 || got.OnlyElsewhere {
			t.Fatalf("got Elsewhere=%d OnlyElsewhere=%v, want 0, false", got.Elsewhere, got.OnlyElsewhere)
		}
	})

	t.Run("mixed hits keeps in-scope hits in order", func(t *testing.T) {
		hits := []search.BlameHit{
			hit("s1", "/work/repo"),
			hit("s2", "/work/other"),
			hit("s3", "/work/repo"),
		}
		got := FilterBlameByScope(hits, []string{"/work/repo"})
		if !slices.Equal(hitIDs(got.Filtered), []string{"s1", "s3"}) {
			t.Fatalf("Filtered = %v, want [s1 s3]", hitIDs(got.Filtered))
		}
		if got.Elsewhere != 1 || got.OnlyElsewhere {
			t.Fatalf("got Elsewhere=%d OnlyElsewhere=%v, want 1, false", got.Elsewhere, got.OnlyElsewhere)
		}
	})

	t.Run("all hits outside scope falls back and sets OnlyElsewhere", func(t *testing.T) {
		hits := []search.BlameHit{hit("s1", "/work/other1"), hit("s2", "/work/other2")}
		got := FilterBlameByScope(hits, []string{"/work/repo"})
		if !slices.Equal(hitIDs(got.Filtered), []string{"s1", "s2"}) {
			t.Fatalf("Filtered = %v, want [s1 s2]", hitIDs(got.Filtered))
		}
		if got.Elsewhere != 2 || !got.OnlyElsewhere {
			t.Fatalf("got Elsewhere=%d OnlyElsewhere=%v, want 2, true", got.Elsewhere, got.OnlyElsewhere)
		}
	})
}
