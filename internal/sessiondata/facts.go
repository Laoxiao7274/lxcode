package sessiondata

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SessionFact 是挂在顶层 owner 会话上的共享事实账本条目。
// 父会话（main）与全部子会话（researcher/coder/tester 等）共用同一份账本：
//   - 调研证实的关键枚举、字段语义、路径、接口契约写入账本后，主 Agent、后续 coder/tester
//     以及上下文压缩之后的新轮次都能直接看到，不再靠层层口头转述丢真；
//   - 未证实或待确认的阻断项可标 verified=false，提醒后续角色必须先实证再动手。
type SessionFact struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Source    string `json:"source,omitempty"`
	Verified  bool   `json:"verified"`
	UpdatedBy string `json:"updated_by,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

const (
	// MaxSessionFacts 单会话事实账本条数上限，防无节制膨胀拖累上下文。
	MaxSessionFacts = 50
	// maxFormattedFactsRunes 注入提示词时的字符上限。
	maxFormattedFactsRunes = 6000
)

// FormatSessionFacts 把事实账本渲染为紧凑可读的 Markdown 列表；空切片返回空串。
func FormatSessionFacts(facts []SessionFact) string {
	if len(facts) == 0 {
		return ""
	}
	var b strings.Builder
	for i, f := range facts {
		tag := "[已实证]"
		if !f.Verified {
			tag = "[未证实/待核实]"
		}
		line := fmt.Sprintf("- %s %s: %s", tag, strings.TrimSpace(f.Key), strings.TrimSpace(f.Value))
		if src := strings.TrimSpace(f.Source); src != "" {
			line += "（来源: " + src + "）"
		}
		if b.Len() > 0 && utf8.RuneCountInString(b.String())+utf8.RuneCountInString(line)+1 > maxFormattedFactsRunes {
			fmt.Fprintf(&b, "\n...（其余 %d 条已截断，可用 session_fact(action=\"list\") 查看完整账本）", len(facts)-i)
			break
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}
