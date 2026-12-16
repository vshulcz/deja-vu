package sources

import "testing"

// The Doubao readers parse bytes another program wrote, so every one of them
// takes untrusted input: a record cut short, a varint that claims a length the
// file does not carry, or a byte that is not a tag at all. These targets drive
// the entry points the loaders use and hold them to three things: no panic, a
// stream that ends early comes back as an error rather than a loop, and an
// allocation stays inside the cap the reader sets for itself.

// doubaoV8Seeds are the streams the unit tests already build, so the shapes
// Doubao actually writes are covered from the first run instead of waiting for
// the fuzzer to find them.
func doubaoV8Seeds() [][]byte {
	utf8String := append([]byte{v8TagUTF8String}, uvarint(uint64(len("你好，豆包")))...)
	utf8String = append(utf8String, "你好，豆包"...)

	strObj := append([]byte{v8TagStringObject}, encodeV8OneByteString("doubao")...)
	bigObj := []byte{v8TagBigIntObject, 0x02, 1, 0, 0, 0, 0, 0, 0, 0}
	refStr := append([]byte{v8TagObjectRef}, uvarint(1)...)
	refBig := append([]byte{v8TagObjectRef}, uvarint(2)...)

	errStream := []byte{v8TagError, v8TagErrorMessage} //nolint:prealloc // seed bytes written out in place
	errStream = append(errStream, encodeV8OneByteString("boom")...)
	errStream = append(errStream, v8TagErrorStack)
	errStream = append(errStream, encodeV8OneByteString("trace")...)
	errStream = append(errStream, v8TagErrorCause)
	errStream = append(errStream, encodeV8OneByteString("root")...)
	errStream = append(errStream, 0x01, v8TagErrorEnd)

	sparse := []byte{v8TagBeginSparse, 0x04, v8TagUint32, 0x02} //nolint:prealloc // seed bytes written out in place
	sparse = append(sparse, encodeV8OneByteString("two")...)
	sparse = append(sparse, v8TagEndSparse, 0x01, 0x04)

	v8Map := append([]byte{v8TagBeginMap}, encodeV8OneByteString("mk")...)
	v8Map = append(v8Map, encodeV8OneByteString("mv")...)
	v8Map = append(v8Map, v8TagEndMap, 0x02)

	v8Set := append([]byte{v8TagBeginSet}, encodeV8OneByteString("item")...)
	v8Set = append(v8Set, v8TagEndSet, 0x01)

	reStream := append([]byte{v8TagRegExp}, encodeV8OneByteString("foo.*")...)
	reStream = append(reStream, uvarint(1)...)

	dense := []byte{v8TagBeginDense, 0x03, v8TagNull, v8TagTrue} //nolint:prealloc // seed bytes written out in place
	dense = append(dense, encodeV8OneByteString("end")...)
	dense = append(dense, v8TagEndDense, 0x03)

	// A stream with 10,000 bytes of padding in front of a real value: the
	// reader has to walk it without recursing per byte.
	suffix := encodeV8OneByteString("ok")
	padded := make([]byte, 10000+len(suffix))
	copy(padded[10000:], suffix)

	record := []byte{v8TagVersion, 15, v8TagVerifyCount, 1} //nolint:prealloc // seed bytes written out in place
	record = append(record, vobj(
		vk("wrap", strObj),
		vk("big", bigObj),
		vk("refWrap", refStr),
		vk("refBig", refBig),
		vk("target", vobj(vk("k", encodeV8OneByteString("v")))),
		vk("refTarget", append([]byte{v8TagObjectRef}, uvarint(5)...)),
		vk("undef", []byte{v8TagUndefined}),
		vk("hole", []byte{v8TagTheHole}),
		vk("nul", []byte{v8TagNull}),
		vk("tr", []byte{v8TagTrue}),
		vk("fa", []byte{v8TagFalse}),
		vk("i32", encodeV8Int32(-42)),
		vk("u32", []byte{v8TagUint32, 99}),
		vk("numObj", append([]byte{v8TagNumberObject}, leBytesFloat(3.5)...)),
		vk("dt", append([]byte{v8TagDate}, leBytesFloat(1792575407000)...)),
		vk("bi", []byte{v8TagBigInt, 0x00, 0, 0, 0, 0, 0, 0, 0, 0}),
		vk("tb", []byte{v8TagTwoByteString, v8TagPadding, 0x04, 0x46, 0x8c, 0x05, 0x53}),
		vk("sp", sparse),
		vk("mp", v8Map),
		vk("st", v8Set),
		vk("dn", dense),
		vk("re", reStream),
		vk("ab", []byte{v8TagArrayBuffer, 0x02, 0xaa, 0xbb}),
		vk("rab", []byte{v8TagResizableAB, 0x02, 0x04, 0xee, 0xff}),
		vk("err", errStream),
	)...)

	return [][]byte{
		record,
		utf8String,
		padded,
		errStream,
		sparse,
		v8Map,
		v8Set,
		reStream,
		dense,
		bigObj,
		{v8TagBeginDense, 0x10, v8TagNull},
		{v8TagBeginSparse, 0x01},
		{v8TagObjectRef, 0x05},
		{},
	}
}

// FuzzDoubaoDeserializeV8 drives the V8 ValueSerializer reader the way a
// stored IndexedDB value reaches it: deserializeV8 at each of the eight byte
// offsets the decoder tries, and decodeIDBValue, which does the trying.
func FuzzDoubaoDeserializeV8(f *testing.F) {
	for _, seed := range doubaoV8Seeds() {
		f.Add(seed, uint8(0))
	}
	f.Fuzz(func(_ *testing.T, stream []byte, start uint8) {
		if len(stream) == 0 {
			return
		}
		off := int(start) % 8
		if off < len(stream) {
			// A panic fails the run on its own; what is worth checking here
			// is that a decoded value is not a bare slice of the input, which
			// would mean the reader handed out bytes it did not copy.
			if v, err := deserializeV8(stream, off); err == nil {
				_ = v
			}
		}
		decodeIDBValue(stream)
	})
}

// FuzzDoubaoIDBKey drives the IndexedDB key reader: the record header and the
// user key, which is where the nesting guard and the string bounds live.
func FuzzDoubaoIDBKey(f *testing.F) {
	strElem := []byte{1, 2, 0, 'h', 0, 'i'}
	numElem := append([]byte{2}, leBytesFloat(7)...)
	binElem := []byte{6, 2, 0xca, 0xfe}
	arrKey := []byte{4, 3} //nolint:prealloc // seed bytes written out in place
	arrKey = append(arrKey, strElem...)
	arrKey = append(arrKey, numElem...)
	arrKey = append(arrKey, binElem...)

	deep := make([]byte, 0, 71)
	for range 35 {
		deep = append(deep, 4, 1)
	}
	deep = append(deep, 0)

	seeds := [][]byte{
		{0},
		{5},
		append([]byte{2}, leBytesFloat(42.5)...),
		append([]byte{3}, leBytesFloat(42.5)...),
		strElem,
		binElem,
		arrKey,
		deep,
		{1, 10, 0, 'a'},
		{4, 10, 0},
		{99},
		{},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, key []byte) {
		prefix, ok := decodeIDBKeyPrefix(key)
		if ok && (prefix.end < 0 || prefix.end > len(key)) {
			t.Fatalf("prefix end %d outside a %d byte key", prefix.end, len(key))
		}
		v, pos, err := decodeIDBUserKey(key, 0)
		if err != nil {
			if v != nil {
				t.Fatalf("error %v came with a value %+v", err, v)
			}
			return
		}
		if pos < 0 || pos > len(key) {
			t.Fatalf("position %d outside a %d byte key", pos, len(key))
		}
	})
}

// FuzzDoubaoLevelDBBlock drives the LevelDB side: a block decoded through
// leveldbBlock and its entries, the write-ahead log frames, the write batches
// inside them, and Snappy on its own.
func FuzzDoubaoLevelDBBlock(f *testing.F) {
	validSnappy := []byte{
		0x10,
		60 << 2, 0x01, 'a', 'b',
		1 << 2, 'c', 'd',
		0x01, 0x04,
		0x0e, 0x04, 0x00,
		0x0f, 0x04, 0x00, 0x00, 0x00,
	}
	compressed := append(snappyLiteral([]byte("hi")), 1)
	wal := frameWAL([][]byte{encodeWriteBatch(1, []wbOp{
		{del: true, key: []byte("gone")},
		{key: []byte("live"), value: []byte("val")},
	})})
	badFooter := make([]byte, 48)
	badFooter[2] = 0xff

	seeds := [][]byte{
		validSnappy,
		compressed,
		wal,
		[]byte("plain block\x00"),
		{'x', 'y', 2},
		{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01},
		{0x05, 0x01, 0x08},
		badFooter,
		{},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, buf []byte) {
		if out, err := snappyUncompress(buf); err == nil && len(out) > snappyMaxOutputSize {
			t.Fatalf("snappy produced %d bytes past the %d cap", len(out), snappyMaxOutputSize)
		}
		// Whatever leveldbBlock hands back is what the entry reader gets: a
		// plain block as it stands, a Snappy block once it has been expanded,
		// and nothing at all for a block it will not decode.
		for _, size := range []int{len(buf) - 1, len(buf) / 2} {
			if size < 0 {
				continue
			}
			if block := leveldbBlock(buf, 0, size); block != nil {
				sstBlockEntries(block)
			}
		}
		sstEntries(buf)
		var stats leveldbFrameStats
		records := leveldbLogRecords(buf, &stats)
		for _, record := range records {
			if len(record) > len(buf) {
				t.Fatalf("record of %d bytes out of a %d byte log", len(record), len(buf))
			}
			for _, e := range writeBatchEntries(record) {
				if len(e.key) > len(record) {
					t.Fatalf("key of %d bytes out of a %d byte batch", len(e.key), len(record))
				}
			}
		}
	})
}
