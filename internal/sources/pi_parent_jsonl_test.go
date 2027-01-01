package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// A prime-agent rlm.spawn child names its parent's transcript in the
// header, and the parent it names is the bare session ID, whatever case
// the transcript's suffix was written in: a header naming a .JSONL file
// left the suffix on, and the child sat parentless beside a parent whose
// ID it did not match (#7118).
func TestPrimeChildParentDropsUpperJSONL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	base := t.TempDir()
	root := filepath.Join(base, "sessions")
	t.Setenv("DEJA_PRIME_ROOT", root)
	parent := "01a0f994-dbc6-75ac-9517-efe6eac2e13e"
	writePrimeSession(t, root, parent, "/tmp/proj-prime-h")
	sub := filepath.Join(base, "session-artifacts", parent, "sub-820d576c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(sub, "01a0f994-e172-71c9-b9fd-834f9bd5836f.jsonl")
	lines := `{"type":"session","version":3,"id":"01a0f994-e172-71c9-b9fd-834f9bd5836f","timestamp":"2026-10-01T22:27:58.000Z","cwd":"/private/tmp/proj-prime-h","parentSession":"~/.prime/agent/sessions/` + parent + `.JSONL","rlmDepth":1}` + "\n" +
		`{"type":"message","id":"u1","timestamp":"2026-10-01T22:27:59.000Z","message":{"role":"user","content":[{"type":"text","text":"check the config"}]}}` + "\n"
	if err := os.WriteFile(child, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range LoadPrime() {
		if s.ID != "01a0f994-e172-71c9-b9fd-834f9bd5836f" {
			continue
		}
		found = true
		if s.Parent != parent {
			t.Errorf("child parent = %q, want %q (the .JSONL suffix stayed on)", s.Parent, parent)
		}
	}
	if !found {
		t.Fatalf("the child was not among the sessions")
	}
}

// The header's parent keeps any suffix that isn't a transcript's, as it
// came: the bare ID is only a .jsonl file's stem.
func TestPrimeChildParentKeepsOtherSuffixes(t *testing.T) {
	var s model.Session
	applyPiHeader(&s, map[string]any{
		"type":          "session",
		"id":            "01a0f994-0000-0000-0000-00000000000z",
		"rlmDepth":      json.Number("1"),
		"parentSession": "session-abc123.ndjson",
	}, true)
	if s.Parent != "session-abc123.ndjson" {
		t.Errorf("parent = %q, want it as it came", s.Parent)
	}
}
