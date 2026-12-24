package redact

import (
	"strings"
	"testing"
)

// Passwords whose flag says too little without its command (#3596 listed
// `openssl enc -k` and `unzip -P`), and the `pass:` form of openssl.
func TestPasswordsOfOpensslKeygenZipAndKeytoolAreMasked(t *testing.T) {
	for _, tc := range []struct {
		line    string
		secrets []string
	}{
		{"openssl enc -aes-256-cbc -k OpensslPass2026 -in a -out b", []string{"OpensslPass2026"}},
		{"openssl enc -d -aes-128-cbc -K 00112233445566778899aabbccddeeff -iv 0", []string{"00112233445566778899aabbccddeeff"}},
		{`echo -n body | openssl dgst -sha256 -hmac "whsecret2026"`, []string{"whsecret2026"}},
		{"openssl rsa -in k.pem -passin pass:RsaPass2026 -passout pass:New2026", []string{"RsaPass2026", "New2026"}},
		{"openssl rsa -in k.pem -passin=pass:RsaPass2026", []string{"RsaPass2026"}},
		{`openssl req -x509 -passout "pass:ReqPass2026"`, []string{"ReqPass2026"}},
		{"apksigner sign --ks r.jks --ks-pass pass:Store2026 --key-pass pass:Key2026 a.apk", []string{"Store2026", "Key2026"}},
		{`ssh-keygen -t ed25519 -N "KeyPass2026" -f id`, []string{"KeyPass2026"}},
		{`{"command":"ssh-keygen -N \"KeyPass2026\" -f id"}`, []string{"KeyPass2026"}},
		{"ssh-keygen -p -P OldPass2026 -N NewPass2026 -f id", []string{"OldPass2026", "NewPass2026"}},
		{"ssh-keygen -p -P $OLD -N NewPass2026 -f id", []string{"NewPass2026"}},
		{"unzip -P ZipPassword2026 archive.zip", []string{"ZipPassword2026"}},
		{"zip -r -P ZipPassword2026 archive.zip dir", []string{"ZipPassword2026"}},
		{"keytool -genkeypair -storepass Store2026 -keypass Key2026", []string{"Store2026", "Key2026"}},
	} {
		got, counts := Text(tc.line)
		for _, secret := range tc.secrets {
			if strings.Contains(got, secret) {
				t.Errorf("the value survived: %q -> %q", tc.line, got)
			}
		}
		if counts["command-password"] != len(tc.secrets) {
			t.Errorf("counted %v for %q -> %q", counts, tc.line, got)
		}
		if again, _ := Text(got); again != got {
			t.Errorf("a second pass changed %q -> %q", got, again)
		}
	}
}

func TestCommandsWithoutAPasswordStay(t *testing.T) {
	for _, line := range []string{
		"openssl version; curl -k https://example.com/health",
		"openssl s_client -connect host:443 && curl -k https://example.com/x",
		"openssl rsa -passin env:KEY_PASS -passout file:/run/pass",
		"openssl rsa -passin pass:$KEY_PASS -in k.pem",
		"openssl enc -aes-256-cbc -k $PASS -in a",
		"openssl enc uses -k for the password",
		`ssh-keygen -t ed25519 -N "" -f id_ed25519`,
		"ssh-keygen -p -f id_ed25519",
		"ssh-keygen -t rsa -b 4096 && ssh -p 2222 deploy@example.com",
		"pass ssh-keygen -N with an empty string",
		"zip -r out.zip dir | tee log; scp -P 2222 out.zip host:",
		"unzip -p archive.zip member.txt",
		"keytool -list -storepass changeit",
		"keytool -list -storepass:env STORE_PASS",
		"the tests pass: nothing left to do",
		"docker run -p pass:8080 -k kube-config-2026",
	} {
		if got, _ := Text(line); got != line {
			t.Errorf("an ordinary line was redacted: %q -> %q", line, got)
		}
	}
}
