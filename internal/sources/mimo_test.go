package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func isolateMimoEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("DEJA_MIMO_CONFIG_DIR", "")
	t.Setenv("MIMOCODE_CONFIG_DIR", "")
	t.Setenv("MIMOCODE_HOME", "")
	t.Setenv("DEJA_MIMO_DB", "")
	t.Setenv("MIMOCODE_DB", "")
	return home
}

func TestMimoConfigDir(t *testing.T) {
	home := isolateMimoEnv(t)

	if got, want := MimoConfigDir(), filepath.Join(home, ".config", "mimocode"); got != want {
		t.Fatalf("default MimoConfigDir() = %q, want %q", got, want)
	}

	xdgCfg := filepath.Join(home, "xdg-cfg")
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)
	if got, want := MimoConfigDir(), filepath.Join(xdgCfg, "mimocode"); got != want {
		t.Fatalf("XDG MimoConfigDir() = %q, want %q", got, want)
	}

	t.Setenv("MIMOCODE_HOME", "  ~/mimo-home  ")
	if got, want := MimoConfigDir(), filepath.Join(home, "mimo-home", "config"); got != want {
		t.Fatalf("MIMOCODE_HOME MimoConfigDir() = %q, want %q", got, want)
	}

	t.Setenv("MIMOCODE_CONFIG_DIR", "  ~/mimo-cfg  ")
	if got, want := MimoConfigDir(), filepath.Join(home, "mimo-cfg"); got != want {
		t.Fatalf("MIMOCODE_CONFIG_DIR MimoConfigDir() = %q, want %q", got, want)
	}

	t.Setenv("DEJA_MIMO_CONFIG_DIR", "  ~/deja-mimo-cfg  ")
	if got, want := MimoConfigDir(), filepath.Join(home, "deja-mimo-cfg"); got != want {
		t.Fatalf("DEJA_MIMO_CONFIG_DIR MimoConfigDir() = %q, want %q", got, want)
	}
}

func TestMimoDB(t *testing.T) {
	t.Run("DEJA_MIMO_DB expands tilde and cleans path", func(t *testing.T) {
		home := isolateMimoEnv(t)
		t.Setenv("DEJA_MIMO_DB", "  ~/mimo//custom/../store.db  ")
		want := filepath.Join(home, "mimo", "store.db")
		if got := MimoDB(); got != want {
			t.Fatalf("MimoDB() = %q, want %q", got, want)
		}
	})

	t.Run("MIMOCODE_DB tilde expands to absolute path", func(t *testing.T) {
		home := isolateMimoEnv(t)
		t.Setenv("MIMOCODE_DB", "  ~/mimo/custom.db  ")
		want := filepath.Join(home, "mimo", "custom.db")
		if got := MimoDB(); got != want {
			t.Fatalf("MimoDB() = %q, want %q", got, want)
		}
	})

	t.Run("MIMOCODE_DB relative joins onto mimoDataDir", func(t *testing.T) {
		home := isolateMimoEnv(t)
		t.Setenv("MIMOCODE_HOME", "~/mimo-root")
		t.Setenv("MIMOCODE_DB", "sub/../alt.db")
		want := filepath.Join(home, "mimo-root", "data", "alt.db")
		if got := MimoDB(); got != want {
			t.Fatalf("MimoDB() = %q, want %q", got, want)
		}
	})

	t.Run("MIMOCODE_DB :memory: falls back to file store", func(t *testing.T) {
		home := isolateMimoEnv(t)
		t.Setenv("MIMOCODE_DB", ":memory:")
		want := filepath.Join(home, ".local", "share", "mimocode", "mimocode.db")
		if got := MimoDB(); got != want {
			t.Fatalf("MimoDB() = %q, want %q", got, want)
		}
	})

	t.Run("whitespace MIMOCODE_HOME still uses XDG fallback", func(t *testing.T) {
		home := isolateMimoEnv(t)
		xdgData := filepath.Join(home, "xdg-data")
		t.Setenv("XDG_DATA_HOME", xdgData)
		t.Setenv("MIMOCODE_HOME", "   \t  ")

		def := filepath.Join(home, ".local", "share", "mimocode", "mimocode.db")
		xdgDB := filepath.Join(xdgData, "mimocode", "mimocode.db")

		// Neither exists yet: XDG path is preferred.
		if got := MimoDB(); got != xdgDB {
			t.Fatalf("neither exists: MimoDB() = %q, want %q", got, xdgDB)
		}

		// Legacy default exists while XDG does not: fall back to default.
		touchDB(t, def)
		if got := MimoDB(); got != def {
			t.Fatalf("default exists: MimoDB() = %q, want %q", got, def)
		}

		// Both exist: XDG wins.
		touchDB(t, xdgDB)
		if got := MimoDB(); got != xdgDB {
			t.Fatalf("both exist: MimoDB() = %q, want %q", got, xdgDB)
		}
	})
}

func TestMimoSessionFiles(t *testing.T) {
	home := isolateMimoEnv(t)
	dbPath := filepath.Join(home, "mimo.db")
	t.Setenv("DEJA_MIMO_DB", dbPath)

	if got := MimoSessionFiles(); got != nil {
		t.Fatalf("missing db: MimoSessionFiles() = %v, want nil", got)
	}

	if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
		t.Fatalf("write empty db: %v", err)
	}
	if got := MimoSessionFiles(); got != nil {
		t.Fatalf("empty db: MimoSessionFiles() = %v, want nil", got)
	}

	if err := os.WriteFile(dbPath, []byte("sqlite"), 0o600); err != nil {
		t.Fatalf("write non-empty db: %v", err)
	}
	got := MimoSessionFiles()
	if len(got) != 1 || got[0] != dbPath {
		t.Fatalf("non-empty db: MimoSessionFiles() = %v, want [%q]", got, dbPath)
	}
}

func TestMimoLoadAndDelta(t *testing.T) {
	_ = isolateMimoEnv(t)
	dbPath, ids := opencodeV2Many(t, 2)
	t.Setenv("DEJA_MIMO_DB", dbPath)

	sessions := LoadMimo()
	if len(sessions) != len(ids) {
		t.Fatalf("LoadMimo() returned %d sessions, want %d", len(sessions), len(ids))
	}
	for _, s := range sessions {
		if s.Harness != "mimo" {
			t.Errorf("session %q Harness = %q, want %q", s.ID, s.Harness, "mimo")
		}
	}

	sinceZero, err := ParseMimoDBSince(dbPath, time.Time{})
	if err != nil {
		t.Fatalf("ParseMimoDBSince(zero) err = %v", err)
	}
	if len(sinceZero) != len(ids) {
		t.Fatalf("ParseMimoDBSince(zero) returned %d sessions, want %d", len(sinceZero), len(ids))
	}

	sinceFuture, err := ParseMimoDBSince(dbPath, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("ParseMimoDBSince(future) err = %v", err)
	}
	if len(sinceFuture) != 0 {
		t.Fatalf("ParseMimoDBSince(future) returned %d sessions, want 0", len(sinceFuture))
	}

	delta, cursor, err := ParseMimoDBDelta(dbPath, time.Time{}, "")
	if err != nil {
		t.Fatalf("ParseMimoDBDelta err = %v", err)
	}
	if len(delta) != len(ids) {
		t.Fatalf("ParseMimoDBDelta returned %d sessions, want %d", len(delta), len(ids))
	}
	if cursor == "" {
		t.Fatal("ParseMimoDBDelta returned empty cursor")
	}

	again, _, err := ParseMimoDBDelta(dbPath, time.Now().Add(time.Hour), cursor)
	if err != nil {
		t.Fatalf("ParseMimoDBDelta(after cursor) err = %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("ParseMimoDBDelta(after cursor) returned %d sessions, want 0", len(again))
	}
}
