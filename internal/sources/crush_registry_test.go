package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// json.Unmarshal refuses a UTF-8 byte order mark, so a projects.json saved with
// one hid every Crush store on the machine.
func TestCrushDBsReadsABOMRegistry(t *testing.T) {
	root := setupHermeticCrushEnv(t)
	project := filepath.Join(t.TempDir(), "api")
	db := filepath.Join(project, ".crush", "crush.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"projects": []crushProject{{Path: project, DataDir: filepath.Dir(db)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "projects.json"), append([]byte("\xef\xbb\xbf"), b...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := CrushDBs(); len(got) != 1 || got[0] != db {
		t.Fatalf("CrushDBs() = %v, want [%s]", got, db)
	}
}
