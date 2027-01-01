package embed

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// SidecarHeader holds the metadata from a vector sidecar header without
// loading its float32 vector payloads.
type SidecarHeader struct {
	Model      string
	Generation string
	Dim        int
	Count      int
	Covered    int
	Version    uint16
	encoding   sidecarEncoding
}

// readSidecarHeader parses the DJV1 header and validates its declared counts
// against r.rem. Both ReadHeader and readFile share this parser.
func readSidecarHeader(r *sidecarReader) (SidecarHeader, error) {
	var got [4]byte
	if _, err := io.ReadFull(r, got[:]); err != nil || got != magic {
		return SidecarHeader{}, errors.New("invalid vector sidecar")
	}
	var version, dim uint16
	var count, covered uint64
	if err := binary.Read(r, binary.LittleEndian, &version); err != nil || version < 1 || version > sidecarVersionV4 {
		return SidecarHeader{}, errors.New("unsupported vector sidecar")
	}
	enc := sidecarEncodingFloat32
	if version >= sidecarVersionV4 {
		var raw uint8
		if err := binary.Read(r, binary.LittleEndian, &raw); err != nil {
			return SidecarHeader{}, err
		}
		enc = sidecarEncoding(raw)
		if enc != sidecarEncodingFloat32 && enc != sidecarEncodingInt8 {
			return SidecarHeader{}, errors.New("unsupported vector sidecar encoding")
		}
	}
	if err := binary.Read(r, binary.LittleEndian, &dim); err != nil {
		return SidecarHeader{}, err
	}
	model, err := readString(r)
	if err != nil {
		return SidecarHeader{}, err
	}
	gen, err := readString(r)
	if err != nil {
		return SidecarHeader{}, err
	}
	if bErr := binary.Read(r, binary.LittleEndian, &count); bErr != nil {
		return SidecarHeader{}, bErr
	}
	if bErr := binary.Read(r, binary.LittleEndian, &covered); bErr != nil {
		return SidecarHeader{}, bErr
	}
	if covered > uint64(math.MaxInt) {
		return SidecarHeader{}, errors.New("invalid vector sidecar covered count")
	}
	vecCount, err := sidecarVectorCount(count, version, enc, dim, r.rem)
	if err != nil {
		return SidecarHeader{}, err
	}
	return SidecarHeader{
		Model:      model,
		Generation: gen,
		Dim:        int(dim),
		Count:      vecCount,
		Covered:    int(covered),
		Version:    version,
		encoding:   enc,
	}, nil
}

// ReadHeader parses only the header of dir's vector sidecar and validates its
// minimum byte-size bound without allocating or decoding vector payloads.
// Unlike Read, it does not scan the vector body for non-finite floats or
// mid-body truncation.
func ReadHeader(dir string) (SidecarHeader, error) {
	dek, err := vault.CheckUnlocked(dir)
	if err != nil {
		return SidecarHeader{}, err
	}
	if len(dek) > 0 {
		defer clear(dek)
	}
	f, err := os.Open(Path(dir))
	if err != nil {
		return SidecarHeader{}, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return SidecarHeader{}, err
	}
	var src io.Reader = f
	if len(dek) > 0 {
		sr, sErr := vault.NewStreamReader(f, dek, vault.DomainEmbed)
		if sErr != nil {
			return SidecarHeader{}, sErr
		}
		src = sr
	}
	r := &sidecarReader{r: bufio.NewReaderSize(src, 4096), rem: fi.Size()}
	return readSidecarHeader(r)
}

// StaleHeader reports whether a sidecar described by h was built for an
// incompatible index layout. Version 2+ sidecars written by deja carry non-zero
// per-record identities and resolve across record-log rewrites.
func StaleHeader(dir string, h SidecarHeader) bool {
	if h.Count == 0 || h.Version >= 2 {
		return false
	}
	gen, err := index.Generation(dir)
	if err != nil {
		return true
	}
	return !sameLayout(h.Generation, gen)
}
