package redact

import (
	"math/rand"
	"strings"
	"testing"
)

const stored = "[redacted:credential]"

// A value on its way into a secret store has a name that says nothing (`SESSION`,
// `--value`), so it reached the index as written.
func TestValuesGivenToASecretStoreAreMasked(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{`gh secret set SESSION --body "correct horse 7"`, `gh secret set SESSION --body "` + stored + `"`},
		{"gh secret set SESSION -b horse-7 --repo o/r", "gh secret set SESSION -b " + stored + " --repo o/r"},
		{"gh secret set SESSION --body=horse-7", "gh secret set SESSION --body=" + stored},
		{"az keyvault secret set --vault-name kv --name db --value horse-7", "az keyvault secret set --vault-name kv --name db --value " + stored},
		{"aws ssm put-parameter --name /db --type SecureString --value horse-7", "aws ssm put-parameter --name /db --type SecureString --value " + stored},
		{"aws ssm put-parameter --value 'horse-7' --type=SecureString", "aws ssm put-parameter --value '" + stored + "' --type=SecureString"},
		{"aws secretsmanager create-secret --name db --secret-string horse-7", "aws secretsmanager create-secret --name db --secret-string " + stored},
		{
			`aws --region eu-west-1 secretsmanager put-secret-value --secret-string '{"conn":"horse-7","n":1}' --secret-id db`,
			`aws --region eu-west-1 secretsmanager put-secret-value --secret-string '` + stored + `' --secret-id db`,
		},
		{"fly secrets set SESSION=horse-7 OTHER='a;b 7' -a app", "fly secrets set SESSION=" + stored + " OTHER='" + stored + "' -a app"},
		{`doppler secrets set "SESSION=correct horse"`, `doppler secrets set "SESSION=` + stored + `"`},
		{"vault kv put -mount=kv app conn=horse-7 ttl=$TTL", "vault kv put -mount=kv app conn=" + stored + " ttl=$TTL"},
		{"vault kv patch kv/app conn=horse-7", "vault kv patch kv/app conn=" + stored},
		{
			"kubectl -n x create secret generic db --from-literal=conn=horse-7 --from-literal 'user=correct horse' --from-literal='k=v 77'",
			"kubectl -n x create secret generic db --from-literal=conn=" + stored + " --from-literal 'user=" + stored + "' --from-literal='k=" + stored + "'",
		},
		// Over several lines, as a shell line and inside a JSON string.
		{
			"gh secret set SESSION \\\n  --repo o/r \\\r\n  --body horse-7\nls -b horse-8",
			"gh secret set SESSION \\\n  --repo o/r \\\r\n  --body " + stored + "\nls -b horse-8",
		},
		{
			`{"command":"gh secret set SESSION \\\n --body \"correct horse\"\nls -b x-1","description":"Set A=b"}`,
			`{"command":"gh secret set SESSION \\\n --body \"` + stored + `\"\nls -b x-1","description":"Set A=b"}`,
		},
		{`{"command":"fly secrets set A=horse-7","description":"Set A=horse"}`, `{"command":"fly secrets set A=` + stored + `","description":"Set A=horse"}`},
		{"fly secrets set KEY=\"line one\nline two\" B=horse-7", "fly secrets set KEY=\"" + stored + "\" B=" + stored},
		{`fly secrets set A="say \"horse\" 7" B=horse-7`, `fly secrets set A="` + stored + `" B=` + stored},
		// The quote or backquote around the command is not part of the value.
		{"run `gh secret set SESSION -b horse-7` and FOO=bar", "run `gh secret set SESSION -b " + stored + "` and FOO=bar"},
		{`sh -c "fly secrets set A=horse-7" && B=horse-8 make`, `sh -c "fly secrets set A=` + stored + `" && B=horse-8 make`},
		{"fly secrets set A=horse-7; fly secrets set B=horse-8 | cat", "fly secrets set A=" + stored + "; fly secrets set B=" + stored + " | cat"},
	} {
		got, counts := Text(tc.line)
		if got != tc.want {
			t.Errorf("%q\n got %q\nwant %q", tc.line, got, tc.want)
		}
		if n := strings.Count(tc.want, stored); counts["credential"] != n {
			t.Errorf("counted %v, not %d, for %q", counts, n, tc.line)
		}
		if again, _ := Text(got); again != got {
			t.Errorf("a second pass changed %q -> %q", got, again)
		}
		if named, _ := TextKinds(tc.line, map[string]bool{"cookie": true}); named != tc.line {
			t.Errorf("masked under another kind: %q", named)
		}
	}
}

func TestSecretStoreCommandsWithoutAValueStay(t *testing.T) {
	for _, line := range []string{
		`gh secret set SESSION --body "$SESSION"`,
		"gh secret set SESSION < session.txt",
		"gh secret set --body",
		"gh secret set SESSION --body --repo o/r",
		"gh secret list && git commit -b horse-7",
		"aws ssm put-parameter --name /region --value eu-west-1 --type String",
		"aws secretsmanager create-secret --secret-string file://secret.json",
		"aws secretsmanager get-secret-value --secret-id app --query SecretString",
		"vault kv put kv/app @data.json",
		"vault kv put kv/app conn=@conn.txt key=- id=7",
		"fly secrets set NAME=VALUE",
		"fly secrets set NAME=<value> OTHER={{ value }}",
		"the secrets set by fly; A=horse-7 stays",
		"mysecret set --body horse-7",
		"kubectl create secret generic db --from-file=./conn.txt",
		"fly secrets set A=\\",
	} {
		if got, _ := Text(line); got != line {
			t.Errorf("an ordinary line was redacted: %q -> %q", line, got)
		}
	}
	// The host says which database it is, and the password is masked already.
	got, _ := Text("fly secrets set DB=postgres://app:horse-7@db.internal/app")
	if want := "fly secrets set DB=postgres://app:[redacted:url-credentials]@db.internal/app"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A quote nobody closed costs its line, not the transcript after it.
func TestAnOpenQuoteInASecretStoreCommandEndsWithItsLine(t *testing.T) {
	rest := "\n" + strings.Repeat("an ordinary line of the session\n", 200) + `"`
	got, _ := Text(`gh secret set SESSION --body "horse-7` + rest)
	if want := `gh secret set SESSION --body "` + stored + rest; got != want {
		t.Errorf("got %.120q", got)
	}
	if got, _ := Text(`gh secret set SESSION --body "horse-7`); got != `gh secret set SESSION --body "`+stored {
		t.Errorf("got %q", got)
	}
}

func TestSecretStoresOnRandomText(t *testing.T) {
	parts := []string{
		"gh secret set ", "secrets set ", "secretsmanager ", "ssm put-parameter ", "vault kv put ", "create secret generic ",
		"--body", "-b", "--value", "--secret-string", "--from-literal=", "--from-literal", "SecureString", "A=", "horse-7", "{\"k\":\"v\"}",
		" ", " ", "=", "\"", "'", "\\", "\\\"", "\\\\\\n", "\\\n", "\\\r\n", "\n", ";", "`", "é", "\xff", "file://x", stored,
	}
	r := rand.New(rand.NewSource(4)) //nolint:gosec // seeded so a failure reproduces
	for range 20000 {
		var b strings.Builder
		for range 1 + r.Intn(16) {
			b.WriteString(parts[r.Intn(len(parts))])
		}
		in := b.String()
		p := kindPass{}
		out := redactStoreCommands(in, &p)
		if n := strings.Count(out, stored) - strings.Count(in, stored); n > p.counts["credential"] {
			t.Fatalf("%q -> %q counted %v", in, out, p.counts)
		}
		if out == in && len(p.counts) > 0 {
			t.Fatalf("%q unchanged but counted %v", in, p.counts)
		}
	}
}
