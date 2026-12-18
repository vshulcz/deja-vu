package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallOpencodePreservesPortablePATHCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	dir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	jsonPath := filepath.Join(dir, "opencode.json")
	origJSON := "{\n  \"mcp\": {\n    \"deja\": {\n      \"command\": [\n        \"deja\",\n        \"mcp\"\n      ],\n      \"type\": \"local\"\n    }\n  }\n}\n"
	if err := os.WriteFile(jsonPath, []byte(origJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := installOpencode("/opt/deja/bin/deja", false)
	if err != nil {
		t.Fatalf("installOpencode: %v", err)
	}
	if res.Action != "unchanged" {
		t.Fatalf("installOpencode action = %q, want unchanged (note=%q)", res.Action, res.Note)
	}
	got, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != origJSON {
		t.Fatalf("opencode.json changed:\ngot:\n%s\nwant:\n%s", got, origJSON)
	}
}

func TestInstallOpencodeJSONCPreservesPortablePATHCommand(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "1.x mcp block",
			body: "{\n  // keep portable\n  \"mcp\": {\n    \"deja\": {\"type\":\"local\",\"command\":[\"deja\",\"mcp\"]}\n  }\n}\n",
		},
		{
			name: "2.x mcp.servers block",
			body: "{\n  \"mcp\": {\n    \"servers\": {\n      \"deja\": {\n        \"type\": \"local\",\n        \"command\": [\"deja\", \"mcp\"]\n      }\n    }\n  }\n}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next, note, err := updateOpencodeJSONC([]byte(tc.body), "/opt/deja/bin/deja", false)
			if err != nil {
				t.Fatalf("updateOpencodeJSONC: %v", err)
			}
			if note != "" {
				t.Fatalf("unexpected note %q", note)
			}
			if strings.Contains(string(next), "/opt/deja/bin/deja") {
				t.Fatalf("replaced portable command with absolute path:\n%s", next)
			}
			if !strings.Contains(string(next), `"deja"`) {
				t.Fatalf("lost portable deja command:\n%s", next)
			}
		})
	}
}

func TestInstallOpencodeStillUpdatesAbsolutePath(t *testing.T) {
	seed := []byte(`{"mcp":{"deja":{"type":"local","command":["/old/bin/deja","mcp"]}}}`)
	next, _, err := updateOpencodeJSON(seed, "opencode.json", "/new/bin/deja", false)
	if err != nil {
		t.Fatalf("updateOpencodeJSON: %v", err)
	}
	if !strings.Contains(string(next), `"/new/bin/deja"`) {
		t.Fatalf("expected absolute path to be updated, got:\n%s", next)
	}
}

func TestInstallCommandFilePreservesPortablePATHCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	cmdPath := commandFilePath("opencode")
	if err := os.MkdirAll(filepath.Dir(cmdPath), 0o755); err != nil {
		t.Fatal(err)
	}
	portable := markdownCommand("deja")
	if err := os.WriteFile(cmdPath, []byte(portable), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := installCommandFile("opencode", "/opt/deja/bin/deja", false)
	if err != nil {
		t.Fatalf("installCommandFile: %v", err)
	}
	if res.Action != "unchanged" {
		t.Fatalf("installCommandFile action = %q, want unchanged", res.Action)
	}
	got, err := os.ReadFile(cmdPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != portable {
		t.Fatalf("commands/deja.md changed:\ngot:\n%s\nwant:\n%s", got, portable)
	}
}

func TestInstallCommandFileStillUpdatesAbsolutePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	cmdPath := commandFilePath("opencode")
	if err := os.MkdirAll(filepath.Dir(cmdPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmdPath, []byte(markdownCommand("/old/bin/deja")), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := installCommandFile("opencode", "/new/bin/deja", false)
	if err != nil {
		t.Fatalf("installCommandFile: %v", err)
	}
	if res.Action != "updated" {
		t.Fatalf("installCommandFile action = %q, want updated", res.Action)
	}
	got, err := os.ReadFile(cmdPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `/new/bin/deja --framed search -- "$ARGUMENTS"`) {
		t.Fatalf("expected absolute path to be updated, got:\n%s", got)
	}
}

func TestPortablePathCommandCmdWrapper(t *testing.T) {
	if !portablePathCommand(map[string]any{"command": "cmd", "args": []any{"/c", "deja", "mcp"}}) {
		t.Error("expected cmd /c deja to be portable")
	}
	if !portablePathCommand(map[string]any{"command": "cmd.exe", "args": []any{"/C", "deja.exe", "mcp"}}) {
		t.Error("expected cmd.exe /C deja.exe to be portable")
	}
	for _, entry := range []map[string]any{
		{"command": "cmd", "args": []any{"/c"}},
		{"command": "cmd", "args": []any{"/k", "deja", "mcp"}},
		{"command": "cmd", "args": []any{"/c", "/opt/bin/deja", "mcp"}},
		{"command": "/opt/bin/deja", "args": []any{"mcp"}},
	} {
		if portablePathCommand(entry) {
			t.Errorf("portablePathCommand(%v) = true, want false", entry)
		}
	}
}
