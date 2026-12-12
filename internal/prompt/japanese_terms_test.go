package prompt

import (
	"slices"
	"testing"
)

func TestTermsJapaneseGrammarBigrams2260(t *testing.T) {
	tests := []struct {
		name   string
		prompt string
		want   []string
	}{
		{
			name:   "test request",
			prompt: "すべてのテストを直してください",
			want:   []string{"テス", "スト"},
		},
		{
			name:   "review request",
			prompt: "この変更をレビューして、問題があれば教えて",
			want:   []string{"変更", "レビ", "ビュ", "ュー", "問題"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Terms(tc.prompt)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Terms(%q) = %v, want %v", tc.prompt, got, tc.want)
			}
		})
	}

	got := Terms("すべての変更を確認")
	for _, grammar := range []string{"すべ", "べて", "ての"} {
		if slices.Contains(got, grammar) {
			t.Errorf("Terms beginning with すべての = %v, contains grammar bigram %q", got, grammar)
		}
	}
	for _, content := range []string{"変更", "確認"} {
		if !slices.Contains(got, content) {
			t.Errorf("Terms beginning with すべての = %v, missing content bigram %q", got, content)
		}
	}
}

func TestTermsJapaneseKeepsContent2260(t *testing.T) {
	prompt := "サーバーのログを確認"
	want := []string{"サー", "ーバ", "バー", "ログ", "確認"}

	got := Terms(prompt)
	if !slices.Equal(got, want) {
		t.Fatalf("Terms(%q) = %v, want %v", prompt, got, want)
	}
}

func TestTermsChineseUnaffected2260(t *testing.T) {
	// The hiragana rule leaves Chinese alone. 数是 is gone for another reason:
	// it is the slide across 计数|是, a copula at the bigram's edge.
	prompt := "装订计数是什么"
	want := []string{"装订", "订计", "计数"}

	got := Terms(prompt)
	if !slices.Equal(got, want) {
		t.Fatalf("Terms(%q) = %v, want %v", prompt, got, want)
	}
}

// A Chinese question glues its English term and is framed with filler and
// particles. The term has to come out on its own, and the framing must not
// take the slots the subject needs.
func TestTermsChineseQuestionKeepsItsSubject(t *testing.T) {
	cases := []struct {
		prompt string
		want   []string
		absent []string
	}{
		{"上次redis超时是怎么修的？", []string{"redis", "超时"}, []string{"上次", "时是", "么修", "修的", "上次redis超时是怎么修的"}},
		{"帮我看下useEffect死循环的问题", []string{"useeffect", "循环"}, []string{"帮我", "看下", "环的"}},
		{"数据库死锁之前怎么处理的", []string{"数据", "死锁", "处理"}, []string{"之前", "锁之", "理的"}},
		{"ＡＰＩ返回４０４怎么办", []string{"api", "404"}, nil},
	}
	for _, c := range cases {
		got := Terms(c.prompt)
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("Terms(%q) = %q, missing %q", c.prompt, got, w)
			}
		}
		for _, a := range c.absent {
			if slices.Contains(got, a) {
				t.Errorf("Terms(%q) = %q, should not hold %q", c.prompt, got, a)
			}
		}
	}
}

// A Chinese prompt puts its question after the background, with fullwidth
// punctuation and no spaces. The clause holding the question has to lead, or
// the background spends the six terms.
func TestChineseQuestionClauseLeads(t *testing.T) {
	cases := []struct {
		prompt string
		ask    string
		want   []string
		absent []string
	}{
		{
			"背景：订单服务最近做了拆分，数据库也迁移到了新集群；问题：支付回调偶尔丢失，怎么排查？",
			"支付回调偶尔丢失，怎么排查？",
			[]string{"支付", "回调"},
			[]string{"背景"},
		},
		{
			"我刚把前端打包工具从webpack换成了vite，配置文件也重写了一遍。现在登录接口一直报502，上次这个问题是怎么解决的？",
			"现在登录接口一直报502，上次这个问题是怎么解决的？",
			[]string{"502", "登录", "接口"},
			[]string{"我刚", "刚把"},
		},
		{
			// A clause mark inside Chinese quotes is part of what is quoted.
			"报错信息是「连接失败：超时。」这个怎么修？",
			"",
			[]string{"连接", "失败"},
			nil,
		},
	}
	for _, c := range cases {
		ask, _ := splitAsk(c.prompt)
		if c.ask != "" && ask != c.ask {
			t.Errorf("splitAsk(%q) ask = %q, want %q", c.prompt, ask, c.ask)
		}
		got := Terms(c.prompt)
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("Terms(%q) = %q, missing %q", c.prompt, got, w)
			}
		}
		for _, a := range c.absent {
			if slices.Contains(got, a) {
				t.Errorf("Terms(%q) = %q, should not hold %q", c.prompt, got, a)
			}
		}
	}
	if got := clauses("报错信息是「连接失败：超时。」这个怎么修？"); len(got) != 1 {
		t.Errorf("clauses cut inside 「」: %q", got)
	}
}
