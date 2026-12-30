package index

import (
	"strings"
	"testing"
)

func TestSignalLinesStreamingEquivalence(t *testing.T) {
	pad := strings.Repeat("compiling example.go\n", 600)
	const stray = "\nwarning: stray\ncontext\n"
	fits := strings.Repeat("a", signalFloor) + stray + strings.Repeat("b", signalTail-len(stray))
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "below floor",
			in:   "error: short\ncontext\n",
			want: "error: short\ncontext\n",
		},
		{
			name: "exact floor unmatched",
			in:   strings.Repeat("a", signalFloor),
			want: strings.Repeat("a", signalFloor),
		},
		{
			name: "exact floor plus tail unmatched",
			in:   strings.Repeat("a", signalFloor+signalTail),
			want: strings.Repeat("a", signalFloor+signalTail),
		},
		{
			name: "exact floor plus tail matched",
			in:   fits,
			want: fits,
		},
		{
			name: "one byte past floor plus tail matched",
			in:   "x" + fits,
			want: "warning: stray\ncontext\n",
		},
		{
			name: "consecutive matches then context",
			in:   pad + "warning: one\nwarning: two\ncontext line\nignored line\n",
			want: "warning: one\nwarning: two\ncontext line\n",
		},
		{
			name: "match at EOF without trailing newline",
			in:   pad + "error: boom",
			want: "error: boom\n",
		},
		{
			name: "match at EOF with trailing newline",
			in:   pad + "error: boom\n",
			want: "error: boom\n\n",
		},
		{
			name: "match followed by non-match and another match",
			in:   pad + "FAIL: A\ndetail A\nnoise\npanic: B\ndetail B\n",
			want: "FAIL: A\ndetail A\npanic: B\ndetail B\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := signalLines(tc.in); got != tc.want {
				t.Fatalf("signalLines mismatch:\ngot:  %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func BenchmarkSignalLines(b *testing.B) {
	cases := []struct {
		name string
		line string
	}{
		{"quiet", "compiling example.go\n"},
		{"mixed", strings.Repeat("compiling example.go\n", 32) + "error: test\n"},
		{"dense", "warning\nwarning\ncontext\n"},
	}

	for _, tc := range cases {
		s := strings.Repeat(tc.line, 1_000_000/len(tc.line))
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = signalLines(s)
			}
		})
	}
}
