package cliarg

import (
	"testing"
	"unicode/utf8"
)

func TestSplitSelectorWindowsPaths(t *testing.T) {
	for _, tc := range []struct{ in, harness, id string }{
		{`C:\repo\app`, "", `C:\repo\app`},
		{`c:/repo/app`, "", `c:/repo/app`},
		{`Z:\`, "", `Z:\`},
		{`a:/`, "", `a:/`},
		{`C:\repo\app:stream`, "", `C:\repo\app:stream`},
		{`C:/資料/فایل`, "", `C:/資料/فایل`},
		{`claude:C:\repo\app`, "claude", `C:\repo\app`},
		{`cursor-cli:C:/repo/app`, "cursor-cli", `C:/repo/app`},
		{`\\server\share\app`, "", `\\server\share\app`},
		{`claude:\\server\share\app`, "claude", `\\server\share\app`},
		{`claude:a:b`, "claude", `a:b`},
		{`c:relative`, "c", "relative"},
		{`C:`, "", `C:`},
		{`1:/value`, "1", "/value"},
		{`_:\value`, "_", `\value`},
		{`é:/value`, "", `é:/value`},
	} {
		t.Run(tc.in, func(t *testing.T) {
			h, id := SplitSelector(tc.in)
			if h != tc.harness || id != tc.id {
				t.Errorf("SplitSelector(%q) = (%q, %q), want (%q, %q)", tc.in, h, id, tc.harness, tc.id)
			}
		})
	}

	for letter := byte('A'); letter <= 'Z'; letter++ {
		for _, drive := range []byte{letter, letter + ('a' - 'A')} {
			for _, separator := range []byte{'/', '\\'} {
				path := string([]byte{drive, ':', separator}) + "repo"
				if h, id := SplitSelector(path); h != "" || id != path {
					t.Errorf("drive path %q split into (%q, %q)", path, h, id)
				}
			}
		}
	}
}

func TestParseSelectorWrappedWindowsPath(t *testing.T) {
	got, err := ParseSelector("  `\"C:\\repo\\app\"`  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Clean != `C:\repo\app` || got.Harness != "" || got.ID != got.Clean {
		t.Fatalf("ParseSelector wrapped path = %+v", got)
	}
}

func FuzzSplitSelector(f *testing.F) {
	for _, seed := range []string{
		"", "abc", "claude:abc", ":abc", "claude:", "a b:c",
		`C:\repo\app`, `c:/repo/app`, `Z:\`, `a:/`, `C:\repo\app:stream`,
		`claude:C:\repo\app`, `claude:\\server\share\app`, `\\server\share\app`,
		"資料:فایل", "claude:資料/فایل", "a:\xff", "\xff:/x", "\x00:\x00",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, clean string) {
		h, id := SplitSelector(clean)
		if h == "" {
			if id != clean {
				t.Fatalf("unprefixed input %q changed to %q", clean, id)
			}
		} else if id == "" || h+":"+id != clean {
			t.Fatalf("selector %q did not round trip through (%q, %q)", clean, h, id)
		}
		if utf8.ValidString(clean) && (!utf8.ValidString(h) || !utf8.ValidString(id)) {
			t.Fatalf("valid UTF-8 input %q produced invalid UTF-8", clean)
		}
		if clean != "" {
			h, id = SplitSelector("claude:" + clean)
			if h != "claude" || id != clean {
				t.Fatalf("prefixed value %q became (%q, %q)", clean, h, id)
			}
		}
		// Every generated suffix must survive both Windows drive separator forms.
		for _, root := range []string{`C:\`, "c:/"} {
			path := root + clean
			if h, id := SplitSelector(path); h != "" || id != path {
				t.Fatalf("drive path %q split into (%q, %q)", path, h, id)
			}
		}
	})
}
