package search

import "testing"

// Chinese has no word edge to find: 死锁 in 数据库出现死锁 sits between two
// letters, and the whole-word rule read every Chinese term as absent from every
// Chinese message, so the prompt hook rejected every session the ranking chose.
func TestTextCarriesTermInUnspacedText(t *testing.T) {
	cases := []struct {
		text, term string
		want       bool
	}{
		{"数据库出现死锁，两个事务加锁顺序不一致", "死锁", true},
		{"数据库出现死锁，两个事务加锁顺序不一致", "超时", false},
		// A Latin term beside Han is a word of its own.
		{"订单服务的Redis连接经常超时", "redis", true},
		{"订单服务的Redis连接经常超时", "redi", false},
		// Still a whole-word rule inside Latin text.
		{"cron minimum granularity is 1 minute", "mini", false},
		// The postings fold Traditional to Simplified; so does this check.
		{"资料库连线逾时", "資料庫", true},
		{"資料庫連線逾時", "资料库", true},
		{"资料库连线逾时", "數據", false},
	}
	for _, c := range cases {
		if got := TextCarriesTerm(c.text, c.term); got != c.want {
			t.Errorf("TextCarriesTerm(%q, %q) = %v, want %v", c.text, c.term, got, c.want)
		}
	}
	if got := TextCarriesAnyTerm("数据库出现死锁", []string{"超时", "死锁"}); !got {
		t.Error("TextCarriesAnyTerm missed 死锁")
	}
}
