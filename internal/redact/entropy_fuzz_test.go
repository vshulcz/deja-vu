package redact

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedactEntropyPreservesAssignmentEquals(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		want     string
		redacted bool
	}{
		{
			name:     "long mixed-case key assignment keeps equals and redacts value",
			in:       "SomeLongMixedCaseEnvKey=xK9mPqR2vL8nWz4yB7cDfG1hJ5kM3pQ6",
			want:     "SomeLongMixedCaseEnvKey=[redacted:entropy]",
			redacted: true,
		},
		{
			name:     "long mixed-case key with short value is untouched",
			in:       "SomeLongMixedCaseEnvKey=short",
			want:     "SomeLongMixedCaseEnvKey=short",
			redacted: false,
		},
		{
			name:     "true base64 padding at token boundary is redacted",
			in:       "TOKEN=xK9mPqR2vL8nWz4yB7cDfG1hJ5kM3pQ6=",
			want:     "TOKEN=[redacted:entropy]",
			redacted: true,
		},
		{
			name:     "true base64 double padding before quote is redacted",
			in:       `SECRET="xK9mPqR2vL8nWz4yB7cDfG1hJ5kM3pQ=="`,
			want:     `SECRET="[redacted:entropy]"`,
			redacted: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, counts := TextKinds(tc.in, map[string]bool{"entropy": true})
			if got != tc.want {
				t.Fatalf("TextKinds(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if tc.redacted && counts["entropy"] == 0 {
				t.Fatalf("expected entropy redaction for %q, got counts %v", tc.in, counts)
			}
			if !tc.redacted && counts.Total() != 0 {
				t.Fatalf("expected no redaction for %q, got counts %v", tc.in, counts)
			}
		})
	}
}

func TestRedactEntropyPreservesRelativeAndWindowsPaths(t *testing.T) {
	paths := []string{
		"internal/redact/entropy.go",
		"internal/Redact/EntropyScanner/Check.go",
		"src/Components/UserProfileCard/Index.tsx",
		"src/Components/UserProfileCard/README",
		`C:\Users\alex\repo\file.go`,
		`C:\Users\Alex\Projects\MyApp\Internal\Config.go`,
		`\\fileserver\share\Projects\MyApp\Config.go`,
		`src\Components\UserProfileCard\Index.tsx`,
	}
	for _, p := range paths {
		if !looksLikePath(p) {
			t.Errorf("looksLikePath(%q) = false, want true", p)
		}
		got, counts := Text(p)
		if got != p || counts.Total() != 0 {
			t.Errorf("path %q was modified: %q (counts=%v)", p, got, counts)
		}
	}

	nonPaths := []string{
		"https://user:aB3dEf9hIjKlMnOpQrStUvWx@example.com/path",
		"dGhpcy9pcy9hL2Jsb2IvY29udGVudA==",
		"dGhpcy9pcy9hL2Jsb2IvY29udGVudA12",
		"aB3dE6gH/9jK2mN5/pQ8rS1tU4vW7yZ0",
		"aB3dEf9h+IjKlMnOp/QrStUvWxYz",
		"/etc/key=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
		`C:\single`,
		`\\server\share`,
		`a\b+c\d`,
	}
	for _, tok := range nonPaths {
		if looksLikePath(tok) {
			t.Errorf("looksLikePath(%q) = true, want false", tok)
		}
	}

	for _, secret := range []string{
		"SOME_VAR=xK9mPqR2/vL8nWz4y/B7cDfG1hJ5kM3pQ6",
		"INTERNAL_KEY=aB3dE6gH/9jK2mN5/pQ8rS1tU4vW7yZ0",
	} {
		got, counts := TextKinds(secret, map[string]bool{"entropy": true})
		if counts["entropy"] == 0 || !strings.Contains(got, "[redacted:entropy]") {
			t.Errorf("slash-heavy secret %q was not redacted: %q (counts=%v)", secret, got, counts)
		}
	}
}

func TestRedactEntropyPreservesSRIDigestsAndIntegrityLabels(t *testing.T) {
	preserved := []string{
		"sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=",
		"sha384-oqVuAfXRKap7fdgcCY5uykM6+R9GqQ8K/uxy9rx7HNQlGYl1kPzQho1wx4JwY8wC",
		"sha512-z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg/SpIdNs6c5H0NE8XYXysP+DGNKHfuwvY7kxvUdBeoGlODJ6+SfaPg==",
		`integrity: sha512-z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg/SpIdNs6c5H0NE8XYXysP+DGNKHfuwvY7kxvUdBeoGlODJ6+SfaPg==`,
		`integrity="47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="`,
		"checksum=z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg/SpIdNs6c5",
		"sri=oqVuAfXRKap7fdgcCY5uykM6+R9GqQ8K/uxy9rx7HNQ",
		"digest=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
		"sha256=47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=",
		"sha384=oqVuAfXRKap7fdgcCY5uykM6+R9GqQ8K/uxy9rx7HNQ",
		"sha512=z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg/SpIdNs6c5",
	}
	for _, in := range preserved {
		got, counts := Text(in)
		if got != in || counts.Total() != 0 {
			t.Errorf("SRI/integrity input %q was redacted: %q (counts=%v)", in, got, counts)
		}
	}

	samples := []string{
		"API_KEY=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
		"PRIVATE_KEY=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
		"AUTH_TOKEN=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
	}
	for _, in := range samples {
		got, counts := TextKinds(in, map[string]bool{"entropy": true})
		if !strings.Contains(got, "[redacted:entropy]") || counts["entropy"] == 0 {
			t.Errorf("secret %q was not redacted: %q (counts=%v)", in, got, counts)
		}
	}

	nonSRI := []string{
		"sha256-short",
		"sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3h===",
		"sha256-47DEQpj8HBSa+/TImW+5JCeu$eRkm5NMpJWZG3h",
	}
	for _, tok := range nonSRI {
		if looksLikeSRIDigest(tok) {
			t.Errorf("looksLikeSRIDigest(%q) = true, want false", tok)
		}
	}
}

func FuzzRedactEntropy(f *testing.F) {
	for _, seed := range []string{
		"",
		"plain prose without secrets",
		"SomeLongMixedCaseEnvKey=ActualSecretValue1234",
		"TOKEN=aB3dEf9hIjKlMnOpQrStUvWxYz012345==",
		"internal/redact/entropy.go",
		"src/Components/UserProfileCard/Index.tsx",
		`C:\Users\alex\repo\file.go`,
		`\\server\share\repo\file.go`,
		"sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=",
		"sha384-oqVuAfXRKap7fdgcCY5uykM6+R9GqQ8K/uxy9rx7HNQlGYl1kPzQho1wx4JwY8wC",
		"sha512-z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg/SpIdNs6c5H0NE8XYXysP+DGNKHfuwvY7kxvUdBeoGlODJ6+SfaPg==",
		"integrity=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
		"API_KEY=aB3dEf9hIjKlMnOpQrStUvWxYz012345",
		"[redacted:entropy]",
		"\x00\xff\xfe invalid utf-8",
	} {
		f.Add(seed)
	}

	allow := map[string]bool{"entropy": true}
	f.Fuzz(func(t *testing.T, in string) {
		out, counts := TextKinds(in, allow)
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			t.Fatalf("valid utf-8 in, invalid out: %q -> %q", in, out)
		}
		again, _ := TextKinds(out, allow)
		if again != out {
			t.Fatalf("entropy redaction is not idempotent:\n once: %q\ntwice: %q", out, again)
		}
		marked := strings.Contains(out, "[redacted:entropy]")
		if marked != (counts["entropy"] > 0) && !strings.Contains(in, "[redacted:") {
			t.Fatalf("marker=%v but count=%d for %q -> %q", marked, counts["entropy"], in, out)
		}
	})
}
