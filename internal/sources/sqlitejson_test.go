package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func installFakeSQLiteScript(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell sqlite3 fixture is unix-only")
	}
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "sqlite3"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ResetSQLite3Probe()
	t.Cleanup(ResetSQLite3Probe)
}

func TestSQLiteRowErrorSurfacesProcessCrashAndStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX kill -9 fixture is unix-only")
	}
	for _, tc := range []struct {
		name      string
		harness   string
		action    string
		wantSub   string
		forbidSub []string
	}{
		{
			name:      "opencode_sigkill_progress_eof",
			harness:   "opencode",
			action:    `printf 'Progress 24'; kill -9 $$`,
			wantSub:   "killed",
			forbidSub: []string{"bad sqlite json", "schema may have changed"},
		},
		{
			name:      "opencode_sigkill_progr",
			harness:   "opencode",
			action:    `printf 'Progr'; kill -9 $$`,
			wantSub:   "killed",
			forbidSub: []string{"bad sqlite json", "schema may have changed"},
		},
		{
			name:      "opencode_exit1_stderr_progr",
			harness:   "opencode",
			action:    `printf 'Progr'; printf 'Error: out of memory\n' >&2; exit 1`,
			wantSub:   "Error: out of memory",
			forbidSub: []string{"bad sqlite json"},
		},
		{
			name:      "hermes_sigkill_progress_eof",
			harness:   "hermes",
			action:    `printf 'Progress 24'; kill -9 $$`,
			wantSub:   "killed",
			forbidSub: []string{"bad sqlite json", "schema may have changed"},
		},
		{
			name:      "hermes_sigkill_progr",
			harness:   "hermes",
			action:    `printf 'Progr'; kill -9 $$`,
			wantSub:   "killed",
			forbidSub: []string{"bad sqlite json", "schema may have changed"},
		},
		{
			name:      "hermes_exit1_stderr_progr",
			harness:   "hermes",
			action:    `printf 'Progr'; printf 'Error: out of memory\n' >&2; exit 1`,
			wantSub:   "Error: out of memory",
			forbidSub: []string{"bad sqlite json"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hermeticSourcesEnv(t)
			script := "#!/bin/sh\ncase \"$*\" in\n" +
				"*\"json_object('deja',1)\"*) printf '{\"deja\":1}\\n'; exit 0 ;;\n" +
				"*count*) printf '1|1\\n'; exit 0 ;;\n" +
				"*table_info*) printf '0|id|TEXT|0||1\\n1|session_id|TEXT|0||0\\n'; exit 0 ;;\n" +
				"*json_object*) " + tc.action + " ;;\n" +
				"esac\nexit 0\n"
			installFakeSQLiteScript(t, script)

			var err error
			if tc.harness == "opencode" {
				db := OpencodeDB()
				if mkErr := os.MkdirAll(filepath.Dir(db), 0o755); mkErr != nil {
					t.Fatal(mkErr)
				}
				if wErr := os.WriteFile(db, []byte("x"), 0o644); wErr != nil {
					t.Fatal(wErr)
				}
				_, err = ParseOpencodeDB(db)
			} else {
				db := filepath.Join(HermesHome(), "state.db")
				if mkErr := os.MkdirAll(filepath.Dir(db), 0o755); mkErr != nil {
					t.Fatal(mkErr)
				}
				if wErr := os.WriteFile(db, []byte("x"), 0o644); wErr != nil {
					t.Fatal(wErr)
				}
				_, err = ParseHermesDB(db)
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", msg, tc.wantSub)
			}
			for _, bad := range tc.forbidSub {
				if strings.Contains(msg, bad) {
					t.Fatalf("error = %q must not contain %q", msg, bad)
				}
			}
		})
	}
}

func TestSQLiteLiveNonJSONBannerDoesNotDeadlock(t *testing.T) {
	hermeticSourcesEnv(t)
	t.Setenv("DEJA_STORE_TIMEOUT", "0")
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"*\"json_object('deja',1)\"*) printf '{\"deja\":1}\\n'; exit 0 ;;\n" +
		"*count*) printf '1|1\\n'; exit 0 ;;\n" +
		"*json_object*) awk 'BEGIN{for(i=0;i<20000;i++)print \"BANNER LINE NOT JSON\"}' ;;\n" +
		"esac\nexit 0\n"
	installFakeSQLiteScript(t, script)

	db := OpencodeDB()
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	type result struct {
		err error
	}
	ch := make(chan result, 1)
	go func() {
		_, err := ParseOpencodeDB(db)
		ch <- result{err: err}
	}()

	select {
	case res := <-ch:
		if res.err == nil {
			t.Fatal("expected error for non-JSON banner output")
		}
		if !strings.Contains(res.err.Error(), "unexpected non-JSON output on sqlite3 stdout") {
			t.Fatalf("got error %q, want unexpected non-JSON output message", res.err.Error())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ParseOpencodeDB deadlocked on >256 KiB non-JSON sqlite3 stdout")
	}
}

func TestSQLiteReadsIgnoreHostileSQLiterc(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	hermeticSourcesEnv(t)
	home := Home()
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sqliterc"), []byte(".mode box\n.headers on\n.stats on\n.timer on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetSQLite3Probe()
	t.Cleanup(ResetSQLite3Probe)

	db := OpencodeDB()
	execSQLite(t, db, `
create table session (id text primary key, directory text, title text, time_created integer, time_updated integer);
create table message (id text primary key, session_id text, role text, data text, time_created integer);
create table part (id text primary key, message_id text, session_id text, data text, time_created integer);
insert into session values ('s1', '/w/proj', 'title', 1767337200000, 1767337260000);
insert into message values ('m1', 's1', 'user', '{"role":"user"}', 1767337210000);
insert into part values ('p1', 'm1', 's1', '{"type":"text","text":"sqliterc isolated needle"}', 1767337220000);
`)
	ss, err := ParseOpencodeDB(db)
	if err != nil {
		t.Fatalf("ParseOpencodeDB failed with hostile .sqliterc: %v", err)
	}
	if len(ss) != 1 || len(ss[0].Messages) != 1 || !strings.Contains(ss[0].Messages[0].Text, "sqliterc isolated needle") {
		t.Fatalf("unexpected ParseOpencodeDB sessions with hostile .sqliterc: %#v", ss)
	}

	// Exercise the stdin > sqliteArgvMax setup path under the same hostile .sqliterc.
	longPadding := strings.Repeat("a", sqliteArgvMax+500)
	where := " and s.id = 's1' /* " + longPadding + " */"
	ssLong, err := ParseOpencodeDBWhere(db, where, 0)
	if err != nil {
		t.Fatalf("ParseOpencodeDBWhere stdin path failed with hostile .sqliterc: %v", err)
	}
	if len(ssLong) != 1 {
		t.Fatalf("unexpected stdin ParseOpencodeDBWhere result: %#v", ssLong)
	}
}
