package agent

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

const (
	maxReceiptFiles    = 15
	maxReceiptBashRuns = 8
	maxReceiptCmdRunes = 90
	maxHandoffRunes    = 3000
)

type childCallMeta struct {
	name     string
	cmd      string
	factKeys []string
}

type childBashRun struct {
	cmd     string
	isError bool
}

// isWriteAgent 判断目标 Agent 是否具备写文件能力（白名单含 edit 或 write_file）。
// 只读调研（researcher，即使配有 bash 做实证）不按写代码角色串行化，保证多路调研全速并行。
func isWriteAgent(ac *sessiondata.AgentContext) bool {
	if ac == nil {
		return false
	}
	for _, t := range ac.Def.Tools {
		if t == "edit" || t == "write_file" {
			return true
		}
	}
	return false
}

// writeDispatchPathsDisjoint 判断同批多个写类子任务是否全部显式声明了非空且两两互不重叠的 owned_paths。
// 任意任务未声明 owned_paths、声明根路径 "."、或两个任务的路径存在祖先/重合关系，都返回 false（触发自动串行保护）。
func writeDispatchPathsDisjoint(workDir string, calls []tools.DispatchCall) bool {
	if len(calls) <= 1 {
		return true
	}
	normalized := make([][]string, len(calls))
	for i, call := range calls {
		var clean []string
		for _, raw := range call.OwnedPaths {
			p := normalizeScopePath(workDir, raw)
			if p != "" {
				clean = append(clean, p)
			}
		}
		if len(clean) == 0 {
			return false
		}
		normalized[i] = clean
	}
	for i := 0; i < len(normalized); i++ {
		for k := i + 1; k < len(normalized); k++ {
			for _, a := range normalized[i] {
				for _, b := range normalized[k] {
					if scopePathsOverlap(a, b) {
						return false
					}
				}
			}
		}
	}
	return true
}

func normalizeScopePath(workDir, raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) && workDir != "" {
		p = filepath.Join(workDir, p)
	}
	cleaned := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func scopePathsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	if rel, err := filepath.Rel(a, b); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	if rel, err := filepath.Rel(b, a); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	return false
}

// lastPureAssistantText 提取最后一条**不含 tool_calls** 的 assistant 纯文本消息。
// 与 lastAssistantText 的区别：若最后一条 assistant 消息携带了 tool_calls（如工具开场白 "I'll start by..."），
// 直接返回空串，绝不把未兑现的开场白当成优雅交接摘要回填给主控。
func lastPureAssistantText(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" {
			if len(msgs[i].ToolCalls) > 0 {
				return ""
			}
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}

func (t *childEvents) recordTurnDone() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.rounds++
	t.mu.Unlock()
}

func (t *childEvents) recordToolCall(ev ToolCallEvent) {
	if t == nil {
		return
	}
	meta := childCallMeta{name: ev.Name}
	switch ev.Name {
	case "bash":
		var p struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(ev.Arguments), &p) == nil {
			cmd := strings.ReplaceAll(strings.TrimSpace(p.Command), "\n", " ")
			if clipped, cut := clipRunes(cmd, maxReceiptCmdRunes); cut {
				cmd = clipped + "…"
			}
			meta.cmd = cmd
		}
	case tools.SessionFactToolName:
		var p struct {
			Action string `json:"action"`
			Key    string `json:"key"`
			Items  []struct {
				Key string `json:"key"`
			} `json:"items"`
		}
		if json.Unmarshal([]byte(ev.Arguments), &p) == nil && strings.EqualFold(strings.TrimSpace(p.Action), "set") {
			if k := strings.TrimSpace(p.Key); k != "" {
				meta.factKeys = append(meta.factKeys, k)
			}
			for _, it := range p.Items {
				if k := strings.TrimSpace(it.Key); k != "" {
					meta.factKeys = append(meta.factKeys, k)
				}
			}
		}
	}
	t.mu.Lock()
	if t.pendingCalls == nil {
		t.pendingCalls = map[string]childCallMeta{}
	}
	t.pendingCalls[ev.ID] = meta
	t.mu.Unlock()
}

func (t *childEvents) recordToolResult(ev ToolResultEvent) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.toolCount++
	if ev.IsError {
		t.toolErrCount++
	}
	meta, ok := t.pendingCalls[ev.ID]
	if ok {
		delete(t.pendingCalls, ev.ID)
	}
	if meta.name == "bash" && meta.cmd != "" && !isRejectedBeforeExec(ev.Content) {
		t.bashRuns = append(t.bashRuns, childBashRun{cmd: meta.cmd, isError: ev.IsError})
	}
	if !ev.IsError && len(meta.factKeys) > 0 {
		for _, k := range meta.factKeys {
			if !slices.Contains(t.factKeys, k) {
				t.factKeys = append(t.factKeys, k)
			}
		}
	}
}

// isRejectedBeforeExec 判断工具是否在执行前即被权限门/确认门/白名单拦截（未真正执行）。
func isRejectedBeforeExec(content string) bool {
	return content == "用户拒绝执行" ||
		strings.HasPrefix(content, "用户拒绝了这次工具调用") ||
		strings.Contains(content, "当前为只读模式（strict），已禁用") ||
		strings.Contains(content, "不在本 Agent 的白名单内")
}

func (t *childEvents) recordFilesChanged(files []FileChange) {
	if t == nil || len(files) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, f := range files {
		merged := false
		for i := range t.files {
			if t.files[i].Path == f.Path {
				t.files[i].Added += f.Added
				t.files[i].Deleted += f.Deleted
				merged = true
				break
			}
		}
		if !merged {
			t.files = append(t.files, FileChange{Path: f.Path, Added: f.Added, Deleted: f.Deleted})
		}
	}
}

// formatReceipt 渲染由内核工具层客观采集的执行回执，直接附在派发结果末尾供主控验收。
// 对写类子 Agent（isWriteAgent=true），即使未改文件或未执行 bash 也显式标明「无」，
// 防止子 Agent 在总结里谎称“已修改某文件 / 已编译通过”。
func (t *childEvents) formatReceipt(isWriteAgent, serializedWrite bool) string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	rounds := t.rounds
	toolCount := t.toolCount
	toolErrCount := t.toolErrCount
	files := append([]FileChange(nil), t.files...)
	bashRuns := append([]childBashRun(nil), t.bashRuns...)
	factKeys := append([]string(nil), t.factKeys...)
	t.mu.Unlock()

	if rounds == 0 && toolCount == 0 && len(files) == 0 && len(bashRuns) == 0 && len(factKeys) == 0 && !serializedWrite {
		return ""
	}

	var lines []string
	if rounds > 0 || toolCount > 0 {
		lines = append(lines, fmt.Sprintf("- 执行统计：%d 轮生成，工具调用 %d 次（失败 %d 次）", rounds, toolCount, toolErrCount))
	}
	if len(files) > 0 {
		shown := files
		extra := 0
		if len(shown) > maxReceiptFiles {
			extra = len(shown) - maxReceiptFiles
			shown = shown[:maxReceiptFiles]
		}
		parts := make([]string, 0, len(shown))
		for _, f := range shown {
			parts = append(parts, fmt.Sprintf("%s (+%d/-%d)", f.Path, f.Added, f.Deleted))
		}
		line := fmt.Sprintf("- 实际改动文件（%d）：%s", len(files), strings.Join(parts, "、"))
		if extra > 0 {
			line += fmt.Sprintf(" 等（另省略 %d 个）", extra)
		}
		lines = append(lines, line)
	} else if isWriteAgent {
		lines = append(lines, "- 实际改动文件：无（未调用 edit/write_file）")
	}

	if len(bashRuns) > 0 {
		shown := bashRuns
		omitted := 0
		if len(shown) > maxReceiptBashRuns {
			omitted = len(shown) - maxReceiptBashRuns
			shown = shown[omitted:]
		}
		parts := make([]string, 0, len(shown))
		for _, b := range shown {
			status := "成功"
			if b.isError {
				status = "失败"
			}
			parts = append(parts, fmt.Sprintf("`%s` [%s]", b.cmd, status))
		}
		line := fmt.Sprintf("- 实际执行命令（%d）：%s", len(bashRuns), strings.Join(parts, "；"))
		if omitted > 0 {
			line += fmt.Sprintf("（前 %d 条已略）", omitted)
		}
		lines = append(lines, line)
	} else if isWriteAgent {
		lines = append(lines, "- 实际执行命令：无（未调用 bash）")
	}

	if len(factKeys) > 0 {
		lines = append(lines, "- 本次写入共享事实账本："+strings.Join(factKeys, "、"))
	}
	if serializedWrite {
		lines = append(lines, "- 并发调度说明：同批存在多个写类子任务且未声明互斥 owned_paths，系统已自动串行执行以避免文件冲突")
	}
	if len(lines) == 0 {
		return ""
	}
	return "[内核执行回执（客观观测，不可伪造）]\n" + strings.Join(lines, "\n")
}
