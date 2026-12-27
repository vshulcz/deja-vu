package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/redact"
)

const (
	fakeAWSSecret = "wJalrXUtnFEMI/" + "K7MDENG/bPxRfiCY" + "EXAMPLEKEY"
	fakeAuthToken = "9a8b7c6d5e4f3a2b" + "1c0d9e8f7a6b"
)

// Key-paired secrets like aws_secret_access_key and Authorization: Token live
// across a JSON key and its string value. deja index redacts the serialized
// text and deja secrets reports them by name, so deja secrets --scrub must
// scrub the value rather than skipping the file as unmatched.
func TestScrubRewritesJSONKeyPairedSecretsEndToEnd(t *testing.T) {
	tmp := hermeticEnv(t)
	root := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", root)
	store := filepath.Join(root, "-w-s")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}

	nestedCreds := jsonLine(t, map[string]any{
		"region":                "us-east-1",
		"aws_secret_access_key": fakeAWSSecret,
	})
	line1 := jsonLine(t, map[string]any{
		"type":      "user",
		"sessionId": "pair-1",
		"cwd":       "/w/s",
		"timestamp": "2026-07-02T10:00:00Z",
		"message": map[string]any{
			"role": "user",
			"content": []any{map[string]any{
				"type":        "tool_result",
				"tool_use_id": "t1",
				"content":     nestedCreds,
			}},
		},
	})
	nestedHeaders := jsonLine(t, map[string]any{
		"url": "https://api.example.test/v1/status",
		"headers": map[string]any{
			"Authorization": "Token " + fakeAuthToken,
		},
	})
	line2 := jsonLine(t, map[string]any{
		"type":      "user",
		"sessionId": "pair-1",
		"cwd":       "/w/s",
		"timestamp": "2026-07-02T10:01:00Z",
		"message": map[string]any{
			"role": "user",
			"content": []any{map[string]any{
				"type":        "tool_result",
				"tool_use_id": "t2",
				"content":     nestedHeaders,
			}},
		},
	})
	transcript := filepath.Join(store, "pair-1.jsonl")
	if err := os.WriteFile(transcript, []byte(line1+"\n"+line2+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(transcript, old, old); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	scan, err := index.ScanSecrets(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundKinds := map[string]bool{}
	for _, f := range scan.Findings {
		foundKinds[f.Kind] = true
	}
	if !foundKinds["aws-secret"] || !foundKinds["bearer-token"] {
		t.Fatalf("ScanSecrets kinds = %v, want aws-secret and bearer-token", foundKinds)
	}

	var out strings.Builder
	if err = runSecretsScrub(dir, false, &out); err != nil {
		t.Fatalf("runSecretsScrub: %v", err)
	}
	if !strings.Contains(out.String(), "rewrote") || strings.Contains(out.String(), "skipped") {
		t.Fatalf("unexpected scrub output:\n%s", out.String())
	}

	after, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(after, []byte(fakeAWSSecret)) {
		t.Errorf("aws secret survived on disk:\n%s", after)
	}
	if bytes.Contains(after, []byte(fakeAuthToken)) {
		t.Errorf("auth token survived on disk:\n%s", after)
	}
	if !bytes.Contains(after, []byte("[redacted:aws-secret]")) {
		t.Errorf("missing aws-secret marker:\n%s", after)
	}
	if !bytes.Contains(after, []byte("Token [redacted:bearer-token]")) {
		t.Errorf("missing bearer-token marker:\n%s", after)
	}
	lines := scrubLines(t, transcript)
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	assertLinesParse(t, lines)

	// Re-running on the already-scrubbed file must be a no-op.
	again, counts := scrubTranscript(after, map[string]bool{"aws-secret": true, "bearer-token": true})
	if !bytes.Equal(again, after) || counts.Total() != 0 {
		t.Errorf("second pass was not idempotent: counts=%v", counts)
	}
}

func TestScrubJSONKeyPairedEdgeCases(t *testing.T) {
	kinds := map[string]bool{
		"aws-secret":      true,
		"bearer-token":    true,
		"cookie":          true,
		"url-credentials": true,
	}

	// Pretty-printed JSON with newlines around ':' and unicode-escaped key name.
	pretty := "{\n  \"\\u0061ws_secret_access_key\"\n  :\n  \"" + fakeAWSSecret + "\"\n}\n"
	got, counts := scrubTranscript([]byte(pretty), kinds)
	if bytes.Contains(got, []byte(fakeAWSSecret)) || counts["aws-secret"] != 1 || !json.Valid(got) {
		t.Errorf("pretty key-paired doc:\n%s\ncounts=%v", got, counts)
	}

	// Both an inline value secret and a key-paired secret in the same value.
	mixed := `{"Authorization": "Token ` + fakeAuthToken + ` via ` + fakeDSN + `"}`
	got, counts = scrubTranscript([]byte(mixed), kinds)
	if bytes.Contains(got, []byte(fakeAuthToken)) || bytes.Contains(got, []byte(fakePass)) ||
		counts["bearer-token"] != 1 || counts["url-credentials"] != 1 || !json.Valid(got) {
		t.Errorf("mixed value:\n%s\ncounts=%v", got, counts)
	}

	// Ordinary JSON "cookie" field must not be treated as an HTTP Cookie: header.
	cookieDoc := `{"cookie": "chocolate chip recipe"}`
	got, counts = scrubTranscript([]byte(cookieDoc), kinds)
	if string(got) != cookieDoc || counts.Total() != 0 {
		t.Errorf("cookie false positive:\n%s\ncounts=%v", got, counts)
	}

	// A secret in an object key is never rewritten or counted, even when paired
	// with a string value.
	secretKey := `{"` + fakeDSN + `": "ordinary value"}`
	got, counts = scrubTranscript([]byte(secretKey), kinds)
	if string(got) != secretKey || counts.Total() != 0 {
		t.Errorf("object key was rewritten or counted:\n%s\ncounts=%v", got, counts)
	}

	// Non-string values clear the pending key so arrays and nested objects do
	// not inherit the outer key name.
	for _, doc := range []string{
		`{"aws_secret_access_key": ["` + fakeAWSSecret + `"]}`,
		`{"aws_secret_access_key": {"note": "` + fakeAWSSecret + `"}}`,
		`{"aws_secret_access_key": ""}`,
	} {
		got, counts = scrubTranscript([]byte(doc), kinds)
		if string(got) != doc || counts.Total() != 0 {
			t.Errorf("unexpected rewrite for %s:\n%s\ncounts=%v", doc, got, counts)
		}
	}

	if gotVal := scrubKeyedValue([]byte("not-json"), fakeAWSSecret, kinds, redact.Counts{}); gotVal != fakeAWSSecret {
		t.Errorf("invalid key literal changed value: %q", gotVal)
	}
}
