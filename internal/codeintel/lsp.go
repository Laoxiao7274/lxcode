package codeintel

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LSPManager 管理按 (workDir, language) 懒启动的本地 LSP 服务器（gopls / tsserver / pyright / rust-analyzer），
// 并在空闲 10 分钟或进程退出时自动清理，零后台常驻开销。
type LSPManager struct {
	mu      sync.Mutex
	clients map[string]*lspClient
	closed  bool
}

// NewLSPManager 创建进程级 LSP 管理器。
func NewLSPManager() *LSPManager {
	return &LSPManager{
		clients: make(map[string]*lspClient),
	}
}

// Close 关闭全部已启动的 LSP 子进程。
func (m *LSPManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	list := make([]*lspClient, 0, len(m.clients))
	for _, c := range m.clients {
		list = append(list, c)
	}
	m.clients = nil
	m.mu.Unlock()
	for _, c := range list {
		c.close()
	}
}

type lspServerSpec struct {
	lang        string
	bin         string
	args        []string
	installHint string
}

func serverSpecForFile(path string) (lspServerSpec, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return lspServerSpec{lang: "go", bin: "gopls", args: []string{"serve"}, installHint: "go install golang.org/x/tools/gopls@latest"}, true
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return lspServerSpec{lang: "typescript", bin: "typescript-language-server", args: []string{"--stdio"}, installHint: "npm i -g typescript-language-server typescript"}, true
	case ".py":
		return lspServerSpec{lang: "python", bin: "pyright-langserver", args: []string{"--stdio"}, installHint: "npm i -g pyright"}, true
	case ".rs":
		return lspServerSpec{lang: "rust", bin: "rust-analyzer", args: nil, installHint: "rustup component add rust-analyzer"}, true
	default:
		return lspServerSpec{}, false
	}
}

func (m *LSPManager) getOrStart(ctx context.Context, workDir, absFile string, warmOnly bool) (*lspClient, error) {
	spec, ok := serverSpecForFile(absFile)
	if !ok {
		return nil, fmt.Errorf("暂不支持文件类型 %s 的 LSP 查询（当前支持 .go/.ts/.tsx/.js/.jsx/.py/.rs）", filepath.Ext(absFile))
	}
	key := filepath.Clean(workDir) + "::" + spec.lang

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, fmt.Errorf("LSP 管理器已关闭")
	}
	if c, exists := m.clients[key]; exists && !c.isDead() {
		c.touch()
		m.mu.Unlock()
		return c, nil
	}
	if warmOnly {
		m.mu.Unlock()
		return nil, nil
	}
	m.mu.Unlock()

	binPath, err := exec.LookPath(spec.bin)
	if err != nil {
		return nil, fmt.Errorf("未检测到本地 %s 语言服务器（安装建议：%s）；可改用 repo_map 或 ripgrep", spec.bin, spec.installHint)
	}

	c, err := startLSPClient(ctx, workDir, spec.lang, binPath, spec.args)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		c.close()
		return nil, fmt.Errorf("LSP 管理器已关闭")
	}
	if prev, exists := m.clients[key]; exists && !prev.isDead() {
		m.mu.Unlock()
		c.close()
		return prev, nil
	}
	m.clients[key] = c
	m.mu.Unlock()
	return c, nil
}

// Query 执行一次结构化 LSP 查询：definition / references / hover / symbols / workspace_symbols / diagnostics。
func (m *LSPManager) Query(ctx context.Context, workDir, action, filePath string, line, col int, query string) (string, error) {
	if m == nil {
		return "", fmt.Errorf("LSP 服务未初始化")
	}
	absFile := filePath
	if absFile != "" && !filepath.IsAbs(absFile) && workDir != "" {
		absFile = filepath.Join(workDir, absFile)
	}
	if absFile != "" {
		absFile = filepath.Clean(absFile)
	}
	if action == "workspace_symbols" && absFile == "" {
		// 默认探测工作区语言
		absFile = probePrimaryFile(workDir)
	}
	if absFile == "" {
		return "", fmt.Errorf("请提供 file 路径以确定语言服务器")
	}

	qctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	c, err := m.getOrStart(qctx, workDir, absFile, false)
	if err != nil {
		return "", err
	}
	uri := pathToFileURI(absFile)
	if err := c.syncDocument(absFile, uri); err != nil {
		return "", err
	}

	// LSP 行列均从 0 开始；工具入参从 1 开始
	l0 := line - 1
	if l0 < 0 {
		l0 = 0
	}
	c0 := col - 1
	if c0 < 0 {
		c0 = 0
	}

	switch action {
	case "definition":
		raw, err := c.call(qctx, "textDocument/definition", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": l0, "character": c0},
		})
		if err != nil {
			return "", err
		}
		return formatLocations(workDir, "定义位置", raw), nil

	case "references":
		raw, err := c.call(qctx, "textDocument/references", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": l0, "character": c0},
			"context":      map[string]any{"includeDeclaration": true},
		})
		if err != nil {
			return "", err
		}
		return formatLocations(workDir, "引用位置", raw), nil

	case "hover":
		raw, err := c.call(qctx, "textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": l0, "character": c0},
		})
		if err != nil {
			return "", err
		}
		return formatHover(raw), nil

	case "symbols":
		raw, err := c.call(qctx, "textDocument/documentSymbol", map[string]any{
			"textDocument": map[string]any{"uri": uri},
		})
		if err != nil {
			return "", err
		}
		return formatSymbols(raw), nil

	case "workspace_symbols":
		raw, err := c.call(qctx, "workspace/symbol", map[string]any{"query": query})
		if err != nil {
			return "", err
		}
		return formatWorkspaceSymbols(workDir, raw), nil

	case "diagnostics":
		diags := c.waitDiagnostics(qctx, uri, 800*time.Millisecond)
		if len(diags) == 0 {
			return fmt.Sprintf("LSP 诊断通过：%s 无错误或警告。", relPath(workDir, absFile)), nil
		}
		return formatDiagnostics(workDir, absFile, diags), nil

	default:
		return "", fmt.Errorf("未知 action %q（支持: definition / references / hover / symbols / workspace_symbols / diagnostics）", action)
	}
}

// WarmDiagnostics 用于 PostEdit 钩子：仅当对应语言服务器已暖机启动时同步文件并等待 <=400ms 拉取即时编译诊断；
// 未暖机时零耗时返回空串，绝不拖慢普通编辑。
func (m *LSPManager) WarmDiagnostics(ctx context.Context, workDir, absFile string) string {
	if m == nil || workDir == "" || absFile == "" {
		return ""
	}
	c, err := m.getOrStart(ctx, workDir, absFile, true)
	if err != nil || c == nil {
		return ""
	}
	uri := pathToFileURI(absFile)
	if err := c.syncDocument(absFile, uri); err != nil {
		return ""
	}
	diags := c.waitDiagnostics(ctx, uri, 400*time.Millisecond)
	var errs []lspDiag
	for _, d := range diags {
		if d.Severity == 1 { // 仅向模型自动回传 Error（避免噪音 warning 干扰编辑）
			errs = append(errs, d)
		}
	}
	if len(errs) == 0 {
		return ""
	}
	return "[LSP 实时诊断]\n" + formatDiagnostics(workDir, absFile, errs)
}

// ---------- LSP JSON-RPC 2.0 底层传输 ----------

type lspDiag struct {
	Range struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
	Severity int    `json:"severity"` // 1=Error, 2=Warning, 3=Info, 4=Hint
	Source   string `json:"source"`
	Message  string `json:"message"`
}

type lspClient struct {
	workDir string
	lang    string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	nextID atomic.Int64
	dead   atomic.Bool

	mu       sync.Mutex
	pending  map[int64]chan rpcResp
	docVer   map[string]int
	diags    map[string][]lspDiag
	diagSeq  map[string]int
	diagCond *sync.Cond
	lastUsed time.Time
}

type rpcResp struct {
	result json.RawMessage
	err    error
}

func startLSPClient(ctx context.Context, workDir, lang, binPath string, args []string) (*lspClient, error) {
	cmd := exec.Command(binPath, args...)
	cmd.Dir = workDir
	hideProcWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 %s 失败: %w", binPath, err)
	}

	c := &lspClient{
		workDir:  workDir,
		lang:     lang,
		cmd:      cmd,
		stdin:    stdin,
		pending:  make(map[int64]chan rpcResp),
		docVer:   make(map[string]int),
		diags:    make(map[string][]lspDiag),
		diagSeq:  make(map[string]int),
		lastUsed: time.Now(),
	}
	c.diagCond = sync.NewCond(&c.mu)

	go c.readLoop(stdout)

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rootURI := pathToFileURI(workDir)
	initParams := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   rootURI,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]any{},
				"definition":         map[string]any{},
				"references":         map[string]any{},
				"hover":              map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"documentSymbol":     map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
	}
	if lang == "go" {
		// 跳过混合语言单仓中的巨型前端/构建目录，避免 gopls 冷启动遍历 node_modules 耗时数十秒。
		initParams["initializationOptions"] = map[string]any{
			"directoryFilters": []string{
				"-**/node_modules",
				"-**/.git",
				"-**/dist",
				"-**/build",
				"-**/release",
				"-**/.gradle",
				"-**/win-unpacked",
				"-**/target",
			},
		}
	}
	_, err = c.call(initCtx, "initialize", initParams)
	if err != nil {
		c.close()
		return nil, fmt.Errorf("LSP initialize 失败: %w", err)
	}
	_ = c.notify("initialized", map[string]any{})
	return c, nil
}

func (c *lspClient) touch() {
	c.mu.Lock()
	c.lastUsed = time.Now()
	c.mu.Unlock()
}

func (c *lspClient) isDead() bool { return c.dead.Load() }

func (c *lspClient) close() {
	if !c.dead.CompareAndSwap(false, true) {
		return
	}
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_, _ = c.cmd.Process.Wait()
	c.mu.Lock()
	for id, ch := range c.pending {
		ch <- rpcResp{err: fmt.Errorf("LSP 连接已关闭")}
		delete(c.pending, id)
	}
	c.diagCond.Broadcast()
	c.mu.Unlock()
}

func (c *lspClient) sendFrame(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := io.WriteString(c.stdin, header); err != nil {
		return err
	}
	_, err = c.stdin.Write(body)
	return err
}

func (c *lspClient) notify(method string, params any) error {
	return c.sendFrame(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *lspClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c.dead.Load() {
		return nil, fmt.Errorf("LSP 进程已退出")
	}
	id := c.nextID.Add(1)
	ch := make(chan rpcResp, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.sendFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}

	select {
	case resp := <-ch:
		return resp.result, resp.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *lspClient) readLoop(stdout io.Reader) {
	defer c.close()
	br := bufio.NewReaderSize(stdout, 32*1024)
	for {
		contentLen := -1
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				v := strings.TrimSpace(line[len("content-length:"):])
				if n, nerr := strconv.Atoi(v); nerr == nil {
					contentLen = n
				}
			}
		}
		if contentLen <= 0 || contentLen > 16<<20 {
			continue
		}
		buf := make([]byte, contentLen)
		if _, err := io.ReadFull(br, buf); err != nil {
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(buf, &msg); err != nil {
			continue
		}
		hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
		// 1. 响应客户端发起的请求
		if hasID && msg.Method == "" {
			var numID int64
			if json.Unmarshal(msg.ID, &numID) == nil {
				c.mu.Lock()
				ch := c.pending[numID]
				delete(c.pending, numID)
				c.mu.Unlock()
				if ch != nil {
					if msg.Error != nil {
						ch <- rpcResp{err: fmt.Errorf("LSP error %d: %s", msg.Error.Code, msg.Error.Message)}
					} else {
						ch <- rpcResp{result: msg.Result}
					}
				}
			}
			continue
		}
		// 2. 服务端反向发起的请求（如 gopls 的 workspace/configuration、client/registerCapability）：
		//    必须回包，否则 gopls 等服务器会阻塞等待响应直至超时。
		if hasID && msg.Method != "" {
			var reply any
			if msg.Method == "workspace/configuration" {
				var p struct {
					Items []json.RawMessage `json:"items"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				reply = make([]any, len(p.Items))
			}
			_ = c.sendFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  reply,
			})
			continue
		}
		// 3. 服务端通知（如实时诊断）
		if msg.Method == "textDocument/publishDiagnostics" {
			var p struct {
				URI         string    `json:"uri"`
				Diagnostics []lspDiag `json:"diagnostics"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && p.URI != "" {
				norm := normalizeURIKey(p.URI)
				c.mu.Lock()
				c.diags[norm] = p.Diagnostics
				c.diagSeq[norm]++
				c.diagCond.Broadcast()
				c.mu.Unlock()
			}
		}
	}
}

func (c *lspClient) syncDocument(absFile, uri string) error {
	raw, err := os.ReadFile(absFile)
	if err != nil {
		return err
	}
	norm := normalizeURIKey(uri)
	c.mu.Lock()
	ver := c.docVer[norm] + 1
	c.docVer[norm] = ver
	c.mu.Unlock()

	if ver == 1 {
		return c.notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": c.lang,
				"version":    ver,
				"text":       string(raw),
			},
		})
	}
	return c.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": ver},
		"contentChanges": []map[string]any{{"text": string(raw)}},
	})
}

func (c *lspClient) waitDiagnostics(ctx context.Context, uri string, wait time.Duration) []lspDiag {
	norm := normalizeURIKey(uri)
	c.mu.Lock()
	startSeq := c.diagSeq[norm]
	c.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.mu.Lock()
		defer c.mu.Unlock()
		for !c.dead.Load() && c.diagSeq[norm] == startSeq {
			c.diagCond.Wait()
		}
	}()

	select {
	case <-done:
	case <-timer.C:
		c.mu.Lock()
		c.diagCond.Broadcast()
		c.mu.Unlock()
	case <-ctx.Done():
		c.mu.Lock()
		c.diagCond.Broadcast()
		c.mu.Unlock()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]lspDiag(nil), c.diags[norm]...)
}

// ---------- URI 与输出格式化 ----------

func pathToFileURI(absPath string) string {
	sl := filepath.ToSlash(filepath.Clean(absPath))
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(sl, "/") {
			sl = "/" + sl
		}
	}
	u := url.URL{Scheme: "file", Path: sl}
	return u.String()
}

func fileURIToPath(rawURI string) string {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "file" {
		return rawURI
	}
	p := u.Path
	if runtime.GOOS == "windows" && strings.HasPrefix(p, "/") && len(p) >= 3 && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func normalizeURIKey(u string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(u)
	}
	return u
}

func relPath(workDir, abs string) string {
	if workDir != "" {
		if r, err := filepath.Rel(workDir, abs); err == nil && !strings.HasPrefix(r, "..") {
			return filepath.ToSlash(r)
		}
	}
	return filepath.ToSlash(abs)
}

func probePrimaryFile(workDir string) string {
	if workDir == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(workDir, "go.mod")); err == nil {
		return filepath.Join(workDir, "main.go")
	}
	if _, err := os.Stat(filepath.Join(workDir, "tsconfig.json")); err == nil {
		return filepath.Join(workDir, "index.ts")
	}
	if _, err := os.Stat(filepath.Join(workDir, "Cargo.toml")); err == nil {
		return filepath.Join(workDir, "src", "main.rs")
	}
	return ""
}

type lspLocation struct {
	URI   string `json:"uri"`
	Range struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
}

func formatLocations(workDir, label string, raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return label + "：未找到匹配结果。"
	}
	var locs []lspLocation
	if err := json.Unmarshal(raw, &locs); err != nil {
		var single lspLocation
		if json.Unmarshal(raw, &single) == nil && single.URI != "" {
			locs = []lspLocation{single}
		}
	}
	if len(locs) == 0 {
		return label + "：未找到匹配结果。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s（共 %d 处）：\n", label, len(locs))
	limit := 50
	if len(locs) < limit {
		limit = len(locs)
	}
	for i := 0; i < limit; i++ {
		l := locs[i]
		p := relPath(workDir, fileURIToPath(l.URI))
		fmt.Fprintf(&b, "- %s:%d:%d\n", p, l.Range.Start.Line+1, l.Range.Start.Character+1)
	}
	if len(locs) > limit {
		fmt.Fprintf(&b, "… 另有 %d 处引用未展开", len(locs)-limit)
	}
	return strings.TrimSpace(b.String())
}

func formatHover(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "（该位置无悬浮类型/文档信息）"
	}
	var h struct {
		Contents json.RawMessage `json:"contents"`
	}
	if err := json.Unmarshal(raw, &h); err != nil || len(h.Contents) == 0 {
		return string(raw)
	}
	var mc struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(h.Contents, &mc) == nil && mc.Value != "" {
		return strings.TrimSpace(mc.Value)
	}
	var s string
	if json.Unmarshal(h.Contents, &s) == nil && s != "" {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(h.Contents))
}

func formatSymbols(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "（该文件无符号信息）"
	}
	type docSym struct {
		Name     string   `json:"name"`
		Detail   string   `json:"detail"`
		Kind     int      `json:"kind"`
		Range    struct {
			Start struct{ Line int `json:"line"` } `json:"start"`
		} `json:"range"`
		Children []docSym `json:"children"`
	}
	var syms []docSym
	if err := json.Unmarshal(raw, &syms); err != nil || len(syms) == 0 {
		return "（该文件无符号信息）"
	}
	var b strings.Builder
	var walk func(list []docSym, depth int)
	count := 0
	walk = func(list []docSym, depth int) {
		for _, s := range list {
			if count >= 120 {
				return
			}
			count++
			indent := strings.Repeat("  ", depth)
			fmt.Fprintf(&b, "%sL%d: %s", indent, s.Range.Start.Line+1, s.Name)
			if s.Detail != "" {
				fmt.Fprintf(&b, " (%s)", clipSig(s.Detail))
			}
			b.WriteByte('\n')
			if len(s.Children) > 0 {
				walk(s.Children, depth+1)
			}
		}
	}
	walk(syms, 0)
	return strings.TrimSpace(b.String())
}

func formatWorkspaceSymbols(workDir string, raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "未找到匹配的工作区符号。"
	}
	var syms []struct {
		Name     string      `json:"name"`
		Location lspLocation `json:"location"`
	}
	if err := json.Unmarshal(raw, &syms); err != nil || len(syms) == 0 {
		return "未找到匹配的工作区符号。"
	}
	var b strings.Builder
	limit := 40
	if len(syms) < limit {
		limit = len(syms)
	}
	for i := 0; i < limit; i++ {
		s := syms[i]
		p := relPath(workDir, fileURIToPath(s.Location.URI))
		fmt.Fprintf(&b, "- %s → %s:%d\n", s.Name, p, s.Location.Range.Start.Line+1)
	}
	return strings.TrimSpace(b.String())
}

func formatDiagnostics(workDir, absFile string, diags []lspDiag) string {
	var b strings.Builder
	rel := relPath(workDir, absFile)
	limit := 20
	if len(diags) < limit {
		limit = len(diags)
	}
	for i := 0; i < limit; i++ {
		d := diags[i]
		lvl := "info"
		switch d.Severity {
		case 1:
			lvl = "error"
		case 2:
			lvl = "warn"
		}
		fmt.Fprintf(&b, "- [%s] %s:%d:%d %s\n", lvl, rel, d.Range.Start.Line+1, d.Range.Start.Character+1, d.Message)
	}
	if len(diags) > limit {
		fmt.Fprintf(&b, "… 另有 %d 条诊断", len(diags)-limit)
	}
	return strings.TrimSpace(b.String())
}
