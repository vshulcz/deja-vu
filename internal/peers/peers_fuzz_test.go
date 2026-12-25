package peers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

func TestSnapshotReadsAFileSavedWithABOM(t *testing.T) {
	writePeers(t, "\ufeff"+`{"peers":[{"host":"mini"}]}`)
	list, why := Snapshot()
	if why != "" || len(list) != 1 || list[0].Host != "mini" {
		t.Fatalf("Snapshot() = %+v, %q, want mini and no reason", list, why)
	}
}

// Nothing usable is not the same as never having synced: a bare sync goes on
// from the second and has to stop at the first.
func TestSnapshotSaysWhyWhenNoHostIsValid(t *testing.T) {
	writePeers(t, `{"peers":[{"host":"user@"},{"host":"-oProxyCommand=id"}]}`)
	list, why := Snapshot()
	if len(list) != 0 {
		t.Fatalf("Snapshot() = %+v, want no rows", list)
	}
	for _, host := range []string{`"user@"`, `"-oProxyCommand=id"`} {
		if !strings.Contains(why, host) {
			t.Errorf("reason %q does not name %s", why, host)
		}
	}
}

func TestLearnStripsControlCharacters(t *testing.T) {
	writePeers(t, `{"peers":[{"host":"mini"}]}`)
	for _, tc := range []struct{ machine, want string }{
		{"\x1b\u009b\x00", ""},
		{"\x1b[31mstudio\u0085\n", "[31mstudio"},
		{"\x07 desk top \x07", "desk top"},
	} {
		if err := Learn("mini", tc.machine); err != nil {
			t.Fatal(err)
		}
		if got := Load()[0].Machine; got != tc.want {
			t.Errorf("Learn(%q) stored %q, want %q", tc.machine, got, tc.want)
		}
	}
}

func FuzzSnapshot(f *testing.F) {
	f.Add([]byte(`{"peers":[{"host":"mini"},{"host":"MINI"}]}`))
	f.Add([]byte("\xef\xbb\xbf" + `{"peers":[{"host":"user@-flag"}]}`))
	f.Add([]byte(`{"peers":[{"host":" a@b "},{"host":"@host"}]}`))
	f.Add([]byte(`{"peers":null}`))
	f.Add([]byte("\xef\xbb\xbf"))
	path := filepath.Join(f.TempDir(), "peers.json")
	f.Setenv("DEJA_PEERS_FILE", path)
	f.Fuzz(func(t *testing.T, raw []byte) {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		list, why := Snapshot()
		if why != "" && len(list) != 0 {
			t.Fatalf("rows %+v came with a reason %q", list, why)
		}
		seen := map[string]bool{}
		for _, p := range list {
			if !ValidHost(p.Host) {
				t.Fatalf("Snapshot returned invalid host %q", p.Host)
			}
			if seen[identity(p.Host)] {
				t.Fatalf("Snapshot returned %q twice", p.Host)
			}
			seen[identity(p.Host)] = true
		}
	})
}

func FuzzValidHostAndIdentity(f *testing.F) {
	for _, host := range []string{"mini", "User@Host", "a@b@c", "@host", "@@host", "user@", "user@-flag", "a\u00a0b", "\u009b", "[::1]"} {
		f.Add(host)
	}
	f.Fuzz(func(t *testing.T, host string) {
		id := identity(host)
		if identity(id) != id {
			t.Fatalf("identity(%q) = %q, which changes again to %q", host, id, identity(id))
		}
		if !ValidHost(host) {
			return
		}
		if strings.ContainsFunc(host, unicode.IsSpace) || strings.ContainsFunc(host, unicode.IsControl) {
			t.Fatalf("ValidHost accepted %q", host)
		}
		login, machine, split := strings.Cut(host, "@")
		if split {
			machine = host[strings.LastIndex(host, "@")+1:]
		} else {
			machine = login
		}
		if login == "" || machine == "" || login[0] == '-' || machine[0] == '-' {
			t.Fatalf("ValidHost accepted %q", host)
		}
	})
}
