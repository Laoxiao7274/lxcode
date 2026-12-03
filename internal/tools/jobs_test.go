package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/jobs"
)

func newJobRegistry(t *testing.T) (*Registry, *jobs.Manager) {
	t.Helper()
	r := New()
	mgr := jobs.NewManager(t.TempDir())
	t.Cleanup(mgr.Shutdown)
	r.SetJobs(mgr)
	return r, mgr
}

func waitJobStatus(t *testing.T, mgr *jobs.Manager, id string, want jobs.Status) jobs.Snapshot {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range mgr.List("") {
			if s.ID == id && s.Status == want {
				return s
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("任务 %s 未在 10s 内到达状态 %s", id, want)
	return jobs.Snapshot{}
}

func TestJobToolRequireManager(t *testing.T) {
	r := New()
	ctx := context.Background()
	for _, args := range []string{
		`{"action":"list"}`,
		`{"action":"status","job_id":"job-1"}`,
		`{"action":"kill","job_id":"job-1"}`,
	} {
		got := r.Execute(ctx, call(JobToolName, args))
		if !strings.Contains(got, "未装配") {
			t.Fatalf("未注入管理器时应回可读错误: %q", got)
		}
	}
}

func TestJobToolParamValidation(t *testing.T) {
	r, _ := newJobRegistry(t)
	ctx := context.Background()
	if got := r.Execute(ctx, call(JobToolName, `{"action":"status"}`)); !strings.Contains(got, "job_id") {
		t.Fatalf("status 缺 job_id 应报错: %q", got)
	}
	if got := r.Execute(ctx, call(JobToolName, `{"action":"kill","job_id":"  "}`)); !strings.Contains(got, "job_id") {
		t.Fatalf("kill 缺 job_id 应报错: %q", got)
	}
	if got := r.Execute(ctx, call(JobToolName, `{"action":"status","job_id":"job-missing"}`)); !strings.Contains(got, "不存在") {
		t.Fatalf("未知任务应报错: %q", got)
	}
	if got := r.Execute(ctx, call(JobToolName, `{"action":"nope"}`)); !strings.Contains(got, "未知 action") {
		t.Fatalf("非法 action 应报错: %q", got)
	}
}

func TestJobToolIsReadOnlyAndLowRisk(t *testing.T) {
	r := New()
	d, ok := r.Get(JobToolName)
	if !ok {
		t.Fatalf("%s 未注册", JobToolName)
	}
	if d.Risk != RiskLow || d.Mutates {
		t.Fatalf("%s 应为低危只读: risk=%v mutates=%v", JobToolName, d.Risk, d.Mutates)
	}
	if r.IsMutating(JobToolName) {
		t.Fatalf("%s 不该被 strict 只读模式拒绝", JobToolName)
	}
	if got := r.Confirm(context.Background(), call(JobToolName, `{"action":"list"}`)); got != "" {
		t.Fatalf("%s 低危不该弹确认: %q", JobToolName, got)
	}
}

func TestJobToolListStatusAndKill(t *testing.T) {
	r, mgr := newJobRegistry(t)
	ctx := WithSessionID(context.Background(), "s1")
	j, err := mgr.Start(jobs.Spec{Kind: "bash", Label: "dev server", SessionID: "s1", Daemon: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = j.Write([]byte("listening on :3000\n"))

	listOut := r.Execute(ctx, call(JobToolName, `{"action":"list","session_only":true}`))
	if !strings.Contains(listOut, j.ID()) || !strings.Contains(listOut, "daemon") {
		t.Fatalf("list 应包含任务与 daemon 标识: %q", listOut)
	}

	statusOut := r.Execute(ctx, call(JobToolName, `{"action":"status","job_id":"`+j.ID()+`"}`))
	if !strings.Contains(statusOut, "listening on :3000") || !strings.Contains(statusOut, "running") {
		t.Fatalf("status 应包含输出与运行状态: %q", statusOut)
	}

	killed := false
	if cr, ok := j.(jobs.CancelRegistrar); ok {
		cr.SetCancel(func() {
			killed = true
			j.Settle(jobs.StatusKilled, jobs.EndedAgent, "已取消")
		})
	}
	killOut := r.Execute(ctx, call(JobToolName, `{"action":"kill","job_id":"`+j.ID()+`"}`))
	if !killed || !strings.Contains(killOut, "已请求停止") {
		t.Fatalf("kill 应触发取消回调: killed=%v out=%q", killed, killOut)
	}
	snap := waitJobStatus(t, mgr, j.ID(), jobs.StatusKilled)
	if snap.EndedBy != jobs.EndedAgent {
		t.Fatalf("EndedBy 应记 agent: %q", snap.EndedBy)
	}
}

func TestBashSyncTimeoutPromotesToBackground(t *testing.T) {
	r, mgr := newJobRegistry(t)
	ctx := WithSessionID(context.Background(), "s-promote")
	sh := selectShell()
	cmd := "sleep 4; echo done"
	if sh.isPowerSh {
		cmd = "Write-Output 'started'; Start-Sleep 4; Write-Output 'done'"
	}
	got := r.Execute(ctx, call("bash", `{"command":`+quote(cmd)+`,"timeout_sec":1}`))
	if !strings.Contains(got, "自动转入后台") || !strings.Contains(got, "job_id:") {
		t.Fatalf("同步超时应自动转入后台而不强杀: %q", got)
	}
	list := mgr.List("s-promote")
	if len(list) != 1 {
		t.Fatalf("应有 1 个升级后的后台任务: %+v", list)
	}
	if list[0].Daemon {
		t.Fatalf("超时升级任务不应标为 Daemon")
	}
	// 等它自然跑完或及时清理
	_, _ = mgr.Kill(list[0].ID, jobs.EndedUser)
}
