// repeat.go —— 单轮死循环守卫与会话级重复调用防护。
//
// 职责：
//  1. repeatGuard（单轮作用域）：捕捉连续完全相同调用、A-B 振荡、语义空转（如 echo poll1..N）、
//     连续全错轮次以及软/硬步数预算，彻底阻断失控循环。
//  2. sessionRepeatGuard（会话级作用域）：基于 container/list 的 O(1) LRU，跨轮统计归一化调用次数
//     （对 sleep 变体收紧阈值），仅提醒不阻断，绝无下标越界风险。
package agent

import (
	"container/list"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/tools"
)

// RepeatNoticePrefix 标注「这条消息是重复调用提醒，不是用户说的」——前端据此渲染成提示条
// 而不是用户气泡（与 protocol.JobNoticePrefix 同一套机制，见 notify.go）。
const RepeatNoticePrefix = "[重复调用提醒] "

const (
	repeatGentle = 3 // 第一次提醒（轻）
	repeatFirm   = 5 // 第二次提醒（点名工具/次数/参数）
	repeatStop   = 8 // 停止：两轮升级提醒都没用，再跑就是纯浪费

	oscillationWarn = 4 // A-B 交替振荡提醒（连续 4 次交替）
	oscillationStop = 6 // A-B 交替振荡停止

	consecErrorWarn = 8  // 连续 8 轮工具全部报错提醒
	consecErrorStop = 25 // 连续 25 轮工具全部报错停止

	roundBudgetSoft = 40 // 软预算：提醒收敛总结
	roundBudgetHard = 80 // 硬预算：强制止损
)

var digitsRe = regexp.MustCompile(`\d+`)

// repeatGuard 记单轮内的重复、振荡、连续报错与步数预算。
type repeatGuard struct {
	key          string
	count        int
	semKey       string
	semCount     int
	prevKey      string
	oscCount     int
	consecErrors int
	softWarned   bool
}

// observe 记一轮工具调用，返回该在下一个轮边界注入的提醒与是否停止本轮。
func (g *repeatGuard) observe(calls []llm.ToolCall) (hint string, stop bool) {
	key := repeatKey(calls)
	if key == "" {
		g.key, g.count = "", 0
		g.semKey, g.semCount = "", 0
		g.prevKey, g.oscCount = "", 0
		return "", false
	}

	// 1. 精确连续相同检测
	if key == g.key {
		g.count++
		g.oscCount = 0
	} else {
		// 检测 A-B-A-B 交替振荡（当前 key 与上上轮相同且与上一轮不同）
		if key == g.prevKey && g.key != "" {
			g.oscCount++
		} else {
			g.oscCount = 0
		}
		g.prevKey = g.key
		g.key, g.count = key, 1
	}

	switch g.count {
	case repeatGentle:
		return RepeatNoticePrefix + "你在重复完全相同的工具调用，参数一个字都没变。" +
			"先仔细看上一次的结果再决定下一步——同样的调用不会给出不同的结果。", false
	case repeatFirm:
		return fmt.Sprintf("%s检测到重复调用：\n- 工具：%s\n- 连续次数：%d\n- 参数：%s\n\n"+
			"这些调用没有产生新进展。换一个思路，或者把已经得到的结论整理出来收尾。",
			RepeatNoticePrefix, repeatNames(calls), g.count, repeatPreview(calls)), false
	case repeatStop:
		return fmt.Sprintf("连续 %d 次完全相同的工具调用，判定为死循环，已停止本轮。"+
			"（停止是因为同一批调用一字不差地重复了 %d 次）",
			g.count, g.count), true
	}

	// 2. A-B 交替振荡检测
	if g.oscCount >= oscillationStop {
		return fmt.Sprintf("检测到连续 %d 次 A-B 交替振荡工具调用，无实质进展，已停止本轮。", g.oscCount), true
	}
	if g.oscCount == oscillationWarn {
		return RepeatNoticePrefix + "检测到你在两组工具调用之间来回振荡（A-B-A-B）且没有新进展。请停下来重新审视问题，换一条路径或整理当前结论收尾。", false
	}

	// 3. 语义空转检测（如 echo poll1 / echo poll2 / echo ok517 等仅数字递增的变体）
	if sk := semanticBusyWaitKey(calls); sk != "" {
		if sk == g.semKey {
			g.semCount++
		} else {
			g.semKey, g.semCount = sk, 1
		}
		if g.semCount >= repeatStop {
			return fmt.Sprintf("检测到连续 %d 次仅数字变化的空转调用（%s），判定为无效轮询死循环，已停止本轮。",
				g.semCount, repeatNames(calls)), true
		}
		if g.semCount == repeatGentle || g.semCount == repeatFirm {
			return fmt.Sprintf("%s检测到你在连续执行仅序号递增的无意义轮询命令（已连续 %d 次）。请立即停止空转——常规构建/测试直接同步执行，后台任务用 job 工具查看状态。",
				RepeatNoticePrefix, g.semCount), false
		}
	} else {
		g.semKey, g.semCount = "", 0
	}

	return "", false
}

// observeOutcome 记录本轮工具执行的报错与步数预算状态。
func (g *repeatGuard) observeOutcome(round int, allErrors bool) (hint string, stop bool) {
	if allErrors {
		g.consecErrors++
		if g.consecErrors >= consecErrorStop {
			return fmt.Sprintf("连续 %d 轮工具调用全部失败，已熔断停止本轮。请先向用户说明遇到的具体障碍。", g.consecErrors), true
		}
		if g.consecErrors == consecErrorWarn {
			return fmt.Sprintf("%s你已经连续 %d 轮工具调用全部报错。请暂停机械重试，先分析根因（检查路径、参数或权限）或直接向用户说明阻塞原因。", RepeatNoticePrefix, g.consecErrors), false
		}
	} else {
		g.consecErrors = 0
	}

	step := round + 1
	if step >= roundBudgetHard {
		return fmt.Sprintf("本轮连续工具执行已达硬预算上限（%d 轮），已自动止损。请基于已有信息整理当前进展与剩余问题。", roundBudgetHard), true
	}
	if !g.softWarned && step >= roundBudgetSoft {
		g.softWarned = true
		return fmt.Sprintf("%s本轮已连续执行 %d 轮工具调用。请评估是否偏离目标，尽快收敛并汇总已有结论，避免继续无止境探索。", RepeatNoticePrefix, step), false
	}
	return "", false
}

// semanticBusyWaitKey 识别单条空转轮询变体：
//  1. bash/bash_readonly 的仅数字递增空转（如 echo poll1、true 等）；
//  2. job(action=status|list) 反复轮询同一后台任务（即使 tail_bytes 略有微调）；
//  3. session_activity 反复查询同一目标会话状态（即使 limit 微调）。
//
// 非空转命令返回空串，避免误伤正常编译/测试调试。
func semanticBusyWaitKey(calls []llm.ToolCall) string {
	if len(calls) != 1 {
		return ""
	}
	name := calls[0].Function.Name
	switch name {
	case "bash", "bash_readonly":
		var p struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &p); err != nil {
			return ""
		}
		cmd := strings.TrimSpace(p.Command)
		if cmd == "" {
			return ""
		}
		lower := strings.ToLower(cmd)
		if lower == "true" || lower == ":" || strings.HasPrefix(lower, "echo ") || strings.HasPrefix(lower, "write-output ") {
			return name + "\x1esem:" + digitsRe.ReplaceAllString(lower, "#")
		}
		return ""
	case tools.JobToolName:
		var p struct {
			Action string `json:"action"`
			JobID  string `json:"job_id"`
		}
		if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &p); err != nil {
			return ""
		}
		act := strings.TrimSpace(p.Action)
		if act == "status" || act == "list" {
			return name + "\x1epoll:" + act + "\x1e" + strings.TrimSpace(p.JobID)
		}
		return ""
	case tools.SessionActivityToolName:
		var p struct {
			SessionID string `json:"session_id"`
			Workspace string `json:"workspace"`
		}
		if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &p); err != nil {
			return ""
		}
		return name + "\x1epoll:" + strings.TrimSpace(p.SessionID) + "\x1e" + strings.TrimSpace(p.Workspace)
	default:
		return ""
	}
}

const (
	sessionRepeatSoft   = 10
	sessionRepeatHard   = 25
	sessionRepeatLRUCap = 200
)

func repeatHintFor(n int, isSleep bool) string {
	if isSleep {
		if n >= sessionSleepHard {
			return fmt.Sprintf("%s该 sleep 类调用（含变体）本会话已执行 %d 次。sleep 不检查任何状态、纯烧轮次——"+
				"常规构建/测试请直接同步执行（支持最长 600s），后台常驻任务用 job(action=\"status\") 查询。停下来换正确的方式。",
				RepeatNoticePrefix, n)
		}
		if n >= sessionSleepSoft {
			return fmt.Sprintf("%s该 sleep 类调用（含变体）本会话已执行 %d 次。sleep 不会带来新信息——"+
				"需要等结果的命令请直接同步执行，已有后台任务请用 job 工具查看状态。",
				RepeatNoticePrefix, n)
		}
		return ""
	}
	switch {
	case n >= sessionRepeatHard:
		return fmt.Sprintf("%s该调用本会话已执行 %d 次（工具与参数完全相同）。你很可能在原地打转："+
			"若相关文件没有变化，结果不会变。停下来整理已得到的结论，或换一个能推进任务的明确动作——不要再发起这个调用。",
			RepeatNoticePrefix, n)
	case n >= sessionRepeatSoft:
		return fmt.Sprintf("%s该调用本会话已执行 %d 次，若相关文件未变化，结果不会变。"+
			"确认你在利用之前的结果，而不是机械重跑。",
			RepeatNoticePrefix, n)
	}
	return ""
}

const (
	sessionSleepSoft = 3
	sessionSleepHard = 8
)

type repeatEntry struct {
	key   string
	count int
}

// sessionRepeatGuard 记「本会话每个 callKey 出现过多少次」，基于 container/list 实现 O(1) LRU。
type sessionRepeatGuard struct {
	mu      sync.Mutex
	cap     int
	entries map[string]*list.Element
	lru     *list.List // front = 最旧，back = 最近使用
}

func newSessionRepeatGuard() *sessionRepeatGuard {
	return &sessionRepeatGuard{
		cap:     sessionRepeatLRUCap,
		entries: map[string]*list.Element{},
		lru:     list.New(),
	}
}

func (g *sessionRepeatGuard) observe(name, args string) string {
	if g == nil {
		return ""
	}
	key := name + "\x1e" + normalizeCallKey(args)
	isSleep := false
	if name == "bash" || name == "bash_readonly" {
		if sleepVariantKey(normalizeCallKey(args)) != "" {
			key = "bash\x1esleep-variant"
			isSleep = true
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if elem, ok := g.entries[key]; ok {
		ent := elem.Value.(*repeatEntry)
		ent.count++
		g.lru.MoveToBack(elem)
		return repeatHintFor(ent.count, isSleep)
	}
	for len(g.entries) >= g.cap && g.lru.Len() > 0 {
		oldest := g.lru.Front()
		ent := oldest.Value.(*repeatEntry)
		g.lru.Remove(oldest)
		delete(g.entries, ent.key)
	}
	elem := g.lru.PushBack(&repeatEntry{key: key, count: 1})
	g.entries[key] = elem
	return ""
}

// normalizeCallKey 把参数 JSON 规范化成键序无关的签名。
func normalizeCallKey(args string) string {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return ""
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return truncateRunes(trimmed, 300)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return truncateRunes(trimmed, 300)
	}
	return string(b)
}

func sleepVariantKey(normArgs string) string {
	if normArgs == "" {
		return ""
	}
	var p struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(normArgs), &p); err != nil || p.Command == "" {
		return ""
	}
	core := strings.TrimSpace(tools.StripTrailingEcho(p.Command))
	if tools.IsPureSleep(core) {
		return "sleep"
	}
	return ""
}

func repeatKey(calls []llm.ToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	var b strings.Builder
	for i, tc := range calls {
		if i > 0 {
			b.WriteByte('\x1f')
		}
		b.WriteString(tc.Function.Name)
		b.WriteByte('\x1e')
		b.WriteString(normalizeCallKey(tc.Function.Arguments))
	}
	return b.String()
}

func repeatNames(calls []llm.ToolCall) string {
	seen := make([]string, 0, len(calls))
	has := map[string]bool{}
	for _, tc := range calls {
		if !has[tc.Function.Name] {
			has[tc.Function.Name] = true
			seen = append(seen, tc.Function.Name)
		}
	}
	return strings.Join(seen, ", ")
}

func repeatPreview(calls []llm.ToolCall) string {
	const maxRunes = 300
	parts := make([]string, 0, len(calls))
	for _, tc := range calls {
		a := strings.TrimSpace(tc.Function.Arguments)
		if r := []rune(a); len(r) > maxRunes {
			a = string(r[:maxRunes]) + "…"
		}
		parts = append(parts, tc.Function.Name+"("+a+")")
	}
	return strings.Join(parts, "; ")
}
