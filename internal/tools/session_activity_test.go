package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/llm"
)

func TestSessionActivityToolRegistrationAndWiring(t *testing.T) {
	r := New()
	d, ok := r.Get(SessionActivityToolName)
	if !ok {
		t.Fatal("session_activity 应注册进内置清单")
	}
	if d.Risk != RiskLow || d.Mutates {
		t.Fatalf("session_activity 应为低危只读: risk=%v mutates=%v", d.Risk, d.Mutates)
	}

	// 未装配时返回自解释错误
	got := r.Execute(context.Background(), llm.ToolCall{
		ID: "c1",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: SessionActivityToolName, Arguments: `{}`},
	})
	if !strings.Contains(got, "未装配") {
		t.Fatalf("未装配应报自解释错误, got: %s", got)
	}

	// 装配后：limit 钳制 + 字段 trim 透传
	var gotQ SessionActivityQuery
	r.SetSessionActivity(func(_ context.Context, q SessionActivityQuery) (string, error) {
		gotQ = q
		return "ok", nil
	})
	out := r.Execute(context.Background(), llm.ToolCall{
		ID: "c2",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: SessionActivityToolName, Arguments: `{"session_id":" s1 ","workspace":" p1 ","running_only":true,"limit":999}`},
	})
	if out != "ok" {
		t.Fatalf("意外返回: %s", out)
	}
	if gotQ.SessionID != "s1" || gotQ.Workspace != "p1" || !gotQ.RunningOnly || gotQ.Limit != sessionActivityMaxLimit {
		t.Fatalf("查询参数未正确规范化: %+v", gotQ)
	}
}

func TestTodoNormalizesInProgressStatus(t *testing.T) {
	r := New()
	var saved []TodoItem
	ctx := WithTodoSink(context.Background(), func(items []TodoItem) { saved = items })
	out := r.Execute(ctx, llm.ToolCall{
		ID: "c-todo",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "todo", Arguments: `{"items":[{"content":"修缓存","status":"in_progress"},{"content":"跑测试","status":"pending"}]}`},
	})
	if strings.HasPrefix(out, "错误:") {
		t.Fatalf("in_progress 应规范化为 active，不应报错: %s", out)
	}
	if len(saved) != 2 || saved[0].Status != "active" {
		t.Fatalf("落库状态应规范化为 active: %+v", saved)
	}
}

func TestSSHHostsMissingAliasListsAvailable(t *testing.T) {
	r := New()
	r.SetSSHHostLookup(func(alias string) (SSHHost, bool) { return SSHHost{}, false })
	r.SetSSHHostAliases(func() []string { return []string{"prod-146", "dev-box"} })
	out := r.Execute(context.Background(), llm.ToolCall{
		ID: "c-ssh",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: sshHostsToolName, Arguments: `{"host":"146","command":"uname -a"}`},
	})
	if !strings.Contains(out, "prod-146, dev-box") {
		t.Fatalf("未知别名报错应附带可用别名列表, got: %s", out)
	}
}

func TestWindowsReservedNameGuard(t *testing.T) {
	for _, bad := range []string{"nul", "NUL", "nul.txt", "CON", "com1", "lpt9.log"} {
		if !isWindowsReservedName(bad) {
			t.Fatalf("%q 应被识别为 Windows 保留设备名", bad)
		}
	}
	for _, okName := range []string{"null.go", "config.json", "console.ts", "common.go"} {
		if isWindowsReservedName(okName) {
			t.Fatalf("%q 不应被误判为保留设备名", okName)
		}
	}
}
