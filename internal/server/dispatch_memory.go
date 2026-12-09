package server

import (
	"encoding/json"

	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// dispatchMemory 处理跨会话长期记忆的协议域（memory.list / memory.save / memory.delete）。
func (s *Server) dispatchMemory(req *protocol.Request, params json.RawMessage) *protocol.Response {
	switch req.Method {
	case protocol.MethodMemoryList:
		if s.st == nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, "会话存储未启用")
		}
		var p protocol.MemoryListParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		var (
			items []sessiondata.MemoryItem
			err   error
		)
		if p.Query != "" {
			items, err = s.st.SearchMemories(p.Workspace, p.Query, p.Limit)
		} else {
			items, err = s.st.ListMemories(p.Workspace, p.Limit)
		}
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, err.Error())
		}
		if items == nil {
			items = []sessiondata.MemoryItem{}
		}
		return protocol.NewResult(req.ID, protocol.MemoryListResult{Items: items})

	case protocol.MethodMemorySave:
		if s.st == nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, "会话存储未启用")
		}
		var p protocol.MemorySaveParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		saved, err := s.st.SaveMemory(sessiondata.MemoryItem{
			ID:        p.ID,
			Workspace: p.Workspace,
			Kind:      p.Kind,
			Title:     p.Title,
			Content:   p.Content,
			Tags:      p.Tags,
		})
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return protocol.NewResult(req.ID, saved)

	case protocol.MethodMemoryDelete:
		if s.st == nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, "会话存储未启用")
		}
		var p protocol.MemoryDeleteParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if err := s.st.DeleteMemory(p.ID); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return protocol.NewResult(req.ID, map[string]any{"ok": true})

	default:
		return nil
	}
}
