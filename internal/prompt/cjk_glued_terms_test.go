package prompt

import (
	"slices"
	"testing"
)

// A Chinese prompt glues its English identifier to the sentence and types
// fullwidth forms. The identifier has to come out on its own: glued, it was one
// field with the Chinese around it, which techTerm rejects whole.
func TestTermsTakeGluedAndFullwidthIdentifiers(t *testing.T) {
	cases := map[string][]string{
		"上次redis超时是怎么修的？":          {"redis"},
		"帮我看下useEffect死循环的问题":      {"useeffect"},
		"ＡＰＩ返回４０４怎么办":              {"api", "404"},
		"把config.yaml里的端口改成8080了吗": {"config.yaml", "8080"},
	}
	for prompt, want := range cases {
		got := Terms(prompt)
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("Terms(%q) = %q, missing %q", prompt, got, w)
			}
		}
		for _, g := range got {
			if len([]rune(g)) > 12 {
				t.Errorf("Terms(%q) holds a glued field %q", prompt, g)
			}
		}
	}
	if got := splitUnspacedBoundaries([]string{"上次redis超时", "plain", "中文"}); !slices.Equal(got, []string{"上次", "redis", "超时", "plain", "中文"}) {
		t.Errorf("splitUnspacedBoundaries = %q", got)
	}
}
