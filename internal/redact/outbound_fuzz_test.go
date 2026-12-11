package redact

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOutboundMasksEncodedUnixAndMacOSHomeSlugs(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		user string
	}{
		{
			name: "linux single dash home slug",
			in:   "session stored under ~/.claude/projects/-home-alice-work-api/log.jsonl",
			want: "session stored under ~/.claude/projects/~-work-api/log.jsonl",
			user: "alice",
		},
		{
			name: "linux double dash home slug",
			in:   `{"cwd":"--home-alice-work-api"}`,
			want: `{"cwd":"~-work-api"}`,
			user: "alice",
		},
		{
			name: "macos single dash Users slug",
			in:   "transcript=/Users/bob/.claude/projects/-Users-bob-src-app",
			want: "transcript=~/.claude/projects/~-src-app",
			user: "bob",
		},
		{
			name: "macos double dash Users slug",
			in:   "workspace --Users-bob-src-app opened",
			want: "workspace ~-src-app opened",
			user: "bob",
		},
		{
			name: "linux single dash root slug",
			in:   "dir ~/.claude/projects/-root-service",
			want: "dir ~/.claude/projects/~-service",
		},
		{
			name: "linux double dash root slug",
			in:   "dir ~/.claude/projects/--root-service",
			want: "dir ~/.claude/projects/~-service",
		},
		{
			name: "windows drive Users slug",
			in:   "dir C--Users-carol-repo",
			want: "dir ~-repo",
			user: "carol",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, counts := Outbound(tc.in)
			if got != tc.want {
				t.Errorf("Outbound(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if tc.user != "" && strings.Contains(got, tc.user) {
				t.Errorf("username %q leaked in %q", tc.user, got)
			}
			if counts[OutboundHome] == 0 {
				t.Errorf("expected OutboundHome count > 0, got %v", counts)
			}
		})
	}
}

func TestOutboundHandlesIPv6ZonesAndExemptions(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   string
		intact bool
	}{
		{
			name: "link-local with eth0 zone is masked completely",
			in:   "bound to fe80::1%eth0 for discovery",
			want: "bound to [redacted:ip] for discovery",
		},
		{
			name: "link-local with lo0 zone is masked completely",
			in:   "listening on fe80::1c2d:5aff:fe12:3456%lo0 now",
			want: "listening on [redacted:ip] now",
		},
		{
			name: "ipv4-mapped routable address is masked",
			in:   "peer ::ffff:10.24.8.9 connected",
			want: "peer [redacted:ip] connected",
		},
		{
			name:   "ipv4-mapped loopback is preserved",
			in:     "bound to ::ffff:127.0.0.1:8080 locally",
			intact: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, counts := Outbound(tc.in)
			if tc.intact {
				if got != tc.in {
					t.Errorf("Outbound(%q) = %q, want intact", tc.in, got)
				}
				if counts[OutboundIP] != 0 {
					t.Errorf("expected OutboundIP count 0, got %v", counts)
				}
				return
			}
			if got != tc.want {
				t.Errorf("Outbound(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if counts[OutboundIP] != 1 {
				t.Errorf("expected OutboundIP count 1, got %v", counts)
			}
		})
	}
}

var leakedSlugRE = regexp.MustCompile(`(?:^|[/\s"'=:])(?:--?home-(?:alice|bob)|--?Users-carol|[Cc]--Users-dave)(?:$|[-/\\\s"'])`)

func FuzzOutbound(f *testing.F) {
	for _, seed := range []string{
		"",
		"plain prose with no sensitive tokens",
		"/home/alice/projects/app and /Users/bob/work",
		"~/.claude/projects/-home-alice-app --home-bob-repo -Users-carol-ui -root-srv C--Users-dave-bin",
		"fe80::1%eth0 and fe80::1c2d:5aff:fe12:3456%lo0",
		"::ffff:127.0.0.1 and ::1 and ::",
		"2001:4860:4860::8888 and ::ffff:10.0.0.5 and 192.168.1.42",
		"alice@corp.internal on host.local",
		"[redacted:ip] [redacted:email] [redacted:internal-host] ~",
		"\x00\xff\xfe invalid utf-8 bytes",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, in string) {
		out, _ := Outbound(in)
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			t.Fatalf("valid utf-8 in, invalid out: %q -> %q", in, out)
		}
		again, _ := Outbound(out)
		if again != out {
			t.Fatalf("Outbound not idempotent:\n once: %q\ntwice: %q", out, again)
		}
		if m := leakedSlugRE.FindString(out); m != "" {
			t.Fatalf("encoded home username %q survived in %q", m, out)
		}
	})
}
