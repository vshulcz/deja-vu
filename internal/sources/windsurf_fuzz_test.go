package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindsurfURIAndTimestamp(t *testing.T) {
	t0 := time.Date(2026, 8, 10, 14, 30, 0, 123456789, time.UTC)

	tests := []struct {
		name        string
		workspace   string
		gitRoot     string
		wantProject string
		wantWork    string
		wantGit     string
	}{
		{
			name:        "percent encoded workspace URI",
			workspace:   "file:///Users/alex/My%20App",
			wantProject: "alex/My App",
			wantWork:    filepath.FromSlash("/Users/alex/My App"),
		},
		{
			name:        "windows drive workspace URI",
			workspace:   "file:///C:/dev/proj",
			wantProject: "dev/proj",
			wantWork:    filepath.FromSlash("C:/dev/proj"),
		},
		{
			name:        "empty workspace falls back to git root URI",
			workspace:   "",
			gitRoot:     "file:///Users/alex/My%20Repo",
			wantProject: "alex/My Repo",
			wantGit:     filepath.FromSlash("/Users/alex/My Repo"),
		},
		{
			name:        "empty workspace falls back to windows git root URI",
			workspace:   "",
			gitRoot:     "file:///C:/work/my%20service",
			wantProject: "work/my service",
			wantGit:     filepath.FromSlash("C:/work/my service"),
		},
		{
			name:        "plain percent encoded path without file scheme",
			workspace:   "/Users/alex/My%20Plain%20App",
			wantProject: "alex/My Plain App",
			wantWork:    "/Users/alex/My Plain App",
		},
		{
			name:        "plain path without percent encoding",
			workspace:   "/Users/alex/plain",
			wantProject: "alex/plain",
			wantWork:    "/Users/alex/plain",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var tr windsurfTrajectory
			meta := windsurfMeta(t0, [2]string{tc.workspace, tc.gitRoot})
			if err := decodeWindsurfMetadata([]byte(meta), &tr); err != nil {
				t.Fatalf("decodeWindsurfMetadata: %v", err)
			}
			if tr.workspace != tc.wantWork {
				t.Errorf("workspace = %q, want %q", tr.workspace, tc.wantWork)
			}
			if tr.gitDir != tc.wantGit {
				t.Errorf("gitDir = %q, want %q", tr.gitDir, tc.wantGit)
			}

			root := t.TempDir()
			t.Setenv("HOME", root)
			t.Setenv("USERPROFILE", root)
			t.Setenv("DEJA_WINDSURF_ROOT", root)
			if err := os.MkdirAll(filepath.Join(root, "cascade"), 0o755); err != nil {
				t.Fatal(err)
			}

			m := pbMsg(nil).
				str(6, "ws-uri-test").
				bytes(2, windsurfUserStep(t0, "check uri decoding", "")).
				bytes(7, meta)
			p := writeWindsurf(t, root, "ws-uri-test", windsurfSeal(m, 9))

			ss, err := ParseWindsurfFile(p)
			if err != nil || len(ss) != 1 {
				t.Fatalf("ParseWindsurfFile: sessions=%d err=%v", len(ss), err)
			}
			if ss[0].Project != tc.wantProject {
				t.Errorf("Project = %q, want %q", ss[0].Project, tc.wantProject)
			}
		})
	}
}

func TestWindsurfDuplicateWorkspaceIgnored(t *testing.T) {
	ws1 := pbMsg(nil).str(2, "file:///Users/alex/first-repo")
	ws2 := pbMsg(nil).str(1, "file:///Users/alex/second-app")
	meta := pbMsg(nil).bytes(1, ws1).bytes(1, ws2)

	var tr windsurfTrajectory
	if err := decodeWindsurfMetadata([]byte(meta), &tr); err != nil {
		t.Fatalf("decodeWindsurfMetadata: %v", err)
	}
	if tr.gitDir != filepath.FromSlash("/Users/alex/first-repo") || tr.workspace != "" {
		t.Fatalf("got workspace=%q gitDir=%q, want first workspace preserved", tr.workspace, tr.gitDir)
	}
}

func TestWindsurfPBTimestampValidation(t *testing.T) {
	tests := []struct {
		name    string
		sec     uint64
		nsec    uint32
		wantErr bool
		want    time.Time
	}{
		{
			name: "zero timestamp",
			sec:  0,
			nsec: 0,
			want: time.Time{},
		},
		{
			name: "valid max nsec",
			sec:  1700000000,
			nsec: 999999999,
			want: time.Unix(1700000000, 999999999),
		},
		{
			name:    "negative nsec rejected",
			sec:     1700000000,
			nsec:    ^uint32(0),
			wantErr: true,
		},
		{
			name:    "nsec equal to 1e9 rejected",
			sec:     1700000000,
			nsec:    1_000_000_000,
			wantErr: true,
		},
		{
			name:    "nsec above 1e9 rejected",
			sec:     1700000000,
			nsec:    2_100_000_000,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var msg pbMsg
			if tc.sec != 0 {
				msg = msg.varint(1, tc.sec)
			}
			if tc.nsec != 0 {
				msg = msg.varint(2, uint64(tc.nsec))
			}
			got, err := pbTimestamp(msg)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("pbTimestamp(sec=%d, nsec=%d) = %v, want error", tc.sec, tc.nsec, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("pbTimestamp unexpected error: %v", err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("pbTimestamp = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("truncated varint rejected", func(t *testing.T) {
		if _, err := pbTimestamp([]byte{0x08, 0x80}); err == nil {
			t.Fatal("pbTimestamp accepted truncated varint, want error")
		}
	})
}

func FuzzWindsurfMetadata(f *testing.F) {
	t0 := time.Date(2026, 8, 10, 14, 30, 0, 500, time.UTC)
	f.Add([]byte(windsurfMeta(t0, [2]string{"file:///Users/alex/My%20App", ""})))
	f.Add([]byte(windsurfMeta(t0, [2]string{"file:///C:/dev/proj", "file:///C:/dev"})))
	f.Add([]byte(windsurfMeta(t0, [2]string{"", "file:///Users/alex/My%20Repo"})))
	f.Add([]byte(pbMsg(nil).bytes(2, pbMsg(nil).varint(1, 1700000000).varint(2, 1_000_000_000))))
	f.Add([]byte(pbMsg(nil).bytes(2, pbMsg(nil).varint(1, 1700000000).varint(2, ^uint64(0)))))
	f.Add([]byte{})

	f.Fuzz(func(_ *testing.T, data []byte) {
		var tr windsurfTrajectory
		err := decodeWindsurfMetadata(data, &tr)
		if err != nil {
			return
		}
		if tr.gitDir != "" {
			_ = projectName(tr.gitDir)
		} else if tr.workspace != "" {
			_ = projectName(tr.workspace)
		}
	})
}
