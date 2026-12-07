package websearch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// allowLoopbackForTest 保留空辅助以兼容下方用例结构（生产已放行本机与局域网抓取）。
func allowLoopbackForTest(t *testing.T) {
	t.Helper()
}

// TestFetchAllowsLocalAndPrivateTargets：本机与局域网地址应直接放行（方便调研拉取本地服务、Swagger 与设备 API）；
// 非 http/https 协议与缺主机名仍必须拒绝。
func TestFetchAllowsLocalAndPrivateTargets(t *testing.T) {
	allowed := []string{
		"http://localhost/admin",
		"http://127.0.0.1:7789/health",
		"http://[::1]:8080/",
		"http://10.10.5.201:8000/api.json",
		"http://172.16.3.4/",
		"http://192.168.1.1/",
		"http://printer.local/",
		"https://example.com/docs",
	}
	for _, raw := range allowed {
		if _, err := ParseFetchURL(raw); err != nil {
			t.Errorf("地址 %s 应放行，实际报错: %v", raw, err)
		}
	}
	blocked := []string{
		"file:///C:/Windows/win.ini",
		"ftp://example.com/x",
		"javascript:alert(1)",
		"http:///no-host",
		"",
	}
	for _, raw := range blocked {
		if _, err := ParseFetchURL(raw); err == nil {
			t.Errorf("非法地址 %q 必须被拒绝", raw)
		}
	}
}

func TestIsLocalOrPrivateHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"127.0.0.1", true},
		{"::1", true},
		{"10.10.5.201", true},
		{"172.16.0.1", true},
		{"192.168.1.10", true},
		{"device.local", true},
		{"8.8.8.8", false},
		{"github.com", false},
	}
	for _, c := range cases {
		if got := isLocalOrPrivateHost(c.host); got != c.want {
			t.Errorf("isLocalOrPrivateHost(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

// TestFetchReadsHTMLAsText：HTML 页面 → 正文（剥脚本样式、块级换行、解实体）。
func TestFetchReadsHTMLAsText(t *testing.T) {
	allowLoopbackForTest(t)
	page := `<html><head><title>标题 &amp; 实体</title>` +
		`<style>body{color:red}</style>` +
		`<script>var secret = "不该出现在正文里";</script></head>` +
		`<body><!-- 注释也不该出现 --><h1>大标题</h1><p>第一段</p><p>第二段 &lt;tag&gt;</p>` +
		`<noscript>无脚本提示</noscript></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), srv.URL, FetchOptions{})
	if err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	if res.Title != "标题 & 实体" {
		t.Errorf("标题 = %q，期望解实体后的 %q", res.Title, "标题 & 实体")
	}
	for _, bad := range []string{"var secret", "color:red", "注释也不该", "无脚本提示"} {
		if strings.Contains(res.Text, bad) {
			t.Errorf("正文不该含 %q（脚本/样式/注释/无脚本区必须整块丢掉）:\n%s", bad, res.Text)
		}
	}
	for _, want := range []string{"大标题", "第一段", "第二段 <tag>"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("正文缺 %q:\n%s", want, res.Text)
		}
	}
	// 块级元素必须换行：不换行整页挤成一行，模型读不出结构。
	// 断言用「不同行」而不是「恰好一个换行」——开闭标签各产生一个换行，
	// 块之间因此是一个空行（段落分隔），那是刻意的。
	if !strings.Contains(res.Text, "大标题\n\n第一段") {
		t.Errorf("块级元素之间应换行分隔:\n%q", res.Text)
	}
}

// TestFetchRejectsBinaryContentType：二进制如实报类型，不灌乱码进上下文。
func TestFetchRejectsBinaryContentType(t *testing.T) {
	allowLoopbackForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
	}))
	defer srv.Close()

	_, err := Fetch(context.Background(), srv.URL, FetchOptions{})
	if err == nil {
		t.Fatal("图片响应必须报「不支持的内容类型」，而不是把二进制灌进上下文")
	}
	if !strings.Contains(err.Error(), "image/png") {
		t.Errorf("错误消息应点明内容类型（模型据此判断这是什么）: %v", err)
	}
}

// TestFetchTruncatesText：超上限截断并置 Truncated（不注明的话模型会以为读到了全文）。
func TestFetchTruncatesText(t *testing.T) {
	allowLoopbackForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("A", 500)))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), srv.URL, FetchOptions{MaxChars: 100})
	if err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	if !res.Truncated {
		t.Error("超过 max_chars 必须置 Truncated")
	}
	if len([]rune(res.Text)) != 100 {
		t.Errorf("正文应截到 100 字符，实际 %d", len([]rune(res.Text)))
	}
}

// TestFetchFollowsRedirectAndReportsFinalURL：最终地址要如实回报。
//
// 重定向可能换了站点——模型据「最终地址」判断出处可信度，报原始地址就是骗它。
func TestFetchFollowsRedirectAndReportsFinalURL(t *testing.T) {
	allowLoopbackForTest(t)
	var dst string
	mux := http.NewServeMux()
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("落地页正文"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dst = srv.URL + "/final"
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst, http.StatusFound)
	})

	res, err := Fetch(context.Background(), srv.URL+"/start", FetchOptions{})
	if err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	if !strings.HasSuffix(res.URL, "/final") {
		t.Errorf("URL 应是重定向后的最终地址，实际 %q", res.URL)
	}
	if !strings.Contains(res.Text, "落地页正文") {
		t.Errorf("正文应来自落地页，实际 %q", res.Text)
	}
}

// TestFetchReportsHTTPError：非 2xx 如实报状态码与响应片段。
func TestFetchReportsHTTPError(t *testing.T) {
	allowLoopbackForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("no such page"))
	}))
	defer srv.Close()

	_, err := Fetch(context.Background(), srv.URL, FetchOptions{})
	if err == nil {
		t.Fatal("404 必须报错")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("错误应含状态码: %v", err)
	}
}

func TestFetchOctetStreamUTF8TextAllowedAndBinaryRejected(t *testing.T) {
	allowLoopbackForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		if r.URL.Path == "/code" {
			_, _ = w.Write([]byte("package main\nfunc main() { println(\"ok\") }\n"))
			return
		}
		_, _ = w.Write([]byte{0x00, 0x01, 0x02, 0xff, 0xfe})
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), srv.URL+"/code", FetchOptions{})
	if err != nil {
		t.Fatalf("UTF-8 octet-stream 源码文件应放行: %v", err)
	}
	if !strings.Contains(res.Text, "package main") {
		t.Errorf("应返回源码正文，实际: %q", res.Text)
	}
	if _, err := Fetch(context.Background(), srv.URL+"/bin", FetchOptions{}); err == nil {
		t.Fatal("含 NUL 字节的二进制 octet-stream 必须拒绝")
	}
}

func TestFetchPreservesPreCodeFormatting(t *testing.T) {
	allowLoopbackForTest(t)
	page := `<html><body><h1>示例</h1><pre><code>func add(a, b int) int {
    return a + b
}</code></pre><p>说明</p></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), srv.URL, FetchOptions{})
	if err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	if !strings.Contains(res.Text, "    return a + b") {
		t.Errorf("<pre> 内缩进与换行应保留，实际:\n%s", res.Text)
	}
}
