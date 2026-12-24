package redact

import (
	"math/rand"
	"strings"
	"testing"
)

// The provider gate decides whether the provider-token matcher runs at all, so
// a wrong skip leaves a live credential in the index. This proves it is a
// necessary condition rather than a heuristic: whenever the regex matches, the
// gate must have passed.
func TestProviderGateNeverHidesAMatch(t *testing.T) {
	rng := rand.New(rand.NewSource(20260813)) //nolint:gosec // seeded so a failure reproduces
	// Fragments that land on and around every alternative in the pattern,
	// including the prefixes the gate was tightened to, near-misses of them,
	// and values just under and just over the length each one requires.
	parts := []string{
		"ghp_", "gho_", "ghs_", "ghu_", "ghr_", "ghx_", "gh", "github_pat_",
		"glpat-", "sk_live_", "sk_test_", "rk_live_", "sk-", "gsk_", "xai-",
		"hf_", "npm_", "xoxb-", "xoxp-", "AIza",
		"glrt-", "glcbt-", "xapp-1-", "xoxe-", "dop_v1_", "shpat_", "sbp_", "rubygems_", "dckr_pat_",
		"whsec_", "pypi-AgE", "GOCSPX-", "ya29.", "hvs.", "SG.", strings.Repeat("0a1b2c3d", 4), strings.Repeat("0a1b2c3d", 8),
		"abcdefghijklmnopqrst", "abcdefghijklmnopqrstuvwxyz0123456789",
		"0123456789012345", "short", " ", "\n", "\t", ".", "-", "_",
		"through", "thought", "enough", "right", "highlight",
	}
	for range 20000 {
		var b strings.Builder
		for n := rng.Intn(8); n >= 0; n-- {
			b.WriteString(parts[rng.Intn(len(parts))])
		}
		s := b.String()
		if providerRE.FindStringIndex(s) != nil && !containsAny(s, providerHints) {
			t.Fatalf("gate skipped a real match: %q", s)
		}
		if issuerTokenRE.FindStringIndex(s) != nil && !containsAny(s, issuerHints) {
			t.Fatalf("issuer gate skipped a real match: %q", s)
		}
	}
}

// And it has to skip what it exists for. "gh" alone is inside ordinary English,
// which put the regex on nearly every message of a chat history.
func TestProviderGateSkipsOrdinaryEnglish(t *testing.T) {
	for _, s := range []string{
		"I thought the through-line was right there",
		"enough light to highlight the neighbourhood",
		"we might have brought the wrong one tonight",
		"the daughter laughed at the tough dough",
	} {
		if containsAny(s, providerHints) || containsAny(s, issuerHints) {
			t.Errorf("gate let ordinary English through: %q", s)
		}
	}
}

// The tokens themselves still have to be redacted end to end.
func TestProviderTokensStillRedacted(t *testing.T) {
	for _, s := range []string{
		"ghp_" + strings.Repeat("a", 30),
		"github_pat_" + strings.Repeat("b", 30),
		"sk-" + strings.Repeat("c", 30),
		"AIza" + strings.Repeat("d", 32),
	} {
		out, _ := Text("here it is: " + s)
		if strings.Contains(out, s) {
			t.Errorf("token survived redaction: %q", out)
		}
	}
}

// Tokens with a documented prefix that no rule knew. Most of them are hex or
// hold a '.', so the entropy pass left them too, and they reached the index as
// written: alone on a line, in a sentence, in a URL and as an argument.
func TestMoreProviderTokensAreRedacted(t *testing.T) {
	hex := strings.Repeat("0a1b2c3d4e5f6789", 4)
	mixed := strings.Repeat("aB3dE5gH7jK9mN1p", 8)
	for _, tc := range []struct{ name, token, kind string }{
		{"slack app", "xapp-1-A012BCD3EFG-1234567890123-" + hex, "slack-token"},
		{"slack refresh", "xoxe-1-" + mixed, "slack-token"},
		{"gitlab deploy", "gldt-" + mixed[:20], "gitlab-token"},
		{"gitlab runner", "glrt-" + mixed[:20], "gitlab-token"},
		{"gitlab job", "glcbt-64_" + mixed[:20], "gitlab-token"},
		{"gitlab trigger", "glptt-" + hex[:40], "gitlab-token"},
		{"digitalocean", "dop_v1_" + hex, "provider-token"},
		{"shopify", "shpat_" + hex[:32], "provider-token"},
		{"supabase", "sbp_" + hex[:40], "provider-token"},
		{"rubygems", "rubygems_" + hex[:48], "provider-token"},
		{"docker hub", "dckr_pat_" + mixed[:27], "provider-token"},
		{"webhook signing", "whsec_" + mixed[:32], "provider-token"},
		{"pypi", "pypi-AgE" + mixed[:80], "provider-token"},
		{"google client secret", "GOCSPX-" + mixed[:28], "provider-token"},
		{"google access", "ya29.a0" + mixed[:100], "provider-token"},
		{"vault", "hvs." + mixed[:90], "provider-token"},
		{"sendgrid", "SG." + mixed[:22] + "." + mixed[:43], "provider-token"},
	} {
		for _, text := range []string{
			"%", "use % for the deploy", "https://api.example.com/v1?t=%&page=2", "mycli connect % --now", `{"value":"%"}`,
		} {
			got, counts := Text(strings.Replace(text, "%", tc.token, 1))
			want := strings.Replace(text, "%", "[redacted:"+tc.kind+"]", 1)
			if got != want || counts[tc.kind] != 1 {
				t.Errorf("%s: got %q %v, want %q", tc.name, got, counts, want)
			}
		}
	}
}

// The prefixes are short enough to open an ordinary word or name.
func TestProviderPrefixesLeaveOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		"pip install pypi-attestations-for-the-release-workflow-of-this-project",
		"set shpat_token in the config, then read dop_v1_example and whsec_xxx",
		"the SG.route.table and hvs.example.com hosts, and ya29.txt",
		"xapp-1-migration, glft-notes and gloas-handbook are branch names",
		"dckr_pat_ is the prefix and rubygems_path is a setting",
	} {
		if got, counts := Text(s); got != s {
			t.Errorf("redacted %v in ordinary text: %q", counts, got)
		}
	}
}
