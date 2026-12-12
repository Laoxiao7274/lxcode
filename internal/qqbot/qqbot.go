// Package qqbot 实现 QQ 开放平台官方机器人（Bot API v2）纯 Go 接入层，
// 吸收 LxRobot 线上实战经验：
//   - 统一走 api.bot.qq.com / sandbox.api.bot.qq.com（/app/getAppAccessToken、/gateway/bot、/v2/*）；
//   - 同时支持 WebSocket Gateway 长连接（自动心跳、Resume 断点续传、4914/4915/4006/4007/4009/4900 关闭码处理）
//     与 Webhook HTTP 回调（Ed25519 验签 + Op 13 回调地址校验）；
//   - 按 msg_id 维护 seqStore 严格递增 msg_seq 防 40054005 去重错误；
//   - 支持 QQ 受限 Markdown 转换（剥代码围栏、表格展平）及 50056 自动降级纯文本；
//   - 支持双向图片：QQ 来图下载入助手视觉，助手 share_file 产出的图片经 file_data base64 直传回 QQ（msg_type=7）。
package qqbot

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/moyunteng/lxcode/internal/config"
)

const (
	intentGroupAndC2C  = 1 << 25 // GROUP_AND_C2C_EVENT（群@ + C2C 单聊）
	maxReplyChunkRunes = 1500    // QQ 单条被动回复安全长度预算（留余量防 4800B 截断）
	maxPassiveReplies  = 4       // QQ 被动回复上限 5 次（含确认提醒/图，正文保守 ≤4 段）
	maxImageBytes      = 10 << 20
	dedupRingCap       = 512
	seqRingCap         = 1024
	tokenEarlyRefresh  = 5 * time.Minute

	msgTypeText     = 0
	msgTypeMarkdown = 2
	msgTypeMedia    = 7

	closeUnknown     = 4006
	closeAuthFailed  = 4007
	closeAlreadyAuth = 4009
	closeSeqInvalid  = 4900
	closeRateLimited = 4914
	closeSandboxOnly = 4915
)

// Attachment 描述 QQ 消息里携带的附件（图片等）。
type Attachment struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Filename    string `json:"filename"`
	Size        int64  `json:"size"`
}

// IncomingMessage 是归一化后的 QQ 入站消息（单聊或群@）。
type IncomingMessage struct {
	Scene       string       // "c2c" | "group"
	MsgID       string       // QQ 原消息 ID（被动回复必带）
	OpenID      string       // 发送者 user_openid / member_openid
	GroupOpenID string       // 群聊时的 group_openid
	Content     string       // 剥离 <@...> 与全角空白后的正文
	Attachments []Attachment // 原始附件列表
}

// Status 是前端与 RPC 可见的运行时状态快照。
type Status struct {
	State       string `json:"state"` // "disabled" | "connecting" | "connected" | "webhook" | "error"
	BotName     string `json:"bot_name,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	ConnectedAt int64  `json:"connected_at,omitempty"`
	MessagesIn  int64  `json:"messages_in"`
	MessagesOut int64  `json:"messages_out"`
	LastUserID  string `json:"last_user_id,omitempty"`
	LastGroupID string `json:"last_group_id,omitempty"`
}

// TestResult 是「测试连接」的结果。
type TestResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	GatewayURL string `json:"gateway_url,omitempty"`
	ExpiresIn  int    `json:"expires_in,omitempty"`
}

// MessageHandler 收到合规 QQ 消息后由宿主（server）负责转发给助手并回发。
type MessageHandler func(ctx context.Context, msg IncomingMessage)

// seqStore 为同一 msg_id 维护严格递增的 msg_seq（1, 2, 3...），防 40054005 去重拦截。
type seqStore struct {
	mu   sync.Mutex
	seqs map[string]int
	ring []string
	pos  int
}

func newSeqStore() *seqStore {
	return &seqStore{seqs: make(map[string]int, 64), ring: make([]string, seqRingCap)}
}

func (s *seqStore) next(msgID string) int {
	if msgID == "" {
		return 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seqs[msgID]++
	n := s.seqs[msgID]
	old := s.ring[s.pos]
	if old != "" && old != msgID {
		delete(s.seqs, old)
	}
	s.ring[s.pos] = msgID
	s.pos = (s.pos + 1) % len(s.ring)
	return n
}

// Service 管理单个 QQ 官方机器人的连接、Token 缓存、Webhook 验签与回复发送。
type Service struct {
	httpClient *http.Client
	wsDialer   *websocket.Dialer
	apiBaseOvr string // 测试覆盖 OpenAPI 基址（同时覆盖 token/gateway/v2 接口）

	handler        MessageHandler
	onStatusChange func(Status)

	mu         sync.Mutex
	cfg        config.QQBot
	runCtx     context.Context
	runCancel  context.CancelFunc
	loopDone   chan struct{}
	cachedTok  string
	tokExpiry  time.Time
	tokAppKey  string
	wsSessID   string
	lastSeq    int64
	state      string
	botName    string
	lastError  string
	connAt     int64
	lastUser   string
	lastGroup  string
	dedupOrder []string
	dedupSet   map[string]struct{}
	seqCache   *seqStore

	msgsIn  atomic.Int64
	msgsOut atomic.Int64
}

// NewService 创建 QQ 机器人服务实例。
func NewService(handler MessageHandler, onStatus func(Status)) *Service {
	return &Service{
		httpClient: &http.Client{Timeout: 20 * time.Second},
		wsDialer: &websocket.Dialer{
			HandshakeTimeout: 15 * time.Second,
		},
		handler:        handler,
		onStatusChange: onStatus,
		state:          "disabled",
		dedupSet:       make(map[string]struct{}, dedupRingCap),
		seqCache:       newSeqStore(),
	}
}

// Config 返回当前生效的配置副本。
func (s *Service) Config() config.QQBot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Status 返回当前运行时状态快照。
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{
		State:       s.state,
		BotName:     s.botName,
		LastError:   s.lastError,
		ConnectedAt: s.connAt,
		MessagesIn:  s.msgsIn.Load(),
		MessagesOut: s.msgsOut.Load(),
		LastUserID:  s.lastUser,
		LastGroupID: s.lastGroup,
	}
}

// Reload 热重载配置：按 Enabled 与 Mode 启动/切换/停止后台 WebSocket 或进入 Webhook 监听态。
func (s *Service) Reload(cfg config.QQBot) {
	s.Stop()

	s.mu.Lock()
	s.cfg = cfg
	s.cachedTok = ""
	s.tokExpiry = time.Time{}
	s.tokAppKey = ""
	s.wsSessID = ""
	s.lastSeq = 0
	s.lastError = ""
	s.botName = ""
	s.connAt = 0

	if !cfg.Enabled {
		s.state = "disabled"
		s.mu.Unlock()
		s.emitStatus()
		return
	}
	if !cfg.Ready() {
		s.state = "error"
		s.lastError = "请填写完整的 AppID 与 ClientSecret"
		s.mu.Unlock()
		s.emitStatus()
		return
	}
	if cfg.EffectiveMode() == config.QQBotModeWebhook {
		s.state = "webhook"
		s.connAt = time.Now().UnixMilli()
		s.mu.Unlock()
		s.emitStatus()
		log.Printf("[qqbot] 已启用 Webhook 回调模式（app_id=%s，路径=/qqbot/webhook）", cfg.AppID)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.runCtx = ctx
	s.runCancel = cancel
	s.loopDone = done
	s.state = "connecting"
	s.mu.Unlock()
	s.emitStatus()

	go s.runWSLoop(ctx, done)
}

// Stop 停止当前 WebSocket 后台循环。
func (s *Service) Stop() {
	s.mu.Lock()
	cancel := s.runCancel
	done := s.loopDone
	s.runCancel = nil
	s.runCtx = nil
	s.loopDone = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *Service) setStatus(state, botName, lastErr string, connAt int64) {
	s.mu.Lock()
	changed := s.state != state || s.lastError != lastErr || (botName != "" && s.botName != botName)
	s.state = state
	if botName != "" {
		s.botName = botName
	}
	s.lastError = lastErr
	if connAt > 0 {
		s.connAt = connAt
	} else if state == "disabled" || state == "error" {
		s.connAt = 0
	}
	s.mu.Unlock()
	if changed {
		s.emitStatus()
	}
}

func (s *Service) emitStatus() {
	if s.onStatusChange != nil {
		s.onStatusChange(s.Status())
	}
}

func (s *Service) apiBase(cfg config.QQBot) string {
	if s.apiBaseOvr != "" {
		return strings.TrimRight(s.apiBaseOvr, "/")
	}
	return cfg.APIBase()
}

// ---------- AccessToken 管理 ----------

func (s *Service) fetchAccessToken(ctx context.Context, cfg config.QQBot) (string, int, error) {
	body, _ := json.Marshal(map[string]string{
		"appId":        strings.TrimSpace(cfg.AppID),
		"clientSecret": strings.TrimSpace(cfg.ClientSecret),
	})
	url := s.apiBase(cfg) + "/app/getAppAccessToken"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("请求 QQ Token 接口失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, fmt.Errorf("读取 QQ Token 响应失败: %w", err)
	}
	var out struct {
		AccessToken string      `json:"access_token"`
		ExpiresIn   json.Number `json:"expires_in"`
		Code        int         `json:"code"`
		Message     string      `json:"message"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", 0, fmt.Errorf("解析 QQ Token 响应失败（HTTP %d）: %s", resp.StatusCode, clipText(string(raw), 180))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || out.Code != 0 || out.AccessToken == "" {
		return "", 0, fmt.Errorf("获取 QQ AccessToken 失败（HTTP %d）: %s",
			resp.StatusCode, translateErrCode(out.Code, out.Message, string(raw)))
	}
	expSec, _ := strconv.Atoi(strings.TrimSpace(out.ExpiresIn.String()))
	if expSec <= 0 {
		expSec = 7200
	}
	return out.AccessToken, expSec, nil
}

func (s *Service) accessToken(ctx context.Context, forceRefresh bool) (string, config.QQBot, error) {
	s.mu.Lock()
	cfg := s.cfg
	appKey := fmt.Sprintf("%s|%s|%v", cfg.AppID, cfg.ClientSecret, cfg.Sandbox)
	if !forceRefresh && s.cachedTok != "" && s.tokAppKey == appKey && time.Now().Before(s.tokExpiry) {
		tok := s.cachedTok
		s.mu.Unlock()
		return tok, cfg, nil
	}
	s.mu.Unlock()

	if cfg.AppID == "" || cfg.ClientSecret == "" {
		return "", cfg, errors.New("QQ 机器人 AppID 或 ClientSecret 未配置")
	}
	tok, expSec, err := s.fetchAccessToken(ctx, cfg)
	if err != nil {
		return "", cfg, err
	}
	ttl := time.Duration(expSec)*time.Second - tokenEarlyRefresh
	if ttl < 30*time.Second {
		ttl = 30 * time.Second
	}
	s.mu.Lock()
	s.cachedTok = tok
	s.tokAppKey = appKey
	s.tokExpiry = time.Now().Add(ttl)
	s.mu.Unlock()
	return tok, cfg, nil
}

// fetchGatewayURL 请求 GET /gateway/bot（2 QPM 限制，仅在建连/重连时调用）。
func (s *Service) fetchGatewayURL(ctx context.Context, cfg config.QQBot, tok string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiBase(cfg)+"/gateway/bot", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "QQBot "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 QQ Gateway 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var out struct {
		URL     string `json:"url"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || out.Code != 0 || out.URL == "" {
		return "", fmt.Errorf("获取 QQ WebSocket 网关失败（HTTP %d）: %s",
			resp.StatusCode, translateErrCode(out.Code, out.Message, string(raw)))
	}
	return out.URL, nil
}

// TestConnection 主动探测凭证与网关连通性（给设置页「测试连接」按钮调用）。
func (s *Service) TestConnection(ctx context.Context, cfg config.QQBot) TestResult {
	if strings.TrimSpace(cfg.AppID) == "" || strings.TrimSpace(cfg.ClientSecret) == "" {
		return TestResult{OK: false, Message: "请先填写 AppID 与 ClientSecret"}
	}
	tok, exp, err := s.fetchAccessToken(ctx, cfg)
	if err != nil {
		return TestResult{OK: false, Message: err.Error() + "（请核对 AppID/ClientSecret、沙箱开关与 QQ 开放平台 IP 白名单）"}
	}
	if cfg.EffectiveMode() == config.QQBotModeWebhook {
		return TestResult{
			OK:        true,
			ExpiresIn: exp,
			Message:   fmt.Sprintf("凭证验证通过（AccessToken 有效 %d 秒）。Webhook 回调端点 /qqbot/webhook 已就绪，请在 QQ 开放平台配置公网 HTTPS 回调地址。", exp),
		}
	}
	gw, err := s.fetchGatewayURL(ctx, cfg, tok)
	if err != nil {
		return TestResult{
			OK:        false,
			ExpiresIn: exp,
			Message:   fmt.Sprintf("AccessToken 获取成功，但请求 WebSocket 网关失败：%v（若该机器人仅开放 Webhook，请切换为 Webhook 模式）", err),
		}
	}
	return TestResult{
		OK:         true,
		GatewayURL: gw,
		ExpiresIn:  exp,
		Message:    fmt.Sprintf("连接测试通过！AccessToken 与 WebSocket 网关就绪（%s）。", gw),
	}
}

// ---------- WebSocket Gateway 主循环 ----------

type gwPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
	S  int64           `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
}

func (s *Service) forgetSession() {
	s.mu.Lock()
	s.wsSessID = ""
	s.lastSeq = 0
	s.mu.Unlock()
}

func (s *Service) runWSLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := 5 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		closeCode, err := s.runWSSession(ctx)
		if ctx.Err() != nil {
			return
		}
		wait := backoff
		switch closeCode {
		case closeRateLimited:
			err = errors.New("WS 连接被限频（4914 连接过快），60 秒后自动重试；请确认没有多个程序用同一 AppID 同时在线")
			wait = 60 * time.Second
		case closeSandboxOnly:
			err = errors.New("WS 被拒绝（4915）：沙箱机器人不能连正式环境（或反之），请检查「沙箱测试环境」开关")
			wait = 60 * time.Second
		case closeAuthFailed, closeUnknown, closeSeqInvalid:
			s.forgetSession()
		}
		if err != nil {
			log.Printf("[qqbot] WebSocket 连接中断（code=%d，%v 后重连）: %v", closeCode, wait, err)
			s.setStatus("error", "", err.Error(), 0)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if closeCode != closeRateLimited && closeCode != closeSandboxOnly {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (s *Service) runWSSession(ctx context.Context) (int, error) {
	s.setStatus("connecting", "", "", 0)
	tok, cfg, err := s.accessToken(ctx, false)
	if err != nil {
		return 0, err
	}
	gwURL, err := s.fetchGatewayURL(ctx, cfg, tok)
	if err != nil {
		tok2, cfg2, err2 := s.accessToken(ctx, true)
		if err2 != nil {
			return 0, err
		}
		gwURL, err = s.fetchGatewayURL(ctx, cfg2, tok2)
		if err != nil {
			return 0, err
		}
		tok = tok2
	}

	conn, _, err := s.wsDialer.DialContext(ctx, gwURL, nil)
	if err != nil {
		return 0, fmt.Errorf("连接 QQ WebSocket 失败: %w", err)
	}
	defer conn.Close()

	connDone := make(chan struct{})
	defer close(connDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-connDone:
		}
	}()

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return conn.WriteJSON(v)
	}

	hbStop := make(chan struct{})
	defer close(hbStop)
	hbStarted := false

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if ce, ok := err.(*websocket.CloseError); ok {
				return ce.Code, err
			}
			return 0, err
		}
		var frame gwPayload
		if err := json.Unmarshal(data, &frame); err != nil {
			continue
		}
		if frame.S > 0 {
			s.mu.Lock()
			if frame.S > s.lastSeq {
				s.lastSeq = frame.S
			}
			s.mu.Unlock()
		}

		switch frame.Op {
		case 10: // Hello
			var hello struct {
				HeartbeatInterval int `json:"heartbeat_interval"`
			}
			_ = json.Unmarshal(frame.D, &hello)
			interval := time.Duration(hello.HeartbeatInterval) * time.Millisecond
			if interval < 5*time.Second {
				interval = 30 * time.Second
			}
			if !hbStarted {
				hbStarted = true
				go func() {
					tk := time.NewTicker(interval)
					defer tk.Stop()
					for {
						select {
						case <-hbStop:
							return
						case <-ctx.Done():
							return
						case <-tk.C:
							s.mu.Lock()
							seq := s.lastSeq
							s.mu.Unlock()
							var d any
							if seq > 0 {
								d = seq
							}
							if err := sendJSON(map[string]any{"op": 1, "d": d}); err != nil {
								return
							}
						}
					}
				}()
			}
			s.mu.Lock()
			sessID := s.wsSessID
			seq := s.lastSeq
			s.mu.Unlock()
			if sessID != "" && seq > 0 {
				err = sendJSON(map[string]any{
					"op": 6,
					"d": map[string]any{
						"token":      "QQBot " + tok,
						"session_id": sessID,
						"seq":        seq,
					},
				})
			} else {
				err = sendJSON(map[string]any{
					"op": 2,
					"d": map[string]any{
						"token":   "QQBot " + tok,
						"intents": intentGroupAndC2C,
						"shard":   []int{0, 1},
					},
				})
			}
			if err != nil {
				return 0, fmt.Errorf("发送 QQ Gateway 鉴权包失败: %w", err)
			}

		case 0: // Dispatch
			s.handleDispatch(ctx, frame.T, frame.D)

		case 7: // Reconnect
			return 0, errors.New("QQ 网关请求重连（Op 7）")

		case 9: // Invalid Session（d=true 可 Resume，false 需重新 Identify）
			var resumable bool
			_ = json.Unmarshal(frame.D, &resumable)
			if !resumable {
				s.forgetSession()
			}
			return 0, errors.New("QQ 网关会话失效（Op 9），即将重连")

		case 11: // Heartbeat ACK
			// ok
		}
	}
}

// ---------- Webhook HTTP 回调（Ed25519 + Op 13） ----------

func deriveEd25519Key(secret string) (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := secret
	for len(seed) < ed25519.SeedSize {
		seed += secret
	}
	priv := ed25519.NewKeyFromSeed([]byte(seed[:ed25519.SeedSize]))
	pub := priv.Public().(ed25519.PublicKey)
	return pub, priv
}

// ServeWebhook 处理 QQ 开放平台 Webhook 回调（POST /qqbot/webhook）。
func (s *Service) ServeWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := s.Config()
	if !cfg.Ready() {
		http.Error(w, "QQ Bot 未启用或未配置凭证", http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	var frame gwPayload
	if err := json.Unmarshal(body, &frame); err != nil {
		http.Error(w, "Bad JSON", http.StatusBadRequest)
		return
	}
	pub, priv := deriveEd25519Key(cfg.ClientSecret)

	// Op 13：QQ 平台配置回调地址时的合法性校验（须在 3 秒内回签）
	if frame.Op == 13 {
		var req struct {
			PlainToken string `json:"plain_token"`
			EventTs    string `json:"event_ts"`
		}
		if err := json.Unmarshal(frame.D, &req); err != nil {
			http.Error(w, "Bad Op13", http.StatusBadRequest)
			return
		}
		sig := ed25519.Sign(priv, []byte(req.EventTs+req.PlainToken))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"plain_token": req.PlainToken,
			"signature":   hex.EncodeToString(sig),
		})
		return
	}

	// 普通事件必须校验 Ed25519 请求签名
	sigHex := strings.TrimSpace(r.Header.Get("X-Signature-Ed25519"))
	ts := strings.TrimSpace(r.Header.Get("X-Signature-Timestamp"))
	sigBytes, decErr := hex.DecodeString(sigHex)
	if decErr != nil || len(sigBytes) != ed25519.SignatureSize || ts == "" ||
		!ed25519.Verify(pub, append([]byte(ts), body...), sigBytes) {
		http.Error(w, "Invalid Signature", http.StatusUnauthorized)
		return
	}

	if frame.Op == 0 {
		go s.handleDispatch(context.Background(), frame.T, frame.D)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"op":12,"d":0}`))
}

// ---------- 事件分发与文本清洗 ----------

func stripMentionsAndSpace(content string) string {
	var out strings.Builder
	rest := content
	for {
		i := strings.Index(rest, "<@")
		if i < 0 {
			out.WriteString(rest)
			break
		}
		j := strings.Index(rest[i:], ">")
		if j < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:i])
		rest = rest[i+j+1:]
	}
	// 同时清理普通空白与中文全角空格（U+3000）
	return strings.Trim(out.String(), " \t\n\r\u3000")
}

func (s *Service) handleDispatch(ctx context.Context, eventType string, raw json.RawMessage) {
	switch eventType {
	case "READY":
		var ready struct {
			SessionID string `json:"session_id"`
			User      struct {
				Username string `json:"username"`
			} `json:"user"`
		}
		_ = json.Unmarshal(raw, &ready)
		s.mu.Lock()
		s.wsSessID = ready.SessionID
		s.mu.Unlock()
		log.Printf("[qqbot] Gateway 已就绪（bot=%s, session=%s）", ready.User.Username, ready.SessionID)
		s.setStatus("connected", ready.User.Username, "", time.Now().UnixMilli())

	case "RESUMED":
		log.Printf("[qqbot] Gateway 会话恢复成功")
		s.setStatus("connected", "", "", time.Now().UnixMilli())

	case "C2C_MESSAGE_CREATE":
		var ev struct {
			ID     string `json:"id"`
			Author struct {
				ID         string `json:"id"`
				UserOpenID string `json:"user_openid"`
			} `json:"author"`
			Content     string       `json:"content"`
			Attachments []Attachment `json:"attachments"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			return
		}
		openID := strings.TrimSpace(ev.Author.UserOpenID)
		if openID == "" {
			openID = strings.TrimSpace(ev.Author.ID)
		}
		s.acceptIncoming(ctx, IncomingMessage{
			Scene:       "c2c",
			MsgID:       strings.TrimSpace(ev.ID),
			OpenID:      openID,
			Content:     stripMentionsAndSpace(ev.Content),
			Attachments: ev.Attachments,
		})

	case "GROUP_AT_MESSAGE_CREATE":
		var ev struct {
			ID          string `json:"id"`
			GroupOpenID string `json:"group_openid"`
			Author      struct {
				ID           string `json:"id"`
				MemberOpenID string `json:"member_openid"`
			} `json:"author"`
			Content     string       `json:"content"`
			Attachments []Attachment `json:"attachments"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			return
		}
		openID := strings.TrimSpace(ev.Author.MemberOpenID)
		if openID == "" {
			openID = strings.TrimSpace(ev.Author.ID)
		}
		s.acceptIncoming(ctx, IncomingMessage{
			Scene:       "group",
			MsgID:       strings.TrimSpace(ev.ID),
			OpenID:      openID,
			GroupOpenID: strings.TrimSpace(ev.GroupOpenID),
			Content:     stripMentionsAndSpace(ev.Content),
			Attachments: ev.Attachments,
		})
	}
}

func (s *Service) acceptIncoming(ctx context.Context, msg IncomingMessage) {
	if msg.MsgID != "" && s.isDuplicate(msg.MsgID) {
		return
	}
	s.mu.Lock()
	if msg.OpenID != "" {
		s.lastUser = msg.OpenID
	}
	if msg.GroupOpenID != "" {
		s.lastGroup = msg.GroupOpenID
	}
	cfg := s.cfg
	s.mu.Unlock()

	if msg.Scene == "c2c" && !cfg.AllowedUser(msg.OpenID) {
		log.Printf("[qqbot] 忽略非白名单私聊消息 user_openid=%s", msg.OpenID)
		s.emitStatus()
		return
	}
	if msg.Scene == "group" && !cfg.AllowedGroup(msg.GroupOpenID) {
		log.Printf("[qqbot] 忽略非白名单群消息 group_openid=%s", msg.GroupOpenID)
		s.emitStatus()
		return
	}
	s.msgsIn.Add(1)
	s.emitStatus()
	if s.handler != nil {
		go s.handler(ctx, msg)
	}
}

func (s *Service) isDuplicate(msgID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.dedupSet[msgID]; ok {
		return true
	}
	if len(s.dedupOrder) >= dedupRingCap {
		oldest := s.dedupOrder[0]
		s.dedupOrder = s.dedupOrder[1:]
		delete(s.dedupSet, oldest)
	}
	s.dedupOrder = append(s.dedupOrder, msgID)
	s.dedupSet[msgID] = struct{}{}
	return false
}

// ---------- QQ 受限 Markdown 适配与消息回复（msg_type=2 失败自动降级 msg_type=0） ----------

// AdaptQQMarkdown 将标准 LLM Markdown 适配为 QQ 客户端易读形态（剥代码块围栏、展平表格），
// 借鉴 LxRobot internal/bot/markdown.go 的实战规则。
func AdaptQQMarkdown(s string) string {
	if s == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, line)
			continue
		}
		if trimmed != "" && strings.Contains(trimmed, "|") {
			if isTableDivider(trimmed) {
				continue
			}
			out = append(out, flattenTableRow(trimmed))
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func isTableDivider(trimmed string) bool {
	for _, r := range trimmed {
		switch r {
		case '|', '-', ':', ' ':
		default:
			return false
		}
	}
	return strings.Contains(trimmed, "-")
}

func flattenTableRow(trimmed string) string {
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	cols := strings.Split(trimmed, "|")
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		if c = strings.TrimSpace(c); c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, " · ")
}

type msgSendParams struct {
	Content  string `json:"content,omitempty"`
	Markdown *struct {
		Content string `json:"content,omitempty"`
	} `json:"markdown,omitempty"`
	MsgType int    `json:"msg_type"`
	MsgID   string `json:"msg_id,omitempty"`
	MsgSeq  int    `json:"msg_seq,omitempty"`
}

func (s *Service) messagesPath(target IncomingMessage) string {
	if target.Scene == "group" {
		return "/v2/groups/" + target.GroupOpenID + "/messages"
	}
	return "/v2/users/" + target.OpenID + "/messages"
}

func (s *Service) filesPath(target IncomingMessage) string {
	if target.Scene == "group" {
		return "/v2/groups/" + target.GroupOpenID + "/files"
	}
	return "/v2/users/" + target.OpenID + "/files"
}

// Reply 向原单聊或群聊发送被动回复（自动适配 QQ Markdown，超长按段分片且严格控制 ≤4 段，
// 优先尝试 msg_type=2，若机器人未开通 markdown 权限 50056 则自动换下一个 msg_seq 降级纯文本）。
func (s *Service) Reply(ctx context.Context, target IncomingMessage, text string) error {
	adapted := AdaptQQMarkdown(strings.TrimSpace(text))
	if adapted == "" {
		return nil
	}
	chunks := splitReplyChunks(adapted, maxReplyChunkRunes, maxPassiveReplies)
	for _, chunk := range chunks {
		if err := s.sendTextWithFallback(ctx, target, chunk); err != nil {
			return err
		}
		s.msgsOut.Add(1)
	}
	s.emitStatus()
	return nil
}

func (s *Service) sendTextWithFallback(ctx context.Context, target IncomingMessage, content string) error {
	path := s.messagesPath(target)
	// 先发纯文本或带 markdown？QQ 未认证/普通个人开发机器人大概率未开 msg_type=2（报 50056），
	// 为避免浪费宝贵的 5 次被动回复配额，仅当明确含 markdown 标题/加粗时才先试 markdown，失败立刻降级纯文本。
	if looksLikeMarkdown(content) {
		p := msgSendParams{
			MsgType: msgTypeMarkdown,
			Markdown: &struct {
				Content string `json:"content,omitempty"`
			}{Content: content},
		}
		if target.MsgID != "" {
			p.MsgID = target.MsgID
			p.MsgSeq = s.seqCache.next(target.MsgID)
		}
		if err := s.postJSON(ctx, path, p); err == nil {
			return nil
		} else {
			log.Printf("[qqbot] markdown 发送降级纯文本: %v", err)
		}
	}
	p := msgSendParams{
		MsgType: msgTypeText,
		Content: content,
	}
	if target.MsgID != "" {
		p.MsgID = target.MsgID
		p.MsgSeq = s.seqCache.next(target.MsgID)
	}
	return s.postJSON(ctx, path, p)
}

func looksLikeMarkdown(s string) bool {
	return strings.Contains(s, "**") || strings.HasPrefix(s, "#") || strings.Contains(s, "\n#")
}

// ReplyImageData 将本地图片字节经 file_data Base64 直传到 QQ 富媒体接口并发送（msg_type=7）。
func (s *Service) ReplyImageData(ctx context.Context, target IncomingMessage, imgBytes []byte) error {
	if len(imgBytes) == 0 {
		return errors.New("图片内容为空")
	}
	if len(imgBytes) > maxImageBytes {
		return errors.New("图片超过 10MB 上限")
	}
	b64 := base64.StdEncoding.EncodeToString(imgBytes)
	upBody := map[string]any{
		"file_type":    1,
		"file_data":    b64,
		"srv_send_msg": false,
	}
	raw, err := s.postJSONRaw(ctx, s.filesPath(target), upBody)
	if err != nil {
		return fmt.Errorf("上传 QQ 图片失败: %w", err)
	}
	var upResp struct {
		FileInfo string `json:"file_info"`
		TTL      int    `json:"ttl"`
	}
	if err := json.Unmarshal(raw, &upResp); err != nil || upResp.FileInfo == "" {
		return fmt.Errorf("上传 QQ 图片响应缺少 file_info: %s", clipText(string(raw), 180))
	}
	sendBody := map[string]any{
		"msg_type": msgTypeMedia,
		"media": map[string]any{
			"file_info": upResp.FileInfo,
			"ttl":       upResp.TTL,
		},
	}
	if target.MsgID != "" {
		sendBody["msg_id"] = target.MsgID
		sendBody["msg_seq"] = s.seqCache.next(target.MsgID)
	}
	if err := s.postJSON(ctx, s.messagesPath(target), sendBody); err != nil {
		return err
	}
	s.msgsOut.Add(1)
	s.emitStatus()
	return nil
}

func (s *Service) postJSON(ctx context.Context, path string, payload any) error {
	_, err := s.postJSONRaw(ctx, path, payload)
	return err
}

func (s *Service) postJSONRaw(ctx context.Context, path string, payload any) ([]byte, error) {
	tok, cfg, err := s.accessToken(ctx, false)
	if err != nil {
		return nil, err
	}
	rawBody, _ := json.Marshal(payload)
	endpoint := s.apiBase(cfg) + path

	doPost := func(bearer string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Authorization", "QQBot "+bearer)
		req.Header.Set("Content-Type", "application/json")
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, rb, nil
	}

	status, rb, err := doPost(tok)
	if err != nil {
		return nil, fmt.Errorf("请求 QQ 接口失败: %w", err)
	}
	if status == http.StatusUnauthorized {
		if tok2, _, err2 := s.accessToken(ctx, true); err2 == nil {
			status, rb, err = doPost(tok2)
			if err != nil {
				return nil, fmt.Errorf("重试 QQ 接口失败: %w", err)
			}
		}
	}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(rb, &env)
	if status < 200 || status >= 300 || env.Code != 0 {
		return nil, fmt.Errorf("QQ 接口拒绝（HTTP %d）: %s", status, translateErrCode(env.Code, env.Message, string(rb)))
	}
	return rb, nil
}

// IsImageAttachment 判断 QQ 附件是否为图片（兼容 content_type 缺失按扩展名兜底）。
func IsImageAttachment(att Attachment) bool {
	if strings.HasPrefix(strings.ToLower(att.ContentType), "image/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(att.Filename)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	}
	return false
}

// DownloadImage 下载 QQ 附件中的图片字节与 MIME（用于接入 Lxcode 助手视觉能力）。
func (s *Service) DownloadImage(ctx context.Context, att Attachment) ([]byte, string, error) {
	u := strings.TrimSpace(att.URL)
	if u == "" {
		return nil, "", errors.New("附件 URL 为空")
	}
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	} else if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = "https://" + u
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("下载附件失败: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxImageBytes {
		return nil, "", errors.New("图片附件超过 10MB 上限")
	}
	mime := strings.TrimSpace(strings.Split(att.ContentType, ";")[0])
	if mime == "" {
		mime = strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	}
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	return data, mime, nil
}

func splitReplyChunks(text string, limit, maxChunks int) []string {
	runes := []rune(text)
	if len(runes) <= limit {
		return []string{text}
	}
	var out []string
	for len(runes) > 0 {
		if len(runes) <= limit || (maxChunks > 0 && len(out) == maxChunks-1) {
			tail := strings.TrimSpace(string(runes))
			if len([]rune(tail)) > limit {
				tail = string([]rune(tail)[:limit-12]) + "\n…（内容过长，请在 Lxcode 查看完整回复）"
			}
			if tail != "" {
				out = append(out, tail)
			}
			break
		}
		cut := limit
		for i := limit; i > limit*2/3; i-- {
			if runes[i-1] == '\n' {
				cut = i
				break
			}
		}
		if chunk := strings.TrimSpace(string(runes[:cut])); chunk != "" {
			out = append(out, chunk)
		}
		runes = runes[cut:]
	}
	return out
}

func translateErrCode(code int, message, raw string) string {
	switch code {
	case 100016:
		return "AppID 或 ClientSecret 错误（100016）"
	case 100014:
		return "沙箱环境不匹配（100014）：请检查「沙箱测试环境」开关"
	case 40034100:
		return "主动消息发送过频（40034100）"
	case 40034128:
		return "被动回复超限（40034128）：每条消息 5 分钟内最多被动回复 5 次"
	case 40034105:
		return "群未开启主动消息（40034105）"
	case 40054002:
		return "机器人在本群被禁言（40054002）"
	case 40054004:
		return "私聊主动消息需先建立好友关系（40054004）"
	case 40054005:
		return "重复回复被去重（40054005）：msg_seq 未递增"
	case 50056:
		return "机器人未开通 markdown 发送权限（50056）"
	case 50057:
		return "content 与 markdown 不能同时发送（50057）"
	case 850018:
		return "机器人被禁言无法发图（850018）"
	case 850019:
		return "富媒体格式不支持（850019）"
	case 850031:
		return "富媒体文件超大（850031）"
	case 40093001:
		return "富媒体上传瞬时失败需重试（40093001）"
	}
	if message != "" {
		return fmt.Sprintf("code=%d: %s", code, message)
	}
	if code != 0 {
		return fmt.Sprintf("code=%d", code)
	}
	return clipText(raw, 180)
}

func clipText(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
