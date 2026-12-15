package sources

import (
	"testing"
)

func FuzzZenflowJsonPatch(f *testing.F) {
	f.Add(`[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:12Z","entry_type":{"type":"thinking"},"content":"secret thought"}}}]` + "\n" +
		`[{"op":"replace","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:14Z","entry_type":{"type":"assistant_message"},"content":"final"}}}]`)
	f.Add(`[{"op":"add","path":"/entries/-","value":{"type":"NORMALIZED_ENTRY","content":{"entry_type":{"type":"tool_use","tool_name":"read_file","action_type":{"action":"file_read","path":"main.go"}},"content":"read"}}}]`)
	f.Add(`[{"op":"replace","path":"/entries/0/content/content","value":"updated"}]` + "\n" + `[{"op":"remove","path":"/entries/0"}]`)
	f.Add(`{invalid json`)

	f.Fuzz(func(t *testing.T, logs string) {
		var st zenflowPatchState
		st.FoldLogs(logs)
		for _, e := range st.entries {
			if !e.dropped && e.kind != "assistant_message" && e.kind != "tool_use" {
				t.Fatalf("unexpected non-dropped entry kind %q", e.kind)
			}
		}
	})
}
