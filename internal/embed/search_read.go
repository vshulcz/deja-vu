package embed

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/vault"
)

var (
	errSearchSnapshotChanged    = errors.New("search vector snapshot changed during read")
	errSearchMappingUnavailable = errors.New("search vector mapping unavailable")
)

type searchMapping struct {
	file  *os.File
	info  os.FileInfo
	data  []byte
	unmap func()
}

func (m *searchMapping) close() {
	m.unmap()
	_ = m.file.Close()
}
func (m *searchMapping) validate() error {
	// Vault Init publishes the config before migrating all plaintext sidecars.
	// SealTree may concurrently zero the old inode; do not serve modified scores.
	if vault.Enabled() {
		return errSearchSnapshotChanged
	}
	st, err := m.file.Stat()
	if err != nil || st.Size() != m.info.Size() || !st.ModTime().Equal(m.info.ModTime()) || st.Mode().Perm()&0o022 != 0 {
		return errSearchSnapshotChanged
	}
	return nil
}

// Cache only parsed metadata and offsets. No cached byte slice refers to a
// mapping, and no mapping or file descriptor is retained between active reads.
// Opening the file before looking at the cache binds the metadata to that inode.
var searchMetadataMemo struct {
	sync.Mutex
	path       string
	info       os.FileInfo
	sidecar    Sidecar
	timer      *time.Timer
	generation uint64
}

func clearSearchMetadataLocked() {
	searchMetadataMemo.generation++
	if searchMetadataMemo.timer != nil {
		searchMetadataMemo.timer.Stop()
		searchMetadataMemo.timer = nil
	}
	searchMetadataMemo.path, searchMetadataMemo.info, searchMetadataMemo.sidecar = "", nil, Sidecar{}
}
func releaseSearchMetadata() {
	searchMetadataMemo.Lock()
	defer searchMetadataMemo.Unlock()
	clearSearchMetadataLocked()
}

var searchMetadataIdle = 2 * time.Minute

func touchSearchMetadataLocked() {
	searchMetadataMemo.generation++
	gen := searchMetadataMemo.generation
	if searchMetadataMemo.timer != nil {
		searchMetadataMemo.timer.Stop()
	}
	searchMetadataMemo.timer = time.AfterFunc(searchMetadataIdle, func() {
		searchMetadataMemo.Lock()
		defer searchMetadataMemo.Unlock()
		if searchMetadataMemo.generation == gen {
			clearSearchMetadataLocked()
		}
	})
}
func sameSearchFile(a, b os.FileInfo) bool {
	if a == nil || b == nil || !os.SameFile(a, b) || a.Size() != b.Size() || !a.ModTime().Equal(b.ModTime()) || a.Mode() != b.Mode() {
		return false
	}
	as, an, ok := searchChangeTime(a)
	bs, bn, ok2 := searchChangeTime(b)
	return ok && ok2 && as == bs && an == bn
}
func metadataForSearch(path string, m *searchMapping) (Sidecar, error) {
	searchMetadataMemo.Lock()
	defer searchMetadataMemo.Unlock()
	if err := m.validate(); err != nil {
		return Sidecar{}, err
	}
	if searchMetadataMemo.path == path && sameSearchFile(searchMetadataMemo.info, m.info) {
		touchSearchMetadataLocked()
		return searchMetadataMemo.sidecar, nil
	}
	car, err := decodeMappedSearch(m.data)
	if err != nil {
		return Sidecar{}, err
	}
	if vErr := m.validate(); vErr != nil {
		return Sidecar{}, vErr
	}
	// The cached vectors contain offsets only; release the mapping reference.
	car.searchData = nil
	searchMetadataMemo.path, searchMetadataMemo.info, searchMetadataMemo.sidecar = path, m.info, car
	touchSearchMetadataLocked()
	return car, nil
}

// ReadSearch keeps a read-only mapped view only for this search. Its metadata
// can be reused for unchanged file identities; release after the final access.
func ReadSearch(dir string) (Sidecar, func(), error) {
	dek, err := vault.CheckUnlocked(dir)
	if len(dek) > 0 || err != nil || atomicfile.SharedGroup(Path(dir)) {
		clear(dek)
		releaseSearchMetadata()
		return heapSearch(dir)
	}
	path := Path(dir)
	m, err := mapSearchFile(path)
	if errors.Is(err, errSearchMappingUnavailable) {
		return heapSearch(dir)
	}
	if err != nil {
		return Sidecar{}, func() {}, err
	}
	car, err := metadataForSearch(path, m)
	if err != nil {
		m.close()
		return Sidecar{}, func() {}, err
	}
	car.searchData = m.data
	car.searchValidate = m.validate
	return car, sync.OnceFunc(m.close), nil
}

func heapSearch(dir string) (Sidecar, func(), error) {
	car, err := Read(dir)
	return car, func() {}, err
}

func decodeMappedSearch(data []byte) (Sidecar, error) {
	reader := bytes.NewReader(data)
	r := &sidecarReader{r: reader, rem: int64(len(data))}
	car, err := readSidecar(r, false, func(r *sidecarReader, v *Vector, n int64) error {
		start := int64(len(data)) - r.rem
		v.encodedStart = start
		for i := start; i < start+n; i += 4 {
			f := float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i:])))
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
	if err == nil {
		car.searchData = data
	}
	return car, err
}
func (s Sidecar) validateSearch() error {
	if s.searchValidate == nil {
		return nil
	}
	return s.searchValidate()
}

func (s Sidecar) similarity(v Vector, a []float32) float64 {
	if s.searchData == nil {
		return Cosine(a, v.Values)
	}
	if len(a) == 0 || len(a) != s.Dim {
		return 0
	}
	encoded := s.searchData[v.encodedStart : v.encodedStart+int64(s.Dim)*4]
	var dot, aa, bb float64
	for i, val := range a {
		x := float64(val)
		y := float64(math.Float32frombits(binary.LittleEndian.Uint32(encoded[i*4:])))
		if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
			return 0
		}
		dot += x * y
		aa += x * x
		bb += y * y
	}
	return finishCosine(dot, aa, bb)
}
