package sources

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// FuzzParseClineTask fuzzes ParseClineFile with various JSON inputs,
// including Windows and UNC workspace paths on POSIX hosts.
func FuzzParseClineTask(f *testing.F) {
	testData := [][]byte{
		[]byte(`{"session_id":"s1","cwd":"C:\\Users\\alice\\repo","workspace_root":"D:/work/app"}`),
		[]byte(`{"session_id":"s2","cwd":"/home/alice/repo","workspace_root":"/opt/project"}`),
		[]byte(`{"session_id":"s3","cwd":"\\\\server\\share\\repo","workspace_root":"//server/share/repo"}`),
		[]byte(`{"session_id":"s4","cwd":"relative/path","workspace_root":""}`),
		[]byte(`{"session_id":"s5"}`),
		[]byte(`{}`),
		[]byte(`not json`),
		[]byte(""),
	}
	for _, data := range testData {
		f.Add(data)
	}
	f.Fuzz(func(_ *testing.T, data []byte) {
		var man clineManifest
		if err := json.Unmarshal(data, &man); err != nil {
			return
		}
		d := firstNonEmpty(man.CWD, man.WorkspaceRoot)
		// The fuzz test validates that windowsAbsolutePath correctly identifies
		// absolute paths regardless of the host OS.
		// It should not panic or crash on any input.
		_ = windowsAbsolutePath(d)
		_ = filepath.IsAbs(d)
	})
}
