package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Snapshot 生成注册表的确定性摘要（热加载变更检测用，对齐 websearch 的
// snapshot 纪律）。
//
// 摘要逐条目覆盖前端消费 model.changed 的全部用途——前端收到事件只是重拉
// model.list 刷新 settings 面板，所以凡是 model.list 会返回的字段都进摘要；
// UpdatedAt 除外（只标落盘时间，不进展示）。摘要会进日志，凭据纪律对齐
// websearch：api_key 不进明文，只折成 8 hex 短哈希（TestSnapshotOmitsKey
// 钉住不泄漏；折哈希是因为「只记有无」检测不到同 为非空时的 key 轮换——
// key/base_url 改了摘要必须变，否则热加载生效但不广播，前端显示旧状态）。
// 角色绑定也在摘要里（SetRole 落盘后 Reload 需要能检出）。
func (r *Registry) Snapshot() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var b strings.Builder
	b.WriteString("models=")
	b.WriteString(fmt.Sprint(len(r.order)))
	for _, key := range r.order {
		m := r.models[key]
		fmt.Fprintf(&b, "|%s", key)
		fmt.Fprintf(&b, ":p=%s", m.Provider)
		fmt.Fprintf(&b, ":d=%s", m.DisplayName)
		fmt.Fprintf(&b, ":u=%s", m.BaseURL)
		fmt.Fprintf(&b, ":f=%s", m.EffectiveFormat())
		fmt.Fprintf(&b, ":e=%t", m.Enabled)
		fmt.Fprintf(&b, ":k=%s", keyDigest(m.APIKey))
		fmt.Fprintf(&b, ":m=%s", m.Model)
		fmt.Fprintf(&b, ":cw=%d", m.ContextWindow)
		fmt.Fprintf(&b, ":mo=%d", m.MaxOutputTokens)
		fmt.Fprintf(&b, ":t=%t:v=%t:j=%t:r=%t:s=%t",
			m.Capabilities.Tools, m.Capabilities.Vision, m.Capabilities.JSONOut,
			m.Capabilities.Reasoning, m.Capabilities.StreamTools)
	}
	b.WriteString(" roles")
	for _, role := range Roles {
		fmt.Fprintf(&b, ":%s=%s", role, r.roles[role])
	}
	return b.String()
}

// keyDigest 把凭据折成 8 hex 短哈希（变更检测用，不泄漏明文）。
func keyDigest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:4])
}
