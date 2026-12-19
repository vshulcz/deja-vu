package index

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// zhAbandonedSubjects writes the sentence as the reply of one session and
// returns the abandoned subjects that project's experience promotes.
func zhAbandonedSubjects(t *testing.T, project, sentence string) []string {
	t.Helper()
	dir := t.TempDir()
	st := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	writeTestStore(t, dir, model.Session{
		Harness: "claude",
		ID:      project + "-01",
		Project: project,
		Started: st,
		Updated: st.Add(5 * time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "continue with the cleanup in this project", Time: st},
			{Role: "assistant", Text: sentence, Time: st.Add(time.Minute)},
		},
	})
	items, _, err := ProjectExperienceBounded(dir, []string{project}, false, 0)
	if err != nil {
		t.Fatalf("ProjectExperienceBounded(%q): %v", project, err)
	}
	var subs []string
	for _, it := range items {
		if it.Kind == ExperienceAbandoned {
			subs = append(subs, it.Subject)
		}
	}
	slices.Sort(subs)
	return subs
}

// 删除, 移除 and 停用 say what was done to a thing: a file deleted, a test
// account disabled, a property taken off a table. Each was an abandoned
// approach, shown to the next session as one to avoid.
func TestZHDeleteIsNotAnAbandonedApproach(t *testing.T) {
	setHome(t, t.TempDir())
	for i, tc := range []struct {
		sentence string
		want     []string
	}{
		{"已删除旧英文版本，现在写入中文版本。", nil},
		{"停用成员会退出这个人的全部登录。", nil},
		{"现在移除表格的分页属性，并重新添加底部的分页组件：", nil},
		{"收尾：停用了服务器上的测试账号，再更新文档。", nil},
		{"已经移除了初始的手动渲染代码。", nil},
		{"現在刪除舊的測試帳號和臨時目錄。", nil},
		// A choice in the same sentence still counts.
		{"删除了旧的缓存目录，以后不再用 Redis。", []string{"redis"}},
		{"不再用深色星空背景，改成和工作台一样的暖白色。", []string{"深色星空背景"}},
	} {
		t.Run(tc.sentence, func(t *testing.T) {
			if got := zhAbandonedSubjects(t, fmt.Sprintf("zh-delete-%02d", i), tc.sentence); !slices.Equal(got, tc.want) {
				t.Errorf("abandoned %q, want %q", got, tc.want)
			}
		})
	}
}
