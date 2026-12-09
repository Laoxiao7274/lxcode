package server

import (
	"bytes"
	"encoding/json"
	"strconv"
	"sync"

	"github.com/moyunteng/lxcode/internal/protocol"
)

const (
	sessionEventRingCap = 512
	maxTrackedEventSess = 256
)

type sessionRing struct {
	seq    int64
	events []protocol.ReplayEvent
}

// sessionEventLog 为每个活跃会话维护单调递增 event_seq 与最近 512 条事件环缓冲，
// 支撑客户端（桌面端 / 安卓弱网重连）经 chat.replay 实现毫秒级无损增量追平。
type sessionEventLog struct {
	mu       sync.Mutex
	sessions map[string]*sessionRing
	order    []string
}

func newSessionEventLog() *sessionEventLog {
	return &sessionEventLog{
		sessions: make(map[string]*sessionRing),
	}
}

// record 记录一条会话级广播事件并返回附加了 "event_seq": seq 的 JSON 载荷。
func (l *sessionEventLog) record(sessionID, method string, params any) (int64, json.RawMessage) {
	raw, err := json.Marshal(params)
	if err != nil {
		return 0, nil
	}
	if l == nil || sessionID == "" {
		return 0, raw
	}
	l.mu.Lock()
	r := l.sessions[sessionID]
	if r == nil {
		if len(l.sessions) >= maxTrackedEventSess && len(l.order) > 0 {
			evict := l.order[0]
			l.order = l.order[1:]
			delete(l.sessions, evict)
		}
		r = &sessionRing{}
		l.sessions[sessionID] = r
		l.order = append(l.order, sessionID)
	}
	r.seq++
	seq := r.seq
	stamped := injectEventSeq(raw, seq)
	r.events = append(r.events, protocol.ReplayEvent{
		Seq:    seq,
		Method: method,
		Params: stamped,
	})
	if len(r.events) > sessionEventRingCap {
		drop := len(r.events) - sessionEventRingCap
		copy(r.events, r.events[drop:])
		r.events = r.events[:sessionEventRingCap]
	}
	l.mu.Unlock()
	return seq, stamped
}

func (l *sessionEventLog) latest(sessionID string) int64 {
	if l == nil || sessionID == "" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.sessions[sessionID]; r != nil {
		return r.seq
	}
	return 0
}

func (l *sessionEventLog) replay(sessionID string, afterSeq int64) protocol.ChatReplayResult {
	res := protocol.ChatReplayResult{SessionID: sessionID}
	if l == nil || sessionID == "" {
		res.Gap = true
		return res
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.sessions[sessionID]
	if r == nil {
		res.Gap = afterSeq > 0
		return res
	}
	res.LatestSeq = r.seq
	if afterSeq <= 0 {
		res.Gap = true
		return res
	}
	if afterSeq >= r.seq {
		res.Gap = false
		return res
	}
	if len(r.events) == 0 || r.events[0].Seq > afterSeq+1 {
		// 缓冲已滚动覆盖或进程重启过：通知客户端平滑回落 chat.history
		res.Gap = true
		return res
	}
	out := make([]protocol.ReplayEvent, 0, int(r.seq-afterSeq))
	for _, ev := range r.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	res.Events = out
	res.Gap = false
	return res
}

// injectEventSeq 零反射向已序列化的 JSON 对象末尾插入 `"event_seq":<n>`。
func injectEventSeq(raw []byte, seq int64) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return raw
	}
	inner := bytes.TrimSpace(trimmed[1 : len(trimmed)-1])
	var buf bytes.Buffer
	buf.Grow(len(trimmed) + 24)
	buf.WriteByte('{')
	buf.Write(inner)
	if len(inner) > 0 {
		buf.WriteByte(',')
	}
	buf.WriteString(`"event_seq":`)
	buf.WriteString(strconv.FormatInt(seq, 10))
	buf.WriteByte('}')
	return buf.Bytes()
}
