package index

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// Regression tests for quote-delimited concept extraction:
// (1) tokens extracted from matched quote pairs must retain their quoted status
// so 2-rune Han terms, kebab identifiers, and Hangul terms are not dropped;
// (2) quotes inside a whitespace field must not mark the whole field as quoted
// and leak fragments or full sentences as concepts;
// (3) curly double quotes “…” must be recognised like other quote pairs;
// (4) mismatched quote pairs such as 「只读】 must not count as quoted.
func TestExperienceConceptQuoteHandling(t *testing.T) {
	setHome(t, t.TempDir())

	const quoteChars = "`\"'«»「」『』【】“”"
	const project = "quote-probe"
	t0 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name             string
		sentence         string
		sessionCounts    []int
		wantSubjects     []string
		forbidSubjects   []string
		forbidSubstrings []string
	}{
		{
			name:          "recurring_cjk_corner_brackets_two_rune_han",
			sentence:      "这个接口默认使用「只读」方式查询状态。",
			sessionCounts: []int{2},
			wantSubjects:  []string{"只读"},
		},
		{
			name:          "recurring_backtick_kebab_identifier",
			sentence:      "We integrated `deja-vu` into the local recall hook pipeline.",
			sessionCounts: []int{2},
			wantSubjects:  []string{"deja-vu"},
		},
		{
			name:          "recurring_backtick_hangul_term",
			sentence:      "오늘 `샤드라우터` 분배 경로를 수정하고 테스트했습니다.",
			sessionCounts: []int{2},
			wantSubjects:  []string{"샤드라우터"},
		},
		{
			name:          "definition_curly_quotes_han",
			sentence:      "“分片锁”是系统的核心组件，用来保护热点键。",
			sessionCounts: []int{1},
			wantSubjects:  []string{"分片锁"},
		},
		{
			name:          "recurring_curly_quotes_two_rune_han",
			sentence:      "系统在故障切换时会切到“只读”状态以保护数据。",
			sessionCounts: []int{2},
			wantSubjects:  []string{"只读"},
		},
		{
			// Forbid "只告诉我" (rather than bare "只告诉", which extractUnspacedCJKContentRuns
			// emits independently before the zhRunBoundary '我') so this targets the
			// embedded-quote clause leak alongside the quote-character invariant.
			name:             "recurring_embedded_quote_does_not_leak_clause",
			sentence:         `用 deja 工具搜索 "lint 崩溃"，只告诉我搜到了几个会话、第一个会话的 id 前 8 位。`,
			sessionCounts:    []int{2},
			forbidSubstrings: []string{"只告诉我"},
		},
		{
			// Check both 1 session (definition promotes 分片锁) and 2 sessions (where the
			// non-definitional embedded-quote leak of the whole sentence surfaces in
			// ProjectExperienceBounded).
			name:             "definition_corner_brackets_does_not_leak_sentence",
			sentence:         "「分片锁」是系统的核心组件，用来保护热点键。",
			sessionCounts:    []int{1, 2},
			wantSubjects:     []string{"分片锁"},
			forbidSubstrings: []string{"是系统"},
		},
		{
			name:             "recurring_backtick_hyphen_suffix_extracts_term_only",
			sentence:         "We created a `deja-vu`-named temporary directory for the probe.",
			sessionCounts:    []int{2},
			wantSubjects:     []string{"deja-vu"},
			forbidSubstrings: []string{"named"},
		},
		{
			name:           "definition_mismatched_brackets_not_promoted",
			sentence:       "「只读】是系统默认访问模式，所有写请求都会被拒绝。",
			sessionCounts:  []int{1},
			forbidSubjects: []string{"只读"},
		},
		{
			name:           "recurring_curly_quoted_clause_not_a_term",
			sentence:       "默认值“只在用户没设过时才补默认值”这条规则要保留。",
			sessionCounts:  []int{2},
			forbidSubjects: []string{"只在用户没设过时才补默认值"},
		},
	}

	for ci, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range tc.sessionCounts {
				dir := t.TempDir()
				ss := make([]model.Session, 0, n)
				for i := range n {
					st := t0.Add(time.Duration(ci*10+i) * time.Hour)
					ss = append(ss, model.Session{
						Harness: "claude",
						ID:      fmt.Sprintf("quote-%02d-n%d-sess-%02d", ci, n, i),
						Project: project,
						Started: st,
						Updated: st.Add(5 * time.Minute),
						Messages: []model.Message{
							{
								Role: "user",
								Text: fmt.Sprintf("check note %d count %d thread %d", ci, n, i),
								Time: st,
							},
							{
								Role: "assistant",
								Text: tc.sentence,
								Time: st.Add(time.Minute),
							},
						},
					})
				}
				writeTestStore(t, dir, ss...)

				items, _, err := ProjectExperienceBounded(dir, []string{project}, false, 0)
				if err != nil {
					t.Fatalf("sessions=%d: ProjectExperienceBounded: %v", n, err)
				}

				var concepts []string
				seen := make(map[string]bool)
				for _, it := range items {
					if it.Kind != ExperienceConcept {
						continue
					}
					concepts = append(concepts, it.Subject)
					seen[it.Subject] = true
				}

				// Invariant: no promoted concept subject may contain any quote character.
				for _, sub := range concepts {
					if strings.ContainsAny(sub, quoteChars) {
						t.Errorf("sessions=%d: promoted concept subject %q contains a quote character (all concepts: %q)", n, sub, concepts)
					}
				}

				for _, want := range tc.wantSubjects {
					if !seen[want] {
						t.Errorf("sessions=%d: missing expected concept %q; got concepts %q", n, want, concepts)
					}
				}
				for _, forbid := range tc.forbidSubjects {
					if seen[forbid] {
						t.Errorf("sessions=%d: unexpected concept %q promoted; got concepts %q", n, forbid, concepts)
					}
				}
				for _, badSub := range tc.forbidSubstrings {
					for _, sub := range concepts {
						if strings.Contains(sub, badSub) {
							t.Errorf("sessions=%d: promoted concept %q contains forbidden substring %q (all concepts: %q)", n, sub, badSub, concepts)
						}
					}
				}
			}
		})
	}
}
