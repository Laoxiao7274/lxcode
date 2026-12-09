package agent

import (
	"strings"
	"testing"
)

func TestTeamCoordinatorDAGAndPeerMailbox(t *testing.T) {
	bus := NewTeamCoordinator()

	t1, err := bus.CreateTask("修改后端协议", "新增字段", nil)
	if err != nil || t1.Status != "pending" {
		t.Fatalf("创建根任务失败: %+v %v", t1, err)
	}
	t2, err := bus.CreateTask("适配前端渲染", "等待后端协议", []string{t1.ID})
	if err != nil || t2.Status != "blocked" {
		t.Fatalf("依赖未完成时下游任务应为 blocked: %+v %v", t2, err)
	}

	// 阻塞任务不可被提前认领
	if _, err := bus.ClaimTask(t2.ID, "coder-fe"); err == nil {
		t.Fatal("blocked 任务不应允许认领")
	}
	// 原子认领防重复
	if _, err := bus.ClaimTask(t1.ID, "coder-be"); err != nil {
		t.Fatalf("首次认领应成功: %v", err)
	}
	if _, err := bus.ClaimTask(t1.ID, "coder-other"); err == nil {
		t.Fatal("已被他人认领的任务不得被二次认领")
	}

	// 完成上游自动解锁下游
	_, unblocked, err := bus.CompleteTask(t1.ID, "coder-be", "已完成")
	if err != nil || len(unblocked) != 1 || unblocked[0] != t2.ID {
		t.Fatalf("完成上游应自动解锁 T2: unblocked=%v err=%v", unblocked, err)
	}
	if _, err := bus.ClaimTask(t2.ID, "coder-fe"); err != nil {
		t.Fatalf("解锁后的 T2 应可被认领: %v", err)
	}

	// 进程内邮箱即时推送 + inbox 消费
	var gotNotice string
	unreg := bus.RegisterMember([]string{"coder-fe"}, func(text string) {
		gotNotice = text
	})
	defer unreg()

	if _, err := bus.SendPeerMessage("coder-be", "coder-fe", "字段名已定为 event_seq"); err != nil {
		t.Fatalf("SendPeerMessage 失败: %v", err)
	}
	if !strings.Contains(gotNotice, "event_seq") {
		t.Fatalf("活跃成员应即时收到推送通告: %q", gotNotice)
	}
	inbox := bus.ReadInbox("coder-fe")
	if len(inbox) != 1 || inbox[0].Body != "字段名已定为 event_seq" {
		t.Fatalf("inbox 应返回未读消息: %+v", inbox)
	}
	if again := bus.ReadInbox("coder-fe"); len(again) != 0 {
		t.Fatalf("已读消息不应重复返回: %+v", again)
	}
}
