package qqbot

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/moyunteng/lxcode/internal/config"
)

func TestWebhookOp13ValidationAndSignatureVerification(t *testing.T) {
	gotCh := make(chan IncomingMessage, 2)
	svc := NewService(func(_ context.Context, msg IncomingMessage) {
		gotCh <- msg
	}, nil)
	svc.Reload(config.QQBot{
		Enabled:      true,
		AppID:        "102000123",
		ClientSecret: "my-secret-key",
		Mode:         config.QQBotModeWebhook,
	})
	defer svc.Stop()

	if st := svc.Status(); st.State != "webhook" {
		t.Fatalf("expected webhook state, got %+v", st)
	}

	// 1. Op 13 URL validation
	op13 := `{"op":13,"d":{"plain_token":"tok-abc","event_ts":"1700000000"}}`
	rec := httptest.NewRecorder()
	svc.ServeWebhook(rec, httptest.NewRequest(http.MethodPost, "/qqbot/webhook", strings.NewReader(op13)))
	if rec.Code != http.StatusOK {
		t.Fatalf("op13 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var valResp struct {
		PlainToken string `json:"plain_token"`
		Signature  string `json:"signature"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &valResp); err != nil {
		t.Fatal(err)
	}
	if valResp.PlainToken != "tok-abc" {
		t.Fatalf("plain_token mismatch: %q", valResp.PlainToken)
	}
	pub, priv := deriveEd25519Key("my-secret-key")
	sigBytes, err := hex.DecodeString(valResp.Signature)
	if err != nil || !ed25519.Verify(pub, []byte("1700000000tok-abc"), sigBytes) {
		t.Fatalf("op13 signature invalid: %s", valResp.Signature)
	}

	// 2. Op 0 with invalid signature → 401
	op0Body := []byte(`{"op":0,"t":"C2C_MESSAGE_CREATE","d":{"id":"m1","author":{"user_openid":"u1"},"content":"hello webhook"}}`)
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", bytes.NewReader(op0Body))
	reqBad.Header.Set("X-Signature-Timestamp", "1700000001")
	reqBad.Header.Set("X-Signature-Ed25519", strings.Repeat("00", 64))
	svc.ServeWebhook(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", recBad.Code)
	}

	// 3. Op 0 with valid Ed25519 signature → accepted & dispatched
	ts := "1700000002"
	validSig := ed25519.Sign(priv, append([]byte(ts), op0Body...))
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", bytes.NewReader(op0Body))
	reqOK.Header.Set("X-Signature-Timestamp", ts)
	reqOK.Header.Set("X-Signature-Ed25519", hex.EncodeToString(validSig))
	svc.ServeWebhook(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", recOK.Code, recOK.Body.String())
	}

	select {
	case msg := <-gotCh:
		if msg.Scene != "c2c" || msg.OpenID != "u1" || msg.Content != "hello webhook" {
			t.Fatalf("unexpected msg: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for webhook message")
	}

	// 4. Duplicate msg_id should be ignored
	recDup := httptest.NewRecorder()
	reqDup := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", bytes.NewReader(op0Body))
	reqDup.Header.Set("X-Signature-Timestamp", ts)
	reqDup.Header.Set("X-Signature-Ed25519", hex.EncodeToString(validSig))
	svc.ServeWebhook(recDup, reqDup)
	select {
	case dup := <-gotCh:
		t.Fatalf("duplicate msg should have been ignored, got %+v", dup)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestWebSocketGatewayDispatchAndChunkedReply(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var (
		mu      sync.Mutex
		replies []map[string]any
		wsURL   string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/app/getAppAccessToken", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-123", "expires_in": "7200"})
	})
	mux.HandleFunc("/gateway/bot", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "QQBot tok-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"url": wsURL})
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 30000}})
		var ident struct {
			Op int `json:"op"`
			D  struct {
				Token   string `json:"token"`
				Intents int    `json:"intents"`
			} `json:"d"`
		}
		if err := c.ReadJSON(&ident); err != nil || ident.Op != 2 || ident.D.Intents != intentGroupAndC2C {
			return
		}
		_ = c.WriteJSON(map[string]any{
			"op": 0, "s": 1, "t": "READY",
			"d": map[string]any{"session_id": "sess-1", "user": map[string]any{"username": "LxcodeBot"}},
		})
		_ = c.WriteJSON(map[string]any{
			"op": 0, "s": 2, "t": "GROUP_AT_MESSAGE_CREATE",
			"d": map[string]any{
				"id":           "gmsg-1",
				"group_openid": "grp-9",
				"author":       map[string]any{"member_openid": "mem-7"},
				"content":      " <@!102000123> 帮我看看项目状态 ",
			},
		})
		// Keep open until client closes
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	})
	mux.HandleFunc("/v2/groups/grp-9/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		replies = append(replies, body)
		mu.Unlock()
		// 模拟未开通 markdown 权限（50056），验证自动换 msg_seq 降级纯文本
		if int(body["msg_type"].(float64)) == msgTypeMarkdown {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 50056, "message": "markdown not allowed"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "sent-1"})
	})
	mux.HandleFunc("/v2/groups/grp-9/files", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["file_data"] == "" {
			http.Error(w, "missing file_data", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"file_info": "fi-xyz", "ttl": 300})
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()
	wsURL = "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	gotCh := make(chan IncomingMessage, 1)
	svc := NewService(func(ctx context.Context, msg IncomingMessage) {
		gotCh <- msg
	}, nil)
	svc.apiBaseOvr = ts.URL

	cfg := config.QQBot{
		Enabled:      true,
		AppID:        "102000123",
		ClientSecret: "sec-xyz",
		Mode:         config.QQBotModeWebSocket,
	}
	res := svc.TestConnection(context.Background(), cfg)
	if !res.OK {
		t.Fatalf("TestConnection failed: %+v", res)
	}
	svc.Reload(cfg)
	defer svc.Stop()

	var msg IncomingMessage
	select {
	case msg = <-gotCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WS GROUP_AT_MESSAGE_CREATE")
	}
	if msg.Scene != "group" || msg.GroupOpenID != "grp-9" || msg.Content != "帮我看看项目状态" {
		t.Fatalf("unexpected group msg: %+v", msg)
	}
	if st := svc.Status(); st.State != "connected" || st.BotName != "LxcodeBot" {
		t.Fatalf("unexpected connected status: %+v", st)
	}

	// Send markdown text → first hits 50056, auto-falls back to msg_type=0 with incremented msg_seq
	if err := svc.Reply(context.Background(), msg, "# 标题\n**加粗**\n```go\nfmt.Println(1)\n```"); err != nil {
		t.Fatalf("Reply markdown fallback failed: %v", err)
	}
	// Send image via base64 file_data → msg_type=7 with next msg_seq
	if err := svc.ReplyImageData(context.Background(), msg, []byte("fake-png-bytes")); err != nil {
		t.Fatalf("ReplyImageData failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(replies) != 3 {
		t.Fatalf("expected 3 message posts (md 50056 + text fallback + image media), got %d", len(replies))
	}
	seq0 := int(replies[0]["msg_seq"].(float64))
	seq1 := int(replies[1]["msg_seq"].(float64))
	seq2 := int(replies[2]["msg_seq"].(float64))
	if seq0 != 1 || seq1 != 2 || seq2 != 3 {
		t.Fatalf("expected strictly incrementing seqStore 1,2,3; got %d,%d,%d", seq0, seq1, seq2)
	}
	if int(replies[2]["msg_type"].(float64)) != msgTypeMedia {
		t.Fatalf("expected msg_type=7 for image, got %v", replies[2]["msg_type"])
	}
}
