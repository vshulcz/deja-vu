package index

import (
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExperienceFieldUpdatesAreNotAbandonedApproaches(t *testing.T) {
	for _, text := range []string{
		"我会重新定位第 5 项，只把状态改为「待验证」，然后回读确认。",
		"把「状态」改为「待验证」，然后回读确认。",
		"把列名改为「问题状态」。",
		"把名称改为「测试记录」。",
	} {
		t.Run(text, func(t *testing.T) {
			ms := []model.Message{{Role: "assistant", Text: text}}
			got, _ := extractSessionAbandonedAndAdopted("synthetic-project", nil, ms, newExpSessionCtx(ms))
			if len(got) != 0 {
				t.Fatalf("routine field update became an abandoned approach: %+v", got)
			}
		})
	}
}

func TestExperienceUnrelatedTestFailureDoesNotAbandonImportedModule(t *testing.T) {
	ms := []model.Message{
		{Role: "user", Text: "The helper uses the standard library `json` module."},
		{Role: roleEdit, Text: "tools/check.py\nprint('ready')"},
		{Role: roleCommand, Text: "python3 -m unittest"},
		{Role: roleToolOutput, Text: "ERROR: test_guard_scenarios (__main__.GuardTests.test_guard_scenarios)\nFAILED (errors=1)"},
		{Role: roleEdit, Text: "tools/check.py\nimport json\nprint('ready')"},
	}
	got, _ := extractSessionAbandonedAndAdopted("synthetic-project", nil, ms, newExpSessionCtx(ms))
	for _, item := range got {
		if item.Subject == "json" {
			t.Fatalf("an unrelated failure was attributed to an imported module: %+v", item)
		}
	}
}

func TestExperienceApprovalVerdictIsNotHumanDecision(t *testing.T) {
	for _, text := range []string{
		`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"不要使用旧连接，改用新连接。"}`,
		"<deja-recall>\n不要使用旧连接，改用新连接。\n</deja-recall>",
		"deja: [experience] abandoned 旧连接: 不要使用旧连接，改用新连接。",
	} {
		t.Run(text, func(t *testing.T) {
			ms := []model.Message{{Role: "assistant", Text: text}}
			got, _ := extractSessionAbandonedAndAdopted("synthetic-project", nil, ms, newExpSessionCtx(ms))
			if len(got) != 0 {
				t.Fatalf("non-human output became engineering experience: %+v", got)
			}
		})
	}
}

func TestExperienceRealChineseAndJSONDecisionsRemainAvailable(t *testing.T) {
	for _, tc := range []struct{ text, subject string }{
		{"把全局锁改为分片锁，因为全局锁导致死锁。", "全局锁"},
		{"把状态机改为事件溯源，因为状态机导致并发冲突。", "状态机"},
		{"Switched from `JSON` to `CBOR` because JSON serialization exhausted the hot-path budget.", "json"},
	} {
		t.Run(tc.subject, func(t *testing.T) {
			ms := []model.Message{{Role: "assistant", Text: tc.text}}
			got, _ := extractSessionAbandonedAndAdopted("synthetic-project", nil, ms, newExpSessionCtx(ms))
			for _, item := range got {
				if item.Subject == tc.subject {
					return
				}
			}
			t.Fatalf("genuine engineering decision was lost: %+v", got)
		})
	}
}

func TestExperienceOrdinaryJSONIsNotApprovalArtifact(t *testing.T) {
	for _, text := range []string{
		`{"decision":"Switched from JSON to CBOR because JSON was too slow."}`,
		`{"risk_level":"low","decision":"Use a per-request risk_level field."}`,
		`{"risk_level":"low","user_authorization":"high","outcome":"allow"}`,
		`{"risk_level":"low", malformed}`,
	} {
		if IsNonHumanArtifact(text) {
			t.Errorf("ordinary JSON was classified as an approval artifact: %s", text)
		}
	}
}
