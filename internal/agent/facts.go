package agent

import (
	"fmt"
	"log"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

const factsSnapshotNotice = SystemNoticePrefix + "[系统事实账本] 以下是当前会话树共享的事实账本（由主 Agent 与各子 Agent 共同维护，压缩后依然保留）。请直接依据其中 [已实证] 事实工作；对 [未证实/待核实] 条目须先用工具实证再写入或据此改代码：\n%s"

// sessionFactStore 实现 tools.FactStore：优先落到顶层 owner 会话的数据库列（并发安全），
// 纯内存/测试桩未实现 FactPersistence 时回落到会话内存切片。
type sessionFactStore struct {
	sess    *Session
	agentID string
}

func (s *Session) factStoreFor(ac *sessiondata.AgentContext) tools.FactStore {
	s.mu.Lock()
	override := s.factStoreOverride
	s.mu.Unlock()
	agentID := ""
	if ac != nil {
		agentID = ac.Def.ID
	}
	if override != nil {
		return &agentTaggedFactStore{inner: override, sess: s, agentID: agentID}
	}
	return &sessionFactStore{sess: s, agentID: agentID}
}

type agentTaggedFactStore struct {
	inner   tools.FactStore
	sess    *Session
	agentID string
}

func (a *agentTaggedFactStore) List() ([]sessiondata.SessionFact, error) { return a.inner.List() }
func (a *agentTaggedFactStore) Delete(key string) ([]sessiondata.SessionFact, error) {
	updated, err := a.inner.Delete(key)
	if err == nil && a.sess != nil {
		a.sess.setLastInjectedFacts(sessiondata.FormatSessionFacts(updated))
	}
	return updated, err
}
func (a *agentTaggedFactStore) Upsert(items []sessiondata.SessionFact) ([]sessiondata.SessionFact, error) {
	if a.agentID != "" {
		cp := append([]sessiondata.SessionFact(nil), items...)
		for i := range cp {
			if cp[i].UpdatedBy == "" {
				cp[i].UpdatedBy = a.agentID
			}
		}
		items = cp
	}
	updated, err := a.inner.Upsert(items)
	if err == nil && a.sess != nil {
		a.sess.setLastInjectedFacts(sessiondata.FormatSessionFacts(updated))
	}
	return updated, err
}

func (f *sessionFactStore) target() (FactPersistence, string) {
	f.sess.mu.Lock()
	st := f.sess.st
	f.sess.mu.Unlock()
	if st == nil {
		return nil, ""
	}
	fp, ok := st.(FactPersistence)
	if !ok {
		return nil, ""
	}
	ownerID := f.sess.OwnerSessionID()
	if ownerID == "" {
		ownerID = f.sess.SessionID()
	}
	if ownerID == "" {
		return nil, ""
	}
	return fp, ownerID
}

func (f *sessionFactStore) List() ([]sessiondata.SessionFact, error) {
	if fp, ownerID := f.target(); fp != nil {
		return fp.FactsOf(ownerID)
	}
	f.sess.mu.Lock()
	defer f.sess.mu.Unlock()
	return append([]sessiondata.SessionFact(nil), f.sess.memFacts...), nil
}

func (f *sessionFactStore) Upsert(items []sessiondata.SessionFact) ([]sessiondata.SessionFact, error) {
	if f.agentID != "" {
		cp := append([]sessiondata.SessionFact(nil), items...)
		for i := range cp {
			if cp[i].UpdatedBy == "" {
				cp[i].UpdatedBy = f.agentID
			}
		}
		items = cp
	}
	if fp, ownerID := f.target(); fp != nil {
		updated, err := fp.UpsertFacts(ownerID, items)
		if err == nil {
			f.sess.setLastInjectedFacts(sessiondata.FormatSessionFacts(updated))
		}
		return updated, err
	}
	f.sess.mu.Lock()
	for _, it := range items {
		replaced := false
		for i := range f.sess.memFacts {
			if f.sess.memFacts[i].Key == it.Key {
				f.sess.memFacts[i] = it
				replaced = true
				break
			}
		}
		if !replaced {
			f.sess.memFacts = append(f.sess.memFacts, it)
		}
	}
	if len(f.sess.memFacts) > sessiondata.MaxSessionFacts {
		f.sess.memFacts = f.sess.memFacts[len(f.sess.memFacts)-sessiondata.MaxSessionFacts:]
	}
	updated := append([]sessiondata.SessionFact(nil), f.sess.memFacts...)
	f.sess.lastInjectedFacts = sessiondata.FormatSessionFacts(updated)
	f.sess.mu.Unlock()
	return updated, nil
}

func (f *sessionFactStore) Delete(key string) ([]sessiondata.SessionFact, error) {
	if fp, ownerID := f.target(); fp != nil {
		updated, err := fp.DeleteFact(ownerID, key)
		if err == nil {
			f.sess.setLastInjectedFacts(sessiondata.FormatSessionFacts(updated))
		}
		return updated, err
	}
	f.sess.mu.Lock()
	kept := f.sess.memFacts[:0]
	for _, it := range f.sess.memFacts {
		if it.Key != key {
			kept = append(kept, it)
		}
	}
	f.sess.memFacts = kept
	updated := append([]sessiondata.SessionFact(nil), f.sess.memFacts...)
	f.sess.lastInjectedFacts = sessiondata.FormatSessionFacts(updated)
	f.sess.mu.Unlock()
	return updated, nil
}

// loadOwnerFacts 读取当前会话树共享的事实账本（出错只记日志，不中断对话）。
func (s *Session) loadOwnerFacts() []sessiondata.SessionFact {
	facts, err := s.factStoreFor(nil).List()
	if err != nil {
		log.Printf("读取共享事实账本失败（继续运行）: %v", err)
		return nil
	}
	return facts
}

// injectFactsSnapshot 当共享事实账本非空且相比上次注入有变化（或刚经历压缩/重建）时，
// 注入一条 Notice 消息，保证父会话与子会话实时感知最新已证实事实且不击穿 KV 缓存。
func (s *Session) injectFactsSnapshot() {
	facts := s.loadOwnerFacts()
	formatted := sessiondata.FormatSessionFacts(facts)
	if formatted == "" {
		return
	}
	s.mu.Lock()
	if s.lastInjectedFacts == formatted {
		s.mu.Unlock()
		return
	}
	s.lastInjectedFacts = formatted
	s.mu.Unlock()

	m := llm.Message{
		Role:    "user",
		Content: fmt.Sprintf(factsSnapshotNotice, formatted),
		Notice:  true,
	}
	s.append(m)
	s.emit(UserMsgEvent{Message: m})
}

func (s *Session) resetFactsInjection() {
	s.mu.Lock()
	s.lastInjectedFacts = ""
	s.lastInjectedTodo = ""
	s.lastInjectedGoal = ""
	s.mu.Unlock()
}

func (s *Session) setLastInjectedFacts(formatted string) {
	s.mu.Lock()
	s.lastInjectedFacts = formatted
	s.mu.Unlock()
}
