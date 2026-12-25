package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/team"
)

func TestValidateQueryRegex(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		wantErr string
	}{
		{name: "valid_alternation", pattern: "foo|bar"},
		{name: "valid_empty", pattern: ""},
		{name: "unclosed_bracket", pattern: "[unclosed", wantErr: `--re "[unclosed" is not a pattern deja can use`},
		{name: "unclosed_paren", pattern: "(", wantErr: `--re "(" is not a pattern deja can use`},
		{name: "unsupported_perl_flag", pattern: "(?x)abc", wantErr: `--re "(?x)abc" is not a pattern deja can use`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateQueryRegex(tc.pattern)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateQueryRegex(%q) = %v, want nil", tc.pattern, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateQueryRegex(%q) = %v, want error containing %q", tc.pattern, err, tc.wantErr)
			}
		})
	}
}

func TestSearchInvalidRegexFailsFastBeforeIndexEnsure(t *testing.T) {
	tmp := hermeticEnv(t)
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := `{"type":"user","message":{"role":"user","content":"grumblewidget retry budget"},"timestamp":"2026-08-01T10:00:00Z","sessionId":"s1","cwd":"/proj"}` + "\n"
	if err := os.WriteFile(filepath.Join(store, "s1.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}

	unbuiltDir := filepath.Join(tmp, "unbuilt-index.db")
	for _, args := range [][]string{
		{"--re", "[unclosed"},
		{"--re", "("},
		{"--re", "[unclosed", "--scope", "team"},
	} {
		err := searchWithOptions(unbuiltDir, args, "", false)
		if err == nil || !strings.Contains(err.Error(), "is not a pattern deja can use") {
			t.Fatalf("searchWithOptions(%v) = %v, want regex pattern error", args, err)
		}
		if index.HasManifest(unbuiltDir) {
			t.Fatalf("searchWithOptions(%v) built index at %s before validating regex", args, unbuiltDir)
		}
	}

	fileAsDir := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badIndexDir := filepath.Join(fileAsDir, "child")
	err := searchWithOptions(badIndexDir, []string{"--re", "[unclosed"}, "", false)
	if err == nil || !strings.Contains(err.Error(), `--re "[unclosed" is not a pattern deja can use`) {
		t.Fatalf("searchWithOptions on bad index path = %v, want regex error before ensure", err)
	}
}

func TestTeamSearchInvalidRegexFailsFastBeforeTeamIndexEnsure(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_TEAM_DIR", "")
	t.Setenv("DEJA_TEAM_STATE_DIR", "")
	teamLocal := filepath.Join(tmp, "team-acme")
	if err := os.MkdirAll(teamLocal, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := team.SaveTeamsConfig(team.TeamsConfig{
		Teams: []team.Entry{{ID: "acme", LocalDir: teamLocal}},
	}); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(tmp, "team-index.db")
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "invalid_regex", args: []string{"--re", "[unclosed"}, wantErr: `--re "[unclosed" is not a pattern deja can use`},
		{name: "empty_regex", args: []string{"--re"}, wantErr: "team search: query required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := runTeamSearch(dir, tc.args, &out)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("runTeamSearch(%v) = %v, want error containing %q", tc.args, err, tc.wantErr)
			}
			if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
				t.Fatalf("runTeamSearch(%v) created %s before validating regex (stat err=%v)", tc.args, dir, statErr)
			}
		})
	}
}
