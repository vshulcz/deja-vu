package redact

import (
	"strings"
	"testing"
)

// A password handed to a program as an argument has no key word beside it, so
// every pattern here missed it: of twelve planted secret shapes, ten were
// redacted at ingest and `sshpass -p '…'` and `curl -u admin:…` reached
// `deja show`, `deja recall` and `deja sync export` in the clear.
func TestACredentialPassedAsAnArgumentIsRedacted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		in     string
		secret string
		keep   string
	}{
		{"sshpass quoted", `sshpass -p 'ZZexampleSSHpassword' ssh deploy@host.example.com`, "ZZexampleSSHpassword", "sshpass"},
		{"sshpass bare", `sshpass -pZZexampleSSHpassword ssh deploy@host.example.com`, "ZZexampleSSHpassword", "sshpass"},
		{"sshpass after flags", `sshpass -e -p ZZexampleSSHpassword scp f host:/tmp`, "ZZexampleSSHpassword", "scp"},
		{"curl basic", `curl -u admin:ZZexampleBASICpass https://api.example.com`, "ZZexampleBASICpass", "admin"},
		{"long user flag", `curl --user admin:ZZexampleBASICpass https://api.example.com`, "ZZexampleBASICpass", "admin"},
		{"mysql attached", `mysql -h db.example.com -uroot -pZZexampleMYSQLpass app`, "ZZexampleMYSQLpass", "mysql"},
		{"docker login", `docker login -u deploy -p ZZexampleDOCKERpass registry.example.com`, "ZZexampleDOCKERpass", "docker login"},
		{"az login", `az login -u ci@example.com -p ZZexampleAZUREpass`, "ZZexampleAZUREpass", "az login"},
		{"redis", `redis-cli -h cache.example.com -a ZZexampleREDISpass ping`, "ZZexampleREDISpass", "redis-cli"},
		{"gh with-token", `gh auth login --with-token <<< ZZexampleGHtokenvalue01`, "ZZexampleGHtokenvalue01", "gh auth login"},
		{"netrc line", `machine api.example.com login deploy password ZZexampleNETRCpass`, "ZZexampleNETRCpass", "api.example.com"},
		{"cookie header", `Cookie: session=ZZexampleSESSIONcookievalue0001`, "ZZexampleSESSIONcookievalue0001", "Cookie"},
		{"russian with filler", `пароль от стейджа: ZZexampleRUpassword01`, "ZZexampleRUpassword01", "пароль"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, counts := Text(tc.in)
			if strings.Contains(out, tc.secret) {
				t.Errorf("the secret survived: %q", out)
			}
			if !strings.Contains(out, tc.keep) {
				t.Errorf("the line lost what makes it findable (%q): %q", tc.keep, out)
			}
			if len(counts) == 0 {
				t.Errorf("a redaction was made and counted nothing: %q", out)
			}
		})
	}
}

// And the shapes that look the same and are not secrets.
func TestArgumentRedactionLeavesTheseAlone(t *testing.T) {
	for _, tc := range []struct{ name, in string }{
		{"uid and gid", `docker run -u 1000:1000 alpine sh`},
		{"a shell reference", `sshpass -p "$DEPLOY_PASSWORD" ssh deploy@host.example.com`},
		{"ssh port", `ssh -p 2222 deploy@host.example.com`},
		{"git push upstream", `git push -u origin feature/retry-budget`},
		{"a user with no password", `curl -u admin https://api.example.com`},
		{"docker run publishing a port", `docker run -p 8080:80 nginx`},
		{"a login failure in prose", `password authentication failed for user deploy`},
		{"a port after a login command", `ssh -p 2222 deploy@host && docker login registry.example.com`},
		{"a russian sentence about a token", `токен лежит в файле: строка 12`},
		{"a cookie name with no value", `the Cookie header was missing`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := Text(tc.in)
			if out != tc.in {
				t.Errorf("redacted something that is not a secret:\n in:  %q\n out: %q", tc.in, out)
			}
		})
	}
}

func TestCommandPasswordPortAndWorkingDirGuards(t *testing.T) {
	keepCases := []struct{ name, in string }{
		{"redis-cli port", `redis-cli -p 6379 PING`},
		{"ftp passive", `ftp -p files.example.com`},
		{"docker login then docker run port", `docker login registry.example.com && docker run -p 8080:80 nginx`},
		{"az login then ssh port", `az login && ssh -p 2222 deploy@203.0.113.10`},
		{"pwd env path", `PWD=/work/example`},
		{"oldpwd env path", `OLDPWD=/Users/alex/project`},
		{"quoted pwd env path", `PWD="/work/example"`},
		{"tilde pwd env path", `pwd="~/project"`},
		{"relative pwd env path", `PWD=./cmd/app`},
	}
	for _, tc := range keepCases {
		t.Run(tc.name, func(t *testing.T) {
			out, counts := Text(tc.in)
			if out != tc.in || counts.Total() != 0 {
				t.Errorf("unexpectedly redacted %q -> %q (%v)", tc.in, out, counts)
			}
		})
	}

	t.Run("redis-cli port and password", func(t *testing.T) {
		in := `redis-cli -p 6379 -a ZZexampleREDISpass ping`
		out, counts := Text(in)
		if !strings.Contains(out, "-p 6379") {
			t.Errorf("port was lost: %q", out)
		}
		if strings.Contains(out, "ZZexampleREDISpass") {
			t.Errorf("secret survived: %q", out)
		}
		if !strings.Contains(out, "[redacted:command-password]") || counts.Total() == 0 {
			t.Errorf("expected command-password redaction, got %q (%v)", out, counts)
		}
	})

	t.Run("docker login password still redacted", func(t *testing.T) {
		in := `docker login -p ZZexampleDOCKERpass registry.example.com`
		out, counts := Text(in)
		if strings.Contains(out, "ZZexampleDOCKERpass") || !strings.Contains(out, "[redacted:command-password]") || counts.Total() == 0 {
			t.Errorf("expected command-password redaction, got %q (%v)", out, counts)
		}
	})

	for _, tc := range []struct{ name, in, secret string }{
		{"pwd secret", `PWD=MySecretPass2026`, "MySecretPass2026"},
		{"db_pwd path-like secret", `DB_PWD=/not/a/workdir`, "/not/a/workdir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, counts := Text(tc.in)
			if strings.Contains(out, tc.secret) || counts.Total() == 0 {
				t.Errorf("expected secret to be redacted: %q -> %q (%v)", tc.in, out, counts)
			}
		})
	}
}
