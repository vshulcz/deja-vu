package redact

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func countsEqual(a, b Counts) bool {
	if a.Total() != b.Total() {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}

// onlyTerminalSequences reports whether every display-unsafe rune in s belongs
// to a 7-bit escape sequence or a terminated 8-bit C1 string sequence (the
// sequences SafeForDisplay strips without replacement bytes).
func onlyTerminalSequences(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	runes := []rune(s)
	noC1Term := false
	for i := 0; i < len(runes); i++ {
		if end, ok := skipSequence(runes, i, &noC1Term); ok {
			i = end
			continue
		}
		r := runes[i]
		if r == '\n' || r == '\t' {
			continue
		}
		if isBidiControl(r) || isInvisible(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func TestCapitalizedIntlKeywordsWithFillerAreRedacted(t *testing.T) {
	val := fake("", 20)
	cases := []struct {
		name string
		in   string
	}{
		{"german capitalized noun", "Passwort für Staging: " + val},
		{"german uppercase", "PASSWORT für Prod: " + val},
		{"russian password capitalized", "Пароль от стейджа: " + val},
		{"russian token capitalized", "Токен для API: " + val},
		{"russian secret capitalized", "Секрет для prod: " + val},
		{"russian key capitalized", "Ключ от prod: " + val},
		{"spanish capitalized", "Contraseña de prod: " + val},
		{"portuguese capitalized", "Senha do banco: " + val},
	}
	credOnly := map[string]bool{"credential": true}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, counts := Text(tc.in)
			if strings.Contains(out, val) {
				t.Errorf("Text(%q) leaked value: %q", tc.in, out)
			}
			if counts["credential"] != 1 {
				t.Errorf("Text(%q) counts = %v, want credential=1", tc.in, counts)
			}
			tkOut, tkCounts := TextKinds(tc.in, credOnly)
			if strings.Contains(tkOut, val) || tkCounts["credential"] != 1 {
				t.Errorf("TextKinds(%q) = (%q, %v), want credential=1", tc.in, tkOut, tkCounts)
			}
			skCounts := ScanKinds(tc.in, credOnly)
			if skCounts["credential"] != 1 {
				t.Errorf("ScanKinds(%q) = %v, want credential=1", tc.in, skCounts)
			}
		})
	}

	prose := []string{
		"Исключение в сервисе: java.lang.IllegalStateException",
		"Включены логи: /var/log/app/server-2026-09-01.log",
	}
	for _, line := range prose {
		if got, counts := Text(line); got != line || counts.Total() != 0 {
			t.Errorf("capitalized prose was redacted: %q -> %q (%v)", line, got, counts)
		}
	}
}

func TestC1EscapeSplitSecretsAreRedacted(t *testing.T) {
	ghTail := "12345678901234567890abcd"
	awsTail := "IOSFODNN7EXAMPLE"
	val := fake("", 20)

	cases := []struct {
		name   string
		in     string
		secret string
		kind   string
	}{
		{"C1 OSC BEL github token", "ghp_" + "\u009d0;x\x07" + ghTail, ghTail, "github-token"},
		{"C1 OSC BEL aws key", "AKIA" + "\u009d\x07" + awsTail, awsTail, "aws-access-key"},
		{"C1 DCS ST github token", "ghp_" + "\u0090dcs\u009c" + ghTail, ghTail, "github-token"},
		{"C1 SOS ESC-ST aws key", "AKIA" + "\u0098sos\x1b\\" + awsTail, awsTail, "aws-access-key"},
		{"C1 PM BEL github token", "ghp_" + "\u009epm\x07" + ghTail, ghTail, "github-token"},
		{"C1 APC ST aws key", "AKIA" + "\u009fapc\u009c" + awsTail, awsTail, "aws-access-key"},
		{"C1 OSC BEL kv assignment", "API_KEY\u009d0;x\x07=" + val, val, "credential"},
		{"C1 OSC after stray 0xc2 byte", "Passwort \xc2\u009d" + strings.Repeat("x", 40) + "\x07: " + val, val, "credential"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, counts := Text(tc.in)
			if counts[tc.kind] != 1 {
				t.Errorf("Text(%q) counts = %v, want %s=1", tc.in, counts, tc.kind)
			}
			displayed := SafeForDisplay(out)
			if strings.Contains(displayed, tc.secret) {
				t.Errorf("SafeForDisplay(Text(%q)) leaked %q: %q", tc.in, tc.secret, displayed)
			}
			if leaked := ScanKinds(displayed, nil); leaked.Total() != 0 {
				t.Errorf("ScanKinds(SafeForDisplay(Text(%q))) = %v, want empty", tc.in, leaked)
			}

			allow := map[string]bool{tc.kind: true}
			skCounts := ScanKinds(tc.in, allow)
			if skCounts[tc.kind] != 1 {
				t.Errorf("ScanKinds(%q) = %v, want %s=1", tc.in, skCounts, tc.kind)
			}
			tkOut, tkCounts := TextKinds(tc.in, allow)
			if !countsEqual(tkCounts, skCounts) {
				t.Errorf("TextKinds counts %v != ScanKinds counts %v", tkCounts, skCounts)
			}
			if strings.Contains(SafeForDisplay(tkOut), tc.secret) {
				t.Errorf("SafeForDisplay(TextKinds(%q)) leaked %q: %q", tc.in, tc.secret, tkOut)
			}
		})
	}

	t.Run("non-secret and unterminated C1 edge cases", func(t *testing.T) {
		unchanged := []string{
			"a\u0090b",
			"a\x07b\u009dc",
			"plain\u009dtext without terminator",
			"before \u009d0;title\x07 after",
			"nbsp\u00a0and © 2026",
			"trailing\xc2",
		}
		for _, in := range unchanged {
			if got, counts := Text(in); got != in || counts.Total() != 0 {
				t.Errorf("Text(%q) = (%q, %v), want unchanged", in, got, counts)
			}
			if got, counts := TextKinds(in, allKinds()); got != in || counts.Total() != 0 {
				t.Errorf("TextKinds(%q) = (%q, %v), want unchanged", in, got, counts)
			}
			if counts := ScanKinds(in, nil); counts.Total() != 0 {
				t.Errorf("ScanKinds(%q) = %v, want empty", in, counts)
			}
		}
	})

	t.Run("many unterminated C1 introducers stay linear", func(t *testing.T) {
		in := "\u009d\x07" + strings.Repeat("\u009d", 20000)
		if got, counts := Text(in); got != in || counts.Total() != 0 {
			t.Errorf("Text(many unterminated C1) changed input or reported %v", counts)
		}
		if got := SafeForDisplay(in); len(got) != 20000 {
			t.Errorf("SafeForDisplay(many unterminated C1) len = %d, want 20000", len(got))
		}
	})
}

func TestTextKindsEscapeAndC1Parity(t *testing.T) {
	ghTail := "AbCdEfGhIjKlMnOpQrStUvWxYz1234567890"
	awsTail := "IOSFODNN7EXAMPLE"
	all := allKinds()

	cases := []struct {
		name       string
		in         string
		allow      map[string]bool
		otherAllow map[string]bool
		wantCounts Counts
	}{
		{
			name:       "7-bit CSI split github token",
			in:         "ghp" + "\x1b[0m_" + ghTail,
			allow:      map[string]bool{"github-token": true},
			otherAllow: map[string]bool{"aws-access-key": true},
			wantCounts: Counts{"github-token": 1},
		},
		{
			name:       "7-bit OSC split aws key",
			in:         "AKIA" + "\x1b]0;t\x07" + awsTail,
			allow:      map[string]bool{"aws-access-key": true},
			otherAllow: map[string]bool{"github-token": true},
			wantCounts: Counts{"aws-access-key": 1},
		},
		{
			name:       "8-bit C1 OSC split github token",
			in:         "ghp_" + "\u009d0;x\x07" + ghTail,
			allow:      map[string]bool{"github-token": true},
			otherAllow: map[string]bool{"aws-access-key": true},
			wantCounts: Counts{"github-token": 1},
		},
		{
			name:       "mixed plain and C1 split secrets",
			in:         "AKIA" + awsTail + " and ghp_" + "\u009d0;x\x07" + ghTail,
			allow:      map[string]bool{"aws-access-key": true, "github-token": true},
			otherAllow: map[string]bool{"jwt": true},
			wantCounts: Counts{"aws-access-key": 1, "github-token": 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantText, wantAllCounts := Text(tc.in)
			gotAllText, gotAllCounts := TextKinds(tc.in, all)
			if gotAllText != wantText || !countsEqual(gotAllCounts, wantAllCounts) {
				t.Errorf("TextKinds(all) = (%q, %v), want (%q, %v)", gotAllText, gotAllCounts, wantText, wantAllCounts)
			}

			gotOut, gotCounts := TextKinds(tc.in, tc.allow)
			scanCounts := ScanKinds(tc.in, tc.allow)
			if !countsEqual(gotCounts, tc.wantCounts) {
				t.Errorf("TextKinds counts = %v, want %v", gotCounts, tc.wantCounts)
			}
			if !countsEqual(gotCounts, scanCounts) {
				t.Errorf("TextKinds counts %v != ScanKinds counts %v", gotCounts, scanCounts)
			}
			if leaked := ScanKinds(SafeForDisplay(gotOut), tc.allow); leaked.Total() != 0 {
				t.Errorf("SafeForDisplay(TextKinds) still matched %v: %q", leaked, gotOut)
			}

			if otherOut, otherCounts := TextKinds(tc.in, tc.otherAllow); otherOut != tc.in || otherCounts.Total() != 0 {
				t.Errorf("disjoint allow rewrote %q -> %q (%v)", tc.in, otherOut, otherCounts)
			}
			if emptyOut, emptyCounts := TextKinds(tc.in, map[string]bool{}); emptyOut != tc.in || emptyCounts.Total() != 0 {
				t.Errorf("empty allow rewrote %q -> %q (%v)", tc.in, emptyOut, emptyCounts)
			}
		})
	}

	t.Run("DEJA_NO_REDACT disables TextKinds but not ScanKinds", func(t *testing.T) {
		t.Setenv("DEJA_NO_REDACT", "1")
		in := "ghp_" + "\u009d0;x\x07" + ghTail
		allow := map[string]bool{"github-token": true}
		if got, counts := TextKinds(in, allow); got != in || counts.Total() != 0 {
			t.Errorf("TextKinds ignored DEJA_NO_REDACT=1: (%q, %v)", got, counts)
		}
		if counts := ScanKinds(in, allow); counts["github-token"] != 1 {
			t.Errorf("ScanKinds under DEJA_NO_REDACT=1 = %v, want github-token=1", counts)
		}
	})
}

func FuzzDisplayRedactionAndKindsParity(f *testing.F) {
	ghTail := "12345678901234567890abcd"
	awsTail := "IOSFODNN7EXAMPLE"
	val := fake("", 20)
	seeds := []string{
		"",
		"plain text",
		"Passwort für Staging: " + val,
		"Пароль от стейджа: " + val,
		"Токен для API: " + val,
		"Contraseña de prod: " + val,
		"Senha do banco: " + val,
		"ghp" + "\x1b[0m_" + ghTail,
		"AKIA" + "\x1b]0;title\x07" + awsTail,
		"ghp_" + "\u009d0;x\x07" + ghTail,
		"AKIA" + "\u009d\x07" + awsTail,
		"ghp_" + "\u0090dcs\u009c" + ghTail,
		"AKIA" + "\u0098sos\x1b\\" + awsTail,
		"ghp_" + "\u009epm\x07" + ghTail,
		"AKIA" + "\u009fapc\u009c" + awsTail,
		"a\u0090b",
		"before \u009d0;title\x07 after",
		"nbsp\u00a0text",
		"\xff\xfe\xc2\xc2\x9d",
		"\u009d\x07" + strings.Repeat("\u009d", 64),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	all := allKinds()
	namedSubset := map[string]bool{
		"github-token":   true,
		"aws-access-key": true,
		"bearer-token":   true,
		"jwt":            true,
		"credential":     true,
	}

	f.Fuzz(func(t *testing.T, s string) {
		out, counts := Text(s)
		if utf8.ValidString(s) && !utf8.ValidString(out) {
			t.Fatalf("valid utf-8 in, invalid out: %q -> %q", s, out)
		}
		if again, c2 := Text(out); again != out || c2.Total() != 0 {
			t.Fatalf("Text not idempotent on %q: once=%q twice=%q (%v)", s, out, again, c2)
		}

		if onlyTerminalSequences(out) {
			if leaked := ScanKinds(SafeForDisplay(out), nil); leaked.Total() != 0 {
				t.Fatalf("SafeForDisplay(Text(%q)) = %q still matched %v", s, SafeForDisplay(out), leaked)
			}
		}

		tkAllOut, tkAllCounts := TextKinds(s, all)
		if tkAllOut != out || !countsEqual(tkAllCounts, counts) {
			t.Fatalf("TextKinds(all) diverged from Text on %q:\n Text:      (%q, %v)\n TextKinds: (%q, %v)", s, out, counts, tkAllOut, tkAllCounts)
		}

		tkOut, tkCounts := TextKinds(s, namedSubset)
		skCounts := ScanKinds(s, namedSubset)
		if !countsEqual(tkCounts, skCounts) {
			t.Fatalf("TextKinds counts %v != ScanKinds counts %v on %q", tkCounts, skCounts, s)
		}
		if onlyTerminalSequences(tkOut) {
			if leaked := ScanKinds(SafeForDisplay(tkOut), namedSubset); leaked.Total() != 0 {
				t.Fatalf("SafeForDisplay(TextKinds(%q)) = %q still matched %v", s, SafeForDisplay(tkOut), leaked)
			}
		}
	})
}
