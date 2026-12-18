package team

import (
	"errors"
	"strings"
	"testing"
)

func syntheticToken() string {
	return "ghp_" + strings.Repeat("a1B2", 6)
}

func TestScrubEventTripleBarrier(t *testing.T) {
	t.Setenv("DEJA_NO_REDACT", "1")

	t.Run("scrubs secrets home paths internal hosts ips and keeps repo paths relative", func(t *testing.T) {
		tok := syntheticToken()
		ev := Event{
			V:          SchemaVersion,
			Op:         OpUpsert,
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/payments",
			Author:     "alex-1a2b3c",
			TS:         "2026-12-17T10:00:00Z",
			Kind:       KindGotcha,
			TopicKey:   "auth/token",
			Summary:    "Use env token for /Users/alex/work/payments/internal/auth.go not 10.20.30.40",
			Body:       "## Context\nSaw token " + tok + " against db.corp.internal and 203.0.113.10 by alex@acme.com.\n",
			Files: []FileRef{
				{Path: "/Users/alex/work/payments/internal/auth.go", Blob: "1111111111111111111111111111111111111111"},
			},
			Commands: []string{"AUTH_TOKEN=" + tok + " go test /Users/alex/work/payments/..."},
			Status:   StatusVerified,
		}

		got, err := ScrubEvent(ev, ScrubOptions{
			RepoRoot: "/Users/alex/work/payments",
			HomeDirs: []string{"/Users/alex"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		joined := got.Summary + "\n" + got.Body + "\n" + got.Files[0].Path + "\n" + strings.Join(got.Commands, "\n")
		for _, leaked := range []string{tok, "/Users/alex", "10.20.30.40", "db.corp.internal", "alex@acme.com"} {
			if strings.Contains(joined, leaked) {
				t.Fatalf("leaked sensitive value %q in scrubbed event:\n%s", leaked, joined)
			}
		}
		if !strings.Contains(joined, "203.0.113.10") {
			t.Fatalf("RFC 5737 documentation IP should be preserved:\n%s", joined)
		}
		if got.Files[0].Path != "internal/auth.go" {
			t.Fatalf("Files[0].Path = %q, want internal/auth.go", got.Files[0].Path)
		}
		if got.ProjectKey != "git.example.internal/acme/payments" {
			t.Fatalf("ProjectKey altered unexpectedly: %q", got.ProjectKey)
		}
	})

	t.Run("rejects raw prompt transcript blocks", func(t *testing.T) {
		ev := Event{
			V:          SchemaVersion,
			Op:         OpUpsert,
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/payments",
			Author:     "alex-1a2b3c",
			TS:         "2026-12-17T10:00:00Z",
			Kind:       KindDecision,
			Summary:    "Captured session exchange",
			Body:       "User: please fix the billing bug\nAssistant: I will inspect the code now\n",
			Status:     StatusUnverified,
		}
		if _, err := ScrubEvent(ev, ScrubOptions{}); !errors.Is(err, ErrRawPrompt) {
			t.Fatalf("got err=%v, want ErrRawPrompt", err)
		}
	})

	t.Run("rejects summary with only redacted placeholder or partial private key", func(t *testing.T) {
		ev := Event{
			V:          SchemaVersion,
			Op:         OpUpsert,
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/payments",
			Author:     "alex-1a2b3c",
			TS:         "2026-12-17T10:00:00Z",
			Kind:       KindGotcha,
			Summary:    syntheticToken(),
			Status:     StatusVerified,
		}
		if _, err := ScrubEvent(ev, ScrubOptions{}); !errors.Is(err, ErrResidualSecret) {
			t.Fatalf("got err=%v, want ErrResidualSecret for secret-only summary", err)
		}

		ev2 := Event{
			V:          SchemaVersion,
			Op:         OpUpsert,
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/payments",
			Author:     "alex-1a2b3c",
			TS:         "2026-12-17T10:00:00Z",
			Kind:       KindGotcha,
			Summary:    "Do not commit unclosed key headers",
			Body:       "-----BEGIN " + "OPENSSH PRIVATE KEY-----\ntruncated",
			Status:     StatusVerified,
		}
		if _, err := ScrubEvent(ev2, ScrubOptions{}); !errors.Is(err, ErrResidualSecret) {
			t.Fatalf("got err=%v, want ErrResidualSecret for truncated PEM", err)
		}
	})
}

func TestAuditShardLinesCatchesHandEditedSecretsAndHomePaths(t *testing.T) {
	t.Setenv("DEJA_NO_REDACT", "1")
	tok := syntheticToken()

	safeLine := `{"v":1,"id":"tm_abc","op":"upsert","team_id":"acme","project_key":"git.example.internal/acme/api","author":"alex-1a2b3c","ts":"2026-12-17T10:00:00Z","kind":"fix","summary":"Run go test with -race","body":"Verified in CI with 203.0.113.5","status":"verified"}`
	if err := AuditShardLines("shards/alex-1a2b3c.jsonl", []string{safeLine}, []string{"/Users/alex"}); err != nil {
		t.Fatalf("safe line rejected: %v", err)
	}

	secretLine := `{"v":1,"id":"tm_bad","op":"upsert","team_id":"acme","project_key":"git.example.internal/acme/api","author":"alex-1a2b3c","ts":"2026-12-17T10:00:00Z","kind":"fix","summary":"Use ` + tok + ` for CI","status":"verified"}`
	if err := AuditShardLines("shards/alex-1a2b3c.jsonl", []string{safeLine, secretLine}, []string{"/Users/alex"}); err == nil {
		t.Fatal("expected pre-push audit error on secret token")
	}

	homeLine := `{"v":1,"id":"tm_home","op":"upsert","team_id":"acme","project_key":"git.example.internal/acme/api","author":"alex-1a2b3c","ts":"2026-12-17T10:00:00Z","kind":"fix","summary":"Edit /Users/alex/work/api/main.go","status":"verified"}`
	if err := AuditShardLines("shards/alex-1a2b3c.jsonl", []string{homeLine}, []string{"/Users/alex"}); err == nil {
		t.Fatal("expected pre-push audit error on home path")
	}
}
