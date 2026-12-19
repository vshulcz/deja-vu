package search

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestSafeSessionSanitizesMessageBranch(t *testing.T) {
	t.Run("strips terminal controls bidi overrides and invisible tags without mutating input", func(t *testing.T) {
		rawBranch := "\x1b[31mfeat/\u202ereversed\u202c\U000E0053\U000E0059main\r\x07"
		orig := model.Session{
			ID:      "s-branch-1",
			Harness: "codex",
			Project: "atlas",
			Title:   "branch safety",
			Messages: []model.Message{
				{Role: "command", Text: "$ pytest -q", Branch: "feat/auth-refresh"},
				{Role: "command", Text: "$ go test ./...", Branch: rawBranch},
				{Role: "user", Text: "run tests"},
			},
		}

		got := SafeSession(orig)

		if orig.Messages[1].Branch != rawBranch {
			t.Fatalf("SafeSession mutated caller slice: got %q, want %q", orig.Messages[1].Branch, rawBranch)
		}
		if got.Messages[0].Branch != "feat/auth-refresh" {
			t.Fatalf("clean branch altered: got %q, want %q", got.Messages[0].Branch, "feat/auth-refresh")
		}
		sanitized := got.Messages[1].Branch
		if sanitized == "" {
			t.Fatal("sanitized branch unexpectedly empty")
		}
		if strings.ContainsAny(sanitized, "\x1b\r\x07\u202e\u202c") {
			t.Fatalf("unsafe control or bidi rune survived SafeSession: %q", sanitized)
		}
		if strings.ContainsRune(sanitized, '\U000E0053') || strings.ContainsRune(sanitized, '\U000E0059') {
			t.Fatalf("invisible tag rune survived SafeSession: %q", sanitized)
		}
		for _, wantPart := range []string{"feat/", "reversed", "main"} {
			if !strings.Contains(sanitized, wantPart) {
				t.Fatalf("visible branch segment %q lost in %q", wantPart, sanitized)
			}
		}
		if got.Messages[2].Branch != "" {
			t.Fatalf("empty branch became %q, want empty", got.Messages[2].Branch)
		}
	})

	t.Run("Print JSON sanitizes message branch and omits empty branch", func(t *testing.T) {
		now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		dirtyBranch := "feat/\u202eauth\u202c\x1b[32m-refresh\U000E0041"
		hit := Hit{
			Session: model.Session{
				ID:      "s-branch-json",
				Harness: "codex",
				Project: "atlas",
				Started: now,
				Updated: now,
				Messages: []model.Message{
					{Role: "command", Text: "$ pytest -q", Time: now, Branch: dirtyBranch},
					{Role: "command", Text: "$ pytest -q", Time: now.Add(time.Second)},
				},
			},
			Count:    2,
			Snippets: []string{"$ pytest -q"},
			Tier:     TierExact,
			matched:  []int{0, 1},
		}

		var buf bytes.Buffer
		Print(&buf, []Hit{hit}, Options{Query: "pytest", JSON: true})

		var env struct {
			Hits []struct {
				Session struct {
					Messages []map[string]any `json:"messages"`
				} `json:"session"`
			} `json:"hits"`
		}
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("json.Unmarshal: %v\n%s", err, buf.String())
		}
		if len(env.Hits) != 1 || len(env.Hits[0].Session.Messages) != 2 {
			t.Fatalf("unexpected JSON output: %s", buf.String())
		}
		msgs := env.Hits[0].Session.Messages
		branch, ok := msgs[0]["branch"].(string)
		if !ok || branch == "" {
			t.Fatalf("first message missing sanitized branch: %#v", msgs[0])
		}
		if strings.ContainsAny(branch, "\x1b\u202e\u202c") || strings.ContainsRune(branch, '\U000E0041') {
			t.Fatalf("unsafe characters survived Print JSON in branch: %q", branch)
		}
		if !strings.Contains(branch, "feat/") || !strings.Contains(branch, "auth") || !strings.Contains(branch, "-refresh") {
			t.Fatalf("visible branch characters lost in Print JSON: %q", branch)
		}
		if _, hasBranch := msgs[1]["branch"]; hasBranch {
			t.Fatalf("empty branch must be omitted in JSON, got %#v", msgs[1]["branch"])
		}
	})
}
