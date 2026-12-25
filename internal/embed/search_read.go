package embed

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// ReadSearch keeps a read-only view of the plaintext sidecar for the duration
// of a search, without allocating a private float32 slice for each vector.
// The caller must call release after its last use, and not retain the vectors.
// The encrypted and unsupported-platform paths keep the existing heap reader.
func ReadSearch(dir string) (Sidecar, func(), error) {
	dek, err := vault.CheckUnlocked(dir)
	if len(dek) > 0 || err != nil || atomicfile.SharedGroup(Path(dir)) {
		clear(dek)
		return heapSearch(dir)
	}
	data, release, err := mapSearchFile(Path(dir))
	if err != nil {
		return Sidecar{}, func() {}, err
	}
	if data == nil {
		return heapSearch(dir)
	}
	car, err := decodeMappedSearch(data)
	if err != nil {
		release()
		return Sidecar{}, func() {}, err
	}
	return car, release, nil
}

func heapSearch(dir string) (Sidecar, func(), error) {
	car, err := Read(dir)
	return car, func() {}, err
}

func decodeMappedSearch(data []byte) (Sidecar, error) {
	reader := bytes.NewReader(data)
	r := &sidecarReader{r: reader, rem: int64(len(data))}
	return readSidecar(r, false, func(r *sidecarReader, v *Vector, n int64) error {
		start := int64(len(data)) - r.rem
		v.encoded = data[start : start+n : start+n]
		for i := 0; i < len(v.encoded); i += 4 {
			f := float64(math.Float32frombits(binary.LittleEndian.Uint32(v.encoded[i:])))
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return errors.New("vector sidecar contains non-finite value")
			}
		}
		if _, err := reader.Seek(n, io.SeekCurrent); err != nil {
			return err
		}
		r.rem -= n
		return nil
	})
}

func (v Vector) similarity(a []float32) float64 {
	if v.encoded == nil {
		return Cosine(a, v.Values)
	}
	if len(a) == 0 || len(a) != len(v.encoded)/4 {
		return 0
	}
	var dot, aa, bb float64
	for i, val := range a {
		x := float64(val)
		y := float64(math.Float32frombits(binary.LittleEndian.Uint32(v.encoded[i*4:])))
		if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
			return 0
		}
		dot += x * y
		aa += x * x
		bb += y * y
	}
	return finishCosine(dot, aa, bb)
}
