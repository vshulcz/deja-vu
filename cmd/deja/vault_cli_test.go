package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVaultCLIInitInteractiveHiddenConfirmAndRestore(t *testing.T) {
	_, dir := withSecurityVaultEnv(t)

	origFile := vaultPromptFile
	origIn := vaultPromptInput
	origOut := vaultPromptOutput
	origEcho := vaultDisableEcho
	t.Cleanup(func() {
		vaultPromptFile = origFile
		vaultPromptInput = origIn
		vaultPromptOutput = origOut
		vaultDisableEcho = origEcho
	})

	var events []string
	vaultPromptFile = func() *os.File { return nil }
	vaultDisableEcho = func(_ *os.File) (func(), bool) {
		events = append(events, "disable")
		return func() {
			events = append(events, "restore")
		}, true
	}

	// Mismatched passphrases must fail without initializing the vault, and still restore echo.
	var out bytes.Buffer
	vaultPromptOutput = &out
	vaultPromptInput = strings.NewReader("first-pass\nsecond-pass\n")
	if err := cmdInit(dir, []string{"--encrypted"}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "match") {
		t.Fatalf("expected passphrase mismatch error, got %v", err)
	}
	if got := strings.Join(events, ","); got != "disable,restore,disable,restore" {
		t.Fatalf("echo toggle events on mismatch = %q, want disable,restore,disable,restore", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "vault.json")); !os.IsNotExist(err) {
		t.Fatalf("mismatched init must not create vault.json, stat err=%v", err)
	}

	// Matching passphrases must prompt twice, restore echo, and create vault cleanly.
	events = nil
	out.Reset()
	vaultPromptInput = strings.NewReader("correct horse battery\ncorrect horse battery\n")
	if err := cmdInit(dir, []string{"--encrypted"}); err != nil {
		t.Fatalf("cmdInit matching passphrases failed: %v", err)
	}
	if got := strings.Join(events, ","); got != "disable,restore,disable,restore" {
		t.Fatalf("echo toggle events on matching init = %q, want disable,restore,disable,restore", got)
	}
	if !strings.Contains(out.String(), "Vault passphrase:") || !strings.Contains(out.String(), "Confirm vault passphrase:") {
		t.Fatalf("expected both prompts in stderr output, got %q", out.String())
	}

	// Unlock on TTY prompts only once with echo disabled and restored.
	events = nil
	out.Reset()
	vaultPromptInput = strings.NewReader("correct horse battery\n")
	if err := cmdUnlock(dir, nil); err != nil {
		t.Fatalf("cmdUnlock failed: %v", err)
	}
	if got := strings.Join(events, ","); got != "disable,restore" {
		t.Fatalf("echo toggle events on unlock = %q, want disable,restore", got)
	}

	// Lock on TTY prompts at most once (when key re-wrapping is needed) with echo disabled/restored.
	events = nil
	out.Reset()
	vaultPromptInput = strings.NewReader("correct horse battery\n")
	if err := cmdLock(dir, nil); err != nil {
		t.Fatalf("cmdLock failed: %v", err)
	}
	if got := strings.Join(events, ","); got != "" && got != "disable,restore" {
		t.Fatalf("unexpected echo toggle events on lock = %q", got)
	}
}

func TestVaultCLINonInteractivePassphraseBypassesConfirmAndEcho(t *testing.T) {
	_, dir := withSecurityVaultEnv(t)

	origFile := vaultPromptFile
	origIn := vaultPromptInput
	origOut := vaultPromptOutput
	origEcho := vaultDisableEcho
	t.Cleanup(func() {
		vaultPromptFile = origFile
		vaultPromptInput = origIn
		vaultPromptOutput = origOut
		vaultDisableEcho = origEcho
	})

	echoCalls := 0
	vaultPromptFile = func() *os.File { return nil }
	vaultDisableEcho = func(_ *os.File) (func(), bool) {
		echoCalls++
		return func() {}, true
	}

	// DEJA_VAULT_PASSPHRASE bypasses prompts and confirmation.
	t.Setenv("DEJA_VAULT_PASSPHRASE", "env-pass-12345")
	if err := cmdInit(dir, []string{"--encrypted"}); err != nil {
		t.Fatalf("cmdInit via env failed: %v", err)
	}
	if echoCalls != 0 {
		t.Fatalf("expected 0 echo toggles with DEJA_VAULT_PASSPHRASE, got %d", echoCalls)
	}

	// --passphrase-stdin reads one line without confirmation or echo toggling.
	_, dir2 := withSecurityVaultEnv(t)
	var out bytes.Buffer
	vaultPromptOutput = &out
	vaultPromptInput = strings.NewReader("stdin-pass-12345\n")
	if err := cmdInit(dir2, []string{"--encrypted", "--passphrase-stdin"}); err != nil {
		t.Fatalf("cmdInit --passphrase-stdin failed: %v", err)
	}
	if echoCalls != 0 {
		t.Fatalf("expected 0 echo toggles with --passphrase-stdin, got %d", echoCalls)
	}
}
