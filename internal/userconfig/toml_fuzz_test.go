package userconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLoadTOMLWithBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, prefix := range []string{"", "\ufeff"} {
		if err := os.WriteFile(path, []byte(prefix+"[embed]\nmodel = '資料'\nbatch = 16\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadPath(path)
		if err != nil {
			t.Fatalf("LoadPath with prefix %q: %v", prefix, err)
		}
		if cfg.Embed.Model != "資料" || cfg.Embed.Batch == nil || *cfg.Embed.Batch != 16 {
			t.Fatalf("LoadPath with prefix %q = %+v", prefix, cfg)
		}
	}
}

func TestTOMLDottedTableHeaders(t *testing.T) {
	for _, header := range []string{
		"[redaction.custom]", "[ redaction . custom ]", `["redaction" . 'custom']`, `["redaction.custom"]`,
	} {
		entries, err := parseTOML("config.toml", header+"\npattern = 'secret'\n")
		if err != nil {
			t.Fatalf("header %q: %v", header, err)
		}
		if len(entries) != 1 || entries[0].table != "redaction.custom" || entries[0].key != "pattern" || entries[0].val.str != "secret" {
			t.Fatalf("header %q produced %+v", header, entries)
		}
	}
	for _, source := range []string{
		"[a.]", "[.a]", "[a..b]", "[a.b", "[[a.b]]",
		"[a.b]\n[ a . b ]\n", "[a.b]\n[\"a.b\"]\n",
		"\"embed.model\" = 'first'\n[embed]\nmodel = 'second'\n",
		"\ufeff\ufeff[embed]\n", " \ufeff[embed]\n",
	} {
		if _, err := parseTOML("config.toml", source); err == nil {
			t.Errorf("invalid source %q was accepted", source)
		}
	}
}

func TestTOMLRejectsRawStringControlsAndInvalidUTF8(t *testing.T) {
	for _, quote := range []string{`"`, `'`} {
		for control := byte(0); control <= 0x7f; control++ {
			if control >= 0x20 && control != 0x7f || control == '\t' {
				continue
			}
			for _, source := range []string{
				"value = " + quote + "a" + string(control) + "b" + quote,
				quote + "a" + string(control) + "b" + quote + " = 'value'",
			} {
				if _, err := parseTOML("config.toml", source); err == nil {
					t.Errorf("raw control in %q was accepted", source)
				}
			}
		}
		for _, invalid := range []string{"\xff", "\xc0\xaf", "\xed\xa0\x80", "\xe2\x82"} {
			source := "[embed]\nmodel = " + quote + invalid + quote
			if _, err := parseTOML("config.toml", source); err == nil {
				t.Errorf("invalid UTF-8 in %q was accepted", source)
			}
		}
	}
	if _, err := parseTOML("config.toml", "# invalid \xff\n"); err == nil {
		t.Error("invalid UTF-8 in a comment was accepted")
	}
}

func TestTOMLStillAcceptsTabsUnicodeAndEscapedControls(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"value = \"a\tb\"", "a\tb"},
		{"value = 'a\tb'", "a\tb"},
		{`value = "\u0000\b\f\n\r\t\u007F"`, "\x00\b\f\n\r\t\x7f"},
		{`value = 'فارسی 資料 �'`, "فارسی 資料 �"},
	} {
		entries, err := parseTOML("config.toml", tc.source)
		if err != nil {
			t.Fatalf("valid source %q: %v", tc.source, err)
		}
		if len(entries) != 1 || entries[0].val.str != tc.want {
			t.Errorf("source %q produced %+v, want %q", tc.source, entries, tc.want)
		}
	}
}

func FuzzLoadTOMLConfig(f *testing.F) {
	for _, seed := range []string{
		"", "\ufeff", "\ufeff[embed]\nmodel = 'test'\n", "[redaction.custom]\npattern = 'secret'\n",
		"[a . 'b']\nkey = true\n", "[a.]\nkey = false\n", "[embed]\nbatch = 16\n",
		"[embed]\nbatch = 9223372036854775807\n", "[embed]\nbatch = -9223372036854775808\n",
		"[embed]\nbatch = 9223372036854775808\n", "[embed]\nbatch = 1__0\n",
		`[embed]` + "\n" + `model = "\uFFFD\t資料"`, "[embed]\nmodel = 'literal'\n",
		"[embed]\nmodel = \"\"\"multiline\ntext\"\"\"\n", "[embed]\nmodel = '''multiline\ntext'''\n",
		"[index]\nexclude_projects = ['one',\n\"two\",]\n", "[index]\nstores = [1]\n",
		"[embed]\nmodel = \"\x00\"\n", "[embed]\nmodel = '\xff'\n",
		"[embed]\nmodel = \"\\uD800\"\n", "[embed]\nmodel = \"\\x20\"\n",
	} {
		f.Add(seed)
	}
	path := filepath.Join(f.TempDir(), "config.toml")
	f.Fuzz(func(t *testing.T, source string) {
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadPath(path)
		if !utf8.ValidString(source) && err == nil {
			t.Fatal("invalid UTF-8 config was accepted")
		}
		if err != nil {
			return
		}
		// A BOM changes the encoding prefix, never the meaning of a valid config.
		withBOM := "\ufeff" + strings.TrimPrefix(source, "\ufeff")
		if writeErr := os.WriteFile(path, []byte(withBOM), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		got, err := LoadPath(path)
		if err != nil || !reflect.DeepEqual(got, cfg) {
			t.Fatalf("adding a BOM changed a valid config: %v", err)
		}
	})
}
