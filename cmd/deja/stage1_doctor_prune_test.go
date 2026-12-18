package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestStage1DoctorConsolidationAndRemovedFlags(t *testing.T) {
	t.Run("removed_flags_exit_nonzero_with_guidance", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index"))
		repo := t.TempDir()
		initStage1GitRepo(t, repo, map[string]string{"main.go": "package main\nfunc main() {}\n"})
		t.Chdir(repo)

		cases := []struct {
			args []string
			want string
		}{
			{[]string{"blame", "--git-note", "main.go"}, "blame"},
			{[]string{"stats", "--card"}, "stats"},
			{[]string{"stats", "--card=out.svg"}, "stats"},
			{[]string{"stats", "--html"}, "stats"},
			{[]string{"stats", "--html=out.html"}, "stats"},
			{[]string{"stats", "--year"}, "stats"},
			{[]string{"stats", "--impact"}, "stats"},
		}
		for _, tc := range cases {
			_, stderr, err := captureRunBoth(t, tc.args...)
			if err == nil {
				t.Errorf("%v unexpectedly succeeded", tc.args)
				continue
			}
			msg := strings.ToLower(stderr + "\n" + err.Error())
			if !strings.Contains(msg, strings.ToLower(tc.want)) {
				t.Errorf("%v stderr/err %q missing guidance %q", tc.args, msg, tc.want)
			}
		}
	})

	t.Run("zero_arg_subcommands_reject_extra_args", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index"))

		for _, cmd := range []string{"version", "update", "lock", "unlock", "statusline"} {
			_, stderr, err := captureRunBoth(t, cmd, "extra")
			if err == nil {
				t.Errorf("deja %s extra unexpectedly succeeded", cmd)
				continue
			}
			if !strings.Contains(stderr+"\n"+err.Error(), "extra") {
				t.Errorf("deja %s extra error %q should name extra argument", cmd, stderr+"\n"+err.Error())
			}
		}
	})

	t.Run("doctor_sources_and_json", func(t *testing.T) {
		tmp := hermeticEnv(t)
		idxDir := filepath.Join(tmp, "index")
		t.Setenv("DEJA_INDEX_DIR", idxDir)

		projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-Users-alex-app")
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Write one unread transcript containing a token so post-index redaction counts also show up.
		tok := "ghp_" + "DoctorSourcesToken1234567890abcdef"
		sessionFile := filepath.Join(projDir, "s1.jsonl")
		rec := `{"type":"user","message":{"role":"user","content":"token=` + tok + ` build retry pipeline"},"timestamp":"2026-11-10T10:00:00Z","sessionId":"s1","cwd":"/Users/alex/app"}` + "\n"
		if err := os.WriteFile(sessionFile, []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}

		// Before indexing, text output should report the session present on disk.
		out, _, err := captureRunBoth(t, "doctor", "--sources")
		if err != nil {
			t.Fatalf("doctor --sources (before index): %v\n%s", err, out)
		}
		if !strings.Contains(out, "claude") || !strings.Contains(out, "sessions=1") {
			t.Fatalf("doctor --sources missing store or session count:\n%s", out)
		}

		// Build index so redaction happens on disk.
		if eErr := index.Ensure(idxDir, "", false, nil); eErr != nil {
			t.Fatalf("index.Ensure: %v", eErr)
		}

		outAfter, _, err := captureRunBoth(t, "doctor", "--sources")
		if err != nil {
			t.Fatalf("doctor --sources (after index): %v\n%s", err, outAfter)
		}
		if !strings.Contains(outAfter, "redacted=") {
			t.Fatalf("doctor --sources missing redacted= count:\n%s", outAfter)
		}

		// A transcript added after an index exists is reported as unread.
		unreadFile := filepath.Join(projDir, "s2.jsonl")
		rec2 := `{"type":"user","message":{"role":"user","content":"second unindexed session"},"timestamp":"2026-11-10T11:00:00Z","sessionId":"s2","cwd":"/Users/alex/app"}` + "\n"
		if wErr := os.WriteFile(unreadFile, []byte(rec2), 0o644); wErr != nil {
			t.Fatal(wErr)
		}
		outUnread, _, err := captureRunBoth(t, "doctor", "--sources")
		if err != nil {
			t.Fatalf("doctor --sources (with unread session): %v\n%s", err, outUnread)
		}
		if !strings.Contains(strings.ToLower(outUnread), "unread") {
			t.Fatalf("doctor --sources missing unread count:\n%s", outUnread)
		}

		outAll, _, err := captureRunBoth(t, "doctor", "--sources", "--all")
		if err != nil {
			t.Fatalf("doctor --sources --all: %v\n%s", err, outAll)
		}
		if len(outAll) <= len(outAfter) {
			t.Fatalf("expected --sources --all output to include additional inactive stores:\n--sources:\n%s\n--sources --all:\n%s", outAfter, outAll)
		}

		jsonOut, _, err := captureRunBoth(t, "doctor", "--sources", "--json")
		if err != nil {
			t.Fatalf("doctor --sources --json: %v\n%s", err, jsonOut)
		}
		var payload struct {
			Sources []json.RawMessage `json:"sources"`
		}
		if uErr := json.Unmarshal([]byte(jsonOut), &payload); uErr != nil {
			t.Fatalf("doctor --sources --json invalid JSON: %v\n%s", uErr, jsonOut)
		}
		if len(payload.Sources) == 0 {
			t.Fatalf("doctor --sources --json returned empty sources array:\n%s", jsonOut)
		}
	})

	t.Run("doctor_secrets_and_fail_on_secrets_readonly", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index"))

		projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-Users-alex-sec")
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			t.Fatal(err)
		}
		cleanFile := filepath.Join(projDir, "clean.jsonl")
		if err := os.WriteFile(cleanFile, []byte(`{"type":"user","message":{"role":"user","content":"discuss retry backoff"}}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Clean fail-on-secrets exits 0.
		cleanOut, _, err := captureRunBoth(t, "doctor", "--fail-on-secrets", "--json")
		if err != nil {
			t.Fatalf("clean doctor --fail-on-secrets --json failed: %v\n%s", err, cleanOut)
		}
		if !json.Valid([]byte(cleanOut)) {
			t.Fatalf("clean doctor --fail-on-secrets --json invalid JSON:\n%s", cleanOut)
		}

		// Plant credential in transcript; files must never be modified.
		tok := "ghp_" + "DoctorFailSecrets1234567890abcdef"
		leakFile := filepath.Join(projDir, "leak.jsonl")
		rawLeak := `{"type":"user","message":{"role":"user","content":"token=` + tok + `"}}` + "\n"
		if wErr := os.WriteFile(leakFile, []byte(rawLeak), 0o644); wErr != nil {
			t.Fatal(wErr)
		}

		secOut, _, err := captureRunBoth(t, "doctor", "--secrets")
		if err != nil {
			t.Fatalf("doctor --secrets exited non-zero: %v\n%s", err, secOut)
		}
		if !strings.Contains(secOut, "github-token") {
			t.Fatalf("doctor --secrets missing github-token finding:\n%s", secOut)
		}
		if strings.Contains(secOut, tok) {
			t.Fatal("doctor --secrets leaked raw credential")
		}

		secJSON, _, err := captureRunBoth(t, "doctor", "--secrets", "--json")
		if err != nil {
			t.Fatalf("doctor --secrets --json exited non-zero: %v\n%s", err, secJSON)
		}
		if !json.Valid([]byte(secJSON)) || !strings.Contains(secJSON, "github-token") || strings.Contains(secJSON, tok) {
			t.Fatalf("unexpected doctor --secrets --json output:\n%s", secJSON)
		}

		// --fail-on-secrets exits non-zero when credential is present.
		failOut, _, err := captureRunBoth(t, "doctor", "--fail-on-secrets")
		if err == nil {
			t.Fatalf("dirty doctor --fail-on-secrets unexpectedly exited 0:\n%s", failOut)
		}
		if !strings.Contains(failOut, "github-token") || strings.Contains(failOut, tok) {
			t.Fatalf("unexpected dirty doctor --fail-on-secrets output:\n%s", failOut)
		}

		failJSON, _, err := captureRunBoth(t, "doctor", "--fail-on-secrets", "--json")
		if err == nil {
			t.Fatalf("dirty doctor --fail-on-secrets --json unexpectedly exited 0:\n%s", failJSON)
		}
		if !json.Valid([]byte(failJSON)) || !strings.Contains(failJSON, "github-token") || strings.Contains(failJSON, tok) {
			t.Fatalf("unexpected dirty doctor --fail-on-secrets --json output:\n%s", failJSON)
		}

		afterRaw, readErr := os.ReadFile(leakFile)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(afterRaw) != rawLeak {
			t.Fatal("doctor --secrets/--fail-on-secrets modified transcript file on disk")
		}
	})

	t.Run("doctor_verify_clean_and_broken_wiring", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index"))

		// Nothing wired yet -> exits 0.
		noneOut, _, err := captureRunBoth(t, "doctor", "--verify")
		if err != nil {
			t.Fatalf("doctor --verify with nothing wired failed: %v\n%s", err, noneOut)
		}

		// Wire Claude MCP cleanly -> verify exits 0.
		if _, _, iErr := captureRunBoth(t, "install", "claude", "--no-index"); iErr != nil {
			t.Fatalf("install claude --no-index: %v", iErr)
		}
		okJSON, _, err := captureRunBoth(t, "doctor", "--verify", "--json")
		if err != nil {
			t.Fatalf("clean doctor --verify --json failed: %v\n%s", err, okJSON)
		}
		if !json.Valid([]byte(okJSON)) || !strings.Contains(okJSON, "claude-code") {
			t.Fatalf("unexpected clean doctor --verify --json:\n%s", okJSON)
		}

		// Break wired MCP binary path in ~/.claude.json -> doctor --verify exits non-zero.
		claudeCfgPath := filepath.Join(os.Getenv("HOME"), ".claude.json")
		cfgBytes, err := os.ReadFile(claudeCfgPath)
		if err != nil {
			t.Fatalf("read %s: %v", claudeCfgPath, err)
		}
		var cfg map[string]any
		if uErr := json.Unmarshal(cfgBytes, &cfg); uErr != nil {
			t.Fatal(uErr)
		}
		servers, _ := cfg["mcpServers"].(map[string]any)
		dejaEntry, _ := servers["deja"].(map[string]any)
		if dejaEntry == nil {
			t.Fatalf("expected mcpServers.deja in %s, got: %s", claudeCfgPath, string(cfgBytes))
		}
		brokenCmd, brokenArgs := mcpCommandArgs(filepath.Join(tmp, "missing-deja-binary"))
		dejaEntry["command"] = brokenCmd
		dejaEntry["args"] = brokenArgs
		if got := mcpEntryCommand(map[string]any{"command": `C:\Windows\System32\cmd.exe`, "args": []any{"/c", "/tmp/missing-deja-binary", "mcp"}}); got != "/tmp/missing-deja-binary" {
			t.Fatalf("mcpEntryCommand cmd /c unwrap = %q, want /tmp/missing-deja-binary", got)
		}
		brokenBytes, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if wErr := os.WriteFile(claudeCfgPath, brokenBytes, 0o644); wErr != nil {
			t.Fatal(wErr)
		}

		badOut, _, err := captureRunBoth(t, "doctor", "--verify")
		if err == nil {
			t.Fatalf("doctor --verify with broken binary unexpectedly exited 0:\n%s", badOut)
		}
		badJSON, _, err := captureRunBoth(t, "doctor", "--verify", "--json")
		if err == nil {
			t.Fatalf("doctor --verify --json with broken binary unexpectedly exited 0:\n%s", badJSON)
		}
		if !json.Valid([]byte(badJSON)) {
			t.Fatalf("broken doctor --verify --json invalid JSON:\n%s", badJSON)
		}
	})

	t.Run("doctor_offline_and_secrets_cli_still_work", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index"))

		if out, _, err := captureRunBoth(t, "doctor", "--offline"); err != nil {
			t.Fatalf("doctor --offline failed: %v\n%s", err, out)
		}
		if out, _, err := captureRunBoth(t, "doctor", "--offline", "--json"); err != nil || !json.Valid([]byte(out)) {
			t.Fatalf("doctor --offline --json failed (err=%v):\n%s", err, out)
		}
		if out, _, err := captureRunBoth(t, "secrets"); err != nil {
			t.Fatalf("deja secrets failed: %v\n%s", err, out)
		}
		if out, _, err := captureRunBoth(t, "secrets", "--scrub", "--dry-run"); err != nil {
			t.Fatalf("deja secrets --scrub --dry-run failed: %v\n%s", err, out)
		}
	})

	t.Run("missing_home_refusal_parity", func(t *testing.T) {
		hermeticEnv(t)
		for _, k := range []string{
			"HOME", "USERPROFILE",
			"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
			"APPDATA", "LOCALAPPDATA",
			"DEJA_DATA_DIR", "DEJA_INDEX_DIR",
		} {
			t.Setenv(k, "")
		}

		for _, args := range [][]string{
			{"doctor", "--sources"},
			{"doctor", "--secrets"},
			{"doctor", "--fail-on-secrets"},
			{"doctor", "--deep"},
		} {
			if _, _, err := captureRunBoth(t, args...); err == nil {
				t.Errorf("deja %v unexpectedly succeeded with missing home", args)
			}
		}

		if offOut, _, err := captureRunBoth(t, "doctor", "--offline"); err != nil {
			t.Fatalf("plain doctor --offline failed with missing home: %v\n%s", err, offOut)
		}
	})

	t.Run("doctor_reports_configured_teams_offline", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index"))

		noTeamTxt, _, err := captureRunBoth(t, "doctor", "--offline")
		if err != nil {
			t.Fatalf("doctor --offline without teams failed: %v\n%s", err, noTeamTxt)
		}
		if strings.Contains(noTeamTxt, "\nTeams:\n") {
			t.Fatalf("unexpected Teams section without configured teams:\n%s", noTeamTxt)
		}
		noTeamJSON, _, err := captureRunBoth(t, "doctor", "--offline", "--json")
		if err != nil {
			t.Fatalf("doctor --offline --json without teams failed: %v\n%s", err, noTeamJSON)
		}
		var noTeamMap map[string]any
		if uErr := json.Unmarshal([]byte(noTeamJSON), &noTeamMap); uErr != nil {
			t.Fatalf("decode doctor json: %v\n%s", uErr, noTeamJSON)
		}
		if _, hasTeams := noTeamMap["teams"]; hasTeams {
			t.Fatalf("expected teams key omitted when unconfigured, got %v", noTeamMap["teams"])
		}

		bareRemote := filepath.Join(tmp, "team.git")
		if _, _, initErr := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-doc", "--member", "alice", "--json"); initErr != nil {
			t.Fatalf("team init --bare failed: %v", initErr)
		}

		withTeamTxt, _, err := captureRunBoth(t, "doctor", "--offline")
		if err != nil {
			t.Fatalf("doctor --offline with team failed: %v\n%s", err, withTeamTxt)
		}
		if !strings.Contains(withTeamTxt, "Teams:") || !strings.Contains(withTeamTxt, "acme-doc") {
			t.Fatalf("doctor --offline missing Teams section for acme-doc:\n%s", withTeamTxt)
		}
		withTeamJSON, _, err := captureRunBoth(t, "doctor", "--offline", "--json")
		if err != nil {
			t.Fatalf("doctor --offline --json with team failed: %v\n%s", err, withTeamJSON)
		}
		var withTeamMap struct {
			Teams []doctorTeamStatus `json:"teams"`
		}
		if err := json.Unmarshal([]byte(withTeamJSON), &withTeamMap); err != nil {
			t.Fatalf("decode doctor json with team: %v\n%s", err, withTeamJSON)
		}
		if len(withTeamMap.Teams) != 1 || withTeamMap.Teams[0].ID != "acme-doc" || !strings.HasPrefix(withTeamMap.Teams[0].MemberID, "alice-") {
			t.Fatalf("unexpected doctor json teams payload: %+v", withTeamMap.Teams)
		}
	})
}
