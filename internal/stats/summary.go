package stats

import (
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// timeBucketSec is 15 minutes in seconds. Every standard and half/quarter-hour
// timezone boundary aligns to 15-minute UTC intervals, so day and month bucketing
// stays exact across any local timezone without storing per-message timestamps.
const timeBucketSec = 900

// TimeBucket counts messages in a 15-minute UTC interval starting at UnixSec.
type TimeBucket struct {
	UnixSec int64
	Count   int
}

// SessionQuestion captures one qualifying person-asked question for cross-session
// repeat counting.
type SessionQuestion struct {
	Stem    string
	At      int64
	Stamped bool
}

// SessionSummary is the compact, timezone-independent per-session digest
// cached on disk for `deja stats`.
type SessionSummary struct {
	Key                  string
	ID                   string
	Harness              string
	Project              string
	From                 string
	Path                 string
	Title                string
	Started              time.Time
	Updated              time.Time
	Messages             int
	MinTime              time.Time
	MaxTime              time.Time
	TimeBuckets          []TimeBucket
	Questions            []SessionQuestion
	Credits              int
	CreditNanos          []int64
	UsedNotCredited      int
	UsedNotCreditedNanos []int64
	HandoffIn            bool
	HasSSH               bool
}

// SummarizeSession extracts a timezone-independent SessionSummary from s.
func SummarizeSession(s model.Session) SessionSummary {
	sum := SessionSummary{
		Key:      s.Key(),
		ID:       s.ID,
		Harness:  s.Harness,
		Project:  s.Project,
		From:     s.From,
		Path:     s.Path,
		Title:    Title(s),
		Started:  s.Started,
		Updated:  s.Updated,
		Messages: len(s.Messages),
	}
	considerTime(&sum.MinTime, &sum.MaxTime, s.Started)
	considerTime(&sum.MinTime, &sum.MaxTime, s.Updated)

	buckets := map[int64]int{}
	seenUnstampedQuestion := map[string]bool{}
	checkedHandoff := false

	for _, m := range s.Messages {
		t := m.Time
		if t.IsZero() {
			t = s.Updated
		}
		considerTime(&sum.MinTime, &sum.MaxTime, t)
		if !t.IsZero() {
			buckets[floorDiv64(t.Unix(), timeBucketSec)*timeBucketSec]++
		}

		if !sum.HasSSH && (strings.Contains(m.Text, "ssh ") || strings.Contains(m.Text, "ssh-")) {
			sum.HasSSH = true
		}

		switch m.Role {
		case "user":
			if !checkedHandoff {
				checkedHandoff = true
				if strings.Contains(m.Text, "picking up work handed off from a") {
					sum.HandoffIn = true
				}
			}
			q := sessionQuestion(m)
			if q.Stem != "" && (q.Stamped || !seenUnstampedQuestion[q.Stem]) {
				if !q.Stamped {
					seenUnstampedQuestion[q.Stem] = true
				}
				sum.Questions = append(sum.Questions, q)
			}
		case "assistant":
			if CreditedAloud(m.Text) {
				sum.Credits++
				if !m.Time.IsZero() {
					sum.CreditNanos = append(sum.CreditNanos, m.Time.UnixNano())
				}
			} else if strings.Contains(m.Text, "deja:") && dejaSessionRef.MatchString(m.Text) {
				sum.UsedNotCredited++
				if !m.Time.IsZero() {
					sum.UsedNotCreditedNanos = append(sum.UsedNotCreditedNanos, m.Time.UnixNano())
				}
			}
		}
	}

	if len(buckets) > 0 {
		sum.TimeBuckets = make([]TimeBucket, 0, len(buckets))
		for sec, count := range buckets {
			sum.TimeBuckets = append(sum.TimeBuckets, TimeBucket{UnixSec: sec, Count: count})
		}
		sort.Slice(sum.TimeBuckets, func(i, j int) bool {
			return sum.TimeBuckets[i].UnixSec < sum.TimeBuckets[j].UnixSec
		})
	}
	sum.Started = utcOrZero(sum.Started)
	sum.Updated = utcOrZero(sum.Updated)
	sum.MinTime = utcOrZero(sum.MinTime)
	sum.MaxTime = utcOrZero(sum.MaxTime)
	return sum
}

func utcOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

func floorDiv64(a, b int64) int64 {
	q := a / b
	if a < 0 && a%b != 0 {
		q--
	}
	return q
}

// FilterSummaries keeps the summaries matching o's harness, project, and age filters.
func FilterSummaries(ss []SessionSummary, o search.Options) []SessionSummary {
	f := newSessionFilter(o)
	if !f.active() {
		return ss
	}
	out := make([]SessionSummary, 0, len(ss))
	for _, s := range ss {
		if !f.matches(s.Harness, s.Project, s.From, s.Updated) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// BuildFromSummaries computes the stats report for pre-summarized sessions as of now.
func BuildFromSummaries(ss []SessionSummary, now time.Time) Report {
	b := newReportBuilder(now)
	weekCut := usage.WeekCut(now)
	questionCounts := map[string]int{}
	sent := map[string]map[int64]bool{}
	for _, s := range ss {
		if b.addSession(s.ID, s.Harness, s.Project, s.Messages, s.MinTime, s.MaxTime) {
			b.report.Longest.Title = s.Title
		}
		for _, tb := range s.TimeBuckets {
			b.addActivity(time.Unix(tb.UnixSec, 0), tb.Count)
		}

		seenQ := map[string]bool{}
		for _, q := range s.Questions {
			if q.firstInSession(sent, seenQ) {
				questionCounts[q.Stem]++
			}
		}

		b.report.AgentCredits += s.Credits
		for _, at := range s.CreditNanos {
			if time.Unix(0, at).After(weekCut) {
				b.report.WeekCredits++
			}
		}
		b.report.UsedNotCredited += s.UsedNotCredited
		for _, at := range s.UsedNotCreditedNanos {
			if time.Unix(0, at).After(weekCut) {
				b.report.WeekUsedNotCredited++
			}
		}
		if s.HandoffIn {
			b.report.HandoffsIn++
		}
	}

	for _, n := range questionCounts {
		if n > 1 {
			b.report.RepeatQuestions++
		}
	}
	return b.finish()
}
