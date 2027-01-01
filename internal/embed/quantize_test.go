package embed

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func quantizeVector(t *testing.T, values []float32) ([]int8, float32, float64) {
	t.Helper()
	q, scale, err := quantizeInt8(values)
	if err != nil {
		t.Fatalf("quantizeInt8: %v", err)
	}
	return q, scale, int8Norm(q)
}

func TestQuantizeInt8RoundTrip(t *testing.T) {
	cases := []struct {
		name string
		in   []float32
	}{
		{name: "mixed", in: []float32{0.5, -0.25, 0.75, 0, -1.25, 0.125}},
		{name: "symmetric", in: []float32{1, -1, 0.5, -0.5}},
		{name: "zeros", in: []float32{0, 0, 0}},
		{name: "empty", in: nil},
		{name: "tiny", in: []float32{1e-30, -2e-30}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, scale, err := quantizeInt8(tc.in)
			if err != nil {
				t.Fatalf("quantizeInt8: %v", err)
			}
			if len(q) != len(tc.in) {
				t.Fatalf("quantized len = %d, want %d", len(q), len(tc.in))
			}
			if scale < 0 || math.IsNaN(float64(scale)) || math.IsInf(float64(scale), 0) {
				t.Fatalf("scale = %v, want finite non-negative", scale)
			}
			var maxAbs float32
			for _, v := range tc.in {
				if a := float32(math.Abs(float64(v))); a > maxAbs {
					maxAbs = a
				}
			}
			if maxAbs == 0 {
				if scale != 0 {
					t.Fatalf("zero vector scale = %v, want 0", scale)
				}
				for i, v := range q {
					if v != 0 {
						t.Fatalf("zero vector q[%d] = %d, want 0", i, v)
					}
				}
				return
			}
			if maxAbs/127 == 0 {
				if scale != 0 {
					t.Fatalf("underflowing vector scale = %v, want 0", scale)
				}
				return
			}
			if want := maxAbs / 127; scale != want {
				t.Fatalf("scale = %v, want %v", scale, want)
			}
			var sawMax bool
			for _, v := range q {
				if v == 127 || v == -127 {
					sawMax = true
				}
			}
			if !sawMax {
				t.Fatal("largest magnitude did not reach the int8 range")
			}
			got := dequantizeInt8(q, scale)
			maxErr := 0.5*float64(scale) + float64(maxAbs)*1e-6
			for i := range tc.in {
				if d := math.Abs(float64(got[i] - tc.in[i])); d > maxErr {
					t.Fatalf("value %d = %v, want %v (err %v > %v)", i, got[i], tc.in[i], d, maxErr)
				}
				if (tc.in[i] > 0 && got[i] < 0) || (tc.in[i] < 0 && got[i] > 0) {
					t.Fatalf("value %d changed sign: %v -> %v", i, tc.in[i], got[i])
				}
			}
		})
	}
}

func TestInt8SidecarRoundTripHeaderAndSize(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := Sidecar{
		Model:      "test-model",
		Generation: "2026-12-25T00:00:00Z+1024",
		Dim:        4,
		Covered:    2,
		encoding:   sidecarEncodingInt8,
		Vectors: []Vector{
			{Offset: 0, Ident: 11, Key: "claude:s1", Values: []float32{1, 0, 0, 0}},
			{Offset: 42, Ident: 22, Key: "claude:s2", Values: []float32{0, 0.5, -0.5, 0.25}},
		},
	}
	if err := write(dir, want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 7 || raw[0] != 'D' || raw[1] != 'J' || raw[2] != 'V' || raw[3] != '1' {
		t.Fatalf("bad sidecar magic %q", raw[:min(len(raw), 4)])
	}
	if v := binary.LittleEndian.Uint16(raw[4:6]); v != sidecarVersionV4 {
		t.Fatalf("version = %d, want %d", v, sidecarVersionV4)
	}
	if raw[6] != byte(sidecarEncodingInt8) {
		t.Fatalf("encoding byte = %d, want %d", raw[6], sidecarEncodingInt8)
	}

	h, err := ReadHeader(dir)
	if err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if h.Version != sidecarVersionV4 || h.Dim != want.Dim || h.Count != len(want.Vectors) ||
		h.Model != want.Model || h.Generation != want.Generation || h.Covered != want.Covered {
		t.Fatalf("header = %+v", h)
	}
	if StaleHeader(dir, h) {
		t.Fatal("int8 v4 header should not be stale")
	}

	got, err := readFile(Path(dir))
	if err != nil {
		t.Fatalf("readFile: %v", err)
	}
	if got.Version != sidecarVersionV4 || got.encoding != sidecarEncodingInt8 || got.Dim != want.Dim {
		t.Fatalf("read sidecar = %+v", got)
	}
	if len(got.Vectors) != len(want.Vectors) {
		t.Fatalf("vectors = %d, want %d", len(got.Vectors), len(want.Vectors))
	}
	for i := range want.Vectors {
		gv, wv := got.Vectors[i], want.Vectors[i]
		if gv.Offset != wv.Offset || gv.Ident != wv.Ident || gv.Key != wv.Key {
			t.Fatalf("vector %d metadata = %+v, want %+v", i, gv, wv)
		}
		if gv.q == nil || gv.Values != nil {
			t.Fatalf("vector %d not kept compact: q=%v values=%v", i, gv.q != nil, gv.Values)
		}
		_, scale, err := quantizeInt8(wv.Values)
		if err != nil {
			t.Fatalf("quantizeInt8: %v", err)
		}
		maxErr := 0.5*float64(scale) + 1e-6
		vals := gv.floats()
		for j := range wv.Values {
			if d := math.Abs(float64(vals[j] - wv.Values[j])); d > maxErr {
				t.Fatalf("vector %d value %d = %v, want %v (err %v)", i, j, vals[j], wv.Values[j], d)
			}
		}
	}

	// The int8 layout must be substantially smaller: each 1024-dim payload
	// drops from 4*dim floats to dim bytes plus one scale.
	bigDir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(bigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bigVals := make([]float32, 1024)
	for i := range bigVals {
		bigVals[i] = float32(i%17-8) / 8
	}
	base := Sidecar{Model: "m", Generation: "g", Dim: 1024, Covered: 1,
		Vectors: []Vector{{Offset: 0, Ident: 1, Key: "claude:s", Values: bigVals}}}
	if err := write(bigDir, base); err != nil {
		t.Fatal(err)
	}
	floatSize := fileSize(t, Path(bigDir))
	base.encoding = sidecarEncodingInt8
	if err := write(bigDir, base); err != nil {
		t.Fatal(err)
	}
	int8Size := fileSize(t, Path(bigDir))
	// Each 1024-dim payload shrinks by 3*dim-4 bytes and the v4 header adds
	// one encoding byte.
	if want := floatSize - (3*1024 - 5); int8Size != want {
		t.Fatalf("int8 file size = %d, want %d (float32 = %d)", int8Size, want, floatSize)
	}
	if int8Size >= floatSize/3 {
		t.Fatalf("int8 file %d bytes is not under a third of float32 %d bytes", int8Size, floatSize)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func TestEmbedIndexInt8OptInWritesV4AndKeepsV3Default(t *testing.T) {
	var embedded atomic.Int64
	client := countingClient(t, &embedded)
	dir, _ := embedStore(t)

	// Default path stays on v3 float32.
	if _, err := EmbedIndex(dir, client, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if v := binary.LittleEndian.Uint16(raw[4:6]); v != sidecarVersion {
		t.Fatalf("default sidecar version = %d, want %d", v, sidecarVersion)
	}
	if embedded.Load() != 5 {
		t.Fatalf("default embed sent %d texts, want 5", embedded.Load())
	}

	// Opting into int8 rewrites the sidecar as v4 without re-embedding
	// already covered records.
	client.Quantize = "int8"
	embedded.Store(0)
	s, err := EmbedIndex(dir, client, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != sidecarVersionV4 {
		t.Fatalf("int8 sidecar version = %d, want %d", s.Version, sidecarVersionV4)
	}
	if n := embedded.Load(); n != 0 {
		t.Fatalf("int8 opt-in re-embedded %d covered records, want 0", n)
	}
	raw, err = os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if v := binary.LittleEndian.Uint16(raw[4:6]); v != sidecarVersionV4 || raw[6] != byte(sidecarEncodingInt8) {
		t.Fatalf("int8 sidecar header = version %d encoding %d", v, raw[6])
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != sidecarVersionV4 || len(got.Vectors) != 5 {
		t.Fatalf("read int8 sidecar = version %d vectors %d", got.Version, len(got.Vectors))
	}
	for i := range got.Vectors {
		v := &got.Vectors[i]
		if v.q == nil || len(v.q) != 2 || v.Values != nil {
			t.Fatalf("vector %d not kept compact: q=%d values=%v", i, len(v.q), v.Values)
		}
		if c := v.cosine([]float32{1, 0}); math.IsNaN(c) || c <= 0 {
			t.Fatalf("vector %d cosine = %v, want positive", i, c)
		}
		for _, x := range v.floats() {
			if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
				t.Fatalf("non-finite dequantized value %v", x)
			}
		}
	}

	// A second int8 run carries the compact payload forward unchanged without
	// sending covered records again.
	embedded.Store(0)
	if _, err := EmbedIndex(dir, client, nil); err != nil {
		t.Fatal(err)
	}
	if n := embedded.Load(); n != 0 {
		t.Fatalf("second int8 run sent %d texts, want 0", n)
	}
	got2, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Version != sidecarVersionV4 || len(got2.Vectors) != len(got.Vectors) {
		t.Fatalf("second int8 read = version %d vectors %d", got2.Version, len(got2.Vectors))
	}
	for i := range got.Vectors {
		a, b := &got.Vectors[i], &got2.Vectors[i]
		if !slices.Equal(a.q, b.q) || a.scale != b.scale || a.qnorm != b.qnorm {
			t.Fatalf("vector %d compact payload changed on rewrite: %v/%v -> %v/%v", i, a.scale, a.qnorm, b.scale, b.qnorm)
		}
	}

	// Turning quantize back off rewrites v3 without sending covered records
	// again.
	client.Quantize = ""
	embedded.Store(0)
	s, err = EmbedIndex(dir, client, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != sidecarVersion || embedded.Load() != 0 {
		t.Fatalf("float32 restore version = %d sent = %d, want version %d and 0 sends", s.Version, embedded.Load(), sidecarVersion)
	}
	raw, err = os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if v := binary.LittleEndian.Uint16(raw[4:6]); v != sidecarVersion {
		t.Fatalf("restored sidecar version = %d, want %d", v, sidecarVersion)
	}
	restored, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range restored.Vectors {
		v := &restored.Vectors[i]
		if v.q != nil || len(v.Values) != 2 {
			t.Fatalf("restored vector %d not float32: q=%v values=%d", i, v.q != nil, len(v.Values))
		}
	}
}

func TestEmbedNewContextQuantizeEnv(t *testing.T) {
	t.Setenv("DEJA_EMBED", "")
	t.Setenv("DEJA_EMBED_OFF", "")
	t.Setenv("DEJA_EMBED_URL", "http://127.0.0.1:1/v1/embeddings")
	t.Setenv("DEJA_EMBED_MODEL", "test-model")
	t.Setenv("DEJA_EMBED_QUANTIZE", "int8")
	c, err := NewContext(context.Background())
	if err != nil {
		t.Fatalf("NewContext: %v", err)
	}
	if enc, err := c.sidecarEncoding(); err != nil || enc != sidecarEncodingInt8 {
		t.Fatalf("sidecar encoding = %d (err %v), want int8", enc, err)
	}

	t.Setenv("DEJA_EMBED_QUANTIZE", "int4")
	if _, err := NewContext(context.Background()); err == nil || !strings.Contains(err.Error(), "DEJA_EMBED_QUANTIZE") {
		t.Fatalf("NewContext invalid quantize err = %v, want DEJA_EMBED_QUANTIZE error", err)
	}
}

func TestReadFileRejectsBadV4EncodingScaleAndTruncation(t *testing.T) {
	badEncoding := buildSidecarBytesEnc(sidecarVersionV4, 2, 2, "m", "g", 0, 0, nil)
	badEncPath := writeSidecarFixture(t, badEncoding)
	if _, err := readFile(badEncPath); err == nil || !strings.Contains(err.Error(), "unsupported vector sidecar encoding") {
		t.Fatalf("readFile bad encoding = %v", err)
	}
	badEncDir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(badEncDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(badEncDir), badEncoding, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHeader(badEncDir); err == nil || !strings.Contains(err.Error(), "unsupported vector sidecar encoding") {
		t.Fatalf("ReadHeader bad encoding = %v", err)
	}

	for name, scale := range map[string]float32{
		"negative": -0.5,
		"nan":      float32(math.NaN()),
		"inf":      float32(math.Inf(1)),
	} {
		t.Run("scale "+name, func(t *testing.T) {
			var tail []byte
			tail = binary.LittleEndian.AppendUint64(tail, 0)
			tail = binary.LittleEndian.AppendUint64(tail, 7)
			tail = appendSidecarString(tail, "claude:a")
			tail = binary.LittleEndian.AppendUint32(tail, math.Float32bits(scale))
			tail = append(tail, 0, 0)
			raw := buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingInt8), 2, "m", "g", 1, 1, tail)
			path := writeSidecarFixture(t, raw)
			if _, err := readFile(path); err == nil || !strings.Contains(err.Error(), "invalid scale") {
				t.Fatalf("readFile %s scale = %v, want invalid scale", name, err)
			}
		})
	}

	var truncTail []byte
	truncTail = binary.LittleEndian.AppendUint64(truncTail, 0)
	truncTail = binary.LittleEndian.AppendUint64(truncTail, 1)
	truncTail = appendSidecarString(truncTail, strings.Repeat("k", 256))
	truncTail = binary.LittleEndian.AppendUint32(truncTail, math.Float32bits(0.5))
	truncTail = append(truncTail, make([]byte, 20)...)
	trunc := buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingInt8), 64, "m", "g", 1, 1, truncTail)
	truncPath := writeSidecarFixture(t, trunc)
	if _, err := readFile(truncPath); err == nil {
		t.Fatal("truncated int8 payload was accepted")
	}
}

func TestReadFileV4Float32AndInt8Fixtures(t *testing.T) {
	// v4 encoding 0 keeps the float32 payload layout.
	floatTail := buildSidecarVector(sidecarVersionV4, 64, 42, "claude:a", []float32{0.5, -0.25})
	floatRaw := buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingFloat32), 2, "m", "g+1", 1, 1, floatTail)
	got, err := readFile(writeSidecarFixture(t, floatRaw))
	if err != nil {
		t.Fatalf("readFile v4 float32: %v", err)
	}
	if got.Version != sidecarVersionV4 || got.encoding != sidecarEncodingFloat32 ||
		len(got.Vectors) != 1 || got.Vectors[0].Values[0] != 0.5 || got.Vectors[0].Values[1] != -0.25 {
		t.Fatalf("v4 float32 sidecar = %+v", got)
	}

	// v4 encoding 1 reads dim int8 bytes plus one float32 scale per vector.
	var int8Tail []byte
	int8Tail = binary.LittleEndian.AppendUint64(int8Tail, 0)
	int8Tail = binary.LittleEndian.AppendUint64(int8Tail, 7)
	int8Tail = appendSidecarString(int8Tail, "claude:a")
	int8Tail = binary.LittleEndian.AppendUint32(int8Tail, math.Float32bits(0.5))
	int8Tail = append(int8Tail, 127, 0x81, 0) // q = 127, -127, 0
	int8Raw := buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingInt8), 3, "m", "g+1", 1, 1, int8Tail)
	got, err = readFile(writeSidecarFixture(t, int8Raw))
	if err != nil {
		t.Fatalf("readFile v4 int8: %v", err)
	}
	if got.Version != sidecarVersionV4 || got.encoding != sidecarEncodingInt8 || got.Vectors[0].Ident != 7 {
		t.Fatalf("v4 int8 sidecar = %+v", got)
	}
	if got.Vectors[0].q == nil || got.Vectors[0].Values != nil {
		t.Fatalf("v4 int8 payload not compact: q=%v values=%v", got.Vectors[0].q, got.Vectors[0].Values)
	}
	for i, want := range []float32{63.5, -63.5, 0} {
		if vals := got.Vectors[0].floats(); vals[i] != want {
			t.Fatalf("v4 int8 value %d = %v, want %v", i, vals[i], want)
		}
	}
}

func TestCosineInt8MatchesDequantizedCosine(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for n := range 50 {
		dim := 2 + n%31
		vals := make([]float32, dim)
		query := make([]float32, dim)
		for i := range vals {
			vals[i] = rng.Float32()*2 - 1
			query[i] = rng.Float32()*2 - 1
		}
		q, scale, qnorm := quantizeVector(t, vals)
		got := cosineInt8(query, q, qnorm)
		want := Cosine(query, dequantizeInt8(q, scale))
		if math.Abs(got-want) > 1e-5 {
			t.Fatalf("dim %d: cosineInt8 = %v, dequantized Cosine = %v", dim, got, want)
		}
	}
	// Zero vectors and invalid query values score 0, matching Cosine.
	if c := cosineInt8([]float32{1, 0}, []int8{0, 0}, int8Norm([]int8{0, 0})); c != 0 {
		t.Fatalf("zero vector cosine = %v, want 0", c)
	}
	if c := cosineInt8([]float32{float32(math.NaN()), 0}, []int8{127, 0}, int8Norm([]int8{127, 0})); c != 0 {
		t.Fatalf("NaN query cosine = %v, want 0", c)
	}
}

func TestVectorCosineAndFloatsUseCompactPayload(t *testing.T) {
	vals := []float32{0.5, -0.25, 0.75, -1}
	query := []float32{0.25, 0.5, -0.5, 0.125}
	q, scale, qnorm := quantizeVector(t, vals)
	v := Vector{q: q, scale: scale, qnorm: qnorm}
	if v.Values != nil {
		t.Fatal("compact vector unexpectedly has float values")
	}
	want := Cosine(query, dequantizeInt8(q, scale))
	if got := v.cosine(query); math.Abs(got-want) > 1e-5 {
		t.Fatalf("Vector.cosine = %v, want %v", got, want)
	}
	if got := v.floats(); !slices.Equal(got, dequantizeInt8(q, scale)) {
		t.Fatalf("Vector.floats = %v, want %v", got, dequantizeInt8(q, scale))
	}
	plain := Vector{Values: vals}
	if got, want := plain.cosine(query), Cosine(query, vals); got != want {
		t.Fatalf("float32 Vector.cosine = %v, want %v", got, want)
	}
	if got := plain.floats(); !slices.Equal(got, vals) {
		t.Fatalf("float32 Vector.floats = %v, want %v", got, vals)
	}
}

func TestReadFileRejectsOverflowingV4Scale(t *testing.T) {
	cases := []struct {
		name  string
		scale float32
		q     []byte
	}{
		{name: "overflowing", scale: math.MaxFloat32, q: []byte{127, 0}},
		{name: "zero with nonzero payload", scale: 0, q: []byte{1, 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tail []byte
			tail = binary.LittleEndian.AppendUint64(tail, 0)
			tail = binary.LittleEndian.AppendUint64(tail, 7)
			tail = appendSidecarString(tail, "claude:a")
			tail = binary.LittleEndian.AppendUint32(tail, math.Float32bits(tc.scale))
			tail = append(tail, tc.q...)
			raw := buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingInt8), 2, "m", "g", 1, 1, tail)
			path := writeSidecarFixture(t, raw)
			if _, err := readFile(path); err == nil || !strings.Contains(err.Error(), "invalid scale") {
				t.Fatalf("readFile %s scale = %v, want invalid scale", tc.name, err)
			}
		})
	}
}

func TestHasPlainSidecarHeaderCoversV4(t *testing.T) {
	for _, ver := range []uint16{1, 2, 3, sidecarVersionV4} {
		if !hasPlainSidecarHeader(buildSidecarBytes(ver, 2, "", "", 0, 0, nil)) {
			t.Fatalf("version %d not recognized as plain sidecar header", ver)
		}
	}
	if hasPlainSidecarHeader(buildSidecarBytes(sidecarVersionV4+1, 2, "", "", 0, 0, nil)) {
		t.Fatal("version 5 recognized as plain sidecar header")
	}
}

func TestQuantizeInt8NearMaxFloat32StaysFinite(t *testing.T) {
	in := []float32{math.MaxFloat32, -math.MaxFloat32}
	q, scale, err := quantizeInt8(in)
	if err != nil {
		t.Fatalf("quantizeInt8 near MaxFloat32: %v", err)
	}
	if scale <= 0 || math.IsNaN(float64(scale)) || math.IsInf(float64(scale), 0) {
		t.Fatalf("scale = %v, want finite positive", scale)
	}
	if float64(scale)*127 > float64(math.MaxFloat32) {
		t.Fatalf("127*scale = %v overflows float32", float64(scale)*127)
	}
	if len(q) != 2 || q[0] != 127 || q[1] != -127 {
		t.Fatalf("q = %v, want [127 -127]", q)
	}
	for i, got := range dequantizeInt8(q, scale) {
		if math.IsNaN(float64(got)) || math.IsInf(float64(got), 0) {
			t.Fatalf("dequantized value %d = %v, want finite", i, got)
		}
	}

	dir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := Sidecar{
		Model: "m", Generation: "g", Dim: len(in), Covered: 1,
		encoding: sidecarEncodingInt8,
		Vectors:  []Vector{{Key: "claude:a", Values: in}},
	}
	if err := write(dir, want); err != nil {
		t.Fatalf("write near-MaxFloat32 int8 sidecar: %v", err)
	}
	if _, err := ReadHeader(dir); err != nil {
		t.Fatalf("ReadHeader near-MaxFloat32 int8 sidecar: %v", err)
	}
	got, err := readFile(Path(dir))
	if err != nil {
		t.Fatalf("readFile near-MaxFloat32 int8 sidecar: %v", err)
	}
	if len(got.Vectors) != 1 {
		t.Fatalf("read vectors = %d, want 1", len(got.Vectors))
	}
	for i, v := range got.Vectors[0].floats() {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("read back value %d = %v, want finite", i, v)
		}
	}
}

func TestEmbedIndexNearMaxFloat32Int8Readable(t *testing.T) {
	newClient := func(t *testing.T, quantize string, embedded *atomic.Int64) *Client {
		t.Helper()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Input []string `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode embed request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			if embedded != nil {
				embedded.Add(int64(len(req.Input)))
			}
			out := make([][]float32, len(req.Input))
			for i := range out {
				out[i] = []float32{math.MaxFloat32, 0}
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]any{"embeddings": out}); err != nil {
				t.Errorf("encode embed response: %v", err)
			}
		}))
		t.Cleanup(ts.Close)
		return &Client{URL: ts.URL, Model: "test", Quantize: quantize}
	}
	checkInt8Finite := func(t *testing.T, dir string) {
		t.Helper()
		got, err := Read(dir)
		if err != nil {
			t.Fatalf("Read int8 sidecar: %v", err)
		}
		if got.Version != sidecarVersionV4 || got.encoding != sidecarEncodingInt8 {
			t.Fatalf("sidecar version=%d encoding=%d, want v4 int8", got.Version, got.encoding)
		}
		if len(got.Vectors) == 0 {
			t.Fatal("int8 sidecar has no vectors")
		}
		for i := range got.Vectors {
			v := &got.Vectors[i]
			if v.q == nil || v.Values != nil {
				t.Fatalf("vector %d not compact: q=%v Values=%v", i, v.q != nil, v.Values)
			}
			for _, x := range v.floats() {
				if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
					t.Fatalf("vector %d dequantized value %v is non-finite", i, x)
				}
			}
		}
	}

	t.Run("direct int8 embed", func(t *testing.T) {
		dir, _ := embedStore(t)
		client := newClient(t, "int8", nil)
		s, err := EmbedIndex(dir, client, nil)
		if err != nil {
			t.Fatalf("EmbedIndex: %v", err)
		}
		if s.Version != sidecarVersionV4 {
			t.Fatalf("EmbedIndex version = %d, want %d", s.Version, sidecarVersionV4)
		}
		checkInt8Finite(t, dir)
	})

	t.Run("convert v3 float32 to int8", func(t *testing.T) {
		dir, _ := embedStore(t)
		var embedded atomic.Int64
		client := newClient(t, "", &embedded)
		if _, err := EmbedIndex(dir, client, nil); err != nil {
			t.Fatalf("EmbedIndex v3: %v", err)
		}
		first := embedded.Load()
		if first == 0 {
			t.Fatal("v3 embed sent no texts")
		}
		client.Quantize = "int8"
		s, err := EmbedIndex(dir, client, nil)
		if err != nil {
			t.Fatalf("EmbedIndex int8 conversion: %v", err)
		}
		if s.Version != sidecarVersionV4 || embedded.Load() != first {
			t.Fatalf("conversion version=%d embedded=%d, want v4 and %d", s.Version, embedded.Load(), first)
		}
		checkInt8Finite(t, dir)
	})
}

func TestReadFileRejectsOutOfRangeInt8Code(t *testing.T) {
	var tail []byte
	tail = binary.LittleEndian.AppendUint64(tail, 0)
	tail = binary.LittleEndian.AppendUint64(tail, 7)
	tail = appendSidecarString(tail, "claude:a")
	// This scale passes the 127*scale bound but -128*scale would overflow.
	tail = binary.LittleEndian.AppendUint32(tail, 0x7c010203)
	tail = append(tail, 0x80)
	raw := buildSidecarBytesEnc(sidecarVersionV4, byte(sidecarEncodingInt8), 1, "m", "g", 1, 1, tail)
	path := writeSidecarFixture(t, raw)
	if _, err := readFile(path); err == nil || !strings.Contains(err.Error(), "out-of-range int8 code") {
		t.Fatalf("readFile -128 code = %v, want out-of-range int8 code", err)
	}

	dir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bad := Sidecar{
		Model: "m", Generation: "g", Dim: 1, Covered: 1,
		encoding: sidecarEncodingInt8,
		Vectors:  []Vector{{Key: "claude:a", q: []int8{-128}, scale: 0.5}},
	}
	if err := write(dir, bad); err == nil || !strings.Contains(err.Error(), "out-of-range int8 code") {
		t.Fatalf("write -128 code = %v, want out-of-range int8 code", err)
	}
}

func TestQuantizeAndWriteRejectNonFiniteInputs(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  float32
	}{
		{name: "nan", val: float32(math.NaN())},
		{name: "positive infinity", val: float32(math.Inf(1))},
		{name: "negative infinity", val: float32(math.Inf(-1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := []float32{tc.val, 1}
			if _, _, err := quantizeInt8(values); err == nil {
				t.Fatalf("quantizeInt8(%v) succeeded, want error", values)
			}
			dir := filepath.Join(t.TempDir(), "index.db")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			int8Sidecar := Sidecar{
				Model: "m", Generation: "g", Dim: len(values), Covered: 1,
				encoding: sidecarEncodingInt8,
				Vectors:  []Vector{{Key: "claude:a", Values: values}},
			}
			if err := write(dir, int8Sidecar); err == nil {
				t.Fatal("write int8 sidecar accepted non-finite values")
			}
			floatSidecar := Sidecar{
				Model: "m", Generation: "g", Dim: len(values), Covered: 1,
				Vectors: []Vector{{Key: "claude:a", Values: values}},
			}
			if err := write(dir, floatSidecar); err == nil {
				t.Fatal("write float32 sidecar accepted non-finite values")
			}
		})
	}

	for name, scale := range map[string]float32{
		"nan":         float32(math.NaN()),
		"inf":         float32(math.Inf(1)),
		"negative":    -0.5,
		"overflowing": math.MaxFloat32,
	} {
		t.Run("scale "+name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "index.db")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			s := Sidecar{
				Model: "m", Generation: "g", Dim: 1, Covered: 1,
				encoding: sidecarEncodingInt8,
				Vectors:  []Vector{{Key: "claude:a", q: []int8{127}, scale: scale}},
			}
			if err := write(dir, s); err == nil {
				t.Fatalf("write int8 sidecar with scale %v succeeded, want error", scale)
			}
		})
	}
}

func TestEmbedIndexRejectsInvalidProgrammaticQuantize(t *testing.T) {
	var embedded atomic.Int64
	client := countingClient(t, &embedded)
	client.Quantize = "int4"
	dir, _ := embedStore(t)

	if _, err := EmbedIndex(dir, client, nil); err == nil || !strings.Contains(err.Error(), "invalid quantize setting") {
		t.Fatalf("EmbedIndex invalid Quantize = %v, want invalid quantize setting error", err)
	}
	if n := embedded.Load(); n != 0 {
		t.Fatalf("invalid Quantize embedded %d texts, want 0", n)
	}
	if _, err := os.Stat(Path(dir)); !os.IsNotExist(err) {
		t.Fatalf("invalid Quantize wrote sidecar: stat err = %v", err)
	}
}
