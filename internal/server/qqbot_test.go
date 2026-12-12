package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/qqbot"
)

func TestQQBotRPCAndSharedAssistantSessionBridge(t *testing.T) {
	srv, client, _ := newTestServer(t, func(_ context.Context, _ config.ModelConfig, msgs []llm.Message, _ []llm.Option) (<-chan llm.StreamEvent, error) {
		ch := make(chan llm.StreamEvent, 2)
		last := ""
		if len(msgs) > 0 {
			last = msgs[len(msgs)-1].Content
		}
		reply := "助手已收到：" + last
		ch <- llm.StreamEvent{Type: "text", TextDelta: reply}
		ch <- llm.StreamEvent{Type: "done", Result: &llm.ChatResult{
			Message: llm.Message{Role: "assistant", Content: reply},
		}}
		close(ch)
		return ch, nil
	})
	defer srv.CloseQQBot()

	qqPath := filepath.Join(t.TempDir(), "qqbot.json")
	srv.AttachQQBot(qqPath)

	// 1. qqbot.get 初始态 = disabled
	resp := client.call(protocol.MethodQQBotGet, nil)
	if resp.Error != nil {
		t.Fatalf("qqbot.get failed: %v", resp.Error)
	}
	var got protocol.QQBotGetResult
	b, _ := json.Marshal(resp.Result)
	_ = json.Unmarshal(b, &got)
	if got.Enabled || got.HasSecret || got.Status.State != "disabled" || got.WebhookPath != "/qqbot/webhook" {
		t.Fatalf("unexpected initial qqbot.get: %+v", got)
	}

	// 2. qqbot.set 写入 Webhook 模式 + 密钥（再测空密钥更新保留原密钥）
	tr := true
	appID := "102999888"
	secret := "test-secret-xyz"
	mode := config.QQBotModeWebhook
	resp = client.call(protocol.MethodQQBotSet, protocol.QQBotSetParams{
		Enabled:      &tr,
		AppID:        &appID,
		ClientSecret: &secret,
		Mode:         &mode,
		AllowUsers:   []string{"u-alpha"},
	})
	if resp.Error != nil {
		t.Fatalf("qqbot.set failed: %v", resp.Error)
	}
	b, _ = json.Marshal(resp.Result)
	_ = json.Unmarshal(b, &got)
	if !got.Enabled || !got.HasSecret || got.Status.State != "webhook" || len(got.AllowUsers) != 1 {
		t.Fatalf("unexpected qqbot.set result: %+v", got)
	}
	// 更新白名单但不传密钥 → 应保留原密钥
	emptySec := ""
	resp = client.call(protocol.MethodQQBotSet, protocol.QQBotSetParams{
		ClientSecret: &emptySec,
		ClearUsers:   true,
	})
	if resp.Error != nil {
		t.Fatalf("qqbot.set keep-secret failed: %v", resp.Error)
	}
	diskCfg := config.LoadQQBot(qqPath)
	if diskCfg.ClientSecret != secret || len(diskCfg.AllowUsers) != 0 {
		t.Fatalf("disk config mismatch: %+v", diskCfg)
	}

	// 3. 验证 /qqbot/webhook 路由已挂载在 Server.routes() 上并能响应 Op 13 验证
	op13Req := httptest.NewRequest(http.MethodPost, "/qqbot/webhook",
		strings.NewReader(`{"op":13,"d":{"plain_token":"hello13","event_ts":"1700001234"}}`))
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, op13Req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"plain_token":"hello13"`) {
		t.Fatalf("webhook op13 route failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. 模拟 QQ 入站消息 → 自动落入共享助手会话并推进助手对话
	id1, sess1, err := srv.resolveQQAssistantSession(false)
	if err != nil || id1 == "" || sess1 == nil {
		t.Fatalf("resolveQQAssistantSession failed: %v", err)
	}
	// 再调一次必须复用同一共享会话
	id1Again, _, err := srv.resolveQQAssistantSession(false)
	if err != nil || id1Again != id1 {
		t.Fatalf("expected same shared session %s, got %s (%v)", id1, id1Again, err)
	}
	// /new 语义（forceNew=true）应切出新助手会话并持久化
	id2, _, err := srv.resolveQQAssistantSession(true)
	if err != nil || id2 == "" || id2 == id1 {
		t.Fatalf("expected new shared session distinct from %s, got %s (%v)", id1, id2, err)
	}
	if config.LoadQQBot(qqPath).SessionID != id2 {
		t.Fatalf("expected qqbot.json SessionID=%s, got %s", id2, config.LoadQQBot(qqPath).SessionID)
	}

	// 验证真实 QQ 消息通过 handleQQBotMessage 驱动共享助手会话落库
	// （外发 Reply 打不到真实腾讯 API，仅报错记日志，但共享助手会话已完成该轮对话并落库）
	srv.handleQQBotMessage(context.Background(), qqbot.IncomingMessage{
		Scene:   "c2c",
		MsgID:   "m-100",
		OpenID:  "u-alpha",
		Content: "你好QQ助手",
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hresp := client.call(protocol.MethodAssistantHistory, protocol.ChatHistoryParams{SessionID: id2})
		raw, _ := json.Marshal(hresp.Result)
		if strings.Contains(string(raw), "助手已收到：你好QQ助手") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("shared assistant session did not record QQ message & assistant reply")
}
