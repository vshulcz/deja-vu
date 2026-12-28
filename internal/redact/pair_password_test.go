package redact

import (
	"strings"
	"testing"
)

func TestPasswordsOfUserPairsAreMasked(t *testing.T) {
	for _, line := range []string{
		"curl --proxy-user me:SECRET https://example.com",
		"curl -x proxy:3128 -U me:SECRET https://example.com",
		`curl --ntlm -u 'DOM\me:SECRET' https://example.com`,
		"curl -u 1000:SECRET https://example.com",
		`{"command":"curl -u \"me:SECRET\" https://example.com"}`,
		"http -a me:SECRET GET https://example.com/api",
		"https --auth=me:SECRET example.com/api",
		`http POST example.com/items name=x --auth "me:SECRET"`,
		"xh -a me:SECRET example.com",
		`http --auth-type=ntlm -a 'DOM\me:SECRET' example.com`,
		"skopeo inspect --creds me:SECRET docker://quay.io/me/app",
		"skopeo copy --src-creds=me:SECRET docker://a/b dir:b",
		"skopeo copy docker://a/b docker://c/b --dest-creds me:SECRET",
		"podman push --creds=me:SECRET app quay.io/me/app",
		"smbclient //srv/share -U me%SECRET -c ls",
		"smbclient -U 'DOM\\me%SECRET' //srv/share",
		"rpcclient -Ume%SECRET srv",
		"winexe -U DOM/me%SECRET //srv ipconfig",
		"smbcacls //srv/share f -U me%SECRET",
		"net rpc shutdown -S srv -U me%SECRET",
		"smbget --user=me%SECRET smb://srv/share/f",
		"lftp -u me,SECRET sftp://example.com",
		`{"command":"lftp -u \"me,SECRET\" sftp://example.com"}`,
	} {
		for _, secret := range []string{"PairPass2026", "correct:horse,battery%staple", "hunter", `Pair\Pass2026`} {
			in := strings.Replace(line, "SECRET", secret, 1)
			want := strings.Replace(line, "SECRET", "[redacted:command-password]", 1)
			got, counts := Text(in)
			if got != want || counts["command-password"] != 1 {
				t.Errorf("%q -> %q, %v", in, got, counts)
			}
			if again, _ := Text(got); again != got {
				t.Errorf("a second pass changed %q -> %q", got, again)
			}
		}
	}

	in := "skopeo copy --src-creds a:PairPass2026 --dest-creds b:PairPass2027 docker://a docker://b"
	want := "skopeo copy --src-creds a:[redacted:command-password] --dest-creds b:[redacted:command-password] docker://a docker://b"
	if got, _ := Text(in); got != want {
		t.Errorf("both pairs: %q", got)
	}
}

func TestPairsThatAreNoLoginStay(t *testing.T) {
	for _, line := range []string{
		"ffuf -u https://example.com/FUZZ -w words.txt",
		`sqlmap -u "http://example.com/?id=1" --batch`,
		`nats sub --creds C:\keys\me.creds updates`,
		"nats sub --creds /run/secrets/me.creds updates",
		"docker run -u 1000:1000 app",
		"date -u +%Y-%m-%dT%H:%M:%SZ; date -u '+%H:%M:%S'",
		"cp -u C:/a/b D:/a",
		"http -a me example.com",
		"http -a me:$API_PASSWORD example.com",
		"http example.com/a -A bearer; rsync -a host:/srv/data .",
		"http example.com/a -A me:file2026",
		"open https://example.com/list -a me:file2026",
		"curl https://example.com | tar -a me:file2026",
		"smbclient //srv/share -U me",
		"smbclient //srv/share -U me%$SMB_PASSWORD",
		"systemctl restart net; date -u +%Y-%m-%d",
		"ssh net date -u +%Y-%m-%d",
		"net time; find -U me%file2026",
		"net time && find -U me%file2026",
		"net time | find -U me%file2026",
		"lftp -u me sftp://example.com",
		"lftp -u me, sftp://example.com",
		"sort -u a,b2026",
	} {
		if got, _ := Text(line); got != line {
			t.Errorf("an ordinary line was redacted: %q -> %q", line, got)
		}
	}
}
