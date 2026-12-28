package stats

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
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
	Text    string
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
			if AskedByAPerson(m.Text) {
				stem := questionStemFor(m.Text)
				if stem != "" && (len(strings.Fields(stem)) >= 4 || cjkfold.CountCJK(stem) >= 4) {
					if !m.Time.IsZero() {
						sum.Questions = append(sum.Questions, SessionQuestion{
							Stem:    stem,
							Text:    strings.TrimSpace(m.Text),
							At:      m.Time.UnixNano(),
							Stamped: true,
						})
					} else if !seenUnstampedQuestion[stem] {
						seenUnstampedQuestion[stem] = true
						sum.Questions = append(sum.Questions, SessionQuestion{
							Stem: stem,
							Text: strings.TrimSpace(m.Text),
						})
					}
				}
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
	wants := o.ProjectWants()
	if o.Harness == "" && len(wants) == 0 && o.Since <= 0 {
		return ss
	}
	cut := time.Time{}
	if o.Since > 0 {
		cut = time.Now().Add(-o.Since)
	}
	out := make([]SessionSummary, 0, len(ss))
	for _, s := range ss {
		if o.Harness != "" && s.Harness != o.Harness {
			continue
		}
		if len(wants) > 0 && !query.ProjectAnyMatches(s.Project, "", wants) {
			continue
		}
		if !cut.IsZero() && s.Updated.Before(cut) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// BuildFromSummaries computes the stats report for pre-summarized sessions as of now.
func BuildFromSummaries(ss []SessionSummary, now time.Time) Report {
	byHarness := map[string]*HarnessStats{}
	byProject := map[string]int{}
	byDayInt := map[int]int{}
	loc := now.Location()
	monthStart := firstMonth(now).AddDate(0, -11, 0)
	months := make([]MonthStats, 12)
	monthIndexInt := map[int]int{}
	for i := range months {
		m := monthStart.AddDate(0, i, 0)
		label := m.Format("2006-01")
		months[i] = MonthStats{Month: label}
		monthIndexInt[m.Year()*100+int(m.Month())] = i
	}

	out := Report{SchemaVersion: jsonout.Version}
	var minT, maxT time.Time
	weekCut := usage.WeekCut(now)

	questionCounts := map[string]int{}
	sent := map[string]map[int64]bool{}

	for _, s := range ss {
		out.TotalSessions++
		out.TotalMessages += s.Messages
		hs := byHarness[s.Harness]
		if hs == nil {
			hs = &HarnessStats{Harness: s.Harness}
			byHarness[s.Harness] = hs
		}
		hs.Sessions++
		hs.Messages += s.Messages
		project := s.Project
		if project == "" {
			project = "-"
		}
		byProject[project]++
		if s.Messages > out.Longest.Messages {
			out.Longest = SessionStat{
				ID:       s.ID,
				Harness:  s.Harness,
				Project:  project,
				Title:    s.Title,
				Messages: s.Messages,
			}
		}
		considerTime(&minT, &maxT, s.MinTime)
		considerTime(&minT, &maxT, s.MaxTime)
		for _, tb := range s.TimeBuckets {
			y, mo, d := time.Unix(tb.UnixSec, 0).In(loc).Date()
			ym := y*100 + int(mo)
			byDayInt[ym*100+d] += tb.Count
			if i, ok := monthIndexInt[ym]; ok {
				months[i].Messages += tb.Count
			}
		}

		seenQ := map[string]bool{}
		for _, q := range s.Questions {
			copied := false
			if q.Stamped {
				copied = sent[q.Stem][q.At]
				if sent[q.Stem] == nil {
					sent[q.Stem] = map[int64]bool{}
				}
				sent[q.Stem][q.At] = true
			}
			if copied || seenQ[q.Stem] {
				continue
			}
			seenQ[q.Stem] = true
			questionCounts[q.Stem]++
		}

		out.AgentCredits += s.Credits
		for _, at := range s.CreditNanos {
			if time.Unix(0, at).After(weekCut) {
				out.WeekCredits++
			}
		}
		out.UsedNotCredited += s.UsedNotCredited
		for _, at := range s.UsedNotCreditedNanos {
			if time.Unix(0, at).After(weekCut) {
				out.WeekUsedNotCredited++
			}
		}
		if s.HandoffIn {
			out.HandoffsIn++
		}
	}

	byDay := make(map[string]int, len(byDayInt))
	for ymd, count := range byDayInt {
		byDay[fmt.Sprintf("%04d-%02d-%02d", ymd/10000, (ymd/100)%100, ymd%100)] = count
	}
	out.Harnesses = make([]HarnessStats, 0, len(byHarness))
	for _, hs := range byHarness {
		out.Harnesses = append(out.Harnesses, *hs)
	}
	sort.Slice(out.Harnesses, func(i, j int) bool { return out.Harnesses[i].Harness < out.Harnesses[j].Harness })

	out.TopProjects = make([]ProjectStats, 0, len(byProject))
	for project, count := range byProject {
		out.TopProjects = append(out.TopProjects, ProjectStats{Project: project, Sessions: count})
	}
	sort.Slice(out.TopProjects, func(i, j int) bool {
		if out.TopProjects[i].Sessions == out.TopProjects[j].Sessions {
			return out.TopProjects[i].Project < out.TopProjects[j].Project
		}
		return out.TopProjects[i].Sessions > out.TopProjects[j].Sessions
	})
	if len(out.TopProjects) > 5 {
		out.TopProjects = out.TopProjects[:5]
	}

	for day, count := range byDay {
		if count > out.BusiestDay.Messages || (count == out.BusiestDay.Messages && (out.BusiestDay.Date == "" || day < out.BusiestDay.Date)) {
			out.BusiestDay = DayStat{Date: day, Messages: count}
		}
	}
	out.Monthly = months
	out.Heatmap = buildHeatmap(byDay, now)
	out.Sparkline = sparkline(months)
	if !minT.IsZero() {
		out.DateRange.Start = minT.In(loc).Format("2006-01-02")
		out.DateRange.End = maxT.In(loc).Format("2006-01-02")
	}
	for _, n := range questionCounts {
		if n > 1 {
			out.RepeatQuestions++
		}
	}
	return out
}
