package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestMCPSharedWorkspaceInstructions(t *testing.T) {
	root := hermeticEnv(t)
	t.Chdir(root)
	projects := make([]string, 0, 2)
	for _, name := range []string{"alpha", "beta"} {
		cwd := filepath.Join(root, "work", name)
		if err := os.MkdirAll(filepath.Join(cwd, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-01-02T03:04:05Z","cwd":%q,"message":{"role":"user","content":"synthetic workspace decision"}}`, name, cwd)
		writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), name, name+".jsonl"), name, []string{line})
		projects = append(projects, cwd)
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "claude", true, nil); err != nil {
		t.Fatal(err)
	}
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	for _, cwd := range projects {
		workers.Go(func() {
			session := newMCPClientSession("")
			params, marshalErr := json.Marshal(map[string]any{
				"clientInfo": map[string]string{"name": "synthetic-client"},
				"_meta":      map[string]string{"dejaCwd": cwd},
			})
			if marshalErr != nil {
				t.Error(marshalErr)
				return
			}
			for range 10 {
				result, code, message := handleMCP(dir, rpcRequest{Method: "initialize", Params: params, Scope: mcpSessionScope{sess: session}})
				if code != 0 {
					t.Errorf("initialize: %d %s", code, message)
					return
				}
				object, ok := result.(map[string]any)
				if !ok {
					t.Errorf("initialize returned %T", result)
					return
				}
				instructions, _ := object["instructions"].(string)
				if !strings.Contains(instructions, "Active project: "+sources.ClaudeProjectName(cwd)) {
					t.Errorf("client %s did not receive its own project instructions: %s", filepath.Base(cwd), instructions)
					return
				}
			}
		})
	}
	workers.Wait()
	if current, _ := os.Getwd(); current != original {
		t.Fatal("shared clients changed the process working directory")
	}
}

func TestMCPWorkspaceInvalidPathsKeepProcessDefault(t *testing.T) {
	hermeticEnv(t)
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "regular-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"", "relative", file, filepath.Join(t.TempDir(), "missing")} {
		t.Run(cwd, func(t *testing.T) {
			withMCPClientSession(newMCPClientSession(""), func() {
				setMCPWorkingDir(cwd)
				if got := howCwd(); got != original {
					t.Errorf("invalid cwd %q changed scope to %q", cwd, got)
				}
			})
		})
	}
	setMCPWorkingDir(t.TempDir())
	if got := howCwd(); got != original {
		t.Fatal("a request without a session changed the CLI working directory")
	}
}
