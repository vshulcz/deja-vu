package main

import (
	"path/filepath"
	"testing"
)

func TestRelativeXDGRegressionAcrossCLIPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// outsideCache lives outside home and stays empty so freshHomePath does not
	// take the under-home or non-empty-dir branches; only a valid absolute
	// XDG_CACHE_HOME equal to outsideCache may satisfy it.
	outsideCache := t.TempDir()
	outsideIdx := filepath.Join(outsideCache, "idx")
	t.Chdir(filepath.Dir(outsideCache))

	for _, rel := range []string{"relative/cfg", "./rel", "../escape", "C:rel", filepath.Base(outsideCache)} {
		t.Run(rel, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", rel)
			t.Setenv("XDG_CACHE_HOME", rel)
			t.Setenv("XDG_DATA_HOME", rel)

			if got, want := opencodeConfigHome(), filepath.Join(home, ".config"); got != want {
				t.Errorf("opencodeConfigHome() = %q, want %q", got, want)
			}
			if got, want := crushConfigDir(), filepath.Join(home, ".config", "crush"); got != want {
				t.Errorf("crushConfigDir() = %q, want %q", got, want)
			}
			if got, want := devinConfigDirFor("linux"), filepath.Join(home, ".config", "devin"); got != want {
				t.Errorf("devinConfigDirFor(linux) = %q, want %q", got, want)
			}
			if got, want := gooseConfigDirFor("linux"), filepath.Join(home, ".config", "goose"); got != want {
				t.Errorf("gooseConfigDirFor(linux) = %q, want %q", got, want)
			}
			if got, want := cherryStudioImportPath(), filepath.Join(home, ".config", "deja", "cherrystudio-mcp.json"); got != want {
				t.Errorf("cherryStudioImportPath() = %q, want %q", got, want)
			}
			if got, want := cursorCLIConfigPath(), filepath.Join(home, ".cursor", "cli-config.json"); got != want {
				t.Errorf("cursorCLIConfigPath() = %q, want %q", got, want)
			}
			if freshHomePath(outsideIdx) {
				t.Errorf("freshHomePath accepted relative XDG_CACHE_HOME %q", rel)
			}
		})
	}

	t.Setenv("XDG_CACHE_HOME", outsideCache)
	if !freshHomePath(outsideIdx) {
		t.Errorf("freshHomePath rejected absolute XDG_CACHE_HOME %q", outsideCache)
	}
}
