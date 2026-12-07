package websearch

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// 抓取（web_fetch 工具的网络层）的限额与超时。
const (
	// FetchDefaultMaxChars 是正文返回的默认上限（字符）。
	FetchDefaultMaxChars = 20000
	// FetchMaxCharsLimit 是正文返回的硬上限——模型可以要更多，但不能无节制。
	FetchMaxCharsLimit = 80000
	// fetchMaxBodyBytes 是响应体读取上限：与搜索渠道同一个理由
	//（防一个 500MB 的页面把内存吃光），抓正文比拿 JSON 宽一些。
	fetchMaxBodyBytes = 8 << 20
	// FetchTimeout 是单次抓取的总超时。抓正文是交互路径上的调用（用户在等），
	// 比搜索渠道宽松一点（页面比 API 慢），但不能挂住整轮生成。
	FetchTimeout = 30 * time.Second
	// fetchMaxRedirects 是重定向跳数上限。
	fetchMaxRedirects = 5
	// fetchProvider 是错误分类用的来源标识（脱敏与报错都走它）。
	fetchProvider = "web_fetch"
)

// FetchOptions 是一次抓取的参数。
type FetchOptions struct {
	MaxChars int // 正文返回上限（字符）；<=0 取 FetchDefaultMaxChars
}

// FetchResult 是一次抓取的结果。
type FetchResult struct {
	URL         string // 最终地址（跟随重定向后——模型据此知道实际读的是哪一页）
	Status      int
	ContentType string
	Title       string // HTML 的 <title>；非 HTML 为空
	Text        string // 正文文本
	Truncated   bool   // 正文是否被 MaxChars 截断
	Bytes       int    // 原始响应体字节数
}

// checkFetchTarget 与 dialFetchTarget 是抓取链路的校验与建连接缝。
// Lxcode 是运行在用户本机的桌面客户端，调研经常需要直连本机 dev 服务与局域网
// 设备 API（如 127.0.0.1 / localhost / 10.x / 192.168.x），因此不再阻断本机与私有网段；
// 仅做 http/https 协议校验、重定向跳数限制与响应体大小保护。
var (
	checkFetchTarget = CheckFetchURL
	dialFetchTarget  = (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
)

// isLocalOrPrivateHost 判断目标主机是否属于本机或局域网私有地址。
// 命中时直连（不走 HTTP(S)_PROXY），避免本机代理软件拦断局域网设备接口抓取。
func isLocalOrPrivateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// fetchUserAgent 是 web_fetch 的请求标识：使用常见浏览器兼容 UA，减少公开技术文档与
// GitHub/Cloudflare 站点对非标准爬虫 UA 返回 403。
const fetchUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// fetchClient 是无代理直连抓取客户端（用于无代理环境，以及本机/局域网目标直连）。
var fetchClient = &http.Client{
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialFetchTarget(ctx, network, addr)
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          4,
	},
	CheckRedirect: checkFetchRedirect,
}

// proxyFetchClient 是配置了 HTTP(S)_PROXY 环境代理时的公网抓取客户端。
var proxyFetchClient = &http.Client{
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          4,
	},
	CheckRedirect: checkFetchRedirect,
}

func checkFetchRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= fetchMaxRedirects {
		return fmt.Errorf("重定向超过 %d 次", fetchMaxRedirects)
	}
	return checkFetchTarget(req.URL)
}

// CheckFetchURL 校验抓取地址的基本合法性：只允许 http/https 且必须带主机名。
// 放行本机与局域网地址，便于调研工具直接读取本地服务与内网设备 Swagger/API。
func CheckFetchURL(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("地址为空")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("只支持 http/https 地址，实际 %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("地址缺少主机名")
	}
	return nil
}

// ParseFetchURL 解析并校验用户给的地址（严格版，守卫不可替换）。
func ParseFetchURL(raw string) (*url.URL, error) {
	return parseFetchURL(raw, CheckFetchURL)
}

// parseFetchURL 是 ParseFetchURL 的实现，校验函数由调用方给——
// 生产传 CheckFetchURL，测试传放行版（见上面的接缝说明）。
func parseFetchURL(raw string, check func(*url.URL) error) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("url 不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("地址解析失败: %w", err)
	}
	if err := check(u); err != nil {
		return nil, err
	}
	return u, nil
}

// Fetch 抓取一个 URL 并返回正文文本。
//
// 只处理 HTML 与文本：二进制（图片/PDF/压缩包）如实报「不支持的内容类型」
// 而不是把乱码灌进上下文——模型对着一屏 `\x89PNG` 什么也做不了。
func Fetch(ctx context.Context, rawURL string, opts FetchOptions) (FetchResult, error) {
	u, err := parseFetchURL(rawURL, checkFetchTarget)
	if err != nil {
		return FetchResult{}, NewProviderError(fetchProvider, KindConfig, 0, err.Error(), "", err)
	}
	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = FetchDefaultMaxChars
	}
	if maxChars > FetchMaxCharsLimit {
		maxChars = FetchMaxCharsLimit
	}

	reqCtx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, NewProviderError(fetchProvider, KindConfig, 0, err.Error(), "", err)
	}
	req.Header.Set("User-Agent", fetchUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/markdown,text/plain,application/json;q=0.9,*/*;q=0.5")

	client := fetchClient
	if !isLocalOrPrivateHost(u.Hostname()) {
		if proxyURL, err := http.ProxyFromEnvironment(req); err == nil && proxyURL != nil {
			client = proxyFetchClient
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		// 分类用**调用方**的 ctx（与 requestJSON 同款纪律）：我们自己的超时
		// 不该被误判成用户取消。
		return FetchResult{}, NewProviderError(fetchProvider, ClassifyTransport(ctx, err), 0, err.Error(), "", err)
	}
	defer resp.Body.Close()

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	// 2xx 时先检 MIME 再读正文，避免下载 8MB 二进制/图片/PDF 后才拒绝。
	// application/octet-stream 允许继续做前 8KB UTF-8 嗅探（GitHub raw 等源码接口常报此类型）。
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && ct != "" && !isHTMLType(ct) && !isTextType(ct) && !isOctetStream(ct) {
		out := FetchResult{
			URL:         resp.Request.URL.String(),
			Status:      resp.StatusCode,
			ContentType: ct,
		}
		return out, NewProviderError(fetchProvider, KindUnsupported, resp.StatusCode,
			fmt.Sprintf("不支持的内容类型 %s（只处理 HTML 与文本）", ct), "", nil)
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBodyBytes))
	if readErr != nil {
		return FetchResult{}, NewProviderError(fetchProvider, KindInvalidResponse,
			resp.StatusCode, "读取响应失败: "+readErr.Error(), "", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FetchResult{}, NewProviderError(fetchProvider, ClassifyStatus(resp.StatusCode),
			resp.StatusCode, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, truncateForError(body)), "", nil)
	}

	out := FetchResult{
		URL:         resp.Request.URL.String(),
		Status:      resp.StatusCode,
		ContentType: ct,
		Bytes:       len(body),
	}
	switch {
	case isHTMLType(ct):
		page := string(body)
		out.Title = HTMLTitle(page)
		out.Text = HTMLToText(page)
	case ct == "" || isTextType(ct):
		out.Text = string(body)
	case isOctetStream(ct) && looksLikeUTF8Text(body):
		out.Text = string(body)
	default:
		// 二进制如实报类型（带 Content-Type 便于模型判断这是什么）。
		return out, NewProviderError(fetchProvider, KindUnsupported, resp.StatusCode,
			fmt.Sprintf("不支持的内容类型 %s（只处理 HTML 与文本）", ct), "", nil)
	}
	if r := []rune(out.Text); len(r) > maxChars {
		out.Text = string(r[:maxChars])
		out.Truncated = true
	}
	return out, nil
}

// isHTMLType 报告 Content-Type 是否是 HTML（含 xhtml）。
func isHTMLType(ct string) bool {
	return strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml")
}

// isTextType 报告 Content-Type 是否是可直接展示的文本。
//
// 刻意**不含** xml/csv 之外的二进制形态；application/json 收进来是因为
// 抓 API 端点看原始响应是常见用法（模型自己会解析）。
func isTextType(ct string) bool {
	for _, p := range []string{"text/", "application/json", "application/xml", "application/javascript", "application/yaml", "application/x-yaml", "application/toml"} {
		if strings.Contains(ct, p) {
			return true
		}
	}
	return false
}

func isOctetStream(ct string) bool {
	return strings.Contains(ct, "application/octet-stream")
}

// looksLikeUTF8Text 对 application/octet-stream 做前 8KB 嗅探：无 NUL 字节且合法 UTF-8
// 视为纯文本/源码文件（如 raw.githubusercontent.com），真二进制立即拒绝。
func looksLikeUTF8Text(body []byte) bool {
	if len(body) == 0 {
		return true
	}
	sample := body
	if len(sample) > 8192 {
		sample = sample[:8192]
		// 避免把 UTF-8 多字节字符切半
		for len(sample) > 0 && !utf8.RuneStart(sample[len(sample)-1]) {
			sample = sample[:len(sample)-1]
		}
		if len(sample) > 0 && !utf8.Valid(sample) {
			sample = sample[:len(sample)-1]
		}
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	return utf8.Valid(sample)
}
