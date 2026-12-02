package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
)

// ---------- 修 2：estimateText 的 CJK 感知 ----------

// 纯英文串：行为不变（仍是字节 ÷4，向上取整）。
func TestEstimateTextAsciiUnchanged(t *testing.T) {
	s := strings.Repeat("abcdefgh", 10) // 80 字节
	want := (80 + 3) / 4             // 20
	if got := estimateText(s); got != want {
		t.Fatalf("纯英文应仍按字节 ÷4: got=%d want=%d", got, want)
	}
}

// 纯中文串：每字 1 token，而不是 3 字节 ÷4 = 0.75。
func TestEstimateTextChinese(t *testing.T) {
	s := strings.Repeat("汉", 100) // 100 字，300 字节
	if got := estimateText(s); got != 100 {
		t.Fatalf("纯中文应按 1 token/字 计: got=%d want=100", got)
	}
	// 旧公式给的是 ceil(300/4)=75——新值必须明显高于它，低估不再
	if old := (len(s) + 3) / 4; estimateText(s) <= old {
		t.Fatalf("CJK 感知估算应高于旧字节估算: new=%d old=%d", estimateText(s), old)
	}
}

// 混合串：CJK 按字计 + 非 CJK 字节按 ÷4 计，两者相加。
func TestEstimateTextMixed(t *testing.T) {
	s := "abcdefgh" + "汉汉汉汉" // 8 ASCII 字节 + 4 个汉字（12 字节）
	want := 4 + (8+3)/4         // 4 + 2 = 6
	if got := estimateText(s); got != want {
		t.Fatalf("混合串应 = CJK 字数 + 其余字节÷4: got=%d want=%d", got, want)
	}
	// 拉丁桶有余数（8 字节 → 2 token，余 1）不丢：换长度验证向上取整
	s2 := "abcdef" + "汉" // 6 字节 + 1 字
	if got := estimateText(s2); got != 1+2 {
		t.Fatalf("拉丁部分应向上取整: got=%d want=3", got)
	}
}

// ---------- 修 1：失败轮不覆盖真实锚点 ----------

// 失败轮保留真实锚点：先成功轮设下真实锚点 → 失败轮 → 锚点不变（采样基线跟上
// 当前历史，供投影算增量）。
func TestFailedRoundKeepsRealAnchor(t *testing.T) {
	s, reg := newTestSession(t)
	bindDefaultWithWindow(t, reg, 32768)
	s.stream = (&fakeStream{script: [][]llm.StreamEvent{textResultWithUsage("好", 5, 777)}}).stream
	if err := s.Send("你好"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !s.Busy() })
	if got := s.ContextUsage(); got.Used != 777 || got.Estimated {
		t.Fatalf("前置条件：应有真实锚点: %+v", got)
	}

	// 失败轮：stream 直接报错（res == nil）
	s.stream = func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		return nil, context.DeadlineExceeded
	}
	if _, err := s.streamRound(context.Background(), "", "", "", nil, s.History().Messages, "", 0); err == nil {
		t.Fatal("前置条件：失败轮应返回错误")
	}
	got := s.ContextUsage()
	if got.Used != 777 || got.Estimated {
		t.Fatalf("失败轮应保留真实锚点: %+v", got)
	}
	// 采样基线跟上当前历史（投影按新基线算"之后长了多少"）
	if want := historyTokens(s.History().Messages); got.SampledTokens != want {
		t.Fatalf("采样基线应跟上当前历史: got=%d want=%d", got.SampledTokens, want)
	}
}

// 无锚点时失败轮仍回落估算（初始可用性）：新会话第一轮就失败，指示器不能是 0。
func TestFailedRoundWithoutAnchorFallsBackToEstimate(t *testing.T) {
	s, reg := newTestSession(t)
	bindDefaultWithWindow(t, reg, 32768)
	s.stream = func(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
		return nil, context.DeadlineExceeded
	}
	history := []llm.Message{{Role: "user", Content: "一段足够长的用户消息，让估算值明显大于零"}}
	if _, err := s.streamRound(context.Background(), "", "", "", nil, history, "", 0); err == nil {
		t.Fatal("前置条件：失败轮应返回错误")
	}
	got := s.ContextUsage()
	if got.Used <= 0 || !got.Estimated {
		t.Fatalf("无锚点时失败轮应回落估算: %+v", got)
	}
	if got.Window != 32768 {
		t.Fatalf("窗口应来自模型配置: %+v", got)
	}
}

// 成功轮正常更新锚点（回归：修 1 不影响成功路径）。
func TestSuccessRoundUpdatesAnchor(t *testing.T) {
	s, reg := newTestSession(t)
	bindDefaultWithWindow(t, reg, 32768)
	s.stream = (&fakeStream{script: [][]llm.StreamEvent{textResultWithUsage("好", 5, 111)}}).stream
	if err := s.Send("一"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !s.Busy() })
	if got := s.ContextUsage(); got.Used != 111 || got.Estimated {
		t.Fatalf("成功轮应更新真实锚点: %+v", got)
	}
	// 上一轮是失败轮（锚点保留）的会话，下一轮成功照样更新——不是被锁死在旧值
	s.stream = (&fakeStream{script: [][]llm.StreamEvent{textResultWithUsage("好", 5, 222)}}).stream
	if err := s.Send("二"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !s.Busy() })
	if got := s.ContextUsage(); got.Used != 222 || got.Estimated {
		t.Fatalf("成功轮应正常更新锚点: %+v", got)
	}
}
