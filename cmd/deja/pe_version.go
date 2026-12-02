package main

import (
	"debug/pe"
	"encoding/binary"
)

// peFixedFileVersion reads one PE file's VS_FIXEDFILEINFO version from .rsrc.
func peFixedFileVersion(path string) (v [3]int, ok bool) {
	f, err := pe.Open(path)
	if err != nil {
		return v, false
	}
	defer func() { _ = f.Close() }()
	sec := f.Section(".rsrc")
	if sec == nil {
		return v, false
	}
	data, err := sec.Data()
	if err != nil {
		return v, false
	}
	return peVersionFromRSRC(data)
}

// peVersionFromRSRC finds VS_VERSION_INFO in a .rsrc section and reads the
// four 16-bit numbers of VS_FIXEDFILEINFO.dwFileVersionMS/LS. The ProductVersion
// string can carry a suffix, so the fixed numbers are the ones to compare.
func peVersionFromRSRC(data []byte) (v [3]int, ok bool) {
	// wLength, wValueLength, wType, then the UTF-16 key "VS_VERSION_INFO\0".
	// Everything after the header is aligned to 4 bytes.
	key := make([]byte, 0, len("VS_VERSION_INFO")*2+2)
	for _, b := range []byte("VS_VERSION_INFO") {
		key = append(key, b, 0x00)
	}
	key = append(key, 0x00, 0x00)
	for i := 6; i+len(key) <= len(data); i += 2 {
		hit := true
		for j := range key {
			if data[i+j] != key[j] {
				hit = false
				break
			}
		}
		if !hit {
			continue
		}
		header := i - 6
		wLength := int(binary.LittleEndian.Uint16(data[header:]))
		wValueLength := int(binary.LittleEndian.Uint16(data[header+2:]))
		if wValueLength < 52 || header+wLength > len(data) {
			return v, false
		}
		val := header + 6 + len(key)
		for (val-header)%4 != 0 {
			val++
		}
		if val+16 > len(data) || binary.LittleEndian.Uint32(data[val:]) != 0xFEEF04BD {
			return v, false
		}
		ms := binary.LittleEndian.Uint32(data[val+8:])
		ls := binary.LittleEndian.Uint32(data[val+12:])
		return [3]int{int(ms >> 16), int(ms & 0xffff), int(ls >> 16)}, true
	}
	return v, false
}
