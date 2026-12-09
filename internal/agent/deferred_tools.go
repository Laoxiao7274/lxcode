package agent

import (
	"sort"
	"strings"

	"github.com/moyunteng/lxcode/internal/tools"
)

// deferredToolThreshold：当 Agent 白名单内动态/MCP 工具数超过此阈值时启用延迟加载，
// 避免首轮向模型灌入数十个 MCP schema 浪费 token 并击穿 Prompt Cache 前缀。
const deferredToolThreshold = 12

type sessionToolActivator struct {
	s     *Session
	allow []string
}

func (a *sessionToolActivator) SearchAndActivate(query string, limit int) ([]tools.DeferredToolMatch, int) {
	if a == nil || a.s == nil || a.s.tools == nil {
		return nil, 0
	}
	allowSet := toolSet(a.allow)
	dynDefs := a.s.tools.DynamicDefs()
	var eligible []*tools.Def
	for _, d := range dynDefs {
		if allowSet != nil && !allowSet[d.Name] {
			continue
		}
		eligible = append(eligible, d)
	}
	if len(eligible) == 0 {
		return nil, 0
	}

	rawQ := strings.TrimSpace(query)
	terms := strings.Fields(strings.ToLower(rawQ))
	browseAll := rawQ == "" || rawQ == "*"

	type scored struct {
		def   *tools.Def
		score int
	}
	var hits []scored
	for _, d := range eligible {
		if browseAll {
			hits = append(hits, scored{def: d, score: 1})
			continue
		}
		nameLow := strings.ToLower(d.Name)
		descLow := strings.ToLower(d.Description)
		sc := 0
		matchedAll := true
		for _, t := range terms {
			switch {
			case strings.Contains(nameLow, t):
				sc += 3
			case strings.Contains(descLow, t):
				sc += 1
			default:
				matchedAll = false
			}
		}
		if matchedAll && sc > 0 {
			hits = append(hits, scored{def: d, score: sc})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].def.Name < hits[j].def.Name
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}

	matches := make([]tools.DeferredToolMatch, 0, len(hits))
	a.s.mu.Lock()
	if a.s.activatedTools == nil {
		a.s.activatedTools = make(map[string]bool)
	}
	for _, h := range hits {
		newly := !a.s.activatedTools[h.def.Name]
		a.s.activatedTools[h.def.Name] = true
		matches = append(matches, tools.DeferredToolMatch{
			Name:        h.def.Name,
			Description: h.def.Description,
			Parameters:  h.def.Parameters,
			NewlyActive: newly,
		})
	}
	a.s.mu.Unlock()
	return matches, len(eligible)
}

// filterDeferredAllow 当动态工具超过 deferredToolThreshold 时，仅将内置工具 + 本会话已激活的动态工具
// 放入 wire tools[]（保护 KV 缓存与 token 预算），并返回一份稳定的延迟工具目录行供提示词索引。
func (s *Session) filterDeferredAllow(allow []string) (wireAllow []string, deferredCatalog string) {
	if s.tools == nil {
		return allow, ""
	}
	allowSet := toolSet(allow)
	dynDefs := s.tools.DynamicDefs()
	var eligibleDyn []*tools.Def
	for _, d := range dynDefs {
		if allowSet != nil && !allowSet[d.Name] {
			continue
		}
		eligibleDyn = append(eligibleDyn, d)
	}
	if len(eligibleDyn) <= deferredToolThreshold {
		return allow, ""
	}

	s.mu.Lock()
	activated := make(map[string]bool, len(s.activatedTools))
	for k, v := range s.activatedTools {
		activated[k] = v
	}
	s.mu.Unlock()

	dynDeferred := make(map[string]bool, len(eligibleDyn))
	var catalogLines []string
	for _, d := range eligibleDyn {
		if activated[d.Name] {
			continue
		}
		dynDeferred[d.Name] = true
		catalogLines = append(catalogLines, "- "+d.Name)
	}
	if len(dynDeferred) == 0 {
		return allow, ""
	}

	// 构造过滤后的允许列表（保留全部非延迟工具 + 确保 tool_search 在列）
	var filtered []string
	hasSearch := false
	if allow != nil {
		for _, name := range allow {
			if dynDeferred[name] {
				continue
			}
			if name == tools.ToolSearchToolName {
				hasSearch = true
			}
			filtered = append(filtered, name)
		}
	} else {
		for _, lt := range s.tools.LLMTools() {
			name := lt.Name
			if dynDeferred[name] {
				continue
			}
			if name == tools.ToolSearchToolName {
				hasSearch = true
			}
			filtered = append(filtered, name)
		}
	}
	if !hasSearch {
		filtered = append(filtered, tools.ToolSearchToolName)
	}

	var b strings.Builder
	b.WriteString("\n\n以下为延迟加载的扩展/MCP 工具（为保护上下文与缓存，首轮未展开参数定义；需要时先调用 `tool_search` 按关键词激活）：\n")
	maxShow := 60
	if len(catalogLines) < maxShow {
		maxShow = len(catalogLines)
	}
	b.WriteString(strings.Join(catalogLines[:maxShow], "\n"))
	if len(catalogLines) > maxShow {
		b.WriteString("\n…（更多请用 tool_search 检索）")
	}
	return filtered, b.String()
}
