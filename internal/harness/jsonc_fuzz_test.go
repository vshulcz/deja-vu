package harness

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func mustStrictJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	strict, err := toStrictJSON(raw)
	if err != nil {
		t.Fatalf("toStrictJSON(%q): %v", raw, err)
	}
	if !json.Valid(strict) {
		t.Fatalf("toStrictJSON(%q) = %q, not valid JSON", raw, strict)
	}
	var root map[string]any
	if err := json.Unmarshal(strict, &root); err != nil {
		t.Fatalf("json.Unmarshal(toStrictJSON(%q)): %v", raw, err)
	}
	return root
}

func TestJSONCLeadingBOMScanAndEdit(t *testing.T) {
	raw := []byte(jsoncBOM + `{
  // keep me
  "theme": "dark",
  "mcp": {
    /* block comment */
    "servers": {}
  }
}
`)
	if isJSONC(raw) != true {
		t.Fatal("isJSONC(BOM + comments) = false, want true")
	}
	if isJSONC([]byte(jsoncBOM + `{"theme": "dark"}`)) {
		t.Fatal("isJSONC(BOM + strict JSON) = true, want false")
	}
	root, err := decodeJSONObject(raw, true)
	if err != nil {
		t.Fatalf("decodeJSONObject(BOM + JSONC): %v", err)
	}
	if root["theme"] != "dark" {
		t.Fatalf("decodeJSONObject(BOM + JSONC) theme = %v, want dark", root["theme"])
	}
	if _, err := decodeJSONObject([]byte(jsoncBOM+`{"theme": "dark"}`), false); err != nil {
		t.Fatalf("decodeJSONObject(BOM + strict JSON): %v", err)
	}
	if _, err := decodeJSONObject([]byte(jsoncBOM+"  \n"), true); err != nil {
		t.Fatalf("decodeJSONObject(BOM + blank): %v", err)
	}

	strict, err := toStrictJSON(raw)
	if err != nil {
		t.Fatalf("toStrictJSON(BOM + JSONC): %v", err)
	}
	if bytes.HasPrefix(strict, utf8BOM) {
		t.Fatalf("toStrictJSON kept the BOM: %q", strict)
	}
	if !json.Valid(strict) {
		t.Fatalf("toStrictJSON(BOM + JSONC) = %q, not valid JSON", strict)
	}
	if stripped := stripTrailingCommas([]byte(jsoncBOM + `{"a": 1,}`)); bytes.HasPrefix(stripped, utf8BOM) {
		t.Fatalf("stripTrailingCommas kept the BOM: %q", stripped)
	}

	entry := map[string]any{"command": "deja", "args": []string{"mcp"}}
	edited, err := setJSONCEntry(raw, "mcp.servers", "deja", entry, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(BOM + JSONC): %v", err)
	}
	if !bytes.HasPrefix(edited, utf8BOM) {
		t.Fatalf("setJSONCEntry dropped the BOM: %q", edited)
	}
	if !strings.Contains(string(edited), "// keep me") || !strings.Contains(string(edited), "/* block comment */") {
		t.Fatalf("setJSONCEntry stripped comments:\n%s", edited)
	}
	got, err := decodeJSONObject(edited, true)
	if err != nil {
		t.Fatalf("decodeJSONObject after setJSONCEntry: %v", err)
	}
	servers, ok := got["mcp"].(map[string]any)["servers"].(map[string]any)
	if !ok {
		t.Fatalf("mcp.servers missing after setJSONCEntry: %v", got)
	}
	if _, ok := servers["deja"]; !ok {
		t.Fatalf("mcp.servers.deja missing after setJSONCEntry: %v", servers)
	}

	pruned, removed, err := removeJSONCKeys(edited, "mcp.servers", []string{"deja"}, nil, nil)
	if err != nil {
		t.Fatalf("removeJSONCKeys(BOM): %v", err)
	}
	if len(removed) != 1 || removed[0] != "deja" {
		t.Fatalf("removeJSONCKeys removed = %v, want [deja]", removed)
	}
	if !bytes.HasPrefix(pruned, utf8BOM) {
		t.Fatalf("removeJSONCKeys dropped the BOM: %q", pruned)
	}
	if _, err := decodeJSONObject(pruned, true); err != nil {
		t.Fatalf("decodeJSONObject after removeJSONCKeys: %v", err)
	}
}

func TestJSONCScanEditCRLF(t *testing.T) {
	raw := []byte("{\r\n  // heading\r\n  \"mcp\": {\r\n    \"servers\": {}\r\n  }\r\n}\r\n")
	entry := map[string]any{"command": "deja"}
	edited, err := setJSONCEntry(raw, "mcp.servers", "deja", entry, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(CRLF): %v", err)
	}
	if bytes.Contains(edited, []byte("\r")) {
		t.Fatalf("setJSONCEntry kept CRLF: %q", edited)
	}
	if !strings.Contains(string(edited), "// heading") {
		t.Fatalf("setJSONCEntry stripped the line comment:\n%s", edited)
	}
	root, err := decodeJSONObject(edited, true)
	if err != nil {
		t.Fatalf("decodeJSONObject after CRLF edit: %v", err)
	}
	if _, ok := root["mcp"].(map[string]any)["servers"].(map[string]any)["deja"]; !ok {
		t.Fatalf("mcp.servers.deja missing after CRLF edit: %v", root)
	}
}

func TestJSONCScanEditNestedCommentsAndEmptyObject(t *testing.T) {
	raw := []byte("{\n  /* outer */\n  \"a\": {\n    // inner\n    /* nested */\n  }\n}\n")
	entry := map[string]any{"enabled": true}
	edited, err := setJSONCEntry(raw, "a", "hooks", entry, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(nested comments): %v", err)
	}
	for _, want := range []string{"/* outer */", "// inner", "/* nested */"} {
		if !strings.Contains(string(edited), want) {
			t.Fatalf("setJSONCEntry dropped %q:\n%s", want, edited)
		}
	}
	root, err := decodeJSONObject(edited, true)
	if err != nil {
		t.Fatalf("decodeJSONObject after nested comment edit: %v", err)
	}
	hooks, ok := root["a"].(map[string]any)["hooks"].(map[string]any)
	if !ok || hooks["enabled"] != true {
		t.Fatalf("a.hooks = %v, want {enabled: true}", root["a"])
	}

	empty, err := setJSONCEntry([]byte("{}"), "", "alpha", map[string]any{"beta": 1}, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(empty object): %v", err)
	}
	// An empty block path defaults to the mcpServers block, so the entry lands there.
	if want := "{\n  \"mcpServers\": {\n    \"alpha\": {\n      \"beta\": 1\n    }\n  }\n}"; string(empty) != want {
		t.Fatalf("setJSONCEntry(empty object) = %q, want %q", empty, want)
	}
	explicit, err := setJSONCEntry([]byte("{\n}\n"), "tool", "alpha", map[string]any{"beta": 1}, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(empty object, explicit path): %v", err)
	}
	if want := "{\n  \"tool\": {\n    \"alpha\": {\n      \"beta\": 1\n    }\n  }\n}\n"; string(explicit) != want {
		t.Fatalf("setJSONCEntry(empty object, explicit path) = %q, want %q", explicit, want)
	}
}

func TestJSONCScanEditDeepDotPath(t *testing.T) {
	entry := map[string]any{"command": "deja"}
	edited, err := setJSONCEntry([]byte("{\n  \"root\": {}\n}\n"), "root.a.b.c", "deja", entry, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(deep path): %v", err)
	}
	root, err := decodeJSONObject(edited, true)
	if err != nil {
		t.Fatalf("decodeJSONObject after deep path edit: %v", err)
	}
	node := root["root"]
	for _, part := range []string{"a", "b", "c"} {
		next, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("deep path missing %q in %v", part, root)
		}
		node = next[part]
	}
	if _, ok := node.(map[string]any)["deja"]; !ok {
		t.Fatalf("deep path leaf missing deja: %v", root)
	}

	parts := splitDotPath("root.a.b.c")
	if strings.Join(parts, ".") != "root.a.b.c" {
		t.Fatalf("splitDotPath = %v", parts)
	}
	if got := joinDotPath(parts); got != "root.a.b.c" {
		t.Fatalf("joinDotPath = %q", got)
	}
}

func TestJSONCInvalidUTF8PathRejected(t *testing.T) {
	bad := "\xa6"
	if _, err := setJSONCEntry([]byte("{}"), bad, "k", map[string]any{"v": 1}, nil); err == nil {
		t.Fatal("setJSONCEntry accepted a non-UTF-8 block path")
	}
	if _, err := setJSONCEntry([]byte("{}"), "a", bad, map[string]any{"v": 1}, nil); err == nil {
		t.Fatal("setJSONCEntry accepted a non-UTF-8 entry key")
	}
	if _, _, err := removeJSONCKeys([]byte(`{"a": {"x": 1}}`), bad, []string{"x"}, nil, nil); err == nil {
		t.Fatal("removeJSONCKeys accepted a non-UTF-8 block path")
	}
	if _, _, err := removeJSONCKeys([]byte(`{"a": {"x": 1}}`), "a", []string{bad}, nil, nil); err == nil {
		t.Fatal("removeJSONCKeys accepted a non-UTF-8 key")
	}
	// The replacement character is valid UTF-8, so it stays a usable key and
	// repeated writes update the same entry instead of appending duplicates.
	entry := map[string]any{"command": "deja"}
	first, err := setJSONCEntry([]byte("{}"), "\ufffd", "k", entry, nil)
	if err != nil {
		t.Fatalf("setJSONCEntry(replacement character path): %v", err)
	}
	second, err := setJSONCEntry(first, "\ufffd", "k", entry, nil)
	if err != nil {
		t.Fatalf("second setJSONCEntry(replacement character path): %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("setJSONCEntry(replacement character path) not idempotent:\nfirst  %q\nsecond %q", first, second)
	}
}

func FuzzJSONCScanAndEdit(f *testing.F) {
	seeds := []struct {
		raw  []byte
		path string
		key  string
	}{
		{[]byte("{}"), "", "k"},
		{[]byte(`{"a": {"b": {}}}`), "a.b", "k"},
		{[]byte(jsoncBOM + `{"a": {}}`), "a", "k"},
		{[]byte("{\r\n  // c\r\n  \"a\": {},\r\n}\r\n"), "a", "k"},
		{[]byte("{\n  /* x */\n  \"a\": {\n    \"b\": {},\n  },\n}\n"), "a.b", "k"},
		{[]byte(`{"a": 1, "b": [1, 2, 3]}`), "a", "k"},
		{[]byte(""), "", "k"},
		{[]byte(jsoncBOM + `{"mcp": {"servers": {"other": {"command": "npx"}}}}`), "mcp.servers", "deja"},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.path, s.key)
	}
	entry := map[string]any{"command": "deja", "args": []string{"mcp"}}

	// validJSONC reports whether raw is a JSONC document whose comments and
	// trailing commas can be removed to leave valid JSON. Inputs that never
	// parsed are passed through untouched, so their edits are not checked.
	validJSONC := func(b []byte) bool {
		stripped, err := toStrictJSON(b)
		return err == nil && json.Valid(bytes.TrimSpace(stripped))
	}

	f.Fuzz(func(t *testing.T, raw []byte, path, key string) {
		_ = isJSONC(raw)

		strict, strictErr := toStrictJSON(raw)
		if strictErr == nil {
			if json.Valid(bytes.TrimSpace(raw)) && !json.Valid(bytes.TrimSpace(strict)) {
				t.Fatalf("toStrictJSON(%q) = %q, not valid JSON", raw, strict)
			}
			if bytes.HasPrefix(strict, utf8BOM) {
				t.Fatalf("toStrictJSON(%q) kept a UTF-8 BOM", raw)
			}
		}

		if !utf8.ValidString(path) || !utf8.ValidString(key) {
			if _, err := setJSONCEntry(raw, path, key, entry, nil); err == nil {
				t.Fatalf("setJSONCEntry accepted a non-UTF-8 path %q key %q", path, key)
			}
			return
		}

		wasValid := validJSONC(raw)
		edited, err := setJSONCEntry(raw, path, key, entry, nil)
		if err != nil {
			return
		}
		if hadBOM := bytes.HasPrefix(raw, utf8BOM); hadBOM != bytes.HasPrefix(edited, utf8BOM) {
			t.Fatalf("setJSONCEntry changed BOM presence for %q: %q", raw, edited)
		}
		if again, againErr := setJSONCEntry(edited, path, key, entry, nil); againErr == nil {
			if !bytes.Equal(edited, again) {
				t.Fatalf("setJSONCEntry not idempotent for raw %q path %q key %q:\nfirst %q\nsecond %q",
					raw, path, key, edited, again)
			}
		}
		if wasValid && !validJSONC(edited) {
			t.Fatalf("setJSONCEntry(%q, %q, %q) = %q, no longer valid JSONC", raw, path, key, edited)
		}

		pruned, _, pruneErr := removeJSONCKeys(edited, path, []string{key}, nil, nil)
		if pruneErr != nil {
			return
		}
		if hadBOM := bytes.HasPrefix(raw, utf8BOM); hadBOM != bytes.HasPrefix(pruned, utf8BOM) {
			t.Fatalf("removeJSONCKeys changed BOM presence for %q: %q", edited, pruned)
		}
		if wasValid && !validJSONC(pruned) {
			t.Fatalf("removeJSONCKeys(%q, %q, %q) = %q, no longer valid JSONC", edited, path, key, pruned)
		}
	})
}
