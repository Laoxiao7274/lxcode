package websearch

import (
	"html"
	"regexp"
	"strings"
)

// dropTags 是「内容不是正文、整块丢掉」的元素。
//
// 不剥的后果：一页的 JS 与 CSS 常常比正文长一个量级，模型拿到的是满屏代码。
// title 也丢——它由 HTMLTitle 单独取，留在正文里会重复一次。
//
// **为什么是一个元素一条正则**：Go 的 regexp 是 RE2，**不支持反向引用**
// （`</\1>` 会 panic: invalid escape sequence）——想用一条正则匹配
// 「同名开闭标签」在 Go 里做不到，只能逐个元素写死。
// 这些都是有闭合标签的元素；void 元素（embed/img/br 等）本来就没内容，
// 交给下面的去标签正则即可。
var dropTags = []string{"script", "style", "noscript", "template", "svg", "title", "iframe", "object"}

var (
	dropRes []*regexp.Regexp

	// 块级边界 → 换行。不换行的话整页挤成一行，标题与正文分不开（模型读不出结构）。
	reHTMLBlock = regexp.MustCompile(`(?i)</?(p|div|br|li|ul|ol|dl|dt|dd|tr|td|th|table|h[1-6]|section|article|header|footer|nav|aside|blockquote|pre|hr|form|figure|figcaption)\b[^>]*>`)

	reHTMLTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	reHTMLTitle   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reHTMLPre     = regexp.MustCompile(`(?is)<pre\b[^>]*>(.*?)</pre>`)
	reHTMLComment = regexp.MustCompile(`(?s)<!--.*?-->`)
)

func init() {
	for _, tag := range dropTags {
		dropRes = append(dropRes, regexp.MustCompile(`(?is)<`+tag+`\b[^>]*>.*?</`+tag+`\s*>`))
	}
}

// HTMLTitle 取 <title> 的文本（取不到返回空）。
func HTMLTitle(page string) string {
	m := reHTMLTitle.FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return CollapseSpaces(html.UnescapeString(m[1]))
}

// HTMLToText 把整页 HTML 转成可读文本（保留 <pre> 代码块的缩进与换行结构）。
func HTMLToText(page string) string {
	s := reHTMLComment.ReplaceAllString(page, "\n")
	for _, re := range dropRes {
		s = re.ReplaceAllString(s, "\n")
	}

	// 提取并暂存 <pre> 代码块，避免后续 CollapseSpaces 破坏代码缩进和换行。
	var preBlocks []string
	s = reHTMLPre.ReplaceAllStringFunc(s, func(m string) string {
		sub := reHTMLPre.FindStringSubmatch(m)
		raw := ""
		if len(sub) > 1 {
			raw = sub[1]
		}
		raw = reHTMLTag.ReplaceAllString(raw, "")
		raw = html.UnescapeString(raw)
		raw = strings.ReplaceAll(raw, "\r\n", "\n")
		raw = strings.Trim(raw, "\n")
		idx := len(preBlocks)
		preBlocks = append(preBlocks, raw)
		return "\n\n\x00PREBLOCK_" + itoa(idx) + "\x00\n\n"
	})

	s = reHTMLBlock.ReplaceAllString(s, "\n")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)

	// 逐行折叠行内空白；连续空行压成一个（代码块占位行还原并原样保留缩进）
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "\x00PREBLOCK_") && strings.HasSuffix(trimmed, "\x00") {
			numStr := strings.TrimSuffix(strings.TrimPrefix(trimmed, "\x00PREBLOCK_"), "\x00")
			if idx, ok := atoi(numStr); ok && idx >= 0 && idx < len(preBlocks) {
				if len(out) > 0 && out[len(out)-1] != "" {
					out = append(out, "")
				}
				out = append(out, "```", preBlocks[idx], "```")
				continue
			}
		}
		l = CollapseSpaces(l)
		if l == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		out = append(out, l)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}
