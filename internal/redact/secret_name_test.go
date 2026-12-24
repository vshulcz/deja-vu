package redact

import (
	"strings"
	"testing"
)

// Names that say what they hold, and that no assignment rule had: a
// passphrase, which only the flag and prose rules knew, and the keys that sign
// or encrypt. Rails writes `secret_key_base` as 128 hex digits, and the entropy
// rule leaves hex alone because digests look the same.
func TestPassphrasesAndSecretKeysAreMaskedByName(t *testing.T) {
	const chosen, random = "Tr0ub4dor-horse7", "lrwZbqcabUGJmGEp7CgQ"
	hex := strings.Repeat("b975729fae923d5a", 8)
	for _, tc := range []struct{ line, secret string }{
		{"SSH_PASSPHRASE=" + chosen, chosen},
		{"export GPG_PASSPHRASE='Short12'", "Short12"},
		{"passphrase: " + chosen, chosen},
		{`"passphrase": "Short12"`, "Short12"},
		{`{\"keyPassphrase\": \"` + chosen + `\"}`, chosen},
		{`"passphrase": "correct horse battery"`, "correct horse battery"},
		{`wrong passphrase "Short12" for id_ed25519`, "Short12"},
		{"passphrase=非常に長い2026", "非常に長い2026"},
		{"passphrase: 非常に長いパスワード2026", "非常に長いパスワード2026"},
		{"app.secret_key = '" + random + "'", random},
		{"secretKey: " + random, random},
		{"  secret_key_base: " + hex, hex},
		{"SECRET_KEY_BASE=" + hex, hex},
		{"secretKeyBase=" + hex, hex},
		{"minio_secret_key=" + random, random},
		{"encryptionKey: " + hex, hex},
		{"active_record.encryption-key = " + random, random},
		{`"signing_key": "` + random + `"`, random},
	} {
		got, counts := Text(tc.line)
		if strings.Contains(got, tc.secret) {
			t.Errorf("the value survived: %q -> %q", tc.line, got)
		}
		if counts["credential"]+counts["quoted-secret"] != 1 {
			t.Errorf("counted %v for %q -> %q", counts, tc.line, got)
		}
	}
}

func TestOtherKeysAndProseAboutPassphrasesStay(t *testing.T) {
	for _, line := range []string{
		"the passphrase is required for encrypted repositories",
		"passphrase: required",
		"passphrase=$GPG_PASSPHRASE",
		"PASSPHRASE=${SSH_PASSPHRASE}",
		"secret_key: short",
		"secret_key_path: /etc/ssl/private/server",
		"secretKeyRef: my-application-secrets",
		"cache_key: users-by-country-2026",
		"primary_key: customer_account_id",
		"public_key: /home/deploy/.ssh/id_ed25519",
		"foreign_key=customer_account_id",
		"designing_keyboards=customer_account_id",
	} {
		if got, _ := Text(line); got != line {
			t.Errorf("an ordinary line was redacted: %q -> %q", line, got)
		}
	}
}
