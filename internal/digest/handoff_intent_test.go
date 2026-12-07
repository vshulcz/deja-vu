package digest

import "testing"

func TestHandoffIntentSourcePrepositionWithoutSessionNoun(t *testing.T) {
	positives := []struct {
		prompt string
		want   string
	}{
		{prompt: "continue from claude", want: "claude"},
		{prompt: "pick up after codex", want: "codex"},
		{prompt: "resume from cursor", want: "cursor"},
		{prompt: "продолжай после claude", want: "claude"},
		{prompt: "продолжи из codex", want: "codex"},
		{prompt: "подхвати от antigravity", want: "antigravity"},
	}
	for _, tc := range positives {
		got, ok := HandoffIntent(tc.prompt)
		if !ok || got.Harness != tc.want {
			t.Errorf("HandoffIntent(%q) = (%+v, %v), want Harness=%q, ok=true", tc.prompt, got, ok, tc.want)
		}
	}

	negatives := []string{
		"continue in claude",
		"продолжай в opencode",
		"compare codex and claude",
		"run pytest from codex docs",
		"continue reading docs about claude",
	}
	for _, prompt := range negatives {
		if got, ok := HandoffIntent(prompt); ok {
			t.Errorf("HandoffIntent(%q) = (%+v, true), want false", prompt, got)
		}
	}
}
