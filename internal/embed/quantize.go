package embed

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// sidecarEncoding is the payload encoding byte carried by a DJV1 version 4
// header. Version 3 and earlier store float32 payloads without the byte.
type sidecarEncoding uint8

const (
	sidecarEncodingFloat32 sidecarEncoding = 0
	sidecarEncodingInt8    sidecarEncoding = 1
)

// parseSidecarEncoding maps the opt-in quantize setting to a sidecar encoding.
// Empty means the default float32 layout.
func parseSidecarEncoding(s string) (sidecarEncoding, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "float32":
		return sidecarEncodingFloat32, nil
	case "int8":
		return sidecarEncodingInt8, nil
	default:
		return sidecarEncodingFloat32, fmt.Errorf("invalid quantize setting %q (want \"float32\" or \"int8\")", s)
	}
}

// quantizeInt8 stores values as a symmetric int8 payload with one scale per
// vector: each element is round(values[i] / scale) in [-127, 127] and reads
// back as float32(q[i]) * scale. Scale is max|values| / 127, so the largest
// magnitude uses the full range, sign is kept, and zero stays zero. An
// all-zero (or subnormal) vector keeps scale 0. When max|values| / 127 rounds
// up so that 127*scale would exceed math.MaxFloat32, scale is stepped down one
// ULP so dequantized values stay finite. Non-finite inputs return an error.
func quantizeInt8(values []float32) ([]int8, float32, error) {
	q := make([]int8, len(values))
	var maxAbs float32
	for i, v := range values {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, 0, fmt.Errorf("cannot quantize non-finite value at index %d", i)
		}
		if a := float32(math.Abs(f)); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs == 0 {
		return q, 0, nil
	}
	scale := maxAbs / 127
	if scale == 0 {
		return q, 0, nil
	}
	// Step down one ULP at a time until 127*scale fits in float32; rounding
	// maxAbs/127 up can otherwise push the dequantized maximum to +Inf.
	for float64(scale)*127 > float64(math.MaxFloat32) {
		scale = math.Nextafter32(scale, 0)
	}
	inv := 1 / float64(scale)
	for i, v := range values {
		n := math.Round(float64(v) * inv)
		switch {
		case n > 127:
			n = 127
		case n < -127:
			n = -127
		}
		q[i] = int8(n)
	}
	return q, scale, nil
}

// validInt8Scale reports whether scale is non-negative, finite, and small
// enough that 127*scale stays a finite float32 after dequantization.
func validInt8Scale(scale float32) bool {
	return scale >= 0 && !math.IsNaN(float64(scale)) && !math.IsInf(float64(scale), 0) &&
		float64(scale)*127 <= float64(math.MaxFloat32)
}

// validateInt8Payload checks that q and scale can be read back and dequantized
// to finite float32 values: codes lie in [-127, 127] and scale is valid, with
// zero scale allowed only for an all-zero payload.
func validateInt8Payload(q []int8, scale float32) error {
	if !validInt8Scale(scale) {
		return errors.New("invalid scale")
	}
	var nonzero bool
	for _, v := range q {
		if v < -127 { // -128 is the only int8 value outside [-127, 127]
			return errors.New("out-of-range int8 code")
		}
		if v != 0 {
			nonzero = true
		}
	}
	if scale == 0 && nonzero {
		return errors.New("invalid scale")
	}
	return nil
}

// dequantizeInt8 rebuilds the float32 values stored by quantizeInt8.
func dequantizeInt8(q []int8, scale float32) []float32 {
	out := make([]float32, len(q))
	for i, v := range q {
		out[i] = float32(v) * scale
	}
	return out
}

// int8Norm is the Euclidean norm of the int8 codes alone. The stored scale
// multiplies it on dequantization and cancels in cosine similarity, so the
// compact payload can be scored without expanding it.
func int8Norm(q []int8) float64 {
	var sum float64
	for _, v := range q {
		x := float64(v)
		sum += x * x
	}
	return math.Sqrt(sum)
}

// cosineInt8 scores query against an int8 payload (and the square root of its
// squared code norm) as if it were dequantized to float32(q[i])*scale. For
// cosine the scale cancels; invalid query values and empty or zero vectors
// score 0, as in Cosine.
func cosineInt8(query []float32, q []int8, qnorm float64) float64 {
	if len(query) != len(q) || len(q) == 0 || qnorm <= 0 || math.IsNaN(qnorm) || math.IsInf(qnorm, 0) {
		return 0
	}
	var dot, qq float64
	for i, y32 := range query {
		y := float64(y32)
		if math.IsNaN(y) || math.IsInf(y, 0) {
			return 0
		}
		dot += float64(q[i]) * y
		qq += y * y
	}
	if qq <= 0 || math.IsNaN(dot) || math.IsInf(dot, 0) || math.IsNaN(qq) || math.IsInf(qq, 0) {
		return 0
	}
	denom := qnorm * math.Sqrt(qq)
	if denom <= 0 || math.IsNaN(denom) || math.IsInf(denom, 0) {
		return 0
	}
	c := dot / denom
	if math.IsNaN(c) || math.IsInf(c, 0) {
		return 0
	}
	return c
}
