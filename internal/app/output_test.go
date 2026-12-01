package app

import "testing"

func TestResolveSessionSlice(t *testing.T) {
	if TerminalLargeSessionThreshold != 1000 {
		t.Fatalf("TerminalLargeSessionThreshold = %d, want 1000", TerminalLargeSessionThreshold)
	}

	cases := []struct {
		name          string
		mode          OutputMode
		total         int
		offset        int
		limit         int
		explicitSlice bool
		want          SliceWindow
	}{
		{
			name:          "JSON mode unsliced never caps large session or suggests hint",
			mode:          ModeJSON,
			total:         2500,
			offset:        0,
			limit:         0,
			explicitSlice: false,
			want: SliceWindow{
				Offset:            0,
				Limit:             2500,
				Total:             2500,
				Sliced:            false,
				SuggestSliceFlags: false,
			},
		},
		{
			name:          "JSON mode explicit slice preserves offset and limit",
			mode:          ModeJSON,
			total:         2500,
			offset:        10,
			limit:         50,
			explicitSlice: true,
			want: SliceWindow{
				Offset:            10,
				Limit:             50,
				Total:             2500,
				Sliced:            true,
				SuggestSliceFlags: false,
			},
		},
		{
			name:          "Terminal mode at threshold does not suggest slice flags",
			mode:          ModeTerminal,
			total:         1000,
			offset:        0,
			limit:         0,
			explicitSlice: false,
			want: SliceWindow{
				Offset:            0,
				Limit:             1000,
				Total:             1000,
				Sliced:            false,
				SuggestSliceFlags: false,
			},
		},
		{
			name:          "Terminal mode above threshold suggests slice flags",
			mode:          ModeTerminal,
			total:         1001,
			offset:        0,
			limit:         0,
			explicitSlice: false,
			want: SliceWindow{
				Offset:            0,
				Limit:             1001,
				Total:             1001,
				Sliced:            false,
				SuggestSliceFlags: true,
			},
		},
		{
			name:          "Terminal mode explicit slice does not suggest flags",
			mode:          ModeTerminal,
			total:         1500,
			offset:        5,
			limit:         20,
			explicitSlice: true,
			want: SliceWindow{
				Offset:            5,
				Limit:             20,
				Total:             1500,
				Sliced:            true,
				SuggestSliceFlags: false,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveSessionSlice(tc.mode, tc.total, tc.offset, tc.limit, tc.explicitSlice)
			if got != tc.want {
				t.Errorf("ResolveSessionSlice() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
