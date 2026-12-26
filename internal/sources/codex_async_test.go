package sources

import (
	"testing"
	"time"
)

func TestCodexAsyncMessages(t *testing.T) {
	hermeticEnv(t)
	const head = `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"id":"thread","cwd":"/w/app"}}
{"timestamp":"2026-10-01T09:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":"run tests"}}
`
	for _, tc := range []struct {
		name, tail, want string
	}{
		{"paginated", `{"timestamp":"2026-10-01T09:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"a","delivery":"async","phase":"final_answer","content":[{"type":"Text","text":"Which tests?\n- All\n- Unit"}],"questions":[{"title":"Which tests?","options":["All","Unit"]}]}}}
{"timestamp":"2026-10-01T09:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","phase":"commentary","content":[{"type":"Text","text":"working"}]}}}
{"timestamp":"2026-10-01T09:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","phase":"final_answer","content":[{"type":"Text","text":"done"}]}}}
{"timestamp":"2026-10-01T09:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","content":"done"}}
`, "assistant:Which tests?\n- All\n- Unit|assistant:done"},
		{"legacy", `{"timestamp":"2026-10-01T09:00:02Z","type":"event_msg","payload":{"type":"agent_message","delivery":"async","phase":"final_answer","message":"Need a fixture"}}
{"timestamp":"2026-10-01T09:00:03Z","type":"event_msg","payload":{"type":"user_message","message":"run tests"}}
`, "assistant:Need a fixture"},
		{"damaged", `{"timestamp":"2026-10-01T09:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","delivery":"async","phase":"final_answer","content":[{"type":"Text","text":"Retry?"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","delivery":"async","content":[{"type":"Text","text":42},{"type":"unknown","text":"skip"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","delivery":"async","questions":[{"title":"skip"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":`, "assistant:Retry?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeShape(t, "sessions/rollout-2026-10-01T09-00-00-abc.jsonl", head+tc.tail)
			for _, offset := range []int64{0, int64(len(head))} {
				ss, err := ParseCodexRolloutFromOffset(path, offset)
				if err != nil || len(ss) != 1 || ss[0].ID != "thread" {
					t.Fatalf("offset %d: sessions = %#v, err = %v", offset, ss, err)
				}
				want, first := tc.want, 0
				if offset == 0 {
					want, first = "user:run tests|"+want, 1
				}
				if got := roleSequence(ss); got != want {
					t.Errorf("offset %d: got %q, want %q", offset, got, want)
				} else if got := ss[0].Messages[first].Time.Format(time.RFC3339); got != "2026-10-01T09:00:02Z" {
					t.Errorf("offset %d: async timestamp = %s", offset, got)
				}
			}
		})
	}
}

func TestCodexAsyncKeepsEventOnlyTurns(t *testing.T) {
	hermeticEnv(t)
	path := writeShape(t, "sessions/rollout-2026-10-01T09-00-00-child.jsonl", `{"type":"session_meta","payload":{"id":"child","cwd":"/w/app"}}
{"type":"session_meta","payload":{"id":"parent"}}
{"type":"event_msg","payload":{"type":"agent_message","delivery":"async","message":"parent only"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":"parent reply"}}
{"type":"event_msg","payload":{"type":"thread_settings_applied"}}
{"timestamp":"2026-10-01T09:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"run tests"}}
{"timestamp":"2026-10-01T09:00:03Z","type":"compacted","payload":{"message":"summary"}}
{"timestamp":"2026-10-01T09:00:03Z","type":"event_msg","payload":{"type":"agent_message","delivery":"async","message":"Retry?"}}
{"timestamp":"2026-10-01T09:00:03Z","type":"event_msg","payload":{"type":"user_message","message":"yes"}}
`)
	ss, err := ParseCodexRollout(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := roleSequence(ss); got != "user:run tests|summary:summary|assistant:Retry?|user:yes" {
		t.Fatalf("messages = %q", got)
	}
}
