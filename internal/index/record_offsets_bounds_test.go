package index

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func mustU64(t *testing.T, v int64) uint64 {
	t.Helper()
	if v < 0 {
		t.Fatalf("unexpected negative int64 %d", v)
		return 0
	}
	return uint64(v)
}

func buildIndexedSessionFixture(t *testing.T, id string, msgs []model.Message) (dir string, key string, logFile *os.File, logSize int64, fp [sha256.Size]byte) {
	t.Helper()
	tmp := hermeticIndexEnv(t)
	dir = filepath.Join(tmp, "idx")
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC)
	sess := model.Session{
		Harness:  "claude",
		ID:       id,
		Project:  "proj-bounds",
		Path:     filepath.Join(tmp, "work", id+".jsonl"),
		Started:  base,
		Updated:  base.Add(time.Minute),
		Messages: msgs,
	}
	if err := writeSessions(dir+".tmp", dir, []model.Session{sess}, nil, ""); err != nil {
		t.Fatalf("writeSessions: %v", err)
	}
	f, err := os.Open(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatalf("open records.bin: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	fi, err := f.Stat()
	if err != nil {
		t.Fatalf("stat records.bin: %v", err)
	}
	gotFP, err := recordLogFingerprint(f, fi.Size())
	if err != nil {
		t.Fatalf("recordLogFingerprint: %v", err)
	}
	return dir, sess.Key(), f, fi.Size(), gotFP
}

func buildCustomOffsetsTable(covered, records uint64, fp [sha256.Size]byte, key string, rawDeltas []uint64) []byte {
	var data bytes.Buffer
	var tmp [binary.MaxVarintLen64]byte
	data.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(key)))])
	data.WriteString(key)
	data.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(rawDeltas)))])
	for _, d := range rawDeltas {
		data.Write(tmp[:binary.PutUvarint(tmp[:], d)])
	}
	dir := make([]byte, 0, 16)
	dir = binary.LittleEndian.AppendUint64(dir, keyHash(key))
	dir = binary.LittleEndian.AppendUint64(dir, 0)

	out := make([]byte, 0, recordOffsetsHeaderSize+len(dir)+data.Len())
	out = append(out, recordOffsetsMagic[:]...)
	out = binary.LittleEndian.AppendUint64(out, covered)
	out = binary.LittleEndian.AppendUint64(out, records)
	out = append(out, fp[:]...)
	out = binary.LittleEndian.AppendUint32(out, 1)
	out = append(out, dir...)
	return append(out, data.Bytes()...)
}

func forgedNegativeFingerprint(rawSize uint64) [sha256.Size]byte {
	var lenb [8]byte
	binary.LittleEndian.PutUint64(lenb[:], rawSize)
	return sha256.Sum256(lenb[:])
}

func deflateRaw(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestSpeed)
	if err != nil {
		t.Fatalf("flate.NewWriter: %v", err)
	}
	if _, err = w.Write(plain); err != nil {
		t.Fatalf("flate write: %v", err)
	}
	if err = w.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	return buf.Bytes()
}

func buildDeflatedRecordFrame(t *testing.T, tbl *recordTables, rc *vault.RecordCipher, plainBody []byte) []byte {
	t.Helper()
	deflated := deflateRaw(t, plainBody)
	frame := make([]byte, 0, 32+len(deflated))
	frame = binary.AppendUvarint(frame, tbl.intern("claude:cap"))
	frame = binary.AppendUvarint(frame, tbl.intern("/work/cap.jsonl"))
	frame = binary.AppendUvarint(frame, tbl.intern("assistant"))
	if rc != nil {
		sealed, err := rc.Seal(recordDeflated, deflated)
		if err != nil {
			t.Fatalf("rc.Seal: %v", err)
		}
		frame = append(frame, recordDeflated|recordSealed)
		return append(frame, sealed...)
	}
	frame = append(frame, recordDeflated)
	return append(frame, deflated...)
}

func TestRecordOffsetsInt64OverflowFallsBackWithoutPanic(t *testing.T) {
	base := time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC)
	wantMsgs := []model.Message{
		{Role: "user", Time: base, Text: "first message in overflow test"},
		{Role: "assistant", Time: base.Add(10 * time.Second), Text: "second message in overflow test"},
	}
	dir, key, f, logSize, fp := buildIndexedSessionFixture(t, "overflow-sess", wantMsgs)
	if logSize <= 0 {
		t.Fatalf("unexpected non-positive fixture logSize %d", logSize)
	}
	logSizeU64 := mustU64(t, logSize)
	m, err := readVisibleManifest(dir)
	if err != nil {
		t.Fatalf("readVisibleManifest: %v", err)
	}
	tbl := tablesFromManifest(m)

	cases := []struct {
		name   string
		deltas []uint64
	}{
		{
			name:   "sign-bit wrap pair [1<<63, 1<<63]",
			deltas: []uint64{uint64(1) << 63, uint64(1) << 63},
		},
		{
			name:   "single delta with sign bit set",
			deltas: []uint64{uint64(1) << 63},
		},
		{
			name:   "cumulative int64 overflow [MaxInt64, 1]",
			deltas: []uint64{math.MaxInt64, 1},
		},
		{
			name:   "offset equal to covered",
			deltas: []uint64{logSizeU64},
		},
		{
			name:   "offset beyond covered",
			deltas: []uint64{logSizeU64 + 64},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			corrupt := buildCustomOffsetsTable(logSizeU64, uint64(len(tc.deltas)), fp, key, tc.deltas)
			if wErr := os.WriteFile(filepath.Join(dir, recordOffsetsFile), corrupt, 0o600); wErr != nil {
				t.Fatal(wErr)
			}

			if _, rErr := readRecordOffsetsFor(dir, f, map[string]bool{key: true}); !errors.Is(rErr, errNoRecordOffsets) {
				t.Errorf("readRecordOffsetsFor err = %v, want %v", rErr, errNoRecordOffsets)
			}
			if rawRO, rawOK := readRawRecordOffsets(dir, f); rawOK {
				if offs, lookupOK := rawRO.lookup(key); lookupOK {
					t.Errorf("rawRO.lookup unexpectedly succeeded with %v", offs)
				}
			}

			used, readErr := eachRecordForKeysByOffsetsHeadTail(
				f, dir, tbl, map[string]bool{key: true}, nil, nil, 0, 0,
				func(Record) {},
			)
			if used || readErr != nil {
				t.Errorf("eachRecordForKeysByOffsetsHeadTail = (%v, %v), want (false, nil)", used, readErr)
			}

			got, found, findErr := FindByIdentity(dir, "claude", "overflow-sess")
			if findErr != nil || !found {
				t.Fatalf("FindByIdentity fallback = (found=%v, err=%v)", found, findErr)
			}
			if len(got.Messages) != len(wantMsgs) || got.Messages[0].Text != wantMsgs[0].Text || got.Messages[1].Text != wantMsgs[1].Text {
				t.Fatalf("FindByIdentity messages = %+v, want %+v", got.Messages, wantMsgs)
			}
		})
	}

	t.Run("lineage roleStubsFrom rejects negative offset span without panic", func(t *testing.T) {
		lr := &lineageReader{
			dir:         dir,
			recordsPath: filepath.Join(dir, "records.bin"),
			manifest:    m,
			file:        f,
			tables:      tbl,
			roOK:        true,
		}
		stubs, ok := lr.roleStubsFrom(key, []int64{math.MinInt64, 0}, 0, nil)
		if ok || len(stubs) != 0 || lr.roOK {
			t.Fatalf("roleStubsFrom = (len=%d, ok=%v, roOK=%v), want (0, false, false)", len(stubs), ok, lr.roOK)
		}
	})
}

func TestRecordOffsetsNegativeCoveredFallsBackToLogWalk(t *testing.T) {
	base := time.Date(2026, 8, 10, 11, 0, 0, 0, time.UTC)
	wantMsgs := []model.Message{
		{Role: "user", Time: base, Text: "negative covered fallback user prompt"},
		{Role: "assistant", Time: base.Add(5 * time.Second), Text: "negative covered fallback assistant reply"},
	}
	dir, key, f, _, _ := buildIndexedSessionFixture(t, "neg-covered-sess", wantMsgs)
	m, err := readVisibleManifest(dir)
	if err != nil {
		t.Fatalf("readVisibleManifest: %v", err)
	}
	tbl := tablesFromManifest(m)

	cases := []struct {
		name       string
		covered    int64
		rawCovered uint64
		records    uint64
	}{
		{name: "covered=-1", covered: -1, rawCovered: ^uint64(0), records: 1},
		{name: "covered=-4096", covered: -4096, rawCovered: ^uint64(4095), records: 1},
		{name: "covered=MinInt64", covered: math.MinInt64, rawCovered: uint64(1) << 63, records: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, fpErr := recordLogFingerprint(f, tc.covered); !errors.Is(fpErr, errCorruptIndex) {
				t.Errorf("recordLogFingerprint(%d) err = %v, want %v", tc.covered, fpErr, errCorruptIndex)
			}

			forgedFP := forgedNegativeFingerprint(tc.rawCovered)
			corrupt := buildCustomOffsetsTable(tc.rawCovered, tc.records, forgedFP, key, nil)
			if wErr := os.WriteFile(filepath.Join(dir, recordOffsetsFile), corrupt, 0o600); wErr != nil {
				t.Fatal(wErr)
			}

			if cov, ok := recordOffsetsCover(dir, f); ok {
				t.Errorf("recordOffsetsCover unexpectedly accepted covered=%d (returned %d)", tc.covered, cov)
			}
			if _, rErr := readRecordOffsetsFor(dir, f, map[string]bool{key: true}); !errors.Is(rErr, errNoRecordOffsets) {
				t.Errorf("readRecordOffsetsFor err = %v, want %v", rErr, errNoRecordOffsets)
			}
			if _, rawOK := readRawRecordOffsets(dir, f); rawOK {
				t.Errorf("readRawRecordOffsets unexpectedly accepted covered=%d", tc.covered)
			}

			used, readErr := eachRecordForKeysByOffsetsHeadTail(
				f, dir, tbl, map[string]bool{key: true}, nil, nil, 0, 0,
				func(Record) {},
			)
			if used || readErr != nil {
				t.Errorf("eachRecordForKeysByOffsetsHeadTail = (%v, %v), want (false, nil)", used, readErr)
			}

			got, found, findErr := FindByIdentity(dir, "claude", "neg-covered-sess")
			if findErr != nil || !found {
				t.Fatalf("FindByIdentity fallback = (found=%v, err=%v)", found, findErr)
			}
			if len(got.Messages) != len(wantMsgs) || got.Messages[0].Text != wantMsgs[0].Text || got.Messages[1].Text != wantMsgs[1].Text {
				t.Fatalf("FindByIdentity messages = %+v, want %+v", got.Messages, wantMsgs)
			}
		})
	}

	t.Run("negative records count rejected cleanly", func(t *testing.T) {
		fi, statErr := f.Stat()
		if statErr != nil {
			t.Fatal(statErr)
		}
		validFP, fpErr := recordLogFingerprint(f, fi.Size())
		if fpErr != nil {
			t.Fatal(fpErr)
		}
		corrupt := buildCustomOffsetsTable(mustU64(t, fi.Size()), ^uint64(0), validFP, key, []uint64{0})
		if wErr := os.WriteFile(filepath.Join(dir, recordOffsetsFile), corrupt, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		if _, rErr := readRecordOffsetsFor(dir, f, map[string]bool{key: true}); !errors.Is(rErr, errNoRecordOffsets) {
			t.Fatalf("readRecordOffsetsFor(records=-1) err = %v, want %v", rErr, errNoRecordOffsets)
		}
	})

	t.Run("covered=0 on empty log still succeeds", func(t *testing.T) {
		emptyDir := t.TempDir()
		emptyPath := filepath.Join(emptyDir, "records.bin")
		if wErr := os.WriteFile(emptyPath, nil, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		ef, openErr := os.Open(emptyPath)
		if openErr != nil {
			t.Fatal(openErr)
		}
		t.Cleanup(func() { _ = ef.Close() })
		emptyFP, fpErr := recordLogFingerprint(ef, 0)
		if fpErr != nil {
			t.Fatalf("recordLogFingerprint(0) err = %v, want nil", fpErr)
		}
		emptyTable := encodeRecordOffsets(0, 0, emptyFP, nil)
		if wErr := os.WriteFile(filepath.Join(emptyDir, recordOffsetsFile), emptyTable, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		if cov, ok := recordOffsetsCover(emptyDir, ef); !ok || cov != 0 {
			t.Fatalf("recordOffsetsCover(0) = (%d, %v), want (0, true)", cov, ok)
		}
		if ro, rErr := readRecordOffsetsFor(emptyDir, ef, nil); rErr != nil || ro.covered != 0 {
			t.Fatalf("readRecordOffsetsFor(0) = (covered=%d, err=%v), want (0, nil)", ro.covered, rErr)
		}
	})
}

func TestDecodeRecordFlateInflateCap(t *testing.T) {
	ts := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	makePlainBody := func(textLen int) ([]byte, string) {
		text := strings.Repeat("a", textLen)
		body := make([]byte, 0, 8+binary.MaxVarintLen64+len(text))
		body = binary.LittleEndian.AppendUint64(body, mustU64(t, recordNanos(ts)))
		body = appendField(body, text)
		return body, text
	}

	// Exact boundary: 8-byte timestamp + 4-byte uvarint(8388596) + 8388596 bytes = 8388608 (maxRecordSize).
	exactTextLen := maxRecordSize - 8 - 4
	exactBody, exactText := makePlainBody(exactTextLen)
	if len(exactBody) != maxRecordSize {
		t.Fatalf("exact boundary body len = %d, want %d", len(exactBody), maxRecordSize)
	}
	overOneBody, _ := makePlainBody(exactTextLen + 1)
	if len(overOneBody) != maxRecordSize+1 {
		t.Fatalf("over-by-one body len = %d, want %d", len(overOneBody), maxRecordSize+1)
	}
	bombBody := make([]byte, 32<<20)

	dek := bytes.Repeat([]byte{0x42}, 32)
	rc, rcErr := vault.NewRecordCipher(dek)
	if rcErr != nil {
		t.Fatalf("vault.NewRecordCipher: %v", rcErr)
	}

	cases := []struct {
		name     string
		body     []byte
		wantText string
		sealed   bool
		wantErr  error
	}{
		{
			name:     "exact maxRecordSize deflated body succeeds",
			body:     exactBody,
			wantText: exactText,
		},
		{
			name:    "maxRecordSize+1 deflated body rejected",
			body:    overOneBody,
			wantErr: errCorruptIndex,
		},
		{
			name:    "32 MiB zero zip-bomb rejected without unbounded inflate",
			body:    bombBody,
			wantErr: errCorruptIndex,
		},
		{
			name:     "vault-sealed exact maxRecordSize deflated body succeeds",
			body:     exactBody,
			wantText: exactText,
			sealed:   true,
		},
		{
			name:    "vault-sealed 32 MiB zip-bomb rejected",
			body:    bombBody,
			sealed:  true,
			wantErr: errCorruptIndex,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tbl := newRecordTables()
			var cipher *vault.RecordCipher
			if tc.sealed {
				cipher = rc
				tbl.cipher = rc
				tbl.cipherChecked = true
			}
			frame := buildDeflatedRecordFrame(t, tbl, cipher, tc.body)
			if len(frame) >= maxRecordSize {
				t.Fatalf("compressed frame unexpectedly large: %d", len(frame))
			}

			rec, decErr := decodeRecord(frame, tbl)
			if tc.wantErr != nil {
				if !errors.Is(decErr, tc.wantErr) {
					t.Fatalf("decodeRecord err = %v, want %v", decErr, tc.wantErr)
				}
				return
			}
			if decErr != nil {
				t.Fatalf("decodeRecord unexpected err: %v", decErr)
			}
			if rec.Key != "claude:cap" || rec.Role != "assistant" || rec.Text != tc.wantText {
				t.Fatalf("decodeRecord mismatch: key=%q role=%q textLen=%d wantLen=%d", rec.Key, rec.Role, len(rec.Text), len(tc.wantText))
			}
		})
	}
}

func FuzzDecodeRecordOffsetsTable(f *testing.F) {
	dummyFP := sha256.Sum256([]byte("seed-log"))
	f.Add("claude:s1", int64(128), encodeRecordOffsets(128, 2, dummyFP, map[string][]int64{"claude:s1": {0, 32}}))
	f.Add("claude:s1", int64(128), buildCustomOffsetsTable(128, 2, dummyFP, "claude:s1", []uint64{uint64(1) << 63, uint64(1) << 63}))
	f.Add("claude:s1", int64(128), buildCustomOffsetsTable(^uint64(0), 1, forgedNegativeFingerprint(^uint64(0)), "claude:s1", []uint64{0}))
	f.Add("claude:s1", int64(128), buildCustomOffsetsTable(uint64(1)<<63, 1, forgedNegativeFingerprint(uint64(1)<<63), "claude:s1", nil))
	f.Add("claude:s1", int64(0), []byte{})
	f.Add("claude:s1", int64(-5), []byte("DJROFF01"))

	f.Fuzz(func(t *testing.T, key string, covered int64, rawTable []byte) {
		if key == "" {
			key = "claude:fuzz"
		}
		dir := t.TempDir()
		logData := bytes.Repeat([]byte("fuzz-record-log-0123456789abcdef"), 8)
		logPath := filepath.Join(dir, "records.bin")
		if err := os.WriteFile(logPath, logData, 0o600); err != nil {
			t.Fatal(err)
		}
		lf, err := os.Open(logPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lf.Close() }()

		if covered < 0 {
			if _, fpErr := recordLogFingerprint(lf, covered); fpErr == nil {
				t.Fatalf("recordLogFingerprint(%d) succeeded on negative size", covered)
			}
		}

		// Re-stamp valid fingerprint when rawTable is large enough so the fuzzer
		// reaches directory and offset-list decoding rather than stopping at SHA-256.
		table := slices.Clone(rawTable)
		if len(table) >= recordOffsetsHeaderSize {
			copy(table[:8], recordOffsetsMagic[:])
			rawCovered := binary.LittleEndian.Uint64(table[8:])
			if hdrCovered, covOK := u64ToInt64(rawCovered); covOK && hdrCovered <= int64(len(logData)) {
				if fp, fpErr := recordLogFingerprint(lf, hdrCovered); fpErr == nil {
					copy(table[24:24+sha256.Size], fp[:])
				}
			} else if !covOK {
				forged := forgedNegativeFingerprint(rawCovered)
				copy(table[24:24+sha256.Size], forged[:])
			}
		}

		if err = os.WriteFile(filepath.Join(dir, recordOffsetsFile), table, 0o600); err != nil {
			t.Fatal(err)
		}

		if ro, roErr := readRecordOffsetsFor(dir, lf, map[string]bool{key: true}); roErr == nil {
			if ro.covered < 0 || ro.covered > int64(len(logData)) {
				t.Fatalf("invalid ro.covered=%d for logSize=%d", ro.covered, len(logData))
			}
			for _, offs := range ro.byKey {
				for idx, off := range offs {
					if off < 0 || off >= ro.covered {
						t.Fatalf("out-of-bounds offset %d for covered=%d", off, ro.covered)
					}
					if idx > 0 && off < offs[idx-1] {
						t.Fatalf("non-monotonic offsets: %v", offs)
					}
				}
			}
		}

		if rawRO, ok := readRawRecordOffsets(dir, lf); ok {
			if rawRO.covered < 0 || rawRO.covered > int64(len(logData)) {
				t.Fatalf("invalid rawRO.covered=%d for logSize=%d", rawRO.covered, len(logData))
			}
			if offs, lookupOK := rawRO.lookup(key); lookupOK {
				for idx, off := range offs {
					if off < 0 || off >= rawRO.covered {
						t.Fatalf("rawRO out-of-bounds offset %d for covered=%d", off, rawRO.covered)
					}
					if idx > 0 && off < offs[idx-1] {
						t.Fatalf("rawRO non-monotonic offsets: %v", offs)
					}
				}
			}
		}
	})
}

func FuzzDecodeRecordBoundedInflate(f *testing.F) {
	seedTbl := tablesFromStrings([]string{"claude:s1", "/work/s1.jsonl", "user", "assistant"})
	rawSeed := encodeRecord(Record{
		Key:        "claude:s1",
		SourcePath: "/work/s1.jsonl",
		Role:       "user",
		Text:       "hello fuzz",
		Time:       time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC),
	}, seedTbl)
	deflatedSeed := encodeRecord(Record{
		Key:        "claude:s1",
		SourcePath: "/work/s1.jsonl",
		Role:       "assistant",
		Text:       strings.Repeat("compressible record text line 0123456789\n", 16),
		Time:       time.Date(2026, 8, 10, 12, 1, 0, 0, time.UTC),
	}, seedTbl)

	f.Add(rawSeed)
	f.Add(deflatedSeed)
	f.Add([]byte{0, 1, 2, recordDeflated, 0xff, 0x00, 0x01})
	f.Add([]byte{0, 1, 2, recordRaw, 1, 2, 3})
	f.Add([]byte{0, 1, 2, 0x7f, 0x00})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, payload []byte) {
		tbl := tablesFromStrings([]string{"claude:s1", "/work/s1.jsonl", "user", "assistant"})
		rec, err := decodeRecord(payload, tbl)
		if err == nil && len(rec.Text) > maxRecordSize {
			t.Fatalf("decoded text len %d exceeds maxRecordSize %d", len(rec.Text), maxRecordSize)
		}
		_, _, _, _ = decodeRecordHeader(payload, tbl)
		_, _ = decodeRecordStubRole(payload, tbl)
		_, _, _ = recordRoleIn(payload, tbl)

		if n32, ok := intToU32(len(payload)); ok && len(payload) <= maxRecordSize {
			framed := make([]byte, 4+len(payload))
			binary.LittleEndian.PutUint32(framed[:4], n32)
			copy(framed[4:], payload)
			if r, decOK := decodeRecordIn(framed, 0, tbl); decOK && len(r.Text) > maxRecordSize {
				t.Fatalf("decodeRecordIn text len %d exceeds maxRecordSize %d", len(r.Text), maxRecordSize)
			}
		}
	})
}
