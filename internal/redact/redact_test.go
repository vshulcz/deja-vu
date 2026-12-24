package redact

import (
	"sort"
	"strings"
	"testing"
)

// Secret-shaped fixtures are assembled at runtime so this file never contains
// token literals — GitHub push protection (rightly) blocks those.
func fake(prefix string, n int) string { return prefix + strings.Repeat("a1B2", n/4+1)[:n] }

func TestTextRedactsSupportedPatterns(t *testing.T) {
	jwt := "eyJ" + strings.Repeat("hA9", 8) + "." + "eyJ" + strings.Repeat("zQ4", 8) + "." + strings.Repeat("Kf7", 10)
	samples := []string{
		"AKIA" + strings.Repeat("ABCD", 4),
		"aws_secret_access_key=" + fake("", 32),
		"api_key=" + fake("", 16),
		"Bearer " + fake("", 24),
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
		fake("ghp_", 24),
		fake("gho_", 24),
		fake("github_pat_", 24),
		fake("sk-", 24),
		fake("npm_", 32),
		"xoxb-123456789012-" + fake("", 12),
		"xoxp-123456789012-" + fake("", 12),
		"xoxc-123456789012-" + fake("", 12),
		fake("AIza", 32),
		jwt,
		"mysql://user:" + fake("", 13) + "@host/db",
	}
	in := strings.Join(samples, " ")
	out, counts := Text("before " + in + " after")
	if counts.Total() < 16 {
		t.Fatalf("counts=%#v out=%s", counts, out)
	}
	secrets := []string{
		"AKIA" + strings.Repeat("ABCD", 4), fake("", 32), fake("ghp_", 24),
		strings.Repeat("Kf7", 10), "xoxc-123456789012-" + fake("", 12),
	}
	for _, sec := range secrets {
		if strings.Contains(out, sec) {
			t.Fatalf("secret %q was not redacted from %q", sec, out)
		}
	}
	for _, keep := range []string{"before", "api_key=", "Bearer ", "mysql://user:", "@host/db", "after"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("surrounding text %q missing from %q", keep, out)
		}
	}
}

// Modern hyphenated provider keys and the env-var / JSON key shapes that a bare
// `api_key=` pattern misses. Fixtures are assembled at runtime so no literal
// token ever lands in the source (GitHub push protection).
func TestTextRedactsModernKeysAndEnvJSONShapes(t *testing.T) {
	ant := fake("sk-ant-api03-", 40)
	proj := fake("sk-proj-", 32)
	cases := []struct {
		name   string
		in     string
		secret string
	}{
		{"anthropic bare in prose", "the key is " + ant + " use it", ant},
		{"anthropic env export", "export ANTHROPIC_API_KEY=" + ant, ant},
		{"anthropic env assign", "ANTHROPIC_API_KEY=" + ant, ant},
		{"anthropic json", `"ANTHROPIC_API_KEY": "` + ant + `"`, ant},
		{"x-api-key json header", `"x-api-key": "` + ant + `"`, ant},
		{"openai project key", "OPENAI_API_KEY=" + proj, proj},
		{"groq key", "GROQ_API_KEY=" + fake("gsk_", 32), fake("gsk_", 32)},
		{"xai key", "XAI_KEY=" + fake("xai-", 32), fake("xai-", 32)},
		{"huggingface token", "HF_TOKEN=" + fake("hf_", 32), fake("hf_", 32)},
		{"gitlab pat", "GITLAB=" + fake("glpat-", 24), fake("glpat-", 24)},
		{"stripe live secret", "using " + fake("sk_live_", 24) + " to charge", fake("sk_live_", 24)},
		{"stripe test secret", fake("sk_test_", 24), fake("sk_test_", 24)},
		{"github server token", "token " + fake("ghs_", 24), fake("ghs_", 24)},
		{"github user token", fake("ghu_", 24), fake("ghu_", 24)},
		{"aws temporary access key", "id=" + "ASIA" + strings.Repeat("WXYZ", 4), "ASIA" + strings.Repeat("WXYZ", 4)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, counts := Text(c.in)
			if strings.Contains(out, c.secret) {
				t.Fatalf("secret leaked: in=%q out=%q", c.in, out)
			}
			if counts.Total() == 0 {
				t.Fatalf("nothing redacted for %q", c.in)
			}
		})
	}
}

// A password containing '@' must be redacted whole, not just up to the first
// '@' (which would leave the rest of the password in the "host" portion).
func TestTextRedactsConnURLPasswordWithAt(t *testing.T) {
	pw := "p@ss@w0rd"
	in := "mysql://user:" + pw + "@dbhost:3306/app"
	out, counts := Text(in)
	if strings.Contains(out, "ss@w0rd") || strings.Contains(out, pw) {
		t.Fatalf("password fragment leaked: out=%q", out)
	}
	for _, keep := range []string{"mysql://user:", "@dbhost:3306/app"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("surrounding text %q missing from %q", keep, out)
		}
	}
	if counts.Total() == 0 {
		t.Fatalf("nothing redacted for %q", in)
	}
}

// Ordinary prose that merely mentions credential words must not be redacted:
// the value class + length floor should keep false positives out.
func TestTextKeepsOrdinaryProse(t *testing.T) {
	for _, s := range []string{
		"this is a token of my appreciation",
		"the secret to success is grit",
		"password reset link sent to your inbox",
		"authorization is pending review",
		"rebase the xai-oauth-correction-loop-retry branch first",
		"see docs/xai-rate-limit-troubleshooting-notes.md for details",
	} {
		out, counts := Text(s)
		if out != s || counts.Total() != 0 {
			t.Fatalf("false positive on %q: out=%q counts=%#v", s, out, counts)
		}
	}
}

func TestDisabledEscapeHatch(t *testing.T) {
	t.Setenv("DEJA_NO_REDACT", "1")
	in := "api_key=" + fake("", 16)
	out, counts := Text(in)
	if out != in || counts.Total() != 0 || !Disabled() {
		t.Fatalf("escape hatch failed: out=%q counts=%#v", out, counts)
	}
}

func TestRedactionGapFixes(t *testing.T) {
	leaks := map[string]string{ //nolint:gosec // fake secrets the test redacts
		"empty-user redis url":  "redis://:s3cr3tpassword@cache.example.com:6379",
		"empty-user pg url":     "postgres://:mypassword123456@db:5432/app",
		"http basic auth":       "Authorization: Basic dXNlcm5hbWU6cGFzc3dvcmQxMjM0",
		"proxy basic auth":      "Proxy-Authorization: Basic YWJjZGVmZ2hpamtsbW5vcA==",
		"pgp armored key block": "-----BEGIN PGP PRIVATE KEY BLOCK-----\nabcdefghij\n-----END PGP PRIVATE KEY BLOCK-----",
	}
	for name, in := range leaks {
		if out, c := Text(in); out == in || c.Total() == 0 {
			t.Errorf("%s: not redacted: %q", name, out)
		}
	}
	realKeys := []string{
		"sk-abcdefghijklmnopqrstuvwxyz012345",
		"sk-proj-abcdefghijklmnopqrstuvwxyz012345",
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz012345",
		"postgres://user:passw0rd1234567@host:5432/db",
	}
	for _, in := range realKeys {
		if out, _ := Text(in); out == in {
			t.Errorf("real secret missed: %q", in)
		}
	}
	prose := []string{
		"sk-my-really-long-feature-branch-name-here",
		"rebased the xai-oauth-correction-loop-retry branch",
		"just a basic english sentence with no secrets",
	}
	for _, in := range prose {
		if out, c := Text(in); out != in || c.Total() != 0 {
			t.Errorf("false positive on prose: %q -> %q", in, out)
		}
	}
}

func TestEntropyAssignmentRedacted(t *testing.T) {
	// A key that says nothing about its value, so this measures the entropy
	// pass rather than the key-word rules: `DB_PASS=` is a credential by name
	// now and is caught before entropy is consulted (#3588).
	in := `BUILD_TAG=V9rT2xK8mQ4nW7jL5hP3sD1f`
	out, counts := Text(in)
	if !strings.Contains(out, "BUILD_TAG=[redacted:entropy]") || counts["entropy"] != 1 {
		t.Fatalf("assignment entropy missed: %q %v", out, counts)
	}
	// And the same value under a key that does say so, caught by the name.
	named, namedCounts := Text(`DB_PASS=V9rT2xK8mQ4nW7jL5hP3sD1f`)
	if !strings.Contains(named, "DB_PASS=[redacted:credential]") || namedCounts["credential"] != 1 {
		t.Fatalf("a named credential missed: %q %v", named, namedCounts)
	}
	in2 := `"private_key": "MIIEvQ2xK8mQ4nW7jL5hP3sD1fV9rT+ab/CDef=="`
	out2, counts2 := Text(in2)
	if !strings.Contains(out2, "[redacted:entropy]") || counts2["entropy"] != 1 {
		t.Fatalf("json entropy missed: %q %v", out2, counts2)
	}
}

func TestEntropyTelegramShape(t *testing.T) {
	in := `token is 8247579861:AAHrT2xK8mQ4nW7jL5hP3sD1fV9x`
	out, counts := Text(in)
	if counts["entropy"] != 1 || strings.Contains(out, "AAHrT2xK8mQ4nW7jL5hP3sD1fV9x") {
		t.Fatalf("telegram-shaped token missed: %q %v", out, counts)
	}
}

func TestEntropyStandaloneLineRedacted(t *testing.T) {
	in := "paste the key below:\n  VqrT2xK8mQ4nW7jL5hP3sD1fV9rT2xK8\nthanks"
	out, counts := Text(in)
	if counts["entropy"] != 1 || !strings.Contains(out, "[redacted:entropy]") {
		t.Fatalf("standalone entropy missed: %q %v", out, counts)
	}
}

func TestEntropyLeavesOrdinaryContentAlone(t *testing.T) {
	for _, in := range []string{
		"the function getUserAccountByIdentifier handles retries",
		"commit 3f1a9c27e4b8d6015a2f3c4d5e6f7a8b9c0d1e2f fixed it",
		"file=/private/tmp/claude-501/-users-me/scratchpad/notes.txt",
		"moved to: L3Zhci9mb2xkZXJzL2puL2NsYXVkZS41MDEvLXVzZXJz",
		"id: 550e8400-e29b-41d4-a716-446655440000",
		"see https://github.com/vshulcz/deja-vu/releases/download/v0.14.1",
	} {
		out, counts := Text(in)
		if counts["entropy"] != 0 {
			t.Fatalf("false positive on %q -> %q %v", in, out, counts)
		}
	}
}

func TestEntropySkipsAlreadyRedacted(t *testing.T) {
	in := `api_key=sk-ant-abcdefghijklmnopqrstuvwxyz0123456789`
	out, counts := Text(in)
	if counts["entropy"] != 0 || strings.Count(out, "[redacted:") != 1 {
		t.Fatalf("double redaction: %q %v", out, counts)
	}
}

// A secret named in prose and quoted rather than assigned. Tool output is full
// of this shape, and the key=value rule cannot reach it: no delimiter, value
// punctuation outside its character class, and under its length floor.
// Measured with six planted secret forms — five were redacted at ingest and
// this one sat in records.bin in the clear, readable through `deja show`.
func TestQuotedSecretsAreRedacted(t *testing.T) {
	for _, c := range []struct{ in, gone string }{
		{`password authentication failed for user "admin" with password "S3cr3tP@ssw0rd!"`, "S3cr3tP@ssw0rd!"},
		{`the password is "hunter2secret"`, "hunter2secret"},
		{`token 'ghp_abcdefghijklmno'`, "ghp_abcdefghijklmno"},
		{"api_key `sk-abcdefghijklmnop`", "sk-abcdefghijklmnop"},
	} {
		got, _ := Text(c.in)
		if strings.Contains(got, c.gone) {
			t.Errorf("secret survived: %q -> %q", c.in, got)
		}
		if !strings.Contains(got, "[redacted:") {
			t.Errorf("nothing was marked as removed: %q", got)
		}
	}
}

// The quotes are what make the rule safe to be loose about delimiters. Prose
// that merely mentions a secret must survive intact — an over-eager redactor
// destroys the message, which is its own failure (#653).
func TestQuotedSecretRuleLeavesProseAlone(t *testing.T) {
	for _, in := range []string{
		`password authentication failed for user admin`,
		`we discussed the password policy at length`,
		`set a token in the config before running`,
		`the secret is that there is no secret`,
		`connection to server failed: FATAL: role "postgres" does not exist`,
	} {
		got, _ := Text(in)
		if got != in {
			t.Errorf("altered ordinary prose:\n  in  %q\n  out %q", in, got)
		}
	}
}

// A second pass over redacted text — what `deja index --rebuild` and `forget
// --unforget` run over imported or kept sessions — must leave the text and
// counts untouched (#5763).
func TestTextIsIdempotentAcrossRulesAndJSONEscapedCookies(t *testing.T) {
	tail := `\nContent-Type: application/json\n\n` + strings.Repeat("ordinary-response-body-", 25)
	cases := []string{
		`"headers": "Cookie: session=secret_value_123456` + tail + `"`,
		`Set-Cookie: sid=secret_value_123456; HttpOnly`,
		`sshpass -p hunter2secret ssh deploy@host`,
		`curl -u admin:hunter2secret https://api.example.com`,
		`mysql -h db -u root -pMySecret99 app`,
		`redis-cli -a SuperSecretPass99 PING`,
		`machine api.example.com login deploy password hunter2secret`,
		`postgres://admin:p@ssw0rd123@db.internal:5432/prod`,
		`password "S3cr3tP@ssw0rd!"`,
		`token "` + fake("ghp_", 24) + `"`,
		`x-api-key: "shortsecret"`,
		`--password=MyRootPass2026`,
		`DATABASE_PASSWORD=ShortPass123`,
		`DB_PASS=ShortPass123`,
		`the password is correcthorsebatterystaple99`,
		`пароль: ТестовыйСекрет2026`,
		`api_key=` + fake("", 20),
	}
	for _, in := range cases {
		pass1, c1 := Text(in)
		if c1.Total() == 0 {
			t.Fatalf("pass 1 redacted nothing in %q", in)
		}
		if strings.Contains(in, "ordinary-response-body-") && !strings.Contains(pass1, strings.Repeat("ordinary-response-body-", 10)) {
			t.Fatalf("pass 1 lost the tail after Cookie: %q", pass1)
		}
		pass2, c2 := Text(pass1)
		if pass2 != pass1 || c2.Total() != 0 {
			t.Errorf("second pass altered already-redacted text:\n  pass1 (%d): %q\n  pass2 (%d): %q\n  counts2: %#v",
				len(pass1), pass1, len(pass2), pass2, c2)
		}
	}
}

func TestProvenanceTagAfterSecretKeywordIsNotRedacted(t *testing.T) {
	line := "- Latest request: секрет создал [claude:2915986c-…b929ca62b8/user @2026-10-28T17:33:38Z]"
	got, c := Text(line)
	if got != line || c.Total() != 0 {
		t.Fatalf("provenance tag was masked:\n  got: %q\n  counts: %#v", got, c)
	}
}

func TestGoTestRunnerLinesAreNotRedactedAsEntropy(t *testing.T) {
	for _, line := range []string{
		"--- FAIL: TestCompactionRecoveryPacket/subtest_with_many_characters_and_mixed_case (0.02s)",
		"    --- FAIL: TestCarryIssueClosesWithItsPR/parenthetical_pair_closes_both_issues (0.00s)",
		"--- PASS: TestDoctorReportsDuplicateCodexHooks/mixed_case_subtest_identifier (0.01s)",
		"--- SKIP: TestIntegrationBrowserStreamableHTTP/skip_when_offline (0.00s)",
	} {
		got, c := Text(line)
		if got != line || c.Total() != 0 {
			t.Fatalf("go test runner line was redacted:\n  in:  %q\n  got: %q\n  counts: %#v", line, got, c)
		}
	}
	// Ordinary "pass: <secret>" with high entropy must still be redacted.
	secretLine := "pass: K9mP2xQ7vL4nR8wT1yZ5bC3d" //nolint:gosec // fake secret for redactor test
	if got, c := Text(secretLine); got == secretLine || c.Total() == 0 {
		t.Fatalf("expected pass: secret to be redacted, got %q", got)
	}
}

func TestTextWithoutEntropy(t *testing.T) {
	for _, in := range []string{
		"ses_4928aBcDeFgHiJkLmNoPqRsTuVwXyZ12",
		"tmp/TestTheSessionStartBlockCarriesAllThreePieces1234567890/001/work",
	} {
		if full, fc := Text(in); full == in || fc["entropy"] == 0 {
			t.Fatalf("expected Text(%q) to trigger entropy, got %q (%#v)", in, full, fc)
		}
		got, c := TextWithoutEntropy(in)
		if got != in || c.Total() != 0 {
			t.Fatalf("TextWithoutEntropy(%q) = %q (%#v), want unchanged", in, got, c)
		}
	}
	for _, in := range []string{
		"ghp_" + strings.Repeat("A1b2", 10),
		"https://alice:S3cretPassw0rd99@git.example.com/org/repo",
		"api_key=SuperSecretValue12345678",
	} {
		got, c := TextWithoutEntropy(in)
		if got == in || c.Total() == 0 {
			t.Fatalf("expected TextWithoutEntropy(%q) to redact secret, got %q (%#v)", in, got, c)
		}
	}
}

// Kinds lists those rule names.
func Kinds() []string {
	out := make([]string, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
