// spill.go —— 工具大输出落盘与头尾预览（对齐 DSH dsh-spill-policy）。
//
// 契约：
//   - 正文与必保元数据（退出码、状态、续读页码、子会话 id）分离；元数据永不截断。
//   - read_file 豁免落盘（自带按行分页与字节上限，避免 read → spill → read 套娃）。
//   - 超过内联预算的文本：先完整落盘到会话级 spill 目录，再按 UTF-8 字符边界取头尾
//     预览 + 落盘文件路径，模型随时可用 read_file / search 零丢失回查全文。
package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// defaultInlineRunes 常规工具正文的内联预算（32K 字符 ≈ 8K-10K tokens）。
	defaultInlineRunes = 32 * 1024
	// noisyToolInlineRunes 高噪音检索/命令工具的收紧预算（16K 字符），避免长日志与网页正文撑爆上下文。
	noisyToolInlineRunes = 16 * 1024
	// spillRetentionAge 过期落盘文件的清理窗口。
	spillRetentionAge = 7 * 24 * time.Hour
)

func inlineBudgetFor(toolName string) int {
	switch toolName {
	case "bash", "search", "ripgrep", "web_fetch", "db_query":
		return noisyToolInlineRunes
	default:
		return defaultInlineRunes
	}
}

// spillDirOf 返回会话级落盘目录（使用系统临时目录下的独立 lxcode-spills 根）。
func spillDirOf(sessionID string) string {
	sid := sanitizeSpillName(sessionID)
	if sid == "" {
		sid = "ephemeral"
	}
	return filepath.Join(os.TempDir(), "lxcode-spills", sid)
}

func sanitizeSpillName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// spillSaveText 把完整文本写入会话落盘目录，返回绝对路径。
func spillSaveText(sessionID, fileStem, fullText string) (string, error) {
	dir := spillDirOf(sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	stem := sanitizeSpillName(fileStem)
	if stem == "" {
		stem = fmt.Sprintf("out-%d", time.Now().UnixNano())
	}
	dst := filepath.Join(dir, stem+".txt")
	if err := os.WriteFile(dst, []byte(fullText), 0o644); err != nil {
		return "", err
	}
	return dst, nil
}

// headTailPreview 按字符数取头尾预览（绝不劈断 UTF-8 字符）。
func headTailPreview(text string, headRunes, tailRunes int) (string, int) {
	r := []rune(text)
	total := len(r)
	if total <= headRunes+tailRunes {
		return text, 0
	}
	omitted := total - headRunes - tailRunes
	var b strings.Builder
	if headRunes > 0 {
		b.WriteString(string(r[:headRunes]))
	}
	fmt.Fprintf(&b, "\n\n[… 已省略中间 %d 字符 …]\n\n", omitted)
	if tailRunes > 0 {
		b.WriteString(string(r[total-tailRunes:]))
	}
	return b.String(), omitted
}

// boundToolOutput 统一处理工具结果的超长落盘与必保尾注拼接。
//   - read_file 豁免落盘；
//   - bash 侧重保留尾部（25% 头 + 75% 尾，报错栈通常在末尾）；
//   - 其余工具均分头尾（50% 头 + 50% 尾）；
//   - footer 始终原样附在最末尾，绝不截断。
func boundToolOutput(sessionID, callID, toolName, body, footer string) string {
	// read_file 豁免 spill，避免 read → spill → read 套娃
	if toolName == "read_file" {
		if footer == "" {
			return body
		}
		return body + footer
	}
	budget := inlineBudgetFor(toolName)
	totalRunes := utf8.RuneCountInString(body)
	if totalRunes <= budget {
		if footer == "" {
			return body
		}
		return body + footer
	}

	headBudget := budget / 2
	tailBudget := budget - headBudget
	if toolName == "bash" {
		headBudget = budget / 4
		tailBudget = budget - headBudget
	}

	preview, omitted := headTailPreview(body, headBudget, tailBudget)
	stem := toolName + "-" + sanitizeSpillName(callID)
	notice := fmt.Sprintf("\n\n[输出过长：全文共 %d 字符，已省略中间 %d 字符]", totalRunes, omitted)
	if saved, err := spillSaveText(sessionID, stem, body); err == nil {
		notice = fmt.Sprintf(
			"\n\n[输出过长：全文共 %d 字符，已省略中间 %d 字符。完整输出已保存至: %s（可用 read_file 或 search 查阅任意片段）]",
			totalRunes, omitted, saved,
		)
	}
	return preview + notice + footer
}

// CleanOldSpills 清理超过保留期的落盘临时目录（启动/后台维护调用）。
func CleanOldSpills(maxAge time.Duration) {
	if maxAge <= 0 {
		maxAge = spillRetentionAge
	}
	root := filepath.Join(os.TempDir(), "lxcode-spills")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// truncateRunes 按字符边界安全截断文本（绝不产生非法 UTF-8 字节）。
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

// truncateUTF8Bytes 按最大字节数截断文本，向前回退到合法 UTF-8 字符边界。
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}
