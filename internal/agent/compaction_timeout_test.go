// 手动压缩超时（2026-12 正确性审查 C）：Session.Compact 曾用 context.Background()
// 跑 runCompaction——端点挂死则请求 goroutine 永挂、compacting 永不复位（此后
// 所有 chat.compact 被 ErrBusy 拒绝，会话的压缩功能整个死掉）。修复：分钟级
// compactTimeout，超时走 runCompaction 既有失败路径（fail-closed，历史不动）。
//
// 钉两条：① 挂死的摘要调用到期被取消、Compact 返回错误、compacting 复位
//（复位后能再压缩）；② 历史未被改动（fail-closed）。
package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
)

func TestManualCompactTimeoutFailsClosed(t *testing.T) {
	s, reg := newTestSession(t)
	bindDefaultWithWindow(t, reg, 100000)
	s.history = bigHistory(6)
	before := append([]llm.Message(nil), s.History().Messages...)

	old := compactTimeout
	compactTimeout = 100 * time.Millisecond
	defer func() { compactTimeout = old }()

	// 摘要调用挂死：忽略 ctx（真实端点挂死时 HTTP 层不响应 ctx，靠超时掐断后
	// 下游才感知——这里模拟「调用方不再读、生成侧永挂」的等价状态）。
	var sawOnce sync.Once
	sawCanceled := make(chan struct{})
	s.stream = func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		go func() {
			<-ctx.Done()
			sawOnce.Do(func() { close(sawCanceled) })
		}()
		ch := make(chan llm.StreamEvent) // 永不产出终态，永不 close
		return ch, nil
	}

	done := make(chan error, 1)
	go func() {
		_, err := s.Compact("")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("挂死的摘要调用应超时返回错误")
		}
		if !strings.Contains(err.Error(), "摘要失败") {
			t.Fatalf("超时应走摘要失败路径（人话）: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("手动压缩未在超时后返回（请求 goroutine 永挂回归）")
	}
	select {
	case <-sawCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("超时后摘要调用的 ctx 应被取消")
	}
	// fail-closed：历史不动
	if len(s.History().Messages) != len(before) {
		t.Fatalf("超时失败不得改动历史: %d → %d", len(before), len(s.History().Messages))
	}
	// compacting 已复位：重入应报「压缩已在进行中」以外的错误（即不再被 compacting 挡）
	_, err := s.Compact("")
	if err != nil && strings.Contains(err.Error(), "压缩已在进行中") {
		t.Fatalf("超时后 compacting 应复位（重入仍被拒）: %v", err)
	}
}

// TestManualCompactBusyRejectedStays：既有防重入不回归（compacting 期间第二次
// Compact 仍被 ErrBusy 语义拒绝）。
func TestManualCompactBusyRejectedStays(t *testing.T) {
	s, reg := newTestSession(t)
	bindDefaultWithWindow(t, reg, 100000)
	s.history = bigHistory(6)

	gate := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	s.stream = func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		last := msgs[len(msgs)-1]
		if last.Role == "user" && strings.Contains(last.Content, "上下文压缩引擎") {
			once.Do(func() { close(gate) })
			<-release
			ch := make(chan llm.StreamEvent, 2)
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: summaryText}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: summaryText}, FinishReason: llm.FinishStop,
			}}
			close(ch)
			return ch, nil
		}
		t.Fatalf("未预期的非摘要调用")
		return nil, nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Compact("")
	}()
	<-gate
	_, err := s.Compact("")
	if err == nil || !strings.Contains(err.Error(), "压缩已在进行中") {
		t.Fatalf("压缩进行中应拒绝重入: %v", err)
	}
	close(release)
	<-done
}
