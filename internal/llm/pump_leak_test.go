// 流泵 goroutine 泄漏修复（2026-12 正确性审查）：
//   - pumpStream 转发 `out <- ev` 无 select、emitFinal 直发——消费端（turn.go 的
//     idle 看门狗 / 排空超时）收尾退出后无人读 out，泵与底层解析 goroutine 永久
//     阻塞在投递上（每个撞上的轮漏一组 goroutine）。
//   - 修法：emit 增加「缓冲还有空间就照常投递」钳制（Go select 的随机偏好会让
//     取消分支在缓冲非满时也被选中——事件被无谓丢弃）；emitFinal 改 select 双路
//     （ch / watchCtx.Done()）——watchCtx 取消是投递的逃生门，不取消时语义不变。
//     pumpStream 持有取消门，消费端停止读取后能单方面掐断它。
//
// 测试：纯函数形态断言（emit/emitFinal 的两路行为）+ 端到端 goroutine 数回归
// （挂死端点 + 消费端中途放弃 → goroutine 数必须回落）。
package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

// TestEmitFinalReturnsWhenWatchCtxCanceled：watchCtx 已断且无人读通道时
// emitFinal 必须返回（修复前的直发在此永久阻塞——泵 goroutine 泄漏的核心形态）。
func TestEmitFinalReturnsWhenWatchCtxCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan StreamEvent) // 无缓冲、无读者
	done := make(chan struct{})
	go func() {
		emitFinal(ctx, ch, StreamEvent{Type: EventError, Err: context.Canceled})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emitFinal 在 watchCtx 已断且无读者时仍阻塞（泵泄漏回归）")
	}
}

// TestEmitFinalDeliversWhenConsumerWaits：watchCtx 未断时终态事件照常送达
// （「取消后收尾事件丢失导致 UI 卡在生成中」的既有语义不回归）。
func TestEmitFinalDeliversWhenConsumerWaits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan StreamEvent, 1)
	emitFinal(ctx, ch, StreamEvent{Type: EventDone, Result: &ChatResult{}})
	if ev := <-ch; ev.Type != EventDone {
		t.Fatalf("终态事件应送达: %+v", ev)
	}
}

// TestEmitDeliversWhileBufferAvailable：ctx 已断但缓冲还有空间时事件仍落进通道
// （循环 64 次钳掉 select 的随机偏好——若恒走取消分支必有一轮命中断言）。
func TestEmitDeliversWhileBufferAvailable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 64; i++ {
		ch := make(chan StreamEvent, 1) // 每次新通道：验证「缓冲非满必不丢」
		if !emit(ctx, ch, StreamEvent{Type: EventText, TextDelta: "x"}) {
			t.Fatalf("第 %d 次：缓冲空着 emit 却走了取消分支（事件被无谓丢弃）", i)
		}
		if len(ch) != 1 {
			t.Fatalf("缓冲通道应收进事件: %d", len(ch))
		}
	}
}

// TestEmitFinalDeliversDuringGrace：消费端已收尾（无人读），终态事件在宽限窗内
// 被延迟到达的消费者收走（turn.go 排空模式的最后一读窗口——纯 select 双路会丢
// 它，TestOpenAIStreamCancel 抓到过）。
func TestEmitFinalDeliversDuringGrace(t *testing.T) {
	old := emitFinalGrace
	emitFinalGrace = 200 * time.Millisecond
	defer func() { emitFinalGrace = old }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan StreamEvent) // 无缓冲、无读者
	delivered := make(chan StreamEvent, 1)
	go func() {
		emitFinal(ctx, ch, StreamEvent{Type: EventError, Result: &ChatResult{FinishReason: FinishAborted}})
	}()
	go func() {
		time.Sleep(50 * time.Millisecond) // 宽限窗内才来的消费者（排空模式同构）
		delivered <- <-ch
	}()
	select {
	case ev := <-delivered:
		if ev.Type != EventError {
			t.Fatalf("终态事件应送达: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("宽限窗内到达的消费者应收到终态事件")
	}
}

// TestEmitReturnsWhenCanceledAndFull：缓冲满且 ctx 已断时 emit 必须返回
// （泵的阻塞位 = out 无缓冲且消费端不再读——这里同构验证）。
func TestEmitReturnsWhenCanceledAndFull(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan StreamEvent, 1)
	if !emit(ctx, ch, StreamEvent{Type: EventText, TextDelta: "a"}) {
		t.Fatal("缓冲空着第一条应送达")
	}
	done := make(chan struct{})
	go func() {
		emit(ctx, ch, StreamEvent{Type: EventText, TextDelta: "b"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("缓冲满且 ctx 已断时 emit 仍阻塞（泵泄漏回归）")
	}
}

// TestEmitWaitsWhenConsumerBusy：ctx 未断、消费者暂时不读时 emit 照常阻塞等待
// （逃生门只在取消时开——不能提前放弃投递）。
func TestEmitWaitsWhenConsumerBusy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan StreamEvent) // 无缓冲，消费者延迟 50ms 再读
	go func() {
		time.Sleep(50 * time.Millisecond)
		<-ch
	}()
	done := make(chan struct{})
	go func() {
		if !emit(ctx, ch, StreamEvent{Type: EventText, TextDelta: "a"}) {
			t.Error("emit 不应走取消分支（ctx 未断）")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emit 在消费者忙碌且 ctx 未断时不应提前返回")
	}
}

// hangingStreamServer：写一条 delta 后保持连接打开、永不吐后续数据（端点挂死）。
// 返回可手动触发「传输层收尾」的 release 句柄——关闭连接会把底层解析 goroutine
// 从读 body 的阻塞中唤醒，等价于看门狗/超时掐断后的传输层状态。
func hangingStreamServer(t *testing.T) (*httptest.Server, func()) {
	t.Helper()
	released := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"开头"}}]}`)
		fl.Flush()
		<-released // 连接保持打开：底层解析阻塞在读 body
	}))
	return srv, func() { close(released) }
}

// TestPumpExitsWhenCallerCancels：端到端——消费端读首事件后**取消调用方 ctx**
//（turn.go 的收尾契约：streamRound 返回前统一 cancelPump），此时端点仍挂死
//（解析阻塞在 body 读上）。修复前的两个泄漏位：泵阻塞在 `out <- ev`（emit 无
// select）、解析的终态直发（emitFinal 无 ctx）——即使请求 ctx 断了也退不出来。
// 修复后：泵经 emit/emitFinal 的 ctx 分支退出；解析的阻塞读被请求 ctx 取消唤醒。
// 不 release 传输层：验证取消路径自身就能收干净（不依赖端点配合断开）。
func TestPumpExitsWhenCallerCancels(t *testing.T) {
	base := runtime.NumGoroutine()
	srv, release := hangingStreamServer(t)
	defer release()
	c := mustClient(t, srv.URL, FormatOpenAI)

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := c.ChatStream(ctx, []Message{{Role: "user", Content: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch: // 消费一个事件后收尾
	case <-time.After(2 * time.Second):
		t.Fatal("等待首事件超时")
	}
	cancel() // 消费端收尾 = 取消调用方 ctx（不再读 ch、不排空）
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > base+2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > base+2 {
		t.Fatalf("消费端收尾（取消 ctx）后 goroutine 未回落（泵/解析泄漏）: 基线 %d 现在 %d", base, n)
	}
}

// TestPumpExitsWhenConsumerAbandons：端到端——消费端读首事件后放弃（不排空，
// 模拟 turn.go 看门狗/排空超时收尾后丢弃通道的真实状态），随后取消调用方 ctx
//（turn.go 的统一收尾）并收传输层。修复前泵阻塞在 `out <- ev`、解析阻塞在
// emitFinal 直发，goroutine 永不回落；修复后泵经 emit 的 ctx 分支退出、解析
// 经请求 ctx 取消退出。
func TestPumpExitsWhenConsumerAbandons(t *testing.T) {
	base := runtime.NumGoroutine()
	srv, release := hangingStreamServer(t)
	c := mustClient(t, srv.URL, FormatOpenAI)

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := c.ChatStream(ctx, []Message{{Role: "user", Content: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch: // 消费一个事件后放弃（通道由 GC 兜底，不排空）
	case <-time.After(2 * time.Second):
		t.Fatal("等待首事件超时")
	}
	cancel()
	release()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > base+2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > base+2 {
		t.Fatalf("消费端放弃后 goroutine 未回落（泵/解析泄漏）: 基线 %d 现在 %d", base, n)
	}
}
