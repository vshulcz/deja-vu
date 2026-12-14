package policy

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadCacheInvalidationAndIsolation(t *testing.T) {
	dir := t.TempDir()
	polPath := filepath.Join(dir, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)
	t.Setenv("DEJA_AUTORECALL_LOCAL_ONLY", "")

	// 1. Missing file initially.
	p0 := Load()
	if len(p0.Ignore) != 0 || p0.SearchOnly || len(p0.Clients) != 0 {
		t.Fatalf("expected empty policy for missing file, got %+v", p0)
	}

	// 2. Create policy file -> cache must notice new file immediately.
	autoTrue := true
	writeSameStamp := func(content string, stamp time.Time) {
		t.Helper()
		if err := os.WriteFile(polPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", polPath, err)
		}
		if err := os.Chtimes(polPath, stamp, stamp); err != nil {
			t.Fatalf("chtimes %s: %v", polPath, err)
		}
	}

	fixedStamp := time.Now().Truncate(time.Second)
	rawA := `{"activations":{"auto":{"local":true,"imported":true}},"ignore":["alpha"],"auto_index":true,"source_hints":false,"write":{"ops":true},"clients":{"cli":{"read":true,"write":false,"projects":["appA"]}},"client_tokens":{"cli":"tokA"}}`
	rawB := `{"activations":{"auto":{"local":true,"imported":true}},"ignore":["bravo"],"auto_index":true,"source_hints":false,"write":{"ops":true},"clients":{"cli":{"read":true,"write":false,"projects":["appB"]}},"client_tokens":{"cli":"tokB"}}`
	if len(rawA) != len(rawB) {
		t.Fatalf("test bug: expected equal byte lengths, got %d vs %d", len(rawA), len(rawB))
	}

	writeSameStamp(rawA, fixedStamp)
	pA := Load()
	if len(pA.Ignore) != 1 || pA.Ignore[0] != "alpha" {
		t.Fatalf("expected Ignore=[alpha], got %+v", pA.Ignore)
	}
	if pA.AutoIndex == nil || !*pA.AutoIndex || pA.SourceHints == nil || *pA.SourceHints {
		t.Fatalf("unexpected bool pointers: auto_index=%v source_hints=%v", pA.AutoIndex, pA.SourceHints)
	}

	// 3. Mutate all reference fields returned by Load() -> cache must stay isolated.
	pA.Ignore[0] = "mutated"
	pA.Activations[ActivationAuto]["imported"] = false
	pA.Activations["extra"] = map[string]bool{"x": true}
	*pA.AutoIndex = false
	*pA.SourceHints = true
	pA.Write["ops"] = false
	*pA.Clients["cli"].Read = false
	*pA.Clients["cli"].Write = true
	pA.Clients["cli"].Projects[0] = "mutatedProj"
	pA.ClientTokens["cli"] = "mutatedTok"
	_ = autoTrue

	pA2 := Load()
	if len(pA2.Ignore) != 1 || pA2.Ignore[0] != "alpha" {
		t.Fatalf("returned slice mutation leaked into cache: %+v", pA2.Ignore)
	}
	if !pA2.Activations[ActivationAuto]["imported"] || pA2.Activations["extra"] != nil {
		t.Fatalf("returned Activations mutation leaked into cache: %+v", pA2.Activations)
	}
	if pA2.AutoIndex == nil || !*pA2.AutoIndex || pA2.SourceHints == nil || *pA2.SourceHints {
		t.Fatalf("returned pointer mutation leaked into cache: auto_index=%v source_hints=%v", pA2.AutoIndex, pA2.SourceHints)
	}
	if !pA2.Write["ops"] {
		t.Fatalf("returned Write map mutation leaked into cache: %+v", pA2.Write)
	}
	cliRule := pA2.Clients["cli"]
	if cliRule.Read == nil || !*cliRule.Read || cliRule.Write == nil || *cliRule.Write || len(cliRule.Projects) != 1 || cliRule.Projects[0] != "appA" {
		t.Fatalf("returned ClientRule mutation leaked into cache: %+v", cliRule)
	}
	if pA2.ClientTokens["cli"] != "tokA" {
		t.Fatalf("returned ClientTokens mutation leaked into cache: %+v", pA2.ClientTokens)
	}

	// 4. Overwrite with exact same size and same mtime within recent window -> must invalidate.
	writeSameStamp(rawB, fixedStamp)
	pB := Load()
	if len(pB.Ignore) != 1 || pB.Ignore[0] != "bravo" || pB.ClientTokens["cli"] != "tokB" {
		t.Fatalf("expected same-second same-size invalidation to load bravo/tokB, got Ignore=%v tok=%q", pB.Ignore, pB.ClientTokens["cli"])
	}

	// 5. DEJA_AUTORECALL_LOCAL_ONLY toggle must apply cleanly and revert when unset.
	t.Setenv("DEJA_AUTORECALL_LOCAL_ONLY", "1")
	pLocalOnly := Load()
	if !pLocalOnly.Activations[ActivationAuto]["local"] || pLocalOnly.Activations[ActivationAuto]["imported"] {
		t.Fatalf("expected DEJA_AUTORECALL_LOCAL_ONLY=1 to disable imported auto activation, got %+v", pLocalOnly.Activations)
	}
	t.Setenv("DEJA_AUTORECALL_LOCAL_ONLY", "")
	pRestored := Load()
	if !pRestored.Activations[ActivationAuto]["imported"] {
		t.Fatalf("expected imported activation restored after unsetting DEJA_AUTORECALL_LOCAL_ONLY, got %+v", pRestored.Activations)
	}

	// 6. Delete file -> must invalidate back to zero Policy.
	if err := os.Remove(polPath); err != nil {
		t.Fatalf("remove %s: %v", polPath, err)
	}
	pDeleted := Load()
	if len(pDeleted.Ignore) != 0 || len(pDeleted.ClientTokens) != 0 || len(pDeleted.Clients) != 0 {
		t.Fatalf("expected empty policy after file deletion, got %+v", pDeleted)
	}

	// 7. Aged policy file (>10s mtime) uses metadata-only stamp path in Load().
	agedStamp := time.Now().Add(-1 * time.Minute)
	writeSameStamp(`{"ignore":["aged"]}`, agedStamp)
	pAged1 := Load()
	pAged2 := Load()
	if len(pAged1.Ignore) != 1 || pAged1.Ignore[0] != "aged" || len(pAged2.Ignore) != 1 || pAged2.Ignore[0] != "aged" {
		t.Fatalf("expected aged Ignore=[aged] on initial and cached loads, got %+v / %+v", pAged1.Ignore, pAged2.Ignore)
	}

	// 8. Exceed policyMemoMaxEntries so clear(policyMemo) eviction triggers deterministically.
	for i := 0; i < policyMemoMaxEntries+2; i++ {
		writeSameStamp(rawA, agedStamp.Add(-time.Duration(i+1)*time.Minute))
		pEvict := Load()
		if len(pEvict.Ignore) != 1 || pEvict.Ignore[0] != "alpha" {
			t.Fatalf("iter %d: expected Ignore=[alpha], got %+v", i, pEvict.Ignore)
		}
	}
}
