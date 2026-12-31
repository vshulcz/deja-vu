package main

import (
	"path/filepath"
	"testing"
)

func TestFirstInstallHoldsLockBeforeWriting(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "new"))
	prev := beforeConfigReplace
	t.Cleanup(func() { beforeConfigReplace = prev })
	checked := false
	beforeConfigReplace = func(path string) {
		if filepath.Base(path) != "mcp.json" {
			return
		}
		checked = true
		release, ok, busy := takeInstallLock(installLockPath(), false)
		defer release()
		if ok || !busy {
			t.Errorf("first write without exclusive install lock: ok=%v busy=%v", ok, busy)
		}
	}
	if _, err := captureRun(t, "install", "pi", "--no-guidance", "--no-index"); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("did not observe MCP write")
	}
}
