package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParsePrimitivesInt64Of(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  int64
	}{
		{"NaN", math.NaN(), 0},
		{"positive infinity", math.Inf(1), 0},
		{"negative infinity", math.Inf(-1), 0},
		{"positive overflow", 1e25, 0},
		{"negative overflow", -1e25, 0},
		{"exclusive upper bound", float64(0x1p63), 0},
		{"below upper bound", math.Nextafter(0x1p63, 0), 9223372036854774784},
		{"inclusive lower bound", float64(-0x1p63), math.MinInt64},
		{"below lower bound", math.Nextafter(-0x1p63, math.Inf(-1)), 0},
		{"above lower bound", math.Nextafter(-0x1p63, 0), -9223372036854774784},
		{"positive fraction", 42.9, 42},
		{"negative fraction", -42.9, -42},
		{"integer", int(42), 42},
		{"maximum integer", int64(math.MaxInt64), math.MaxInt64},
		{"minimum integer", int64(math.MinInt64), math.MinInt64},
		{"maximum string", " 9223372036854775807 ", math.MaxInt64},
		{"minimum string", "\t-9223372036854775808\n", math.MinInt64},
		{"string overflow", "9223372036854775808", 0},
		{"string underflow", "-9223372036854775809", 0},
		{"fractional string", "42.9", 0},
		{"invalid string", "no number", 0},
		{"maximum JSON integer", json.Number("9223372036854775807"), math.MaxInt64},
		{"minimum JSON integer", json.Number("-9223372036854775808"), math.MinInt64},
		{"JSON integer overflow", json.Number("9223372036854775808"), 0},
		{"JSON integer underflow", json.Number("-9223372036854775809"), 0},
		{"JSON fraction", json.Number("-42.9"), -42},
		{"JSON exponent", json.Number("4.2e1"), 42},
		{"JSON large mantissa", json.Number("100000000000000000000e-18"), 100},
		{"JSON negative large mantissa", json.Number("-100000000000000000000e-18"), -100},
		{"JSON NaN", json.Number("NaN"), 0},
		{"JSON infinity", json.Number("+Inf"), 0},
		{"JSON float overflow", json.Number("1e25"), 0},
		{"JSON float underflow", json.Number("-1e25"), 0},
		{"JSON upper bound", json.Number("9.223372036854776e18"), 0},
		{"JSON lower bound", json.Number("-9.223372036854776e18"), math.MinInt64},
		{"invalid JSON number", json.Number("invalid"), 0},
		{"missing", nil, 0},
		{"other type", true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := int64Of(tt.value); got != tt.want {
				t.Fatalf("int64Of(%v) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestParsePrimitivesWithStderr(t *testing.T) {
	cause := errors.New("sqlite failed")
	if got := withStderr(cause, nil); !errors.Is(got, cause) || got.Error() != cause.Error() {
		t.Fatalf("nil buffer: got %v, want original error", got)
	}
	tests := []struct{ name, input, want string }{
		{"empty", "", ""},
		{"whitespace", " \t\r\n ", ""},
		{"first line", " first line \r\nsecond line", "first line"},
		{"ASCII limit", strings.Repeat("a", 200), strings.Repeat("a", 200)},
		{"ASCII truncated", strings.Repeat("a", 201), strings.Repeat("a", 200) + "…"},
		{"CJK 80 runes", strings.Repeat("界", 80), strings.Repeat("界", 80)},
		{"CJK 200 runes", strings.Repeat("界", 200), strings.Repeat("界", 200)},
		{"CJK truncated", strings.Repeat("界", 201), strings.Repeat("界", 200) + "…"},
		{"emoji limit", strings.Repeat("🙂", 200), strings.Repeat("🙂", 200)},
		{"mixed truncated", strings.Repeat("a界", 101), strings.Repeat("a界", 100) + "…"},
		{"trim truncated prefix", strings.Repeat("a", 199) + " b", strings.Repeat("a", 199) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := withStderr(cause, bytes.NewBufferString(tt.input))
			if !errors.Is(got, cause) {
				t.Fatalf("lost wrapped error: %v", got)
			}
			if tt.want == "" {
				if got.Error() != cause.Error() {
					t.Fatalf("got %v, want original error", got)
				}
			} else if want := tt.want + " (sqlite failed)"; got.Error() != want {
				t.Fatalf("got %q, want %q", got.Error(), want)
			}
		})
	}
}

func FuzzParsePrimitives(f *testing.F) {
	for _, seed := range []struct {
		number  float64
		stderr  string
		integer int64
	}{
		{0, "", 0}, {42.9, "first\nsecond", 42}, {math.NaN(), "invalid", -42},
		{math.Inf(1), strings.Repeat("界", 80), math.MaxInt64},
		{math.Inf(-1), strings.Repeat("界", 200), math.MinInt64},
		{0x1p63, strings.Repeat("界", 201), 1}, {-0x1p63, "\xff\xfe", -1},
		{math.Nextafter(0x1p63, 0), strings.Repeat("a", 201), 2147483648},
		{-1e25, " \t\n", -2147483649},
	} {
		f.Add(seed.number, seed.stderr, seed.integer)
	}
	f.Fuzz(func(t *testing.T, number float64, raw string, integer int64) {
		// big.Float gives an independent exact reference for finite binary floats.
		var want int64
		if !math.IsNaN(number) && !math.IsInf(number, 0) {
			value := new(big.Float).SetFloat64(number)
			lower := new(big.Float).SetInt64(math.MinInt64)
			upper := new(big.Float).SetInt(new(big.Int).Lsh(big.NewInt(1), 63))
			if value.Cmp(lower) >= 0 && value.Cmp(upper) < 0 {
				want, _ = value.Int64()
			}
		}
		for _, value := range []any{number, json.Number(strconv.FormatFloat(number, 'g', -1, 64))} {
			if got := int64Of(value); got != want {
				t.Fatalf("int64Of(%v) = %d, want %d", value, got, want)
			}
		}
		decimal := strconv.FormatInt(integer, 10)
		for _, value := range []any{decimal, json.Number(decimal)} {
			if got := int64Of(value); got != integer {
				t.Fatalf("integer round trip %q = %d, want %d", decimal, got, integer)
			}
		}
		int64Of(raw)
		cause := errors.New("sqlite failed")
		got := withStderr(cause, bytes.NewBufferString(raw))
		if !errors.Is(got, cause) {
			t.Fatalf("lost wrapped error: %v", got)
		}
		if !utf8.ValidString(raw) {
			return
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			if got.Error() != cause.Error() {
				t.Fatalf("empty stderr: got %v, want original error", got)
			}
			return
		}
		if i := strings.IndexAny(line, "\r\n"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		runes := []rune(line)
		if len(runes) > 200 {
			line = strings.TrimSpace(string(runes[:200])) + "…"
		}
		if expected := line + " (sqlite failed)"; got.Error() != expected {
			t.Fatalf("stderr = %q, want %q", got.Error(), expected)
		}
	})
}
