// 流式 idle 看门狗（2026-12「怎么发都没用」busy 假死链的治本修复）：
//   - 端点 TCP 挂着不吐字 → 流事件停更 → 看门狗到点取消本轮 → busy 正常复位
//     （此前该轮永久阻塞，s.busy 永不复位，后续 Send 全被 ErrBusy 拒绝）；
//   - 正常长流（事件间隔 < 阈值）不受影响（每条事件都喂狗）；
//   - 中断收尾走既有取消语义：partial 保留、未执行的 tool_call 补配对（P5）。
// 看门狗阈值按分钟计（真实配置域），单测经 WithStreamIdle 注入分钟级以下的
// 值（deadline = N 分钟，N 可为 0 之外的任意正整数——单测用 1 分钟仍太慢，
// 故注入场景与真实链路共用同一份代码路径，时值由测试决定）。
package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
)

// hangingStream：发一个 delta 后永久挂住（端点挂死——永不吐第二个事件、
// 也不关闭通道、不响应取消）。看门狗必须能在阈值后收掉这一轮。
func hangingStream() StreamFn {
	return func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent) // 无缓冲、无人投递——消费端 range 永久阻塞
		go func() {
			<-ctx.Done() // 取消后才退出（不投递任何终态事件——模拟适配器不响应）
			_ = ctx
		}()
		go func() {
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "开头"}
			<-ctx.Done()
		}()
		return ch, nil
	}
}

// TestStreamIdleWatchdogInterruptsHangingStream：流挂起超过阈值 → 本轮被中断、
// busy 复位、TurnError 带人话文案（含「生成无响应」与分钟数）、errors.As 命中
// idleWatchdogError、非 aborted 语义（不喂「用户中断」通告）、partial 保留。
// 这组断言钉的是 P1-A 哨兵死代码回归：触发分支只 break 不取消派生 ctx 时，
// wrapIdleWatchdog 判定恒 false → TurnError 永远落在「流意外结束」（tester
// 探针实测抓到的缺陷）。TurnError 文案从事件流里取证（宿主视角，不是内部态）。
func TestStreamIdleWatchdogInterruptsHangingStream(t *testing.T) {
	old := idleDeadlineOverride
	idleDeadlineOverride = func(minutes int) time.Duration { return 150 * time.Millisecond }
	t.Cleanup(func() { idleDeadlineOverride = old })

	s, reg := newTestSession(t)
	bindDefault(t, reg)
	s.SetStream(hangingStream())

	// 收 TurnError 事件（宿主视角取证——文案与 aborted 位都在事件里）。
	errEvents := make(chan TurnErrorEvent, 4)
	s.SetEmitter(func(ev Event) {
		if e, ok := ev.(TurnErrorEvent); ok {
			errEvents <- e
		}
	})

	if err := s.Send("慢慢说", WithStreamIdle(1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !s.Busy() }) // 看门狗掐断后 busy 必须复位
	if s.Busy() {
		t.Fatal("看门狗中断后 busy 应已复位")
	}
	// TurnError 文案必须是人话（P1-A 主断言）：含「生成无响应」与分钟数，
	// 绝不能落在「流意外结束」的兜底分支。
	select {
	case e := <-errEvents:
		if e.Aborted {
			t.Fatal("看门狗中断不应标 aborted 位（不是用户停的）")
		}
		for _, want := range []string{"生成无响应", "1 分钟"} {
			if !strings.Contains(e.Message, want) {
				t.Fatalf("TurnError 文案缺 %q: %q", want, e.Message)
			}
		}
		if strings.Contains(e.Message, "流意外结束") {
			t.Fatalf("TurnError 落在断流兜底文案（哨兵死代码回归）: %q", e.Message)
		}
		if e.Partial == nil || !strings.Contains(e.Partial.Content, "开头") {
			t.Fatalf("TurnError 应携带 partial（已生成部分）: %+v", e.Partial)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未见 TurnError 事件")
	}
	// errors.As 判定命中（runTurn 错误分支的判定依据——不命中就走 aborted 语义）。
	// 直接复现错误路径取 err 太重，这里验证 wrapIdleWatchdog 的判定接缝：
	// 派生 ctx 已取消 + 会话 ctx 未断 + lastErr 非空 → 必须包成 idleWatchdogError。
	var werr error = errors.New("任意收尾错误")
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	<-cancelledCtx.Done()
	wrapped := wrapIdleWatchdog(cancelledCtx, context.Background(), werr, 1)
	var idleErr *idleWatchdogError
	if !errors.As(wrapped, &idleErr) {
		t.Fatalf("wrapIdleWatchdog 判定接缝失效（errors.As 未命中）: %v", wrapped)
	}
	// 对照组：会话 ctx 也断了（用户取消）→ 不包装（aborted 语义归 runTurn）。
	if errors.As(wrapIdleWatchdog(cancelledCtx, cancelledCtx, werr, 1), &idleErr) {
		t.Fatal("会话 ctx 已断（用户取消）时不应包装成看门狗错误")
	}
	// partial 保留：开头那个 delta 已入历史（中断保留已生成部分的既有语义）。
	hist := s.History()
	if len(hist.Messages) == 0 || !strings.Contains(hist.Messages[len(hist.Messages)-1].Content, "开头") {
		t.Fatalf("partial 内容应保留入历史: %+v", hist.Messages)
	}
	// 非 aborted 语义：不喂「用户中断」被动通告（看门狗不是用户停的）。
	if n := len(s.passiveNotices); n != 0 {
		t.Fatalf("看门狗中断不应入队用户中断通告: %v", s.passiveNotices)
	}
}

// TestStreamIdleWatchdogNoteIsHuman：文案钉住（人话 + 配置指引）。
func TestStreamIdleWatchdogNoteIsHuman(t *testing.T) {
	got := streamIdleNote(5)
	for _, want := range []string{"生成无响应", "5 分钟", "流式空闲超时"} {
		if !strings.Contains(got, want) {
			t.Fatalf("文案缺 %q: %q", want, got)
		}
	}
}

// TestNormalSlowStreamUnaffected：事件间隔小于阈值的长思考流不受影响——
// 每条 delta 都喂狗（间隔重置），正常收尾（busy 复位 + done 内容完整）。
// 注入阈值 1 分钟、事件间隔 40ms（远小于任何真实阈值）。
func TestNormalSlowStreamUnaffected(t *testing.T) {
	old := idleDeadlineOverride
	idleDeadlineOverride = func(minutes int) time.Duration { return 5 * time.Second }
	t.Cleanup(func() { idleDeadlineOverride = old })

	s, reg := newTestSession(t)
	bindDefault(t, reg)
	s.SetStream(func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 8)
		go func() {
			defer close(ch)
			for i := 0; i < 5; i++ {
				time.Sleep(40 * time.Millisecond)
				ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "块"}
			}
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "块块块块块"}, FinishReason: llm.FinishStop}}
		}()
		return ch, nil
	})
	if err := s.Send("长思考", WithStreamIdle(1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !s.Busy() })
	hist := s.History()
	last := hist.Messages[len(hist.Messages)-1]
	if last.Role != "assistant" || !strings.Contains(last.Content, "块块块块块") {
		t.Fatalf("正常流不应被看门狗干扰: %+v", last)
	}
	if last.Interrupted {
		t.Fatal("正常完成的轮不应带 interrupted 位")
	}
}

// TestIdleWatchdogRepairsUnpairedToolCalls：流在 tool_call 聚合完成后被看门狗
// 掐断——未执行的调用必须补配对（P5 sinkSkippedToolResults 语义），否则压缩
// 切点永久卡在它之前（严格端点还会 400 拒收整轮）。
func TestIdleWatchdogRepairsUnpairedToolCalls(t *testing.T) {
	old := idleDeadlineOverride
	idleDeadlineOverride = func(minutes int) time.Duration { return 150 * time.Millisecond }
	t.Cleanup(func() { idleDeadlineOverride = old })

	s, reg := newTestSession(t)
	bindDefault(t, reg)
	s.SetStream(func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent)
		go func() {
			ch <- llm.StreamEvent{Type: llm.EventToolCall, ToolCall: func() llm.ToolCall {
				tc := llm.ToolCall{ID: "call-1", Type: "function"}
				tc.Function.Name = "read_file"
				tc.Function.Arguments = `{"path":"x"}`
				return tc
			}()}
			<-ctx.Done() // 挂死——聚合完成后不再有任何事件
		}()
		return ch, nil
	})
	if err := s.Send("读个文件", WithStreamIdle(1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !s.Busy() })
	// 配对不变量：AnalyzeToolPairing 对整段历史不应报出未等到结果的调用。
	hist := s.History()
	a := AnalyzeToolPairing(hist.Messages)
	if len(a.Unpaired) != 0 {
		t.Fatalf("看门狗中断后仍存在未配对的 tool_call: %v", a.Unpaired)
	}
}

// TestStreamIdleDisabledByDefault：不注入阈值（内核默认 0）时挂死流不被掐——
// 护栏只在 server 显式配置后生效（纯内核调用方零副作用）。用例以「取消路径
// 仍可用」收尾避免真挂死：验证 N=0 时看门狗 goroutine 没有在短窗内取消 ctx。
func TestStreamIdleDisabledByDefault(t *testing.T) {
	old := idleDeadlineOverride
	idleDeadlineOverride = nil
	t.Cleanup(func() { idleDeadlineOverride = old })

	s, reg := newTestSession(t)
	bindDefault(t, reg)
	released := make(chan struct{})
	s.SetStream(func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent)
		go func() {
			defer close(ch)
			ch <- llm.StreamEvent{Type: llm.EventText, TextDelta: "开头"}
			<-ctx.Done()
			close(released)
		}()
		return ch, nil
	})
	if err := s.Send("挂住", WithStreamIdle(0)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // 远超单测用的看门狗窗——没被掐就是没启用
	select {
	case <-released:
		t.Fatal("未配置阈值时看门狗不应取消本轮")
	default:
	}
	s.Cancel()
	waitFor(t, func() bool { return !s.Busy() })
}

// TestDrainDeadlineFinishesAfterCancelWithHangingStream（P1-B）：用户取消 +
// 端点挂死（取消后既不吐终态也不关流——适配器「取消后必发 emitFinal」的约定
// 不兑现）→ 排空模式不能永久阻塞：兜底 deadline 到点强制收尾，busy 复位、
// TurnError 带「排空超时」人话（而不是永远卡在 busy 或「流意外结束」）。
// drainDeadline 是 30s 常量，单测等不动——这里注入一个极小的排空兜底
//（复用 idleDeadlineOverride 钩子的分钟换算口径：drain = idle 阈值 ×2），
// 收尾路径与生产共用同一份代码。
func TestDrainDeadlineFinishesAfterCancelWithHangingStream(t *testing.T) {
	old := drainDeadlineForTest
	drainDeadlineForTest = func() time.Duration { return 200 * time.Millisecond }
	t.Cleanup(func() { drainDeadlineForTest = old })

	s, reg := newTestSession(t)
	bindDefault(t, reg)
	s.SetStream(hangingStream())

	errEvents := make(chan TurnErrorEvent, 4)
	s.SetEmitter(func(ev Event) {
		if e, ok := ev.(TurnErrorEvent); ok {
			errEvents <- e
		}
	})

	if err := s.Send("慢慢说", WithStreamIdle(5)); err != nil {
		t.Fatal(err)
	}
	// 轮跑起来（busy 置位）后取消——进入排空模式，端点永不收尾。
	// 等 100ms 让首个 delta 先流出：取消信号与 delta 在 select 里竞争，
	// delta 先被选中时轮直接终态收尾（也合法，但会绕开排空路径）——
	// 这里钉的是「取消后排空超时」分支，让 delta 稳定先走。
	waitFor(t, func() bool { return s.Busy() })
	time.Sleep(100 * time.Millisecond)
	s.Cancel()
	// 排空兜底到点必须收尾：busy 复位（探针实测的「取消后 3s busy 仍 true」回归钉）。
	deadline := time.Now().Add(3 * time.Second)
	for s.Busy() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s.Busy() {
		t.Fatal("取消后排空超时应强制收尾，busy 仍卡死")
	}
	select {
	case e := <-errEvents:
		if !e.Aborted {
			t.Fatal("用户取消的收尾应标 aborted 位")
		}
		if !strings.Contains(e.Message, "排空超时") {
			t.Fatalf("取消后排空超时应呈人话（含「排空超时」）: %q", e.Message)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未见 TurnError 事件")
	}
	// partial 入历史（第一个 delta 已被消费——它必须保留在历史里）。
	hist := s.History()
	if len(hist.Messages) == 0 || !strings.Contains(hist.Messages[len(hist.Messages)-1].Content, "开头") {
		t.Fatalf("partial 内容应保留入历史: %+v", hist.Messages)
	}
}
