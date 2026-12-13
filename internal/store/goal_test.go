package store

import (
	"reflect"
	"testing"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

func TestGoalRoundTripAndClear(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}

	got, err := st.GoalOf(id)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("新建会话默认 GoalOf 应为 nil，实得 %+v", got)
	}

	want := &sessiondata.SessionGoal{
		Objective:   "实现 /goal 长任务模式并验证前后端测试全部通过",
		Acceptance:  "go test 与 frontend npm test 全绿",
		Constraints: []string{"不破坏现有会话段", "Objective 不可篡改"},
		Status:      sessiondata.GoalStatusActive,
		Milestones: []sessiondata.GoalMilestone{
			{ID: "m1", Title: "完成存储层", Status: "done", Summary: "SQLite 读写就绪"},
			{ID: "m2", Title: "完成前端横幅", Status: "in_progress"},
		},
		CurrentPhase: 2,
		ResetCount:   1,
		LastHandoff:  "后端工具已注册",
		StallPhases:  0,
		UpdatedAt:    "2026-12-13T15:00:00Z",
	}
	if err := st.SaveGoal(id, want); err != nil {
		t.Fatal(err)
	}
	got, err = st.GoalOf(id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GoalOf 往返不一致:\ngot:  %+v\nwant: %+v", got, want)
	}

	if err := st.SaveGoal(id, nil); err != nil {
		t.Fatal(err)
	}
	got, err = st.GoalOf(id)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("清空后 GoalOf 应返回 nil，实得 %+v", got)
	}
}
