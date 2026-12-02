// behavior.go —— 行为开关配置（config/behavior.json，与 models.json 同目录）。
//
// 与 remote.json 同一条模式：**小而关键的行为开关**，文件缺失/损坏不拒绝启动——
// 行为开关的坏配置不该拖垮对话主功能，回落默认值并在读侧如实生效。
// 热加载不靠 reloadLoop 主动 Reload：服务端每次组装提示词时现读（文件只有
// 几十字节，读一次的开销可以忽略），所以手改 / set 后**下一轮**立即生效；
// 广播由 server 侧负责（set 后与 reloadLoop 的变更检测各一处）。
package config

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/moyunteng/lxcode/internal/atomicfile"
)

// todo-first 指令注入档位（提示词层的行为开关，见 internal/agent/prompt.go）。
const (
	// TodoPromptStrict 严格（默认）：需要工具的任务必须先建清单（现有文案）。
	TodoPromptStrict = "strict"
	// TodoPromptNormal 常规：按任务复杂度用清单，小任务直接做完汇报。
	TodoPromptNormal = "normal"
	// TodoPromptOff 关闭：不注入任何 todo-first 指令。
	TodoPromptOff = "off"
)

// ValidTodoPromptMode 判断模式值合法（空串不算——空 = 缺省，由读侧补默认）。
func ValidTodoPromptMode(m string) bool {
	switch m {
	case TodoPromptStrict, TodoPromptNormal, TodoPromptOff:
		return true
	}
	return false
}

// 审批档位（工具执行三档策略——与 tools.Approval* / 协议值域同一份口径）。
const (
	// ApprovalConfirm 默认（behavior.json 的缺省）：低危自动执行，高危需确认。
	ApprovalConfirm = "confirm"
	// ApprovalAuto 完全访问：全部自动执行。
	ApprovalAuto = "auto"
	// ApprovalStrict 只读：变更类工具直接拒绝。
	ApprovalStrict = "strict"
)

// ValidApprovalMode 判断审批档位值合法（空串不算——空 = 缺省，由读侧补默认）。
func ValidApprovalMode(m string) bool {
	switch m {
	case ApprovalConfirm, ApprovalAuto, ApprovalStrict:
		return true
	}
	return false
}

// StreamIdleTimeoutDefault 是流式轮 idle 看门狗的默认阈值（分钟）。
// 保守值：long-thinking/reasoning 模型的合法事件间隔可能在分钟级，3 分钟太紧
// （真机实测过思考期 67s，自建代理更慢）；5 分钟无任何流事件已可判定端点挂死。
const StreamIdleTimeoutDefault = 5

// Behavior 是 behavior.json 的载荷。
type Behavior struct {
	// TodoPrompt 是 todo-first 提示词的注入档位；空 = strict（读侧补默认）。
	TodoPrompt string `json:"todoPrompt"`
	// Approval 是**新会话**的默认审批档（会话创建时用它初始化并落库；既有会话
	// 的档位是它自己的落库值，改这里不影响它们）；空 = confirm（读侧补默认）。
	Approval string `json:"approval"`
	// AutoTitle 是 AI 自动命名会话的开关（B1）：首轮收尾后标题仍是默认截断值时
	// 用当前模型生成 4-8 字短标题。**指针三态**：nil（键缺席）= 开（缺省行为，
	// 老配置文件零迁移）；显式 false = 关。失败静默回落默认标题，见 agent 包
	// autotitle.go。
	AutoTitle *bool `json:"autoTitle,omitempty"`
	// StreamIdleTimeoutMinutes 是流式轮 idle 看门狗阈值（分钟）：流式生成超过
	// 这么久没有任何事件（delta/tool_call/done/error）→ 取消本轮（busy 正常
	// 复位）。治「端点 TCP 挂着不吐字 → 该轮永久阻塞 → busy 永久卡死」。
	// **指针三态**（与 AutoTitle 同一条模式）：nil（键缺席）= 默认阈值
	//（StreamIdleTimeoutDefault，保守 5 分钟——长思考模型的合法事件间隔在
	// 分钟级）；显式数字原样生效（含 0 = 用户显式关闭护栏）；负值 = 填错，
	// 回落默认。chat.send 现读传入，热加载对下一轮生效。
	StreamIdleTimeoutMinutes *int `json:"stream_idle_timeout_minutes,omitempty"`
}
// Normalized 返回补齐缺省后的配置（空/非法值回落默认而不是报错，与 LoadBehavior
// 的容错语义一致：行为开关宁可回默认也不让会话发不出）。两个字段**各自独立**
// 归一——只校验出一个非法值就把另一个合法值一起丢掉是错的（set 只改一个字段
// 时另一个必须原样保留）。
func (b Behavior) Normalized() Behavior {
	n := b
	if !ValidTodoPromptMode(n.TodoPrompt) {
		n.TodoPrompt = TodoPromptStrict
	}
	if !ValidApprovalMode(n.Approval) {
		n.Approval = ApprovalConfirm
	}
	// 流式 idle 看门狗阈值：键缺席 = 默认；显式负值 = 填错回落默认；
	// 显式 0 原样保留（用户显式关闭护栏——读侧不得擅自复活）。
	if n.StreamIdleTimeoutMinutes != nil && *n.StreamIdleTimeoutMinutes < 0 {
		v := StreamIdleTimeoutDefault
		n.StreamIdleTimeoutMinutes = &v
	}
	return n
}

// StreamIdleTimeout 返回流式 idle 看门狗阈值（分钟）：键缺席/负值 = 默认
//（StreamIdleTimeoutDefault）；显式 0 = 关闭（原样返回 0）；显式正值原样生效。
// server 的 chat.send 现读路径（每轮一次）与测试共用这一份归一口径。
func (b Behavior) StreamIdleTimeout() int {
	if b.StreamIdleTimeoutMinutes == nil {
		return StreamIdleTimeoutDefault
	}
	if v := *b.StreamIdleTimeoutMinutes; v < 0 {
		return StreamIdleTimeoutDefault
	} else {
		return v
	}
}

// AutoTitleEnabled 返回 AI 自动命名是否开启（nil = 缺省开；读侧补默认与
// Normalized 的容错语义一致）。
func (b Behavior) AutoTitleEnabled() bool {
	return b.AutoTitle == nil || *b.AutoTitle
}

// LoadBehavior 读行为配置。文件缺失/损坏/字段非法 = 各字段默认（strict / confirm）。
func LoadBehavior(path string) Behavior {
	data, err := os.ReadFile(path)
	if err != nil {
		return Behavior{TodoPrompt: TodoPromptStrict, Approval: ApprovalConfirm}
	}
	var b Behavior
	if err := json.Unmarshal(data, &b); err != nil {
		return Behavior{TodoPrompt: TodoPromptStrict, Approval: ApprovalConfirm}
	}
	return b.Normalized()
}

// SaveBehavior 校验并原子写回（与 remote.json 同一份 atomicfile 实现）。
func SaveBehavior(path string, b Behavior) error {
	b = b.Normalized()
	data, err := json.Marshal(b)
	if err != nil {
		return fmt.Errorf("序列化行为配置失败: %w", err)
	}
	return atomicfile.Write(path, data)
}
