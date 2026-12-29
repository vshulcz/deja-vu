package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCodeArtsReadsModelRefAndCurrentModel(t *testing.T) {
	t.Run("history model_ref", func(t *testing.T) {
		dir := t.TempDir()
		meta := `{"session_id":"ca-m1","title":"check model","working_directory":"/work/ca","created_at":"2026-10-18T10:00:00Z"}`
		hist := `{"role":"User","content":{"SinglePart":{"Text":{"text":"hello"}}},"timestamp":"2026-10-18T10:00:00Z"}` + "\n" +
			`{"role":"Assistant","content":{"SinglePart":{"Text":{"text":"hi"}}},"model_ref":{"provider_id":"huawei","model_id":"glm-5"},"timestamp":"2026-10-18T10:00:01Z"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, codeartsMetaFile), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
		hp := filepath.Join(dir, codeartsHistoryFile)
		if err := os.WriteFile(hp, []byte(hist), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseCodeArtsFile(hp)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 1 || ss[0].Model == nil || ss[0].Model.Provider != "huawei" || ss[0].Model.ID != "glm-5" {
			t.Fatalf("Model = %+v, want {Provider:huawei ID:glm-5}", ss[0].Model)
		}
	})

	t.Run("meta current_model fallback", func(t *testing.T) {
		dir := t.TempDir()
		meta := `{"session_id":"ca-m2","title":"meta model","working_directory":"/work/ca","current_model":{"provider_id":"acme","model_id":"codearts-pro"},"created_at":"2026-10-18T10:00:00Z"}`
		hist := `{"role":"User","content":{"SinglePart":{"Text":{"text":"hello"}}},"timestamp":"2026-10-18T10:00:00Z"}` + "\n" +
			`{"role":"Assistant","content":{"SinglePart":{"Text":{"text":"hi"}}},"timestamp":"2026-10-18T10:00:01Z"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, codeartsMetaFile), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
		hp := filepath.Join(dir, codeartsHistoryFile)
		if err := os.WriteFile(hp, []byte(hist), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseCodeArtsFile(hp)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 1 || ss[0].Model == nil || ss[0].Model.Provider != "acme" || ss[0].Model.ID != "codearts-pro" {
			t.Fatalf("Model = %+v, want {Provider:acme ID:codearts-pro}", ss[0].Model)
		}
	})
}
