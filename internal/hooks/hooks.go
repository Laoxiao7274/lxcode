// Package hooks 实现确定性生命周期钩子（Harness Engineering）：
// 在工具执行前（PreToolUse）、工具执行后（PostToolUse）、上下文压缩后（PostCompact）、
// 子任务/轮次完成前（TaskCompleted / Stop）执行外部命令或内置校验回调，
// 突破“纯靠 Prompt 约束模型自觉”的上限。
//
// 配置加载自 `<workDir>/.lxcode/hooks.json` 与可选用户全局配置，按 (mtime, size) 缓存；
// 无配置文件时零开销直通。
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Event 标识生命周期钩子事件类型。
type Event string

const (
	EventPreToolUse    Event = "PreToolUse"
	EventPostToolUse   Event = "PostToolUse"
	EventPostCompact   Event = "PostCompact"
	EventTaskCompleted Event = "TaskCompleted"
	EventStop          Event = "Stop"
)

// Rule 是单条钩子规则配置。
type Rule struct {
	Matcher    string `json:"matcher,omitempty"`    // 工具名正则或 "*" / 空（匹配全部）
	Command    string `json:"command"`              // 要执行的 shell 命令
	TimeoutSec int    `json:"timeoutSec,omitempty"` // 超时秒数（默认 10，上限 60）
}

// Config 是 `.lxcode/hooks.json` 的配置结构。
type Config struct {
	PreToolUse    []Rule `json:"PreToolUse,omitempty"`
	PostToolUse   []Rule `json:"PostToolUse,omitempty"`
	PostCompact   []Rule `json:"PostCompact,omitempty"`
	TaskCompleted []Rule `json:"TaskCompleted,omitempty"`
	Stop          []Rule `json:"Stop,omitempty"`
}

func (c Config) rulesFor(ev Event) []Rule {
	switch ev {
	case EventPreToolUse:
		return c.PreToolUse
	case EventPostToolUse:
		return c.PostToolUse
	case EventPostCompact:
		return c.PostCompact
	case EventTaskCompleted:
		return c.TaskCompleted
	case EventStop:
		return c.Stop
	default:
		return nil
	}
}

// Payload 是传递给钩子命令 stdin 的结构化 JSON 载荷。
type Payload struct {
	Event     Event  `json:"event"`
	SessionID string `json:"session_id,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	WorkDir   string `json:"work_dir,omitempty"`
	ToolName  string `json:"tool_name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

// Result 是钩子集合的执行汇总结果。
type Result struct {
	Blocked  bool   // PreToolUse / TaskCompleted 硬拦截标志（exit 2 或 decision="block"）
	Reason   string // 拦截原因
	Feedback string // 非拦截反馈文本（拼入工具返回或注入系统通告）
}

// PostEditHook 是内置的改后即时诊断回调（例如 LSP 诊断桥接），由宿主装配层注入。
type PostEditHook func(ctx context.Context, workDir, filePath string) string

// Runner 管理钩子配置缓存与执行。零值不可直接用，请通过 NewRunner() 创建。
type Runner struct {
	globalPath string

	mu            sync.RWMutex
	cache         map[string]cachedCfg
	postEditHooks []PostEditHook
}

type cachedCfg struct {
	exists    bool
	mtimeNano int64
	size      int64
	cfg       Config
}

// NewRunner 创建钩子运行器；globalPath 可选（为空时仅读项目级 `.lxcode/hooks.json`）。
func NewRunner(globalPath string) *Runner {
	return &Runner{
		globalPath: globalPath,
		cache:      make(map[string]cachedCfg),
	}
}

// RegisterPostEdit 注册内置改后诊断钩子（如 LSP 实时诊断）。
func (r *Runner) RegisterPostEdit(fn PostEditHook) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	r.postEditHooks = append(r.postEditHooks, fn)
	r.mu.Unlock()
}

// Run 执行某生命周期事件下匹配的全部规则，并在 PostToolUse(edit/write_file) 时附加内置改后诊断。
func (r *Runner) Run(ctx context.Context, p Payload) Result {
	if r == nil {
		return Result{}
	}
	var rules []Rule
	if r.globalPath != "" {
		rules = append(rules, r.loadFile(r.globalPath).rulesFor(p.Event)...)
	}
	if p.WorkDir != "" {
		projPath := filepath.Join(p.WorkDir, ".lxcode", "hooks.json")
		rules = append(rules, r.loadFile(projPath).rulesFor(p.Event)...)
	}

	var feedbacks []string
	for _, rule := range rules {
		if strings.TrimSpace(rule.Command) == "" {
			continue
		}
		if p.ToolName != "" && !matchRule(rule.Matcher, p.ToolName) {
			continue
		}
		res := execRule(ctx, rule, p)
		if res.Blocked {
			return res
		}
		if fb := strings.TrimSpace(res.Feedback); fb != "" {
			feedbacks = append(feedbacks, fb)
		}
	}

	// 内置改后即时诊断（edit / write_file 成功时触发，LSP 暖机态 <300ms 返回编译/类型错误）。
	if p.Event == EventPostToolUse && !p.IsError && (p.ToolName == "edit" || p.ToolName == "write_file") {
		if fp := extractPathArg(p.WorkDir, p.Arguments); fp != "" {
			r.mu.RLock()
			cbs := append([]PostEditHook(nil), r.postEditHooks...)
			r.mu.RUnlock()
			for _, cb := range cbs {
				if diag := strings.TrimSpace(cb(ctx, p.WorkDir, fp)); diag != "" {
					feedbacks = append(feedbacks, diag)
				}
			}
		}
	}

	return Result{Feedback: strings.Join(feedbacks, "\n")}
}

func (r *Runner) loadFile(path string) Config {
	info, err := os.Stat(path)
	exists := err == nil && !info.IsDir()
	var mtimeNano, size int64
	if exists {
		mtimeNano = info.ModTime().UnixNano()
		size = info.Size()
	}

	r.mu.RLock()
	if ent, ok := r.cache[path]; ok && ent.exists == exists && ent.mtimeNano == mtimeNano && ent.size == size {
		r.mu.RUnlock()
		return ent.cfg
	}
	r.mu.RUnlock()

	var cfg Config
	if exists && size <= 256*1024 {
		if raw, rerr := os.ReadFile(path); rerr == nil {
			_ = json.Unmarshal(raw, &cfg)
		}
	}

	r.mu.Lock()
	if len(r.cache) >= 64 {
		r.cache = make(map[string]cachedCfg, 16)
	}
	r.cache[path] = cachedCfg{exists: exists, mtimeNano: mtimeNano, size: size, cfg: cfg}
	r.mu.Unlock()
	return cfg
}

func matchRule(matcher, toolName string) bool {
	m := strings.TrimSpace(matcher)
	if m == "" || m == "*" {
		return true
	}
	if m == toolName {
		return true
	}
	re, err := regexp.Compile("^(?:" + m + ")$")
	if err != nil {
		return false
	}
	return re.MatchString(toolName)
}

func execRule(ctx context.Context, rule Rule, p Payload) Result {
	sec := rule.TimeoutSec
	if sec <= 0 {
		sec = 10
	}
	if sec > 60 {
		sec = 60
	}
	hctx, cancel := context.WithTimeout(ctx, time.Duration(sec)*time.Second)
	defer cancel()

	cmd := buildShellCmd(hctx, rule.Command)
	if p.WorkDir != "" {
		cmd.Dir = p.WorkDir
	}
	cmd.Env = append(os.Environ(),
		"LXCODE_HOOK_EVENT="+string(p.Event),
		"LXCODE_TOOL_NAME="+p.ToolName,
		"LXCODE_WORK_DIR="+p.WorkDir,
		"LXCODE_SESSION_ID="+p.SessionID,
		"LXCODE_AGENT_ID="+p.AgentID,
	)

	inBytes, _ := json.Marshal(p)
	cmd.Stdin = bytes.NewReader(inBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	outStr := clipHookOutput(strings.TrimSpace(stdout.String()))
	errStr := clipHookOutput(strings.TrimSpace(stderr.String()))

	if err != nil {
		var exitErr *exec.ExitError
		if asExitError(err, &exitErr) && exitErr.ExitCode() == 2 {
			reason := errStr
			if reason == "" {
				reason = outStr
			}
			if reason == "" {
				reason = fmt.Sprintf("Hook %s 拦截了 %s（exit 2）", p.Event, p.ToolName)
			}
			return Result{Blocked: true, Reason: reason}
		}
		// 非 exit 2 的错误（包括超时）按非阻塞反馈回传，不崩主循环。
		msg := errStr
		if msg == "" {
			msg = outStr
		}
		if msg != "" {
			return Result{Feedback: msg}
		}
		return Result{}
	}

	// 支持结构化 JSON 响应：{"decision":"block","reason":"..."} 或 {"feedback":"..."}
	if strings.HasPrefix(outStr, "{") {
		var parsed struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
			Feedback string `json:"feedback"`
		}
		if json.Unmarshal([]byte(outStr), &parsed) == nil {
			if strings.EqualFold(parsed.Decision, "block") {
				reason := strings.TrimSpace(parsed.Reason)
				if reason == "" {
					reason = strings.TrimSpace(parsed.Feedback)
				}
				if reason == "" {
					reason = fmt.Sprintf("Hook %s 拒绝执行 %s", p.Event, p.ToolName)
				}
				return Result{Blocked: true, Reason: reason}
			}
			if fb := strings.TrimSpace(parsed.Feedback); fb != "" {
				return Result{Feedback: fb}
			}
		}
	}

	if outStr != "" {
		return Result{Feedback: outStr}
	}
	return Result{}
}

func asExitError(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}

func clipHookOutput(s string) string {
	const maxRunes = 4000
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…（Hook 输出已截断）"
}

func extractPathArg(workDir, argsJSON string) string {
	var a struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil || strings.TrimSpace(a.Path) == "" {
		return ""
	}
	p := strings.TrimSpace(a.Path)
	if filepath.IsAbs(p) || workDir == "" {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(workDir, p))
}
