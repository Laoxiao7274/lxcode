package tools

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/websearch"
)

// webFetchCall 构造一次 web_fetch 调用（坏 JSON 也允许，用来测修复路径）。
func webFetchCall(args string) llm.ToolCall {
	var c llm.ToolCall
	c.Function.Name = WebFetchToolName
	c.Function.Arguments = args
	return c
}

func TestWebFetchToolIsLowRiskReadOnly(t *testing.T) {
	r := New()
	d, ok := r.Get(WebFetchToolName)
	if !ok {
		t.Fatalf("应注册 %s 工具", WebFetchToolName)
	}
	// 抓取是只读操作：strict 只读模式下必须可用——标成变更类会让
	// 「只读模式」连读文档都做不到（与 web_search 同款判定）。
	if d.Risk != RiskLow {
		t.Errorf("%s 应为低危（自动执行），实际 %v", WebFetchToolName, d.Risk)
	}
	if d.Mutates {
		t.Errorf("%s 不该标记为变更外部世界", WebFetchToolName)
	}
	if r.IsMutating(WebFetchToolName) {
		t.Error("strict 只读模式不该拒绝 web_fetch")
	}
	if r.Confirm(context.Background(), webFetchCall(`{"url":"https://example.com"}`)) != "" {
		t.Error("web_fetch 不该需要人工确认")
	}
}

// TestWebFetchAllowsLocalAndBlocksNonHTTP：放行本机与局域网 http/https 目标
// （本地调试服务、内网 API），同时拒绝非 http(s) 协议。
func TestWebFetchAllowsLocalAndBlocksNonHTTP(t *testing.T) {
	r := New()
	for _, raw := range []string{
		`{"url":"file:///C:/Windows/win.ini"}`,
		`{"url":"ftp://example.com/a"}`,
		`{"url":"javascript:alert(1)"}`,
	} {
		out := r.Execute(context.Background(), webFetchCall(raw))
		if !strings.Contains(out, "只支持") {
			t.Errorf("非 http(s) 地址 %s 必须在工具层被拒绝，实际: %s", raw, out)
		}
	}
	for _, u := range []string{
		"http://127.0.0.1:7789/rpc",
		"http://localhost/admin",
		"http://192.168.1.1/api/v1/status",
	} {
		parsed, err := url.Parse(u)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", u, err)
		}
		if err := websearch.CheckFetchURL(parsed); err != nil {
			t.Errorf("内网/本机 http 地址 %s 应被放行，实际报错: %v", u, err)
		}
	}
}

func TestWebFetchRejectsEmptyURL(t *testing.T) {
	r := New()
	out := r.Execute(context.Background(), webFetchCall(`{"url":"   "}`))
	if !strings.Contains(out, "url 不能为空") {
		t.Errorf("空 url 应被拒绝，实际: %s", out)
	}
}

// 坏 JSON 走既有的一次保守修复；修不动则自解释报错（不能静默返回空串）。
func TestWebFetchBadJSONArgs(t *testing.T) {
	r := New()
	out := r.Execute(context.Background(), webFetchCall(`{"url": }`))
	if out == "" {
		t.Error("坏参数应给出结果（修复或报错），不能是空串")
	}
}

// TestFormatFetchResultRendersContext：三件必须显式告知的事。
//
// 1. 最终地址（重定向可能换站点，出处影响可信度）；
// 2. 正文为空 vs 抓取失败（两种结论，处置不同）；
// 3. 被截断（不注明的话模型以为读到了全文，据此下结论）。
func TestFormatFetchResultRendersContext(t *testing.T) {
	full := formatFetchResult(websearch.FetchResult{
		URL: "https://example.com/a", Title: "标题", ContentType: "text/html", Text: "正文内容",
	})
	for _, want := range []string{"https://example.com/a", "标题", "正文内容"} {
		if !strings.Contains(full, want) {
			t.Errorf("结果应含 %q:\n%s", want, full)
		}
	}

	truncated := formatFetchResult(websearch.FetchResult{
		URL: "https://example.com/a", Text: "正文", Truncated: true,
	})
	if !strings.Contains(truncated, "已截断") || !strings.Contains(truncated, "max_chars") {
		t.Errorf("被截断必须注明并指出怎么要更多（否则模型以为读到了全文）:\n%s", truncated)
	}

	empty := formatFetchResult(websearch.FetchResult{
		URL: "https://example.com/spa", ContentType: "text/html", Text: "   ",
	})
	if !strings.Contains(empty, "没有提取出正文") {
		t.Errorf("抓到页面但没正文要如实说明（模型该换来源）:\n%s", empty)
	}
}
