package index

import (
	"os"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestMergeFixesUpgradesLegacyRedactionAndFastPathsSubsequentAppends(t *testing.T) {
	dir := t.TempDir()
	secret := "AKIAIOSFODNN7EXAMPLE" //nolint:gosec // synthetic test secret matching AWS docs example
	errLine := "aws: Unable to locate credentials"
	sig := frictionHash(errLine)
	legacy := []FixPair{
		{
			Key:     "claude:s1",
			Project: "alpha",
			Sig:     sig,
			Error:   errLine,
			Command: "AWS_ACCESS_KEY_ID=" + secret + " aws s3 ls",
		},
		{
			Key:     "claude:s2",
			Project: "alpha",
			Sig:     sig,
			Error:   errLine,
			Command: "AWS_ACCESS_KEY_ID=" + secret + " aws s3 ls",
		},
	}
	if err := writeGobAtomic(fixRawPath(dir), fixRawDisk{
		Version:  fixRawVersion,
		Pairs:    legacy,
		Redacted: false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeGobAtomic(fixesPath(dir), judgeFixes(legacy)); err != nil {
		t.Fatal(err)
	}

	mergeFixes(dir, dir, nil, nil, nil)

	pairs, redacted, ok := readFixRawState(dir)
	if !ok || !redacted {
		t.Fatalf("readFixRawState() = (len=%d, redacted=%v, ok=%v), want redacted=true ok=true", len(pairs), redacted, ok)
	}
	for _, p := range pairs {
		if strings.Contains(p.Command, secret) {
			t.Fatalf("legacy fixraw pair kept secret after upgrade: %q", p.Command)
		}
	}
	served := ReadFixes(dir)
	if len(served) == 0 {
		t.Fatal("expected corroborated pair in fixes.gob")
	}
	for _, p := range served {
		if strings.Contains(p.Command, secret) {
			t.Fatalf("served fix pair kept secret after upgrade: %q", p.Command)
		}
	}

	infoBefore, err := os.Stat(fixRawPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	mergeFixes(dir, dir, nil, nil, nil)
	infoAfter, err := os.Stat(fixRawPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatalf("no-op mergeFixes rewrote already-redacted fixraw.gob: before=%v after=%v", infoBefore.ModTime(), infoAfter.ModTime())
	}

	repl := model.Session{
		Harness: "claude",
		ID:      "s3",
		Project: "alpha",
		Messages: []model.Message{
			{Role: roleToolOutput, Text: "Unable to locate credentials. command not found: awscli"},
			{Role: "command", Text: "AWS_ACCESS_KEY_ID=" + secret + " aws s3 ls"},
			{Role: roleToolOutput, Text: "ok"},
		},
	}
	mergeFixes(dir, dir, nil, []model.Session{repl}, map[string]bool{repl.Key(): true})
	pairs2, redacted2, ok2 := readFixRawState(dir)
	if !ok2 || !redacted2 {
		t.Fatalf("after replacement readFixRawState() = (len=%d, redacted=%v, ok=%v), want redacted=true ok=true", len(pairs2), redacted2, ok2)
	}
	for _, p := range pairs2 {
		if strings.Contains(p.Command, secret) {
			t.Fatalf("replacement fixraw pair kept secret: %q", p.Command)
		}
	}
}
