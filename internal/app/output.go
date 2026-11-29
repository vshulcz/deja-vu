package app

// OutputMode distinguishes interactive terminal formatting from structured JSON output.
type OutputMode string

const (
	// ModeTerminal formats human-oriented output with size hints for very large sessions.
	ModeTerminal OutputMode = "terminal"
	// ModeJSON emits machine-readable output without implicit terminal truncation or hints.
	ModeJSON OutputMode = "json"
)

// TerminalLargeSessionThreshold is the message count above which terminal show suggests slicing flags.
const TerminalLargeSessionThreshold = 1000

// SliceWindow describes the message slice and hint behavior resolved for a session view.
type SliceWindow struct {
	Offset            int
	Limit             int
	Total             int
	Sliced            bool
	SuggestSliceFlags bool
}

// ResolveSessionSlice computes the output message window for ModeTerminal or ModeJSON.
func ResolveSessionSlice(mode OutputMode, total, offset, limit int, explicitSlice bool) SliceWindow {
	if explicitSlice {
		return SliceWindow{
			Offset:            offset,
			Limit:             limit,
			Total:             total,
			Sliced:            true,
			SuggestSliceFlags: false,
		}
	}
	return SliceWindow{
		Offset:            0,
		Limit:             total,
		Total:             total,
		Sliced:            false,
		SuggestSliceFlags: mode == ModeTerminal && total > TerminalLargeSessionThreshold,
	}
}
