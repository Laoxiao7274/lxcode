// qqbot.go —— QQ 官方机器人服务端接入层：
//   - 管理 config/qqbot.json 落盘与重启自动恢复连接；
//   - 暴露 /qqbot/webhook（官方 Ed25519 签名回调端点）与 qqbot.get/set/test JSON-RPC；
//   - 将 QQ 单聊 / 群@ 消息路由到 Lxcode 共享的助手主会话（PC/手机/QQ 同一上下文，实时流同步），
//     支持 /new（开新助手会话）、/stop（中断当前任务）、/status（查询状态）、/help。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/qqbot"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

const qqBotWebhookPath = "/qqbot/webhook"

// AttachQQBot 装配 QQ 机器人配置文件路径并立即按落盘配置启动（重启自动恢复在线态）。
func (s *Server) AttachQQBot(path string) {
	s.qqMu.Lock()
	s.qqPath = path
	if s.qqSvc == nil {
		s.qqSvc = qqbot.NewService(s.handleQQBotMessage, s.onQQBotStatusChanged)
	}
	svc := s.qqSvc
	s.qqMu.Unlock()

	cfg := config.LoadQQBot(path)
	svc.Reload(cfg)
}

// CloseQQBot 停止 QQ 机器人后台连接（服务端优雅退出时调用）。
func (s *Server) CloseQQBot() {
	s.qqMu.Lock()
	svc := s.qqSvc
	s.qqMu.Unlock()
	if svc != nil {
		svc.Stop()
	}
}

func (s *Server) qqBotService() *qqbot.Service {
	s.qqMu.Lock()
	defer s.qqMu.Unlock()
	return s.qqSvc
}

func (s *Server) qqBotPath() string {
	s.qqMu.Lock()
	defer s.qqMu.Unlock()
	return s.qqPath
}

func (s *Server) handleQQBotWebhook(w http.ResponseWriter, r *http.Request) {
	svc := s.qqBotService()
	if svc == nil {
		http.Error(w, "QQ 机器人服务未装配", http.StatusServiceUnavailable)
		return
	}
	svc.ServeWebhook(w, r)
}

func (s *Server) onQQBotStatusChanged(_ qqbot.Status) {
	s.broadcast(protocol.EventQQBotChanged, s.qqBotGetResult())
}

func (s *Server) qqBotGetResult() protocol.QQBotGetResult {
	var cfg config.QQBot
	var st qqbot.Status
	if svc := s.qqBotService(); svc != nil {
		cfg = svc.Config()
		st = svc.Status()
	} else if path := s.qqBotPath(); path != "" {
		cfg = config.LoadQQBot(path)
		st = qqbot.Status{State: "disabled"}
	} else {
		st = qqbot.Status{State: "disabled"}
	}
	users := cfg.AllowUsers
	if users == nil {
		users = []string{}
	}
	groups := cfg.AllowGroups
	if groups == nil {
		groups = []string{}
	}
	return protocol.QQBotGetResult{
		Enabled:     cfg.Enabled,
		AppID:       cfg.AppID,
		HasSecret:   strings.TrimSpace(cfg.ClientSecret) != "",
		Mode:        cfg.EffectiveMode(),
		Sandbox:     cfg.Sandbox,
		AllowUsers:  users,
		AllowGroups: groups,
		SessionID:   cfg.SessionID,
		WebhookPath: qqBotWebhookPath,
		Status: protocol.QQBotStatus{
			State:       st.State,
			BotName:     st.BotName,
			LastError:   st.LastError,
			ConnectedAt: st.ConnectedAt,
			MessagesIn:  st.MessagesIn,
			MessagesOut: st.MessagesOut,
			LastUserID:  st.LastUserID,
			LastGroupID: st.LastGroupID,
		},
	}
}

func (s *Server) dispatchQQBot(req *protocol.Request, params json.RawMessage) *protocol.Response {
	switch req.Method {
	case protocol.MethodQQBotGet:
		return protocol.NewResult(req.ID, s.qqBotGetResult())

	case protocol.MethodQQBotSet:
		path := s.qqBotPath()
		if path == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "QQ 机器人配置路径未装配")
		}
		var p protocol.QQBotSetParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		s.qqMu.Lock()
		cur := config.LoadQQBot(path)
		if p.Enabled != nil {
			cur.Enabled = *p.Enabled
		}
		if p.AppID != nil {
			cur.AppID = strings.TrimSpace(*p.AppID)
		}
		if p.ClientSecret != nil && strings.TrimSpace(*p.ClientSecret) != "" {
			cur.ClientSecret = strings.TrimSpace(*p.ClientSecret)
		}
		if p.Mode != nil {
			cur.Mode = *p.Mode
		}
		if p.Sandbox != nil {
			cur.Sandbox = *p.Sandbox
		}
		if p.ClearUsers {
			cur.AllowUsers = nil
		} else if p.AllowUsers != nil {
			cur.AllowUsers = config.CleanStringSlice(p.AllowUsers)
		}
		if p.ClearGroups {
			cur.AllowGroups = nil
		} else if p.AllowGroups != nil {
			cur.AllowGroups = config.CleanStringSlice(p.AllowGroups)
		}
		cur.Mode = cur.EffectiveMode()
		if err := config.SaveQQBot(path, cur); err != nil {
			s.qqMu.Unlock()
			return protocol.NewError(req.ID, protocol.CodeInternal, err.Error())
		}
		if s.qqSvc == nil {
			s.qqSvc = qqbot.NewService(s.handleQQBotMessage, s.onQQBotStatusChanged)
		}
		svc := s.qqSvc
		s.qqMu.Unlock()

		svc.Reload(cur)
		res := s.qqBotGetResult()
		s.broadcast(protocol.EventQQBotChanged, res)
		return protocol.NewResult(req.ID, res)

	case protocol.MethodQQBotTest:
		var p protocol.QQBotTestParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		cfg := config.QQBot{}
		if path := s.qqBotPath(); path != "" {
			cfg = config.LoadQQBot(path)
		}
		if strings.TrimSpace(p.AppID) != "" {
			cfg.AppID = strings.TrimSpace(p.AppID)
		}
		if strings.TrimSpace(p.ClientSecret) != "" {
			cfg.ClientSecret = strings.TrimSpace(p.ClientSecret)
		}
		if strings.TrimSpace(p.Mode) != "" {
			cfg.Mode = p.Mode
		}
		if p.Sandbox != nil {
			cfg.Sandbox = *p.Sandbox
		}
		svc := s.qqBotService()
		if svc == nil {
			svc = qqbot.NewService(nil, nil)
		}
		ctx, cancel := context.WithTimeout(s.Ctx(), 20*time.Second)
		defer cancel()
		tr := svc.TestConnection(ctx, cfg)
		return protocol.NewResult(req.ID, protocol.QQBotTestResult{
			OK:         tr.OK,
			Message:    tr.Message,
			GatewayURL: tr.GatewayURL,
			ExpiresIn:  tr.ExpiresIn,
		})
	}
	return nil
}

// ---------- 助手事件轻监听（供 QQ 桥接等待共享助手会话的最终回复） ----------

type assistantTapEntry struct {
	id uint64
	fn func(agent.Event)
}

var nextAssistantTapID atomic.Uint64

func (s *Server) registerAssistantTap(sessionID string, fn func(agent.Event)) func() {
	tid := nextAssistantTapID.Add(1)
	s.assistantTapMu.Lock()
	if s.assistantTaps == nil {
		s.assistantTaps = make(map[string][]assistantTapEntry)
	}
	s.assistantTaps[sessionID] = append(s.assistantTaps[sessionID], assistantTapEntry{id: tid, fn: fn})
	s.assistantTapMu.Unlock()
	return func() {
		s.assistantTapMu.Lock()
		list := s.assistantTaps[sessionID]
		for i := range list {
			if list[i].id == tid {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(s.assistantTaps, sessionID)
		} else {
			s.assistantTaps[sessionID] = list
		}
		s.assistantTapMu.Unlock()
	}
}

func (s *Server) notifyAssistantTaps(sessionID string, ev agent.Event) {
	s.assistantTapMu.RLock()
	list := s.assistantTaps[sessionID]
	if len(list) == 0 {
		s.assistantTapMu.RUnlock()
		return
	}
	cp := make([]assistantTapEntry, len(list))
	copy(cp, list)
	s.assistantTapMu.RUnlock()
	for _, entry := range cp {
		entry.fn(ev)
	}
}

// ---------- QQ 入站消息 → 共享助手主会话 ----------

func (s *Server) persistQQSessionID(sessionID string) {
	path := s.qqBotPath()
	if path == "" || sessionID == "" {
		return
	}
	s.qqMu.Lock()
	defer s.qqMu.Unlock()
	cfg := config.LoadQQBot(path)
	if cfg.SessionID == sessionID {
		return
	}
	cfg.SessionID = sessionID
	_ = config.SaveQQBot(path, cfg)
}

// resolveQQAssistantSession 定位或新建共享的 Lxcode 助手主会话（PC/手机/QQ 同一上下文）。
func (s *Server) resolveQQAssistantSession(forceNew bool) (string, *agent.Session, error) {
	if s.st == nil {
		return "", nil, errors.New("会话存储未启用")
	}
	if !forceNew {
		var savedID string
		if path := s.qqBotPath(); path != "" {
			savedID = config.LoadQQBot(path).SessionID
		}
		if savedID != "" {
			if sess, err := s.assistantSession(savedID); err == nil {
				return savedID, sess, nil
			}
		}
		if metas, err := s.st.AssistantSessions(); err == nil && len(metas) > 0 {
			id := metas[0].ID
			if sess, err := s.assistantSession(id); err == nil {
				s.persistQQSessionID(id)
				return id, sess, nil
			}
		}
	}
	id, err := s.st.CreateIn(sessiondata.SpaceAssistant)
	if err != nil {
		return "", nil, err
	}
	sess, err := s.assistantSession(id)
	if err != nil {
		return "", nil, err
	}
	s.persistQQSessionID(id)
	s.broadcast(protocol.EventSessionChanged, protocol.SessionChangedParams{ID: id, Reason: "created"})
	s.broadcast(protocol.EventQQBotChanged, s.qqBotGetResult())
	return id, sess, nil
}

func (s *Server) handleQQBotMessage(ctx context.Context, msg qqbot.IncomingMessage) {
	svc := s.qqBotService()
	if svc == nil {
		return
	}
	reply := func(text string) {
		rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := svc.Reply(rctx, msg, text); err != nil {
			log.Printf("[qqbot] 回复 QQ 失败（scene=%s, msg_id=%s）: %v", msg.Scene, msg.MsgID, err)
		}
	}

	text := strings.TrimSpace(msg.Content)
	lower := strings.ToLower(text)

	// 1. 内置斜杠指令（秒回，不消耗模型）
	switch lower {
	case "/help", "/帮助":
		reply("Lxcode QQ 助手指令：\n• 直接发消息（或发图）：与 Lxcode 助手主会话实时同步对话\n• /new 或 /新会话：开启全新的助手会话\n• /stop 或 /停止：立即中断当前执行中的任务\n• /status 或 /状态：查看当前绑定会话与运行状态")
		return

	case "/new", "/新会话":
		id, _, err := s.resolveQQAssistantSession(true)
		if err != nil {
			reply("新建助手会话失败：" + err.Error())
			return
		}
		reply(fmt.Sprintf("已开启新的 Lxcode 助手会话（%s），桌面端与手机端同步可见。", id))
		return

	case "/stop", "/停止":
		id, sess, err := s.resolveQQAssistantSession(false)
		if err != nil {
			reply("获取助手会话失败：" + err.Error())
			return
		}
		if sess.Busy() {
			sess.Cancel()
			reply(fmt.Sprintf("已中断当前助手任务（会话 %s）。", id))
		} else {
			reply(fmt.Sprintf("当前助手会话（%s）处于空闲状态。", id))
		}
		return

	case "/status", "/状态":
		id, sess, err := s.resolveQQAssistantSession(false)
		if err != nil {
			reply("获取助手状态失败：" + err.Error())
			return
		}
		stateText := "空闲"
		if sess.Busy() {
			stateText = "执行中"
		}
		st := svc.Status()
		reply(fmt.Sprintf("Lxcode 助手状态：%s\n• 当前共享会话：%s\n• QQ 通道状态：%s（收 %d / 发 %d）",
			stateText, id, st.State, st.MessagesIn, st.MessagesOut))
		return
	}

	// 2. 普通消息（串行排队，避免并发撞 ErrBusy）
	s.qqRunMu.Lock()
	defer s.qqRunMu.Unlock()

	sessionID, sess, err := s.resolveQQAssistantSession(false)
	if err != nil {
		reply("无法连接 Lxcode 助手会话：" + err.Error())
		return
	}

	// 若桌面端/手机端正在该会话里跑任务，最多等其收尾
	if sess.Busy() {
		waitDone := make(chan struct{}, 1)
		unsubBusy := s.registerAssistantTap(sessionID, func(ev agent.Event) {
			if b, ok := ev.(agent.BusyEvent); ok && !b.Busy && b.DispatchID == "" {
				select {
				case waitDone <- struct{}{}:
				default:
				}
			}
		})
		if sess.Busy() {
			select {
			case <-waitDone:
			case <-ctx.Done():
				unsubBusy()
				return
			case <-time.After(10 * time.Minute):
				unsubBusy()
				reply("助手正在处理前一条长任务，请稍后再试或发 /stop 中断。")
				return
			}
		}
		unsubBusy()
	}

	// 下载 QQ 附图（如有）
	var imgRefs []llm.ImageRef
	for _, att := range msg.Attachments {
		if len(imgRefs) >= 4 {
			break
		}
		if !qqbot.IsImageAttachment(att) {
			continue
		}
		data, mime, derr := svc.DownloadImage(ctx, att)
		if derr != nil {
			log.Printf("[qqbot] 下载 QQ 图片附件失败: %v", derr)
			continue
		}
		if !llm.ValidImageMime(mime) {
			continue
		}
		if s.st != nil {
			if relPath, serr := s.st.SaveAttachment(sessionID, mime, data); serr == nil {
				imgRefs = append(imgRefs, llm.ImageRef{Path: relPath, Mime: mime})
			}
		}
	}
	if text == "" && len(imgRefs) == 0 {
		return
	}
	if text == "" && len(imgRefs) > 0 {
		text = "请查看我发送的图片。"
	}

	// 订阅助手本轮输出（含最终文本、share_file 产出的图片、错误或需用户桌面确认的提示）
	type turnOutcome struct {
		text   string
		err    string
		images []llm.AttachmentRef
	}
	doneCh := make(chan turnOutcome, 1)
	var lastText string
	var sharedImages []llm.AttachmentRef
	var confirmNotified atomic.Bool
	unsub := s.registerAssistantTap(sessionID, func(ev agent.Event) {
		switch e := ev.(type) {
		case agent.ToolResultEvent:
			if e.DispatchID != "" || len(e.Attachments) == 0 {
				return
			}
			for _, att := range e.Attachments {
				if llm.ValidImageMime(att.Mime) && len(sharedImages) < 2 {
					sharedImages = append(sharedImages, att)
				}
			}
		case agent.TurnDoneEvent:
			if e.DispatchID != "" {
				return
			}
			if strings.TrimSpace(e.Message.Content) != "" {
				lastText = strings.TrimSpace(e.Message.Content)
			}
			if len(e.Message.ToolCalls) == 0 {
				select {
				case doneCh <- turnOutcome{text: lastText, images: append([]llm.AttachmentRef(nil), sharedImages...)}:
				default:
				}
			}
		case agent.TurnErrorEvent:
			select {
			case doneCh <- turnOutcome{text: lastText, err: e.Message, images: append([]llm.AttachmentRef(nil), sharedImages...)}:
			default:
			}
		case agent.BusyEvent:
			if !e.Busy && e.DispatchID == "" {
				select {
				case doneCh <- turnOutcome{text: lastText, images: append([]llm.AttachmentRef(nil), sharedImages...)}:
				default:
				}
			}
		case agent.ConfirmRequestEvent:
			if e.Request.DispatchID == "" && confirmNotified.CompareAndSwap(false, true) {
				summary := strings.TrimSpace(e.Request.Prompt)
				if summary == "" {
					summary = e.Request.Name
				}
				go reply("【需确认】助手等待你在 Lxcode 桌面端或手机端确认：" + summary)
			}
		}
	})
	defer unsub()

	opts := []agent.SendOpt{
		agent.WithAgent(assistantAgentDef.ID),
		agent.WithApproval("auto"),
	}
	if len(imgRefs) > 0 {
		opts = append(opts, agent.WithImages(imgRefs))
	}
	if err := sess.Send(text, opts...); err != nil {
		reply("发送给助手失败：" + err.Error())
		return
	}

	select {
	case out := <-doneCh:
		switch {
		case out.err != "" && out.text != "":
			reply(out.text + "\n\n（中断说明：" + out.err + "）")
		case out.err != "":
			reply("助手执行中断：" + out.err)
		case out.text != "":
			reply(out.text)
		case len(out.images) == 0:
			reply("助手已完成处理。")
		}
		// 若助手经 share_file 产出了图片，自动经 file_data base64 直传回 QQ（msg_type=7）
		if len(out.images) > 0 && s.st != nil {
			attRoot := filepath.Clean(s.st.AttachmentsRoot())
			for _, att := range out.images {
				abs := filepath.Clean(filepath.Join(attRoot, filepath.FromSlash(att.Path)))
				if !strings.HasPrefix(abs, attRoot+string(filepath.Separator)) {
					continue
				}
				data, rerr := os.ReadFile(abs)
				if rerr != nil {
					continue
				}
				ictx, icancel := context.WithTimeout(context.Background(), 25*time.Second)
				if ierr := svc.ReplyImageData(ictx, msg, data); ierr != nil {
					log.Printf("[qqbot] 转发助手图片到 QQ 失败（%s）: %v", att.Name, ierr)
				}
				icancel()
			}
		}
	case <-ctx.Done():
		return
	}
}
