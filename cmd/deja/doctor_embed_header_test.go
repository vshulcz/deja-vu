package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/embed"
	"github.com/vshulcz/deja-vu/internal/index"
)

func TestCollectDoctorEmbedReadsHeaderWithoutScanningRecords(t *testing.T) {
	hermeticEnv(t)
	dir := index.DefaultDir()
	claudeDir := filepath.Join(t.TempDir(), "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeDir)
	projDir := filepath.Join(claudeDir, "projects", "demo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().UTC().Format(time.RFC3339)
	line := `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"hello doctor header"}}` + "\n" +
		`{"type":"assistant","timestamp":"` + ts + `","message":{"role":"assistant","content":"reply"}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "sess-1.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	gen, err := index.Generation(dir)
	if err != nil {
		t.Fatalf("index.Generation: %v", err)
	}

	// Write a minimal valid v3 sidecar covering 1 of the 2 records.
	var b bytes.Buffer
	b.WriteString("DJV1")
	_ = binary.Write(&b, binary.LittleEndian, uint16(3))
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	writeSidecarString(&b, "demo-model")
	writeSidecarString(&b, gen)
	_ = binary.Write(&b, binary.LittleEndian, uint64(1))
	_ = binary.Write(&b, binary.LittleEndian, uint64(1))
	_ = binary.Write(&b, binary.LittleEndian, int64(0))
	_ = binary.Write(&b, binary.LittleEndian, uint64(12345))
	writeSidecarString(&b, "claude:sess-1")
	_ = binary.Write(&b, binary.LittleEndian, []float32{1, 0})
	if err := os.WriteFile(embed.Path(dir), b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	scansBefore := index.RecordLogScans()
	got := collectDoctorEmbed(dir)
	if got == nil {
		t.Fatal("collectDoctorEmbed returned nil")
	}
	if got.Model != "demo-model" || got.Dim != 2 || got.Sidecar != "" {
		t.Fatalf("unexpected report: %+v", got)
	}
	if math.Abs(got.Coverage-50.0) > 0.01 {
		t.Fatalf("coverage = %.2f, want 50.00", got.Coverage)
	}
	if index.RecordLogScans() != scansBefore {
		t.Fatal("collectDoctorEmbed scanned records.bin instead of using recoffsets.bin")
	}
}
