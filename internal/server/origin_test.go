// origin_test.go —— WS 升级的 Origin 校验门（checkOriginLoopback）。
//
// 威胁模型：WebSocket 不受 CORS 约束——用户浏览器里任意网页都能
// new WebSocket("ws://127.0.0.1:7789/rpc") 连上本机后端，经 hello → chat.send
// → 自批确认门驱动 agent 本机执行任意 bash。门规则：空 Origin 放行（CLI/壳
// sidecar/安卓等非浏览器客户端不发 Origin），非空 Origin 仅回环 host 放行
// （本机浏览器页面合法），其余 403（gorilla/websocket 的 CheckOrigin=false
// 默认拒绝路径）。远程访问 token 门叠加其上（remote_test.go 钉住）。
package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/protocol"
)

// originTestServer 起一个服务 Handler() 的测试端点，返回升级 URL（带 /rpc）。
func originTestServer(t *testing.T, srv *Server) string {
	t.Helper()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return "ws" + strings.TrimPrefix(ts.URL, "http") + protocol.Path
}

// dialWithOrigin 带指定 Origin 头直连升级：成功返回连接（调用方经 t.Cleanup
// 关闭），失败返回 HTTP 响应。origin 为空 = 不带 Origin 头。
func dialWithOrigin(t *testing.T, addr, origin string) (*websocket.Conn, *http.Response) {
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	conn, resp, err := websocket.DefaultDialer.Dial(addr, header)
	if err != nil {
		if resp == nil {
			t.Fatalf("升级失败且无 HTTP 响应: %v", err)
		}
		return nil, resp
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, nil
}

func TestOriginGate(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	addr := originTestServer(t, srv)

	cases := []struct {
		name   string
		origin string
		allow  bool
	}{
		{"空 Origin（非浏览器客户端）放行", "", true},
		{"壳产线 app://lxcode 放行", "app://lxcode", true},
		{"壳产线 app:// 大小写放行", "app://LXCODE", true},
		{"其他 app:// 拒绝", "app://evil.example.com", false},
		{"回环 IP 带端口", "http://127.0.0.1:5190", true},
		{"localhost 带端口", "http://localhost:5190", true},
		{"回环 IPv6", "http://[::1]:5190", true},
		{"回环任意端口变体", "http://127.0.0.1:8080", true},
		{"大小写 host", "http://LOCALHOST:5190", true},
		{"外部网站拒绝", "https://evil.example.com", false},
		{"外部 IP 拒绝", "http://192.168.1.5:3000", false},
		{"app:// 特权 scheme 解析失败 fail-closed", "http://app://lxcode", false},
		{"纯垃圾 Origin fail-closed", "not-a-url", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, resp := dialWithOrigin(t, addr, c.origin)
			if conn == nil {
				if c.allow {
					t.Fatalf("Origin %q 应放行，实际 HTTP %d", c.origin, resp.StatusCode)
				}
				if resp.StatusCode != http.StatusForbidden {
					t.Fatalf("外部 Origin 应 403，实际 %d", resp.StatusCode)
				}
				return
			}
			if !c.allow {
				t.Fatalf("Origin %q 应拒绝，实际升级成功", c.origin)
			}
		})
	}
}

// TestOriginGateRemoteTokenStacks：远程开启时 Origin 门与 token 门叠加——
// 回环 Origin + 正确 token 放行；回环 Origin 无 token 仍 401（Origin 门放行
// 不代表绕过 token 门）。
func TestOriginGateRemoteTokenStacks(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	path := attachRemote(t, srv)
	writeRemote(t, path, config.RemoteAccess{Enabled: true, Token: "tok-abc"})
	addr := originTestServer(t, srv)

	// 回环 Origin + 正确 token：两层门都过
	if conn, resp := dialWithOrigin(t, addr+"?token=tok-abc", "http://127.0.0.1:5190"); conn == nil {
		t.Fatalf("回环 Origin + 正确 token 应放行: HTTP %d", resp.StatusCode)
	}
	// 回环 Origin 但无 token：token 门拒绝（Origin 门放行不是通行证）
	if conn, resp := dialWithOrigin(t, addr, "http://127.0.0.1:5190"); conn != nil {
		t.Fatal("远程开启后回环 Origin 无 token 仍必须 401")
	} else if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401，实际 %d", resp.StatusCode)
	}
}
