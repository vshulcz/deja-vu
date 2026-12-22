package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Unit tests for the two fixes: case-insensitive Bearer and IPv6 zone-ID stripping.

func TestMCPHTTPBearerCaseInsensitive(t *testing.T) {
	token := "supersecret"
	dir := t.TempDir()
	h := newMCPHTTPHandler(dir, false, token, false, nil)

	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	for _, scheme := range []string{"Bearer", "bearer", "BEARER", "bEaReR"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			"http://127.0.0.1:8788/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", scheme+" "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusUnauthorized {
			t.Errorf("Authorization: %s <token> was rejected (401); want non-401", scheme)
		}
	}

	// Wrong token must still be rejected regardless of scheme case.
	for _, scheme := range []string{"Bearer", "bearer", "BEARER"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			"http://127.0.0.1:8788/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", scheme+" wrongtoken")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Authorization: %s wrongtoken status = %d; want 401", scheme, rec.Code)
		}
	}
}

func TestIsLoopbackHostIPv6Zone(t *testing.T) {
	for _, h := range []struct {
		host string
		want bool
	}{
		{"::1", true},
		{"[::1]", true},
		{"::1%lo0", true},
		{"[::1%lo0]", true},
		{"fe80::1%eth0", false},   // link-local, not loopback
		{"[fe80::1%eth0]", false}, // link-local, not loopback
		{"127.0.0.1", true},
		{"localhost", true},
		{"LOCALHOST", true},
		{"192.168.1.1", false},
		{"evil.com", false},
		{"", false},
		// Percent-encoded zone-like suffix on an IPv4 address must be rejected.
		// url.Parse("http://127.0.0.1%25evil.com:8788").Hostname() == "127.0.0.1%evil.com"
		{"127.0.0.1%evil.com", false},
		{"127.0.0.1%25evil.com", false},
		// Empty zone suffix: netip.ParseAddr accepts "::1%" but returns zone == "";
		// we must still reject it because an empty zone is not a valid identifier.
		{"::1%", false},
		{"[::1%]", false},
		// Malformed zone contents.
		{"::1%%", false},        // '%' in zone
		{"::1%lo0/evil", false}, // '/' in zone
		{"::1%lo0 x", false},    // space in zone
		// IPv4-mapped IPv6 with a zone must be rejected (RFC 4007 zones are for
		// scoped IPv6 addresses only).
		{"::ffff:127.0.0.1%lo0", false},
		{"[::ffff:127.0.0.1%lo0]", false},
	} {
		got := isLoopbackHost(h.host)
		if got != h.want {
			t.Errorf("isLoopbackHost(%q) = %v; want %v", h.host, got, h.want)
		}
	}
}

// FuzzMCPHTTPRequestGuard fuzzes mcpHTTPAllowedRequestWithOpts by sending
// adversarial Authorization headers, Host headers, and Origin headers.
func FuzzMCPHTTPRequestGuard(f *testing.F) {
	f.Add("Bearer secret", "127.0.0.1:8788", "", "secret")
	f.Add("bearer secret", "127.0.0.1:8788", "", "secret")
	f.Add("BEARER secret", "localhost:8788", "", "secret")
	f.Add("", "127.0.0.1:8788", "http://127.0.0.1:3000", "secret")
	f.Add("Bearer bad", "127.0.0.1:8788", "", "secret")
	f.Add("Basic dXNlcjpwYXNz", "127.0.0.1:8788", "", "secret")
	f.Add("", "[::1]:8788", "http://[::1]:3000", "")
	f.Add("Bearer tok", "[::1%lo0]:8788", "", "tok")

	f.Fuzz(func(t *testing.T, authHdr, hostHdr, originHdr, token string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			"http://127.0.0.1:8788/mcp", strings.NewReader("{}"))
		if err != nil {
			return
		}
		if authHdr != "" {
			req.Header.Set("Authorization", authHdr)
		}
		if hostHdr != "" {
			req.Host = hostHdr
		}
		if originHdr != "" {
			req.Header.Set("Origin", originHdr)
		}
		rec := httptest.NewRecorder()
		// Must not panic.
		mcpHTTPAllowedRequestWithOpts(rec, req, token, false)
	})
}

// FuzzMCPHTTPSessionAndHeader fuzzes cleanMCPSessionID and cleanMCPHeaderText
// to verify they never panic, always return valid ASCII or empty string.
func FuzzMCPHTTPSessionAndHeader(f *testing.F) {
	f.Add("")
	f.Add("mcp:aabbccdd00112233aabbccdd00112233")
	f.Add("bad\nid")
	f.Add("bad id")
	f.Add(strings.Repeat("a", 129))
	f.Add("\x00")
	f.Add("\x7f")
	f.Add("hello world")
	f.Add("a\tb")

	f.Fuzz(func(t *testing.T, raw string) {
		sessID := cleanMCPSessionID(raw)
		if sessID != "" {
			for i := range len(sessID) {
				b := sessID[i]
				if b < 0x21 || b > 0x7e {
					t.Fatalf("cleanMCPSessionID(%q) = %q contains non-printable byte 0x%02x at pos %d", raw, sessID, b, i)
				}
			}
			if len(sessID) > 128 {
				t.Fatalf("cleanMCPSessionID(%q) = %q len=%d > 128", raw, sessID, len(sessID))
			}
		}

		headerVal := cleanMCPHeaderText(raw, 512)
		if headerVal != "" {
			for i := range len(headerVal) {
				b := headerVal[i]
				if b < 0x20 || b > 0x7e {
					t.Fatalf("cleanMCPHeaderText(%q) = %q contains non-printable byte 0x%02x at pos %d", raw, headerVal, b, i)
				}
			}
			if len(headerVal) > 512 {
				t.Fatalf("cleanMCPHeaderText(%q) = %q len=%d > 512", raw, headerVal, len(headerVal))
			}
		}
	})
}

// FuzzMCPHTTPPostHandler fuzzes serveMCPHTTPPost with adversarial JSON bodies
// and headers to ensure it never panics and always writes a valid HTTP response.
func FuzzMCPHTTPPostHandler(f *testing.F) {
	f.Add(`{"jsonrpc":"2.0","id":1,"method":"ping"}`, "", "")
	f.Add(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, "", "")
	f.Add(`{}`, "", "")
	f.Add(``, "", "")
	f.Add(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, "", "")
	f.Add(`{"jsonrpc":"1.0","id":1,"method":"ping"}`, "", "")
	f.Add(`{"id":1,"method":"ping"}`, "", "")
	f.Add(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, "", "mcp:aabbccdd00112233aabbccdd00112233")
	f.Add(strings.Repeat("x", 1024), "", "")
	f.Add(`{"jsonrpc":"2.0","id":null,"method":"ping"}`, "myclient", "")

	f.Fuzz(func(t *testing.T, body, clientHdr, sessID string) {
		dir := t.TempDir()
		store := newMCPHTTPSessionStore()
		srv := newMCPSurface(dir, json.NewEncoder(io.Discard), false, nil)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			"http://127.0.0.1:8788/mcp", strings.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if clientHdr != "" {
			req.Header.Set("X-Deja-Client", clientHdr)
		}
		if sessID != "" {
			req.Header.Set("Mcp-Session-Id", sessID)
		}
		rec := httptest.NewRecorder()
		// Must not panic; response code must be a valid HTTP status.
		serveMCPHTTPPost(rec, req, srv, store)
		if rec.Code < 100 || rec.Code > 599 {
			t.Fatalf("serveMCPHTTPPost wrote invalid status %d for body %q", rec.Code, body)
		}
	})
}
