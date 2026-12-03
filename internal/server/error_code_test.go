// 错误语义通道钉子（2026-12 降级兜底专项·批一）：三类前端语义分叉必须靠
// **协议 error.code**（而非文案匹配）判定——
//   - busy 类（CodeBusy）：ErrBusy（会话忙）与 busyChildAnywhere（正在派发中）
//     两个拒绝源都要带码（前端 sendRejectedBusy 自愈链的入口）；
//   - 附件读取失败（CodeAttachmentRead）：chat.send 的 path 形态读不到文件时
//     带专用码（前端 base64 降级重发链的入口）；大小超限等**别的**参数错
//     必须仍是 CodeInvalidParams（降级重发也救不了，不能误触发降级）。
// 文案不变：老客户端（只看 message）的兼容回落判定继续有效。
package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/protocol"
)

// TestSendBusyRejectCarriesCode：会话生成中（ErrBusy → errorCode → CodeBusy）
// 的 chat.send 拒绝必须带 CodeBusy。
func TestSendBusyRejectCarriesCode(t *testing.T) {
	release := make(chan struct{})
	srv, client, _ := newTestServer(t, func(_ context.Context, _ config.ModelConfig, _ []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 4)
		go func() {
			defer close(ch)
			<-release // 挂住这一轮：会话保持 busy
			ch <- llm.StreamEvent{Type: llm.EventDone, Result: &llm.ChatResult{
				Message: llm.Message{Role: "assistant", Content: "完成。"}, FinishReason: llm.FinishStop}}
		}()
		return ch, nil
	})
	_ = srv
	t.Cleanup(func() { close(release) })

	resp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{Text: "开轮占住会话"})
	if resp == nil || resp.Error != nil {
		t.Fatalf("首条 send 应成功: %+v", resp)
	}

	blocked := client.call(protocol.MethodChatSend, protocol.ChatSendParams{Text: "再发一条"})
	if blocked == nil || blocked.Error == nil {
		t.Fatalf("busy 中的 send 应被拒绝: %+v", blocked)
	}
	if blocked.Error.Code != protocol.CodeBusy {
		t.Fatalf("错误码应为 CodeBusy=%d: %+v", protocol.CodeBusy, blocked.Error)
	}
}

// TestAttachmentPathReadErrorCarriesCode：path 形态附件读不到文件 →
// CodeAttachmentRead（不降级白读的判定入口）；同一响应的其他参数错（大小超限、
// 类型不支持）仍是 CodeInvalidParams。
func TestAttachmentPathReadErrorCarriesCode(t *testing.T) {
	srv, client, _ := newTestServer(t, nil)
	_ = srv

	// path 不存在 → 专用码
	missing := filepath.Join(t.TempDir(), "gone.png")
	resp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{
		Text:   "带图",
		Images: []protocol.ChatSendImage{{Path: missing, Mime: "image/png"}},
	})
	if resp == nil || resp.Error == nil {
		t.Fatalf("path 读不到应报错: %+v", resp)
	}
	if resp.Error.Code != protocol.CodeAttachmentRead {
		t.Fatalf("错误码应为 CodeAttachmentRead=%d: %+v", protocol.CodeAttachmentRead, resp.Error)
	}
	if !strings.Contains(resp.Error.Message, "本地文件读取失败") {
		t.Fatalf("文案回落特征串应保留（老客户端兼容）: %q", resp.Error.Message)
	}

	// 文件存在但超限 → 别的参数错，仍是 CodeInvalidParams（不误触发降级）
	big := filepath.Join(t.TempDir(), "big.png")
	if err := os.WriteFile(big, make([]byte, llm.MaxImageBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	oversize := client.call(protocol.MethodChatSend, protocol.ChatSendParams{
		Text:   "带图",
		Images: []protocol.ChatSendImage{{Path: big, Mime: "image/png"}},
	})
	if oversize == nil || oversize.Error == nil {
		t.Fatal("超限应报错")
	}
	if oversize.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("超限错误码应为 CodeInvalidParams（不是附件读取失败）: %+v", oversize.Error)
	}
}
