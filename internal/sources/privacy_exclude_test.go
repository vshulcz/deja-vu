package sources

import (
	"reflect"
	"strings"
	"testing"
)

func TestExclusionPatternsBOMAndLargeLines(t *testing.T) {
	const bom = "\xef\xbb\xbf"

	t.Run("BOM on leading comment line is ignored", func(t *testing.T) {
		privacyHome(t)
		writeExcludeFile(t, bom+"# leading comment\nsecret-proj\n")

		got := ExclusionPatterns()
		want := []string{"secret-proj"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ExclusionPatterns() = %v, want %v", got, want)
		}
		if ExcludedProject("# leading comment") {
			t.Fatal("BOM-prefixed comment was treated as a literal exclusion pattern")
		}
	})

	t.Run("BOM on leading harness rule is recognized", func(t *testing.T) {
		privacyHome(t)
		writeExcludeFile(t, bom+"harness:OpenCode\n")

		if !HarnessExcluded("opencode") {
			t.Fatal("BOM-prefixed harness:OpenCode was not recognized by HarnessExcluded")
		}
		if !NewExcluder().Empty() {
			t.Fatalf("NewExcluder kept BOM-prefixed harness rule as project pattern: %v", NewExcluder().patterns)
		}
	})

	t.Run("BOM on leading project rule is recognized", func(t *testing.T) {
		privacyHome(t)
		writeExcludeFile(t, bom+"Secret\n")

		if !ExcludedProject("secret") {
			t.Fatal("BOM-prefixed Secret rule did not match project secret")
		}
	})

	t.Run("rules after >64KiB line are retained", func(t *testing.T) {
		privacyHome(t)
		longComment := "# " + strings.Repeat("x", 100*1024)
		writeExcludeFile(t, longComment+"\nafter-large-line\nharness:Cursor\n")

		if !ExcludedProject("after-large-line") {
			t.Fatal("project rule after >64 KiB line was dropped")
		}
		if !HarnessExcluded("cursor") {
			t.Fatal("harness rule after >64 KiB line was dropped")
		}
	})

	t.Run("env vars normalize case and whitespace", func(t *testing.T) {
		privacyHome(t)
		t.Setenv("DEJA_EXCLUDE_PROJECTS", " Alpha , BETA/Service , ")
		t.Setenv("DEJA_EXCLUDE_HARNESSES", " Claude , ZED , ")

		gotProjects := ExclusionPatterns()
		wantProjects := []string{"alpha", "beta/service"}
		if !reflect.DeepEqual(gotProjects, wantProjects) {
			t.Fatalf("ExclusionPatterns() = %v, want %v", gotProjects, wantProjects)
		}
		if !ExcludedProject("alpha") || !ExcludedProject("beta/service") {
			t.Fatal("normalized DEJA_EXCLUDE_PROJECTS rules did not match")
		}
		if !HarnessExcluded("claude") || !HarnessExcluded("zed") {
			t.Fatal("normalized DEJA_EXCLUDE_HARNESSES rules did not match")
		}
	})
}
