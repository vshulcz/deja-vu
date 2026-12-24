package evidence

import "testing"

func TestIsMiddleOmittedMarkerShortOverlapNoPanic(t *testing.T) {
	if isMiddleOmittedMarker("...[middle omitted]...") {
		t.Fatal("overlapping prefix/suffix marker must return false without panicking")
	}
	if !isMiddleOmittedMarker("...[middle 42 bytes omitted]...") {
		t.Fatal("valid middle omitted marker should return true")
	}
	if isMiddleOmittedMarker("...[middle [nested] omitted]...") {
		t.Fatal("marker containing brackets must return false")
	}
}
