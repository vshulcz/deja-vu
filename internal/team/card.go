// Package team stores, redacts, syncs, and replays conflict-free team
// knowledge shards backed by plain Git repositories outside project trees.
package team

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// SchemaVersion is the current JSONL event format version.
	SchemaVersion = 1
	// MaxSummaryRunes caps single-line summaries for low-cost hook digests.
	MaxSummaryRunes = 240
	// MaxBodyBytes caps full Markdown card bodies expanded on read surfaces.
	MaxBodyBytes = 4096
	// DefaultHandoffTTLDays expires unrenewed handoff cards after two weeks.
	DefaultHandoffTTLDays = 14

	// OpUpsert creates, revises, or confirms a team knowledge card.
	OpUpsert = "upsert"
	// OpRetract tombstones a previously published card by ID.
	OpRetract = "retract"

	// KindDecision records an architecture or tooling decision.
	KindDecision = "decision"
	// KindGotcha records a recurring pitfall or non-obvious invariant.
	KindGotcha = "gotcha"
	// KindFix records an error signature paired with its verified remedy.
	KindFix = "fix"
	// KindTopic records a living specification revised by topic_key.
	KindTopic = "topic"
	// KindHandoff records a time-bounded open thread or stop point.
	KindHandoff = "handoff"

	// StatusUnverified marks machine-captured drafts pending confirmation.
	StatusUnverified = "unverified"
	// StatusVerified marks cards confirmed by explicit write, verify, or >=2 members.
	StatusVerified = "verified"

	// ModeAutopilot appends machine-captured candidates directly to the shard.
	ModeAutopilot = "autopilot"
	// ModeManual stages candidates in a local approval queue until approved.
	ModeManual = "manual"
)

// FileRef binds a team card to a repo-relative path and optional HEAD blob OID.
type FileRef struct {
	Path string `json:"path"`
	Blob string `json:"blob,omitempty"`
}

// Event represents one append-only JSONL record inside shards/<member>.jsonl.
type Event struct {
	V             int       `json:"v"`
	ID            string    `json:"id"`
	Op            string    `json:"op"`
	TeamID        string    `json:"team_id"`
	ProjectKey    string    `json:"project_key"`
	Author        string    `json:"author"`
	TS            string    `json:"ts"`
	Kind          string    `json:"kind,omitempty"`
	TopicKey      string    `json:"topic_key,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	Body          string    `json:"body,omitempty"`
	Files         []FileRef `json:"files,omitempty"`
	Commands      []string  `json:"commands,omitempty"`
	Status        string    `json:"status,omitempty"`
	Confirmations []string  `json:"confirmations,omitempty"`
	TTLDays       int       `json:"ttl_days,omitempty"`
	TargetID      string    `json:"target_id,omitempty"`
	Reason        string    `json:"reason,omitempty"`
}

// Card represents the materialized active state after replaying member shards.
type Card struct {
	ID            string    `json:"id"`
	TeamID        string    `json:"team_id"`
	ProjectKey    string    `json:"project_key"`
	Author        string    `json:"author"`
	CreatedTS     string    `json:"created_ts"`
	UpdatedTS     string    `json:"updated_ts"`
	Kind          string    `json:"kind"`
	TopicKey      string    `json:"topic_key,omitempty"`
	Summary       string    `json:"summary"`
	Body          string    `json:"body,omitempty"`
	Files         []FileRef `json:"files,omitempty"`
	Commands      []string  `json:"commands,omitempty"`
	Status        string    `json:"status"`
	Confirmations []string  `json:"confirmations,omitempty"`
	TTLDays       int       `json:"ttl_days,omitempty"`
	Expired       bool      `json:"expired,omitempty"`
	Supersedes    []string  `json:"supersedes,omitempty"`
	Stale         bool      `json:"stale,omitempty"`
	StaleFiles    []string  `json:"stale_files,omitempty"`
	ShardPath     string    `json:"shard_path,omitempty"`
}

var validKinds = []string{KindDecision, KindGotcha, KindFix, KindTopic, KindHandoff}

// ValidKind reports whether kind is one of the 5 schema card kinds.
func ValidKind(kind string) bool {
	return slices.Contains(validKinds, kind)
}

// ComputeEventID deterministically derives a stable card ID when none is supplied.
func ComputeEventID(ev Event) string {
	h := sha256.New()
	write := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	for _, s := range []string{
		ev.TeamID, ev.ProjectKey, ev.Author, ev.TS, ev.Op, ev.Kind, ev.TopicKey, ev.Summary, ev.TargetID,
		ev.Body, ev.Reason, strconv.Itoa(ev.TTLDays),
	} {
		write(s)
	}
	write(strconv.Itoa(len(ev.Files)))
	for _, f := range ev.Files {
		write(f.Path)
		write(f.Blob)
	}
	write(strconv.Itoa(len(ev.Commands)))
	for _, cmd := range ev.Commands {
		write(cmd)
	}
	return "tm_" + hex.EncodeToString(h.Sum(nil))[:12]
}

// ValidateEvent normalizes defaults and verifies all schema constraints on ev.
func ValidateEvent(ev *Event) error {
	if ev == nil {
		return errors.New("team event is nil")
	}
	if ev.V == 0 {
		ev.V = SchemaVersion
	}
	if ev.V != SchemaVersion {
		return fmt.Errorf("unsupported team event version %d", ev.V)
	}
	ev.TeamID = strings.TrimSpace(ev.TeamID)
	ev.ProjectKey = strings.TrimSpace(ev.ProjectKey)
	ev.Author = strings.TrimSpace(ev.Author)
	if ev.TeamID == "" {
		return errors.New("team event requires team_id")
	}
	if ev.ProjectKey == "" {
		return errors.New("team event requires project_key")
	}
	if ev.Author == "" {
		return errors.New("team event requires author")
	}
	if strings.TrimSpace(ev.TS) == "" {
		ev.TS = time.Now().UTC().Format(time.RFC3339)
	} else if _, err := time.Parse(time.RFC3339Nano, ev.TS); err != nil {
		return fmt.Errorf("invalid ts %q: %w", ev.TS, err)
	}
	switch ev.Op {
	case OpRetract:
		ev.TargetID = strings.TrimSpace(ev.TargetID)
		if ev.TargetID == "" {
			return errors.New("retract event requires target_id")
		}
		if strings.TrimSpace(ev.ID) == "" {
			ev.ID = ComputeEventID(*ev)
		}
		return nil
	case OpUpsert:
		if !ValidKind(ev.Kind) {
			return fmt.Errorf("invalid team card kind %q (want decision, gotcha, fix, topic, or handoff)", ev.Kind)
		}
		ev.Summary = strings.TrimSpace(ev.Summary)
		if ev.Summary == "" {
			return errors.New("team card summary cannot be empty")
		}
		if strings.ContainsAny(ev.Summary, "\r\n") {
			return errors.New("team card summary must be single-line")
		}
		if utf8.RuneCountInString(ev.Summary) > MaxSummaryRunes {
			return fmt.Errorf("team card summary exceeds %d characters", MaxSummaryRunes)
		}
		if len(ev.Body) > MaxBodyBytes {
			return fmt.Errorf("team card body exceeds %d bytes", MaxBodyBytes)
		}
		if ev.Status == "" {
			ev.Status = StatusUnverified
		}
		if ev.Status != StatusUnverified && ev.Status != StatusVerified {
			return fmt.Errorf("invalid team card status %q", ev.Status)
		}
		if ev.Kind == KindHandoff && ev.TTLDays <= 0 {
			ev.TTLDays = DefaultHandoffTTLDays
		}
		if len(ev.Confirmations) == 0 {
			ev.Confirmations = []string{ev.Author}
		} else {
			ev.Confirmations = dedupeNonEmpty(ev.Confirmations)
		}
		if strings.TrimSpace(ev.ID) == "" {
			ev.ID = ComputeEventID(*ev)
		}
		return nil
	default:
		return fmt.Errorf("invalid team event op %q (want upsert or retract)", ev.Op)
	}
}

func dedupeNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
