package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Manager 管理一组 MCP 服务器连接，并对配置做**幂等对账**。
//
// Sync(specs) 是唯一入口：调用方每次把「当前应该连哪些服务器」整份传进来，
// Manager 自己算出「要连的 / 要断的 / 保持的」：
//
//   - 新增（或配置变了）→ 连接 + 列举工具；
//   - 配置没变 → **保持原连接**（不重连：重连会打断正在进行的调用，
//     也会让子进程反复重启）；
//   - 从清单里消失（用户删了）→ 断开 + 丢弃工具；
//   - 停用的服务器 → 断开 + 丢弃工具（「能力挂起」）。
//
// 对账而不是增量命令的理由：配置是「当前状态」而不是「变更流」——增量接口
// 会在漏调/重复调时静默漂移，对账天然收敛（与工具注册表 SetDynamic 同款）。
type Manager struct {
	mu      sync.Mutex
	entries map[string]*entry
}

// entry 是一个服务器的运行时状态。
type entry struct {
	cfg     ServerConfig
	client  *Client
	tools   []ToolEntry
	status  Status
	fingerp string // 配置指纹：变了就重连
}

// NewManager 构造一个空的 Manager。
func NewManager() *Manager {
	return &Manager{entries: map[string]*entry{}}
}

// close 断开连接（幂等，nil-safe——连接失败的条目没有 client）。
func (e *entry) close() {
	if e.client != nil {
		e.client.Close()
	}
}

// Sync 按 specs 对账（幂等）。返回本次的对账错误（按服务器 id）——
// 单个服务器连不上不影响其余服务器（一个坏配置不该让整份 MCP 面消失）。
func (m *Manager) Sync(ctx context.Context, specs []ServerConfig) map[string]error {
	errs := map[string]error{}
	want := make(map[string]ServerConfig, len(specs))
	for _, s := range specs {
		if strings.TrimSpace(s.ID) == "" {
			continue
		}
		want[s.ID] = s
	}

	// 1. 持锁识别需要断开的旧连接与需要新建的连接；真正耗时的 Close/Dial 在锁外并发执行。
	m.mu.Lock()
	var toClose []*entry
	for id, e := range m.entries {
		next, keep := want[id]
		if !keep || e.client == nil || fingerprint(next) != e.fingerp {
			toClose = append(toClose, e)
			delete(m.entries, id)
		}
	}
	var toDial []ServerConfig
	ids := make([]string, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, ok := m.entries[id]; !ok {
			toDial = append(toDial, want[id])
		}
	}
	m.mu.Unlock()

	for _, e := range toClose {
		e.close()
	}

	// 2. 锁外并发 Dial，避免单个慢/失联 MCP 服务器阻塞其他服务器与工具调用。
	if len(toDial) == 0 {
		return errs
	}
	dialed := make([]*entry, len(toDial))
	var wg sync.WaitGroup
	for i, cfg := range toDial {
		wg.Add(1)
		go func(idx int, c ServerConfig) {
			defer wg.Done()
			dialed[idx] = m.connect(ctx, c)
		}(i, cfg)
	}
	wg.Wait()

	m.mu.Lock()
	for i, cfg := range toDial {
		e := dialed[i]
		if prev, exists := m.entries[cfg.ID]; exists {
			prev.close()
		}
		m.entries[cfg.ID] = e
		if e.status.State != StateConnected {
			errs[cfg.ID] = fmt.Errorf("%s", e.status.LastError)
		}
	}
	m.mu.Unlock()
	return errs
}

// connect 连一个服务器并列举工具（失败不返回 error，而是记进状态——
// 一个服务器连不上是常态，调用方要的是「其余照常可用 + 界面看得见原因」）。
func (m *Manager) connect(ctx context.Context, cfg ServerConfig) *entry {
	e := &entry{cfg: cfg, fingerp: fingerprint(cfg), status: Status{State: StateError}}
	client, err := Dial(ctx, cfg)
	if err != nil {
		e.status.LastError = err.Error()
		return e
	}
	tools, err := client.ListTools(ctx)
	if err != nil {
		client.Close()
		e.status.LastError = err.Error()
		e.status.Stderr = client.StderrTail()
		return e
	}
	e.client = client
	e.tools = tools
	e.status = Status{
		State:     StateConnected,
		ToolCount: len(tools),
		Stderr:    client.StderrTail(),
	}
	return e
}

// Tools 返回全部服务器已列举到的工具（按服务器 id、再按工具名排序——稳定）。
func (m *Manager) Tools() []ToolEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.entries))
	for id := range m.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []ToolEntry
	for _, id := range ids {
		out = append(out, m.entries[id].tools...)
	}
	return out
}

// Statuses 返回各服务器的状态（按 id 排序，界面用）。
func (m *Manager) Statuses() map[string]Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]Status, len(m.entries))
	for id, e := range m.entries {
		st := e.status
		// 连接后再取一次 stderr 尾部（进程可能刚打了日志）。
		if e.client != nil {
			st.Stderr = e.client.StderrTail()
		}
		out[id] = st
	}
	return out
}

// Call 调用某个服务器的工具（exposedName 是暴露给模型的名字）。
// 当底层 stdio/HTTP 传输异常断开（非调用方主动取消）时自动重连并重试一次，避免 MCP 服务器偶发崩溃后永久死亡。
func (m *Manager) Call(ctx context.Context, exposedName string, args json.RawMessage) (CallResult, error) {
	m.mu.Lock()
	var target *entry
	var targetID string
	for id, e := range m.entries {
		for _, t := range e.tools {
			if t.Name == exposedName {
				target = e
				targetID = id
				break
			}
		}
		if target != nil {
			break
		}
	}
	var client *Client
	var cfg ServerConfig
	if target != nil {
		client = target.client
		cfg = target.cfg
	}
	m.mu.Unlock()
	if target == nil || client == nil {
		return CallResult{}, fmt.Errorf("未知 MCP 工具 %q（服务器可能未连接或已停用）", exposedName)
	}
	res, err := client.CallTool(ctx, exposedName, args)
	if err == nil || ctx.Err() != nil {
		return res, err
	}
	// 传输/连接断线自愈：仅对底层断链/进程退出错误重连一次（不重试业务 JSON-RPC 错误）。
	if !isMCPTransportFailure(err) {
		return res, err
	}
	fresh := m.connect(ctx, cfg)
	m.mu.Lock()
	cur := m.entries[targetID]
	if cur == target {
		if fresh.client != nil {
			m.entries[targetID] = fresh
		} else {
			cur.status = fresh.status
		}
	}
	m.mu.Unlock()
	if fresh.client == nil {
		return res, err
	}
	target.close()
	return fresh.client.CallTool(ctx, exposedName, args)
}

func isMCPTransportFailure(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	for _, k := range []string{"eof", "closed", "broken", "已关闭", "已退出", "连接断开", "reset by peer", "pipe"} {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

// Close 断开全部连接（幂等）。
func (m *Manager) Close() {
	m.mu.Lock()
	entries := m.entries
	m.entries = map[string]*entry{}
	m.mu.Unlock()
	for _, e := range entries {
		e.close()
	}
}

// fingerprint 是配置指纹：内容变了才重连（键顺序不该导致重连）。
func fingerprint(cfg ServerConfig) string {
	keys := make([]string, 0, len(cfg.Env))
	for k := range cfg.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(cfg.Transport)
	b.WriteString("\x00")
	b.WriteString(cfg.Command)
	b.WriteString("\x00")
	b.WriteString(strings.Join(cfg.Args, "\x00"))
	b.WriteString("\x00")
	b.WriteString(cfg.URL)
	b.WriteString("\x00")
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(cfg.Env[k])
		b.WriteString("\x00")
	}
	return b.String()
}
