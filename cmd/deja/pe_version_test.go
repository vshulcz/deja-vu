package main

import (
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildVSVersionInfoRSRC(major, minor, patch, wValueLen uint16, sig uint32) []byte {
	const headerBytes = 6
	keyUTF16Len := (len("VS_VERSION_INFO") + 1) * 2
	valOffset := headerBytes + keyUTF16Len
	for valOffset%4 != 0 {
		valOffset++
	}
	valueSize := int(wValueLen)
	if valueSize < 16 {
		valueSize = 16
	}
	rsrc := make([]byte, valOffset+valueSize)
	binary.LittleEndian.PutUint16(rsrc[0:], uint16(len(rsrc)))
	binary.LittleEndian.PutUint16(rsrc[2:], wValueLen)
	off := headerBytes
	for _, b := range []byte("VS_VERSION_INFO") {
		rsrc[off] = b
		off += 2
	}
	binary.LittleEndian.PutUint32(rsrc[valOffset:], sig)
	binary.LittleEndian.PutUint32(rsrc[valOffset+4:], 0x00010000)
	binary.LittleEndian.PutUint32(rsrc[valOffset+8:], uint32(major)<<16|uint32(minor))
	binary.LittleEndian.PutUint32(rsrc[valOffset+12:], uint32(patch)<<16)
	return rsrc
}

func buildSyntheticPERsrcFile(t *testing.T, name string, withRsrc bool, rsrc []byte) string {
	t.Helper()
	const peOffset = 0x40
	const secHdrOffset = peOffset + 4 + 20
	const rawOffset = 0x80

	size := rawOffset
	if withRsrc {
		size += len(rsrc)
	}
	buf := make([]byte, size)
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[0x3c:], peOffset)
	copy(buf[peOffset:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(buf[peOffset+4:], pe.IMAGE_FILE_MACHINE_AMD64)
	if withRsrc {
		binary.LittleEndian.PutUint16(buf[peOffset+6:], 1)
		copy(buf[secHdrOffset:], ".rsrc")
		binary.LittleEndian.PutUint32(buf[secHdrOffset+8:], uint32(len(rsrc)))
		binary.LittleEndian.PutUint32(buf[secHdrOffset+12:], 0x1000)
		binary.LittleEndian.PutUint32(buf[secHdrOffset+16:], uint32(len(rsrc)))
		binary.LittleEndian.PutUint32(buf[secHdrOffset+20:], rawOffset)
		copy(buf[rawOffset:], rsrc)
	}

	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPEVersionFromRSRCAndFile(t *testing.T) {
	rsrc := buildVSVersionInfoRSRC(1, 6, 4, 52, 0xFEEF04BD)
	exePath := buildSyntheticPERsrcFile(t, "Kimi Code.exe", true, rsrc)

	got, ok := peFixedFileVersion(exePath)
	if !ok || got != [3]int{1, 6, 4} {
		t.Fatalf("peFixedFileVersion(valid PE) = %v, %v, want [1 6 4], true", got, ok)
	}
	if ver := kimiDesktopVersionFromPath(exePath); ver != "1.6.4" {
		t.Fatalf("kimiDesktopVersionFromPath(synthetic PE) = %q, want 1.6.4", ver)
	}

	noRsrc := buildSyntheticPERsrcFile(t, "no-rsrc.exe", false, nil)
	if _, ok := peFixedFileVersion(noRsrc); ok {
		t.Fatal("peFixedFileVersion(no .rsrc) = true, want false")
	}

	notPE := filepath.Join(t.TempDir(), "plain.exe")
	if err := os.WriteFile(notPE, []byte("not-a-pe-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := peFixedFileVersion(notPE); ok {
		t.Fatal("peFixedFileVersion(non-PE) = true, want false")
	}

	shortVal := buildVSVersionInfoRSRC(1, 6, 0, 16, 0xFEEF04BD)
	if _, ok := peVersionFromRSRC(shortVal); ok {
		t.Fatal("peVersionFromRSRC(wValueLength < 52) = true, want false")
	}

	badSig := buildVSVersionInfoRSRC(1, 6, 0, 52, 0xDEADBEEF)
	if _, ok := peVersionFromRSRC(badSig); ok {
		t.Fatal("peVersionFromRSRC(bad signature) = true, want false")
	}

	if _, ok := peVersionFromRSRC([]byte("no-version-info-here")); ok {
		t.Fatal("peVersionFromRSRC(missing marker) = true, want false")
	}
}
