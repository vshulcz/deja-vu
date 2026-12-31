package index

import "testing"

func TestAgentOwnedFileMatchesLogAndOutputSuffixesInAnyCase(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/work/app/build.log", true},
		{"/work/app/BUILD.LOG", true},
		{"/work/app/task.output", true},
		{"/work/app/task.Output", true},
		{"/work/app/catalog", false},
		{"/work/app/LOG.md", false},
		{"/work/app/output.go", false},
	} {
		if got := agentOwnedFile(tc.path); got != tc.want {
			t.Errorf("agentOwnedFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
