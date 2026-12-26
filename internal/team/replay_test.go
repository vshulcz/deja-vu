package team

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReplayShardsMergeTopicRetractPromoteAndTTL(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	shardAlex := stringsJoinLines(
		// Initial unverified gotcha later promoted via TargetID verify event.
		`{"v":1,"id":"tm_g1","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"2026-12-01T10:00:00Z","kind":"gotcha","summary":"Pass -tags=fts5 to test index","status":"unverified","files":[{"path":"Makefile","blob":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`,
		// Initial topic revision v1.
		`{"v":1,"id":"tm_t1","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"2026-12-02T10:00:00Z","kind":"topic","topic_key":"auth/jwt","summary":"JWT v1 uses HS256","body":"Legacy HS256","status":"verified"}`,
		// Retracted decision.
		`{"v":1,"id":"tm_r1","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"2026-12-03T10:00:00Z","kind":"decision","summary":"Use XML config","status":"verified"}`,
		// Expired handoff (20 days old with default 14d TTL).
		`{"v":1,"id":"tm_h_old","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"2026-11-20T10:00:00Z","kind":"handoff","summary":"Old migration handoff","status":"verified"}`,
		// Active handoff (2 days old).
		`{"v":1,"id":"tm_h_new","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"2026-12-15T10:00:00Z","kind":"handoff","summary":"Finish webhook retry test","status":"verified"}`,
		// Peer-corroborated card #1 from alex on shared topic.
		`{"v":1,"id":"tm_peer1","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"2026-12-04T09:00:00Z","kind":"gotcha","topic_key":"db/pool","summary":"Cap postgres max conns at 20","status":"unverified"}`,
	)

	shardSam := stringsJoinLines(
		// Topic revision v2 supersedes tm_t1.
		`{"v":1,"id":"tm_t2","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"sam-222222","ts":"2026-12-05T10:00:00Z","kind":"topic","topic_key":"auth/jwt","summary":"JWT v2 uses EdDSA","body":"Rotated to EdDSA","status":"verified"}`,
		// Retraction of tm_r1.
		`{"v":1,"id":"tm_del1","op":"retract","team_id":"acme","project_key":"github.com/acme/api","author":"sam-222222","ts":"2026-12-06T10:00:00Z","target_id":"tm_r1","reason":"superseded by yaml"}`,
		// Explicit human verify of tm_g1.
		`{"v":1,"id":"tm_ver1","op":"upsert","target_id":"tm_g1","team_id":"acme","project_key":"github.com/acme/api","author":"sam-222222","ts":"2026-12-07T10:00:00Z","kind":"gotcha","summary":"Pass -tags=fts5 to test index","status":"verified","confirmations":["sam-222222"]}`,
		// Peer corroboration #2 from sam on topic db/pool -> promotes to verified.
		`{"v":1,"id":"tm_peer2","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"sam-222222","ts":"2026-12-08T09:00:00Z","kind":"gotcha","topic_key":"db/pool","summary":"Cap postgres max conns at 20","status":"unverified"}`,
	)

	res, err := ReplayShards([]ShardInput{
		{Path: "shards/sam-222222.jsonl", Data: []byte(shardSam)},
		{Path: "shards/alex-111111.jsonl", Data: []byte(shardAlex)},
	}, ReplayOptions{Now: now})
	if err != nil {
		t.Fatalf("ReplayShards failed: %v", err)
	}

	byID := make(map[string]Card, len(res.Cards))
	for _, c := range res.Cards {
		byID[c.ID] = c
	}

	if _, ok := byID["tm_r1"]; ok {
		t.Fatal("retracted card tm_r1 must not appear in active cards")
	}
	if _, ok := byID["tm_t1"]; ok {
		t.Fatal("superseded topic tm_t1 must not appear as active card")
	}
	if t2, ok := byID["tm_t2"]; !ok {
		t.Fatal("latest topic tm_t2 missing")
	} else {
		if t2.Summary != "JWT v2 uses EdDSA" || len(t2.Supersedes) != 1 || t2.Supersedes[0] != "tm_t1" {
			t.Fatalf("unexpected topic v2 card: %+v", t2)
		}
		if t2.CreatedTS != "2026-12-02T10:00:00Z" || t2.UpdatedTS != "2026-12-05T10:00:00Z" {
			t.Fatalf("unexpected topic timestamps: created=%q updated=%q", t2.CreatedTS, t2.UpdatedTS)
		}
	}

	if g1, ok := byID["tm_g1"]; !ok {
		t.Fatal("verified target card tm_g1 missing")
	} else if g1.Status != StatusVerified || len(g1.Confirmations) < 2 {
		t.Fatalf("tm_g1 expected verified with >=2 confirmations, got status=%q confirmations=%v", g1.Status, g1.Confirmations)
	}

	if peer, ok := byID["tm_peer2"]; !ok {
		t.Fatal("corroborated topic card tm_peer2 missing")
	} else if peer.Status != StatusVerified || len(peer.Confirmations) != 2 {
		t.Fatalf("peer corroborated card expected verified with 2 confirmations, got status=%q confirmations=%v", peer.Status, peer.Confirmations)
	}

	if _, ok := byID["tm_h_old"]; ok {
		t.Fatal("expired handoff tm_h_old must be excluded by default")
	}
	if _, ok := byID["tm_h_new"]; !ok {
		t.Fatal("active handoff tm_h_new missing")
	}

	// Deterministic order independent of input slice order.
	resRev, err := ReplayShards([]ShardInput{
		{Path: "shards/alex-111111.jsonl", Data: []byte(shardAlex)},
		{Path: "shards/sam-222222.jsonl", Data: []byte(shardSam)},
	}, ReplayOptions{Now: now, IncludeExpired: true})
	if err != nil {
		t.Fatalf("ReplayShards(IncludeExpired) failed: %v", err)
	}
	var sawOldExpired bool
	for _, c := range resRev.Cards {
		if c.ID == "tm_h_old" {
			sawOldExpired = true
			if !c.Expired {
				t.Fatal("tm_h_old expected Expired=true")
			}
		}
	}
	if !sawOldExpired {
		t.Fatal("expected tm_h_old when IncludeExpired=true")
	}
}

func TestReplayShardsSameSecondAndClockSkewCausalOrder(t *testing.T) {
	now := time.Date(2026, 12, 18, 13, 6, 0, 0, time.UTC)
	tsSame := "2026-12-18T13:05:11Z"
	tsEarlier := "2026-12-18T13:05:09Z"

	// Put base cards with lexicographically higher IDs and lower-ID verify/retract
	// events in separate shards and reverse input order to stress tie-breaking and skew.
	shardAlice := stringsJoinLines(
		// Same-second unverified card created by Alice; Bob's verify ID sorts lower.
		`{"v":1,"id":"tm_zzzz00000001","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alice-111111","ts":"`+tsSame+`","kind":"fix","summary":"Bump pool timeout","status":"unverified"}`,
		// Base card whose verify event arrives with an earlier clock-skewed timestamp.
		`{"v":1,"id":"tm_zzzz00000004","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alice-111111","ts":"`+tsSame+`","kind":"gotcha","summary":"Pass -tags=fts5","status":"unverified"}`,
		// Topic card retracted at same timestamp (retract ID sorts lower than card ID).
		`{"v":1,"id":"tm_zzzz00000002","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alice-111111","ts":"`+tsSame+`","kind":"topic","topic_key":"cache/policy","summary":"Old cache policy","status":"verified"}`,
		// Later active topic revision on same topic_key.
		`{"v":1,"id":"tm_zzzz00000005","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alice-111111","ts":"2026-12-18T13:05:15Z","kind":"topic","topic_key":"cache/policy","summary":"New cache policy","status":"verified"}`,
		// Two topic revisions in the same shard within the same second; line 2 must win despite lower ID.
		`{"v":1,"id":"tm_zzzz00000003","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alice-111111","ts":"`+tsSame+`","kind":"topic","topic_key":"db/driver","summary":"Topic rev 1","status":"verified"}`,
		`{"v":1,"id":"tm_000000000003","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alice-111111","ts":"`+tsSame+`","kind":"topic","topic_key":"db/driver","summary":"Topic rev 2","status":"verified"}`,
	)

	shardBob := stringsJoinLines(
		// Same-second verify whose ID sorts lower than tm_zzzz00000001.
		`{"v":1,"id":"tm_000000000001","op":"upsert","target_id":"tm_zzzz00000001","team_id":"acme","project_key":"github.com/acme/api","author":"bob-222222","ts":"`+tsSame+`","kind":"fix","summary":"Bump pool timeout","status":"verified","confirmations":["bob-222222"]}`,
		// Clock-skewed verify with earlier TS than base card tm_zzzz00000004.
		`{"v":1,"id":"tm_000000000004","op":"upsert","target_id":"tm_zzzz00000004","team_id":"acme","project_key":"github.com/acme/api","author":"bob-222222","ts":"`+tsEarlier+`","kind":"gotcha","summary":"Pass -tags=fts5","status":"verified","confirmations":["bob-222222"]}`,
		// Same-second retract whose ID sorts lower than tm_zzzz00000002.
		`{"v":1,"id":"tm_000000000002","op":"retract","target_id":"tm_zzzz00000002","team_id":"acme","project_key":"github.com/acme/api","author":"bob-222222","ts":"`+tsSame+`","reason":"withdrawn"}`,
	)

	res, err := ReplayShards([]ShardInput{
		{Path: "shards/bob-222222.jsonl", Data: []byte(shardBob)},
		{Path: "shards/alice-111111.jsonl", Data: []byte(shardAlice)},
	}, ReplayOptions{Now: now})
	if err != nil {
		t.Fatalf("ReplayShards failed: %v", err)
	}

	byID := make(map[string]Card, len(res.Cards))
	for _, c := range res.Cards {
		byID[c.ID] = c
	}

	if c1, ok := byID["tm_zzzz00000001"]; !ok {
		t.Fatal("same-second card tm_zzzz00000001 missing")
	} else if c1.Status != StatusVerified || len(c1.Confirmations) != 2 {
		t.Fatalf("tm_zzzz00000001 expected verified with 2 confirmations, got status=%q confirmations=%v", c1.Status, c1.Confirmations)
	}

	if c4, ok := byID["tm_zzzz00000004"]; !ok {
		t.Fatal("skew-verified card tm_zzzz00000004 missing")
	} else if c4.Status != StatusVerified || len(c4.Confirmations) != 2 || c4.UpdatedTS != tsSame {
		t.Fatalf("tm_zzzz00000004 expected verified with 2 confirmations and updated=%q, got status=%q confirmations=%v updated=%q", tsSame, c4.Status, c4.Confirmations, c4.UpdatedTS)
	}

	if _, ok := byID["tm_zzzz00000002"]; ok {
		t.Fatal("retracted card tm_zzzz00000002 must not remain active")
	}
	if c5, ok := byID["tm_zzzz00000005"]; !ok {
		t.Fatal("active topic card tm_zzzz00000005 missing")
	} else if len(c5.Supersedes) != 0 {
		t.Fatalf("tm_zzzz00000005 must not supersede retracted card, got supersedes=%v", c5.Supersedes)
	}

	if _, ok := byID["tm_zzzz00000003"]; ok {
		t.Fatal("superseded same-second topic rev 1 should not remain active")
	}
	if rev2, ok := byID["tm_000000000003"]; !ok {
		t.Fatal("same-second topic rev 2 tm_000000000003 missing")
	} else if len(rev2.Supersedes) != 1 || rev2.Supersedes[0] != "tm_zzzz00000003" {
		t.Fatalf("tm_000000000003 expected supersedes=[tm_zzzz00000003], got %v", rev2.Supersedes)
	}
}

func TestReplaySameSecondTopicBodyRevisionAndDuplicateIdempotency(t *testing.T) {
	ts := "2026-12-20T10:00:00Z"
	ev1 := Event{
		V:          SchemaVersion,
		Op:         OpUpsert,
		TeamID:     "acme",
		ProjectKey: "github.com/acme/api",
		Author:     "alex-111111",
		TS:         ts,
		Kind:       KindTopic,
		TopicKey:   "auth/tokens",
		Summary:    "Rotate signing keys",
		Body:       "Version 1 body",
		Status:     StatusVerified,
	}
	ev1.ID = ComputeEventID(ev1)

	ev2 := ev1
	ev2.ID = ""
	ev2.Body = "Version 2 body"
	ev2.ID = ComputeEventID(ev2)

	if ev1.ID == ev2.ID {
		t.Fatalf("expected distinct event IDs for different bodies at same second, both got %q", ev1.ID)
	}

	raw1 := `{"v":1,"id":"` + ev1.ID + `","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"` + ts + `","kind":"topic","topic_key":"auth/tokens","summary":"Rotate signing keys","body":"Version 1 body","status":"verified"}`
	raw2 := `{"v":1,"id":"` + ev2.ID + `","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"` + ts + `","kind":"topic","topic_key":"auth/tokens","summary":"Rotate signing keys","body":"Version 2 body","status":"verified"}`
	rawNonTopic := `{"v":1,"id":"tm_dup_plain","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"` + ts + `","kind":"decision","summary":"Keep SQLite WAL","status":"verified","confirmations":["alex-111111","sam-222222"]}`
	rawNonTopicDup := `{"v":1,"id":"tm_dup_plain","op":"upsert","team_id":"acme","project_key":"github.com/acme/api","author":"alex-111111","ts":"` + ts + `","kind":"decision","summary":"Keep SQLite WAL","status":"unverified"}`

	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{name: "no_duplicate", lines: []string{raw1, raw2}},
		{name: "current_duplicate", lines: []string{raw1, raw2, raw2}},
		{name: "superseded_duplicate", lines: []string{raw1, raw2, raw1}},
		{name: "repeated_superseded_duplicate", lines: []string{raw1, raw2, raw1, raw1}},
		{name: "superseded_then_current_duplicate", lines: []string{raw1, raw2, raw1, raw2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := slices.Concat(tc.lines, []string{rawNonTopic, rawNonTopicDup})
			res, err := ReplayShards([]ShardInput{
				{Path: "shards/alex-111111.jsonl", Data: []byte(stringsJoinLines(lines...))},
			}, ReplayOptions{})
			if err != nil {
				t.Fatalf("ReplayShards failed: %v", err)
			}

			byID := make(map[string]Card, len(res.Cards))
			for _, c := range res.Cards {
				byID[c.ID] = c
			}

			if _, ok := byID[ev1.ID]; ok {
				t.Fatalf("expected superseded rev1 %s to be hidden", ev1.ID)
			}
			got2, ok := byID[ev2.ID]
			if !ok {
				t.Fatalf("expected active rev2 %s to survive duplicate replay (not self-superseded)", ev2.ID)
			}
			if got2.Body != "Version 2 body" {
				t.Fatalf("got2.Body = %q, want %q", got2.Body, "Version 2 body")
			}
			if len(got2.Supersedes) != 1 || got2.Supersedes[0] != ev1.ID {
				t.Fatalf("got2.Supersedes = %v, want [%s]", got2.Supersedes, ev1.ID)
			}

			gotPlain, ok := byID["tm_dup_plain"]
			if !ok {
				t.Fatal("duplicate non-topic card tm_dup_plain missing")
			}
			if gotPlain.Status != StatusVerified || len(gotPlain.Confirmations) != 2 {
				t.Fatalf("duplicate non-topic card lost verification: status=%q confirmations=%v", gotPlain.Status, gotPlain.Confirmations)
			}
		})
	}
}

func stringsJoinLines(lines ...string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}
