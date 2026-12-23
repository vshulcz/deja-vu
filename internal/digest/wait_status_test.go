package digest

import (
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestIsWaitStatusTurn(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "ru_wait_with_timer",
			text: "Жду завершения таргетированных тестов Part 1 (поток job-a1, поставлен таймер на 25с).",
			want: true,
		},
		{
			name: "ru_short_wait_seconds",
			text: "Подожду 45 с.",
			want: true,
		},
		{
			name: "ru_wait_more_minutes",
			text: "Жду ещё 3 минуты.",
			want: true,
		},
		{
			name: "ru_check_in_minute",
			text: "Проверю через минуту.",
			want: true,
		},
		{
			name: "ru_check_in_30_seconds",
			text: "Проверю через 30 секунд.",
			want: true,
		},
		{
			name: "ru_building_and_recheck",
			text: "`build-a2` ещё собирается/выполняется, проверю через 30 секунд.",
			want: true,
		},
		{
			name: "ru_ci_still_executing_and_wait",
			text: "`test 1/1 / macos-latest` всё ещё выполняет `go test -count=1 -timeout 20m ./...` (идёт ~8 мин). Жду ещё 3 минуты.",
			want: true,
		},
		{
			name: "ru_process_active_and_recheck",
			text: "`worker.test` (`27411`) активно работает (`113.6% CPU`, `2:48` CPU time, `~163 MB` RSS). Проверю через 3 минуты.",
			want: true,
		},
		{
			name: "en_waiting_briefly",
			text: "Waiting briefly for the Slice 3/4 test run (run-b3) to finish.",
			want: true,
		},
		{
			name: "en_waiting_ci",
			text: "Waiting for the CI build to finish.",
			want: true,
		},
		{
			name: "en_still_running_check_back",
			text: "Build job is still running (elapsed 4m). Will check back in 2 minutes.",
			want: true,
		},
		{
			name: "keep_substantive_progress_ending_with_wait",
			text: "Запустил полный прогон. -race для internal/peers и internal/usage прошли, leak check чистый. Проверю через 2 минуты.",
			want: false,
		},
		{
			name: "keep_merge_report_ending_with_wait",
			text: "PR [#410](https://example.com/pr/410) прошёл все чеки и влит в main. Жду 20 секунд до пересборки.",
			want: false,
		},
		{
			name: "keep_failure_report_ending_with_poll",
			text: "Парсер падает на пустом ключе в config.go. Проверю через минуту.",
			want: false,
		},
		{
			name: "keep_deferred_tomorrow",
			text: "Посмотрю завтра на чистых сутках.",
			want: false,
		},
		{
			name: "keep_deferred_two_days",
			text: "Перепроверю через 2 дня на чистой выборке.",
			want: false,
		},
		{
			name: "keep_deferred_one_hour",
			text: "Вернусь с результатом через час.",
			want: false,
		},
		{
			name: "keep_deferred_after_ci",
			text: "Вернусь к проверке PR #4639 после прогона CI.",
			want: false,
		},
		{
			name: "keep_question_to_user",
			text: "Жду твоего подтверждения: пушим ветку в origin?",
			want: false,
		},
		{
			name: "keep_waiting_for_pr_review",
			text: "Открыл issue #4638 и PR #4639, жду ревью.",
			want: false,
		},
		{
			name: "keep_waiting_for_bare_review",
			text: "Жду ревью.",
			want: false,
		},
		{
			name: "keep_code_fence",
			text: "Waiting for build:\n```sh\ngo test ./...\n```",
			want: false,
		},
		{
			name: "keep_bullet_list",
			text: "Status:\n- waiting for build\n- timer set for 30s",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsWaitStatusTurn(tc.text); got != tc.want {
				t.Fatalf("IsWaitStatusTurn(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestHandoffAndConclusionsSkipWaitStatusTurns(t *testing.T) {
	t0 := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
	msgs := []model.Message{
		{Role: "user", Text: "Исправь обрезку кириллицы и проверь прогон тестов", Time: t0},
		{Role: "assistant", Text: "Причина найдена: использовался срез по байтам вместо рун в formatter.go.", Time: t0.Add(time.Minute)},
		{Role: "assistant", Text: "Посмотрю завтра на чистых сутках.", Time: t0.Add(2 * time.Minute)},
		{Role: "assistant", Text: "Итог: переключили formatter.go на WordsEllipsis, все пакеты зелёные.", Time: t0.Add(3 * time.Minute)},
		{Role: "assistant", Text: "Жду завершения прогона (поток job-9, поставлен таймер на 30с).", Time: t0.Add(4 * time.Minute)},
		{Role: "assistant", Text: "Подожду 45 с.", Time: t0.Add(5 * time.Minute)},
		{Role: "assistant", Text: "Проверю через 30 секунд.", Time: t0.Add(6 * time.Minute)},
		{Role: "assistant", Text: "Жду ещё 3 минуты.", Time: t0.Add(7 * time.Minute)},
		{Role: "assistant", Text: "Проверю через минуту.", Time: t0.Add(8 * time.Minute)},
	}
	s := model.Session{Harness: "claude", Project: "alpha", ID: "sess-wait-1", Updated: t0.Add(8 * time.Minute), Messages: msgs}

	handoff := Handoff(s, 4000)
	if !strings.Contains(handoff, "переключили formatter.go на WordsEllipsis") {
		t.Fatalf("handoff dropped substantive conclusion:\n%s", handoff)
	}
	for _, chatter := range []string{"Подожду 45 с.", "Жду ещё 3 минуты.", "Проверю через минуту."} {
		if strings.Contains(handoff, chatter) {
			t.Fatalf("handoff kept wait chatter %q:\n%s", chatter, handoff)
		}
	}

	concs := strings.Join(Conclusions(s, 800, 4), "\n")
	if !strings.Contains(concs, "WordsEllipsis") {
		t.Fatalf("conclusions dropped substantive finding:\n%s", concs)
	}
	if strings.Contains(concs, "Проверю через минуту.") || strings.Contains(concs, "Жду ещё 3 минуты.") {
		t.Fatalf("conclusions kept wait chatter:\n%s", concs)
	}

	carry := ExtractCarry(msgs, nil)
	var keptTomorrow bool
	for _, item := range carry {
		if item.Kind == carryRecheck && strings.Contains(item.Text, "Посмотрю завтра") {
			keptTomorrow = true
		}
		if item.Kind == carryRecheck && (strings.Contains(item.Text, "через минуту") || strings.Contains(item.Text, "через 30 секунд")) {
			t.Fatalf("short polling timer leaked into carry: %+v", carry)
		}
	}
	if !keptTomorrow {
		t.Fatalf("expected tomorrow recheck to stay in carry: %+v", carry)
	}
}
