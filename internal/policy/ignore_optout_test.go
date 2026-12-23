package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// writePolicyFile points Load and Diagnose at a throwaway file holding body.
func writePolicyFile(t *testing.T, body string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_AUTORECALL_LOCAL_ONLY", "")
	path := filepath.Join(home, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", path)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// An omitted key takes the default; `[]` is somebody opting out of it (#6885).
func TestAnEmptyIgnoreListOptsOutOfTheDefault(t *testing.T) {
	const scratch = "/home/u/.claude/jobs/1/tmp/s.jsonl"
	for _, tc := range []struct {
		name, body string
		patterns   []string
		ignored    bool
	}{
		{"omitted", `{}`, defaultIgnore, true},
		{"null", `{"ignore":null}`, defaultIgnore, true},
		{"empty", `{"ignore":[]}`, []string{}, false},
		{"own rule", `{"ignore":["*/scratch/*"]}`, []string{"*/scratch/*"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writePolicyFile(t, tc.body)
			// Twice: the second answer comes out of the memo, through a clone.
			for range 2 {
				p := Load()
				if got := p.IgnorePatterns(); !slices.Equal(got, tc.patterns) {
					t.Fatalf("IgnorePatterns() = %q, want %q", got, tc.patterns)
				}
				if got := p.Ignored(scratch, "app"); got != tc.ignored {
					t.Fatalf("Ignored() = %v, want %v", got, tc.ignored)
				}
			}
			exists, unknown, err := Diagnose()
			if !exists || len(unknown) != 0 || err != nil {
				t.Fatalf("Diagnose() = %v, %q, %v", exists, unknown, err)
			}
			// The opt-out survives being written back out.
			b, err := json.Marshal(Load())
			if err != nil {
				t.Fatal(err)
			}
			var again Policy
			if err := json.Unmarshal(b, &again); err != nil {
				t.Fatal(err)
			}
			if got := again.IgnorePatterns(); !slices.Equal(got, tc.patterns) {
				t.Fatalf("after %s: IgnorePatterns() = %q, want %q", b, got, tc.patterns)
			}
		})
	}
}

// Load never fails and Diagnose is where the failure is said out loud (#6885).
func TestLoadFallsBackWhereDiagnoseReports(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		patterns   []string
		imported   bool
	}{
		{"truncated", `{"ignore":[],"activations":{"search":{"imported":false}}`, defaultIgnore, true},
		{"not json", `ignore: []`, defaultIgnore, true},
		{"wrong type for the file", `[]`, defaultIgnore, true},
		// One mistyped field does not lift the rules that did decode.
		{"wrong type for one field", `{"auto_index":"no","ignore":[],"activations":{"search":{"imported":false}}}`, []string{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writePolicyFile(t, tc.body)
			p := Load()
			if got := p.IgnorePatterns(); !slices.Equal(got, tc.patterns) {
				t.Errorf("IgnorePatterns() = %q, want %q", got, tc.patterns)
			}
			if got := p.Allows(ActivationSearch, "imported:x/app"); got != tc.imported {
				t.Errorf("Allows(imported) = %v, want %v", got, tc.imported)
			}
			if exists, _, err := Diagnose(); !exists || err == nil {
				t.Errorf("Diagnose() = %v, err %v; want the file reported", exists, err)
			}
		})
	}
}
