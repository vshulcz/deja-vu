package query

import (
	"slices"
	"testing"
)

func TestSplitUnspacedRuns(t *testing.T) {
	cases := map[string][]string{
		"redis":        {"redis"},
		"超时":           {"超时"},
		"redis超时":      {"redis", "超时"},
		"装订v2计数":       {"装订", "v2", "计数"},
		"config.yaml里": {"config.yaml", "里"},
		"...":          {"..."},
		"-redis-超时-":   {"-redis-", "超时-"},
		"api返回404，ok吗": {"api", "返回", "404，ok", "吗"},
	}
	for in, want := range cases {
		if got := splitUnspacedRuns(in); !slices.Equal(got, want) {
			t.Errorf("splitUnspacedRuns(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Tokens("redis超时 config.yaml里"); !slices.Equal(got, []string{"redis", "超时", "config.yaml", "里"}) {
		t.Errorf("Tokens = %q", got)
	}
}
