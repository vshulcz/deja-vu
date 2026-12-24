package team

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/gitread"
)

func TestNormalizeRemoteURLAndSSHConfig(t *testing.T) {
	sshCfg := `
# Corp alias with custom port
Host corp-git cg
    HostName git.example.internal
    Port 2222
    User git

Host gh-work
    HostName github.com
    Port 22
    User git
`
	hosts := ParseSSHConfig(sshCfg)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"https standard", "https://GitHub.COM/Acme/Payments.git", "github.com/acme/payments"},
		{"https default 443", "https://github.com:443/Acme/Payments/", "github.com/acme/payments"},
		{"http default 80", "http://git.example.internal:80/acme/payments.git", "git.example.internal/acme/payments"},
		{"scp style", "git@github.com:Acme/Payments.git", "github.com/acme/payments"},
		{"ssh url port 22", "ssh://git@github.com:22/Acme/Payments.git", "github.com/acme/payments"},
		{"ssh alias scp", "corp-git:Acme/Payments.git", "git.example.internal:2222/acme/payments"},
		{"ssh alias user", "git@cg:Acme/Payments", "git.example.internal:2222/acme/payments"},
		{"ssh alias url", "ssh://corp-git/Acme/Payments.git", "git.example.internal:2222/acme/payments"},
		{"ssh alias port 22 omitted", "gh-work:Acme/Payments.git", "github.com/acme/payments"},
		{"subgroup gitlab", "https://gitlab.example.internal:8443/Platform/Core/Payments.git", "gitlab.example.internal:8443/platform/core/payments"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeRemoteURL(tc.raw, hosts); got != tc.want {
				t.Fatalf("NormalizeRemoteURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestResolveProjectKeyWithGitFallbackAndAliases(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "payments")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) string {
		t.Helper()
		full := append([]string{"-C", repo}, args...)
		cmd := gitread.Command(ctx, full...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init")
	runGit("config", "user.name", "Alex Rivera")
	runGit("config", "user.email", "alex@example.com")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# payments\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial commit")
	rootSHA := runGit("rev-list", "--max-parents=0", "HEAD")

	// Without remotes, falls back to root:<first-commit-sha>.
	subDir := filepath.Join(repo, "cmd", "api")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gotKey, gotRoot, err := ResolveProjectKeyWithOptions(ctx, subDir, ProjectResolveOptions{})
	if err != nil {
		t.Fatalf("ResolveProjectKeyWithOptions(no remote) failed: %v", err)
	}
	if gotKey != "root:"+rootSHA {
		t.Fatalf("gotKey = %q, want %q", gotKey, "root:"+rootSHA)
	}
	if evalPath(gotRoot) != evalPath(repo) {
		t.Fatalf("gotRoot = %q, want %q", gotRoot, repo)
	}

	// With remote + SSH config + manifest project_aliases.
	sshPath := filepath.Join(tmp, "ssh_config")
	if writeErr := os.WriteFile(sshPath, []byte("Host mirror\n  HostName git.example.internal\n  Port 2222\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	runGit("remote", "add", "origin", "mirror:Acme/Payments-Mirror.git")

	manifest := &Manifest{
		V:      SchemaVersion,
		TeamID: "acme",
		ProjectAliases: map[string]string{
			"git.example.internal:2222/acme/payments-mirror": "github.com/acme/payments",
		},
	}
	gotAliased, _, err := ResolveProjectKeyWithOptions(ctx, repo, ProjectResolveOptions{
		SSHConfigPath: sshPath,
		Manifest:      manifest,
	})
	if err != nil {
		t.Fatalf("ResolveProjectKeyWithOptions(alias) failed: %v", err)
	}
	if gotAliased != "github.com/acme/payments" {
		t.Fatalf("gotAliased = %q, want github.com/acme/payments", gotAliased)
	}
}

func TestManifestResolveAliasNormalizesKeysAndValues(t *testing.T) {
	m := &Manifest{
		V:      SchemaVersion,
		TeamID: "acme",
		ProjectAliases: map[string]string{
			"HTTPS://Git.Example.Internal/Acme/API.git": "Acme/Backend-API.git",
			"Acme/Service":                          "HTTPS://Git.Example.Internal/Acme/Mono.git",
			"git.example.internal:2222/acme/legacy": "git.example.internal/acme/current",
		},
	}
	cases := []struct {
		in   string
		want string
	}{
		{"git.example.internal/acme/api", "acme/backend-api"},
		{"https://git.example.internal/Acme/API.git", "acme/backend-api"},
		{"acme/service", "git.example.internal/acme/mono"},
		{"git.example.internal:2222/acme/legacy", "git.example.internal/acme/current"},
		{"unmatched/repo", "unmatched/repo"},
	}
	for _, tc := range cases {
		if got := m.ResolveAlias(tc.in); got != tc.want {
			t.Errorf("ResolveAlias(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMemberIDDeterministicFormat(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	cmd := gitread.Command(ctx, "init", tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for _, kv := range [][2]string{{"user.name", "Alex.Rivera+Ops"}, {"user.email", "alex@example.com"}} {
		c := gitread.Command(ctx, "-C", tmp, "config", kv[0], kv[1])
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git config %s: %v\n%s", kv[0], err, out)
		}
	}

	id1 := MemberID(ctx, tmp, "")
	id2 := MemberID(ctx, tmp, "")
	if id1 != id2 {
		t.Fatalf("MemberID not deterministic: %q vs %q", id1, id2)
	}
	re := regexp.MustCompile(`^[a-z0-9-]+-[0-9a-f]{6}$`)
	if !re.MatchString(id1) {
		t.Fatalf("MemberID %q does not match <handle>-<6hex>", id1)
	}
	if !strings.HasPrefix(id1, "alex-rivera-ops-") {
		t.Fatalf("unexpected handle prefix in MemberID %q", id1)
	}
	if ShardRelPath(id1) != "shards/"+id1+".jsonl" {
		t.Fatalf("ShardRelPath(%q) = %q", id1, ShardRelPath(id1))
	}
}

func evalPath(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(r)
}

func TestBracketedSCP(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"username", "git@[2001:db8::1]:owner/repo.git", "2001:db8::1/owner/repo"},
		{"no username", "[2001:db8::1]:owner/repo.git", "2001:db8::1/owner/repo"},
		{"username with at in path", "git@[2001:db8::1]:owner/repo@work.git", "2001:db8::1/owner/repo@work"},
		{"no username with at in path", "[2001:db8::1]:owner/repo@work.git", "2001:db8::1/owner/repo@work"},
		{"loopback", "[::1]:owner/repo.git", "::1/owner/repo"},
		{"mixed case", "git@[2001:DB8::A]:Owner/Repo.git", "2001:db8::a/owner/repo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeAliasValue(tc.raw); got != tc.want {
				t.Errorf("normalizeAliasValue(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if got := NormalizeRemoteURL(tc.raw, nil); got != tc.want {
				t.Errorf("NormalizeRemoteURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestSSHInlineComments(t *testing.T) {
	for _, user := range []string{"git", "'git#work'", `"git#work"`} {
		hosts := ParseSSHConfig("Host work # alias\nHostName git.example.com # host\nPort=2222 # port\nUser " + user + " # user")
		want := SSHHostEntry{HostName: "git.example.com", Port: "2222", User: strings.Trim(user, `"'`)}
		if len(hosts) != 1 || hosts["work"] != want {
			t.Errorf("%s: got %+v", user, hosts)
		}
	}
}
