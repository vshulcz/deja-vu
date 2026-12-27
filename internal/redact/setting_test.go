package redact

import (
	"math/rand"
	"strings"
	"testing"
)

// The name of a setting and its value are two words of a command, so no rule that
// wants `name=value` or `name: value` sees them.
func TestSecretsGivenToConfigCommandsAreMasked(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"npm config set //registry.npmjs.org/:_authToken horse-7-battery", "npm config set //registry.npmjs.org/:_authToken " + stored},
		{"npm config set '//r.example/:_password' \"aG9yc2U3\" --location project", "npm config set '//r.example/:_password' \"" + stored + "\" --location project"},
		{"pnpm config set --location=project _auth bWU6aG9yc2U3", "pnpm config set --location=project _auth " + stored},
		{"yarn config set npmAuthToken horse-7-battery", "yarn config set npmAuthToken " + stored},
		{"npm config set //r.example/:_authToken=horse-7-battery", "npm config set //r.example/:_authToken=" + stored},
		{"aws configure set aws_secret_access_key horse/7+battery --profile dev", "aws configure set aws_secret_access_key " + stored + " --profile dev"},
		{"aws configure set aws_session_token horse-7-battery", "aws configure set aws_session_token " + stored},
		{"git config --global github.token horse-7-battery", "git config --global github.token " + stored},
		{"poetry config pypi-token.pypi horse-7-battery", "poetry config pypi-token.pypi " + stored},
		{"poetry config http-basic.corp me correcthorse7", "poetry config http-basic.corp me " + stored},
		{"composer config -g github-oauth.github.com horse-7-battery", "composer config -g github-oauth.github.com " + stored},
		{"composer config http-basic.repo.example me horse-7", "composer config http-basic.repo.example me " + stored},
		{"kubectl config set users.me.token horse-7-battery", "kubectl config set users.me.token " + stored},
		{"pulumi config set --secret conn horse-7", "pulumi config set --secret conn " + stored},
		{
			"rclone config create b s3 access_key_id me secret_access_key horse-7-battery region eu-west-1",
			"rclone config create b s3 access_key_id me secret_access_key " + stored + " region eu-west-1",
		},
		{"npm config set password horse7batterystaple", "npm config set password " + stored},
		{"setx DB_PASSWORD Horse7 /M", "setx DB_PASSWORD " + stored + " /M"},
		{`setx DB_PASSWORD "correct horse 7" /M`, `setx DB_PASSWORD "` + stored + `" /M`},
		{"ngrok config add-authtoken 2horse7battery_staple", "ngrok config add-authtoken " + stored},
		{"cargo login --registry corp-2 horse7batterystaple", "cargo login --registry corp-2 " + stored},
		{"wandb login --relogin horse7batterystaple", "wandb login --relogin " + stored},
		{"vault login horse7batterystaple", "vault login " + stored},
		// In a longer command, over two lines, and inside a JSON string.
		{"cd web && npm config set _auth bWU6aG9yc2U3 && npm ci", "cd web && npm config set _auth " + stored + " && npm ci"},
		{"npm config set \\\n  _auth bWU6aG9yc2U3\nnpm ci", "npm config set \\\n  _auth " + stored + "\nnpm ci"},
		{`{"command":"npm config set _auth \"bWU6aG9yc2U3\"","timeout":7}`, `{"command":"npm config set _auth \"` + stored + `\"","timeout":7}`},
	} {
		got, counts := Text(tc.line)
		if got != tc.want {
			t.Errorf("%q\n got %q\nwant %q", tc.line, got, tc.want)
		}
		if counts["credential"] != 1 {
			t.Errorf("counted %v for %q", counts, tc.line)
		}
		if again, _ := Text(got); again != got {
			t.Errorf("a second pass changed %q -> %q", got, again)
		}
		if named, _ := TextKinds(tc.line, map[string]bool{"cookie": true}); named != tc.line {
			t.Errorf("masked under another kind: %q", named)
		}
	}
}

func TestConfigCommandsWithoutASecretStay(t *testing.T) {
	for _, line := range []string{
		"npm config set registry https://r2.example/npm-2026/",
		"npm config set //r.example/:_authToken ${NPM_TOKEN}",
		`npm config set //r.example/:_authToken "$NPM_TOKEN"`,
		"npm config set //r.example/:_authToken",
		"npm config set _authToken 2>/dev/null",
		"npm config get //r.example/:_authToken && git log -7",
		"aws configure set region eu-west-1 --profile dev2",
		"git config --global user.signingkey 0A1B2C3D4E5F6071",
		"git config --global credential.helper store-2026",
		"git config --unset github.token",
		"poetry config virtualenvs.in-project true",
		"poetry config http-basic.corp me",
		"composer config -g repos.packagist composer https://repo2.example",
		"gcloud config set project horse-7-battery",
		"docker config create my_secret ./horse-7.conf; git config -l",
		"pulumi config set --secret conn",
		"pulumi config set --secret conn $CONN",
		"use setx DB_PASSWORD before you start the service",
		"git config password helper and the token horse",
		"npm config set password horse-7 is in the wiki",
		"setx PATH C:\\tools-2026",
		"cargo login --registry corp-2026",
		"wandb login --host https://wandb.corp2026.example",
		"vault login -method=github -path=corp-github-2026",
		"vault login -method=oidc role=developers-2026",
		"run cargo login to publish",
	} {
		if got, _ := Text(line); got != line {
			t.Errorf("an ordinary line was redacted: %q -> %q", line, got)
		}
	}
}

func TestConfigCommandsOnRandomText(t *testing.T) {
	parts := []string{
		"npm config set ", "git config ", "aws configure set ", "poetry config ", "rclone config create ", "setx ", "cargo login ", "ngrok config add-authtoken ",
		"_auth", ":_authToken", "http-basic.r", "pypi-token.r", "DB_PASSWORD", "--secret", "-g", "horse-7-battery-staple", "=", " ", " ", "\"", "'", "\\",
		"\\\"", "\\\\\\n", "\\\n", "\n", ";", ">", "é", "\xff", "$X", stored,
	}
	r := rand.New(rand.NewSource(5)) //nolint:gosec // seeded so a failure reproduces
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
