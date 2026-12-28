package index

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Pi Roam writes on into a session's store, and its rows carry no clock, so the
// store is read whole each time: a session is brought up to date, not doubled.
func TestPiRoamStoreGrows(t *testing.T) {
	const id = "01920000-0000-7000-8000-000000000001"
	root := parityEnv(t, map[string]string{"DEJA_PI_ROAM_ROOT": "roam"})
	db := filepath.Join(root, "roam", "default", "workers", id, "store.sqlite")
	fixture, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "pi-roam", "session.sql"))
	if err != nil {
		t.Fatal(err)
	}
	paritySQL(t, db, string(fixture))
	inc := filepath.Join(root, "inc")
	parityPass(t, inc, false)
	before := paritySnapshot(t, inc)
	if before["pi-roam:"+id] == "" {
		t.Fatal("the store was not indexed")
	}
	parityPass(t, inc, false)
	if again := paritySnapshot(t, inc); !maps.Equal(again, before) {
		t.Errorf("a second pass over the same store changed the index:\n%q\nwas\n%q", again, before)
	}

	paritySQL(t, db, `insert into "pi.harness.durable:entries" values (43, 1, 16, '{"id":43,"conversationId":1,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"The late crate is counted too."}],"timestamp":1798000043000}]}', 1, 1);`)
	parityPass(t, inc, false)
	after := paritySnapshot(t, inc)
	found := 0
	for _, v := range after {
		found += strings.Count(v, "The late crate is counted too.")
	}
	if found != 1 {
		t.Errorf("the new message is held %d times, want once: %q", found, after)
	}
	sameAsRebuild(t, inc)
}
