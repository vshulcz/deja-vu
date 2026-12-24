package redact

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Outbound is the second pass, for text that leaves the machine.
//
// The index's own redaction is tuned for what a credential looks like, and that
// is the right bar for a local store. It is not the bar for a standup message
// or a PR description: prototyping `deja recap` against a real corpus surfaced
// an infrastructure IP address from a networking session, which no rule here
// calls a secret and nobody would want pasted into a public thread (#544).
//
// So this masks the things that identify a machine or a network rather than the
// things that authenticate to one, and it is deliberately a short list. Four
// classes, each of which a person would have to remove by hand:
//
//   - an IP address, except loopback and the RFC 5737 documentation ranges
//   - an internal hostname — .local, .internal, .lan, .corp, .svc and friends
//   - an email address
//   - a path under a home directory, which becomes ~/…
//
// What it deliberately does not touch: public hostnames (github.com is not
// private), ports, repository and branch names, and anything the ingest pass
// already masked. A rule that fired on every dotted name would mask half the
// Go import paths in a week's work and the output would be unreadable.

// homeName is one path segment: anything but a separator, a space or a quote.
const homeName = `[^/\\\s"'<>:]+`

// OutboundIP and the rest are the marker kinds this pass adds.
const (
	OutboundIP    = "ip"
	OutboundHost  = "internal-host"
	OutboundEmail = "email"
	OutboundHome  = "home-path"
)

var (
	outIPv4RE = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
	// Only the spellings that cannot be a clock or a MAC address: a run
	// containing `::` (including IPv4-mapped forms), or all eight groups
	// written out, with an optional RFC 4007 zone identifier.
	outIPv6RE = regexp.MustCompile(`(?i)(?:\b(?:[0-9a-f]{1,4}:){7}[0-9a-f]{1,4}\b|\b(?:[0-9a-f]{1,4}:)+:(?:(?:[0-9a-f]{1,4}:)*\d{1,3}(?:\.\d{1,3}){3}\b|[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*)?|::(?:(?:[0-9a-f]{1,4}:)*\d{1,3}(?:\.\d{1,3}){3}\b|[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*)?)(?:%[0-9a-z._-]+)?`)
	outHostRE = regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.(local|internal|lan|corp|home|svc|intranet|localdomain)\b\.?`)
	// A user@host pair, which is how an email and an ssh target are both
	// written. Both are worth masking in outbound text.
	outEmailRE = regexp.MustCompile(`(?i)\b[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}\b`)
	// The account name is whatever the system allowed: a letter outside ASCII,
	// and on macOS a full name with spaces ("Alice Smith"), taken only when a
	// path goes on after it so prose after a bare home directory stays. The
	// Windows form may be JSON-escaped, `C:\\Users\\name`.
	outHomeRE = regexp.MustCompile(`(/Users/|/home/|(?i:[A-Z]:\\+Users\\+))(` + homeName + `(?: \p{Lu}[^/\\\s"'<>:]*){1,2}/|` + homeName + `)`)
	// Coding agents name a project folder after the path, slashes as dashes:
	// ~/.claude/projects/-Users-name-src-app, --home-name-src-app, or -root-app.
	// Only the account segment is taken; one that holds a dash of its own keeps
	// the part after it, there is no telling.
	outEncodedHomeRE = regexp.MustCompile(`(^|[/\s"'=:])(?:(?:--?(?:Users|home)|(?i:[A-Z]--Users))-[^-/\\\s"']+|(?i:--root)-|(?i:-root)\b)`)
	outIPv6DocPrefix = netip.MustParsePrefix("2001:db8::/32")
)

// Outbound masks what identifies a machine or a network and reports what it
// masked, by kind.
func Outbound(s string) (string, Counts) {
	c := Counts{}
	if s == "" {
		return s, c
	}
	// Home paths first: the segment that follows is a real directory name, and
	// the host rule would otherwise read `/Users/me/src/api.internal` as a
	// hostname inside a path deja is about to shorten anyway.
	s = outHomeRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := outHomeRE.FindStringSubmatch(m)
		seg := strings.TrimPrefix(m, sub[1])
		if strings.HasPrefix(seg, "~") || strings.HasPrefix(seg, strings.TrimSuffix(Marker, ":")) {
			return m
		}
		c.Add(OutboundHome, 1)
		// A full name with spaces was taken with the slash after it.
		if strings.HasSuffix(m, "/") {
			return "~/"
		}
		return "~"
	})
	s = outEncodedHomeRE.ReplaceAllStringFunc(s, func(m string) string {
		c.Add(OutboundHome, 1)
		lead := outEncodedHomeRE.FindStringSubmatch(m)[1]
		if strings.HasSuffix(m, "-") {
			return lead + "~-"
		}
		return lead + "~"
	})
	s = outEmailRE.ReplaceAllStringFunc(s, func(_ string) string {
		c.Add(OutboundEmail, 1)
		return Marker + OutboundEmail + "]"
	})
	s = outHostRE.ReplaceAllStringFunc(s, func(_ string) string {
		c.Add(OutboundHost, 1)
		return Marker + OutboundHost + "]"
	})
	s = redactOutboundIPv6(s, &c)
	s = outIPv4RE.ReplaceAllStringFunc(s, func(m string) string {
		if !maskableIPv4(m) {
			return m
		}
		c.Add(OutboundIP, 1)
		return Marker + OutboundIP + "]"
	})
	return s, c
}

// maskableIPv4 rejects what is not an address at all and what is safe to print:
// loopback, the unspecified address, and the three RFC 5737 documentation
// ranges, which exist to be written down.
func maskableIPv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	var oct [4]int
	for i, p := range parts {
		// A leading zero means this is a version or a date, not an address.
		if len(p) > 1 && p[0] == '0' {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n > 255 {
			return false
		}
		oct[i] = n
	}
	switch {
	case oct[0] == 127, s == "0.0.0.0":
		return false
	case oct[0] == 192 && oct[1] == 0 && oct[2] == 2:
		return false
	case oct[0] == 198 && oct[1] == 51 && oct[2] == 100:
		return false
	case oct[0] == 203 && oct[1] == 0 && oct[2] == 113:
		return false
	}
	return true
}

// maskableIPv6 keeps ::1, the unspecified address, and IPv4-mapped loopback
// literals readable, and refuses anything invalid or with no hex group at all —
// `::` on its own is punctuation in prose far more often than an address.
func maskableIPv6(s string) bool {
	if i := strings.IndexByte(s, '%'); i >= 0 {
		s = s[:i]
	}
	trimmed := strings.Trim(s, ":")
	if trimmed == "" || trimmed == "1" {
		return false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is6() {
		return false
	}
	if addr.IsLoopback() || addr.IsUnspecified() {
		return false
	}
	if addr.Is4In6() {
		return maskableIPv4(addr.Unmap().String())
	}
	if outIPv6DocPrefix.Contains(addr) {
		return false
	}
	return true
}

func redactOutboundIPv6(s string, c *Counts) string {
	matches := outIPv6RE.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for _, m := range matches {
		lo, hi := m[0], m[1]
		if !hasIPv6TokenBoundary(s, lo, hi) || !maskableIPv6(s[lo:hi]) {
			continue
		}
		b.WriteString(s[prev:lo])
		b.WriteString(Marker)
		b.WriteString(OutboundIP)
		b.WriteByte(']')
		c.Add(OutboundIP, 1)
		prev = hi
	}
	if prev == 0 {
		return s
	}
	b.WriteString(s[prev:])
	return b.String()
}

func hasIPv6TokenBoundary(s string, lo, hi int) bool {
	if lo > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:lo])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return false
		}
		if r == ':' && (s[lo] == ':' || (lo >= 2 && s[lo-2] == ':')) {
			return false
		}
	}
	if hi < len(s) {
		r, w := utf8.DecodeRuneInString(s[hi:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return false
		}
		if r == ':' && hi+w < len(s) {
			r2, _ := utf8.DecodeRuneInString(s[hi+w:])
			if r2 == ':' || unicode.IsLetter(r2) || unicode.IsDigit(r2) || r2 == '_' {
				return false
			}
		}
	}
	return true
}
