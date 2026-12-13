package usage

import "testing"

// One consumer session that recalls the same past session twice is one re-use,
// not two: WornSessions feeds wornBoost, and counting the same pair twice made
// a chatty agent look like a heavy re-user. Untagged events keep counting every
// time, because nothing identifies the consumer for them (#6629).
func TestWornSessionsDeduplicatesByConsumerSession(t *testing.T) {
	dir := t.TempDir()
	RecordDigestInto(dir, KindRecall, "d1", "agent-1", 1, 10, nil, "s1")
	RecordDigestInto(dir, KindRecall, "d1", "agent-1", 1, 10, nil, "s1")
	if got := WornSessions(dir); got["s1"] != 1 {
		t.Fatalf("same consumer recalled s1 twice: worn = %v, want s1 counted once", got)
	}

	untagged := t.TempDir()
	RecordServedSessions(untagged, KindRecall, 10, 1, false, 0, []string{"s1"})
	RecordServedSessions(untagged, KindRecall, 10, 1, false, 0, []string{"s1"})
	if got := WornSessions(untagged); got["s1"] != 2 {
		t.Fatalf("untagged recalls must keep counting each event: worn = %v", got)
	}
}
