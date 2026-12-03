// remote.go —— 远程访问的门（token 校验）与本地管理端点。
//
// 门：remote.json Enabled 时，**所有** /rpc 升级都必须携带匹配 token
// （查询参数 token= 或 Authorization: Bearer）——含本机回环：公网隧道最终
// 从 frpc 所在机器的回环进来，回环豁免等于门是假的。
// 管理端点：/remote-access 仅限**回环**访问（壳在本机，读 token / 开关 /
// 轮换都走它）；远程侧永远拿不到管理权。
package server

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strings"

	"github.com/moyunteng/lxcode/internal/config"
)

// AttachRemoteAccess 装配 remote.json 路径（不装配 = 门不存在，行为与旧版一致）。
func (s *Server) AttachRemoteAccess(path string) {
	s.remoteMu.Lock()
	s.remotePath = path
	s.remoteMu.Unlock()
}

// checkRemoteToken 升级前的凭证校验。返回 error = 拒绝（HTTP 401）。
//
// remote.json 每次升级现读（连接不频繁，文件很小）——开关与轮换即时生效，
// 不需要热加载机制。
func (s *Server) checkRemoteToken(r *http.Request) error {
	ra := s.remoteConfig()
	if !ra.Enabled {
		return nil
	}
	token := r.URL.Query().Get("token")
	if token == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimPrefix(auth, "Bearer ")
		}
	}
	if token == "" {
		return errRemoteTokenRequired
	}
	if subtleEqual(token, ra.Token) {
		return nil
	}
	return errRemoteTokenInvalid
}

var (
	errRemoteTokenRequired = remoteErr("缺少访问令牌（后端已开启远程访问）")
	errRemoteTokenInvalid  = remoteErr("访问令牌无效")
)

type remoteErr string

func (e remoteErr) Error() string { return string(e) }

// subtleEqual 常量时间比较（避免逐字节短路的时序侧信道）。长度不同的
// token 本身就无效，先比长度再比较即可。
func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isLoopbackAddr 是 isLoopback 的 net.Addr 版本（closeRemoteClients 用）。
func isLoopbackAddr(a net.Addr) bool {
	if a == nil {
		return false
	}
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		host = a.String()
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

const adminSecretHeader = "X-Lxcode-Admin"

func (s *Server) adminSecretValue() string {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	return s.adminSecret
}

func (s *Server) hasValidAdminSecret(r *http.Request) bool {
	secret := s.adminSecretValue()
	if secret == "" {
		return false
	}
	got := r.Header.Get(adminSecretHeader)
	return got != "" && subtleEqual(got, secret)
}

func (s *Server) requireLocalAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !isLoopback(r) {
		http.Error(w, "管理端点仅限本机", http.StatusForbidden)
		return false
	}
	if secret := s.adminSecretValue(); secret != "" {
		if !subtleEqual(r.Header.Get(adminSecretHeader), secret) {
			http.Error(w, "缺少有效的本地管理密钥", http.StatusForbidden)
			return false
		}
	}
	return true
}

// closeRemoteClients 断开所有远程/隧道客户端：关闭远程访问或轮换 token 时调用。
// 配置了 adminSecret 时断开全部非 admin 客户端（包含经 frpc 回环隧道进来的远端连接）；
// 未配置 adminSecret（单测/开发）时维持断开非回环连接。
func (s *Server) closeRemoteClients() {
	hasAdmin := s.adminSecretValue() != ""
	s.mu.Lock()
	targets := make([]*wsClient, 0, len(s.clients))
	for c := range s.clients {
		if hasAdmin {
			if !c.isLocalAdmin {
				targets = append(targets, c)
			}
		} else if !isLoopbackAddr(c.conn.RemoteAddr()) {
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()
	for _, c := range targets {
		c.close()
	}
	if len(targets) > 0 {
		log.Printf("远程访问状态变更: 已断开 %d 个非本机管理连接", len(targets))
	}
}

func (s *Server) handleRemoteAccess(w http.ResponseWriter, r *http.Request) {
	if !s.requireLocalAdmin(w, r) {
		return
	}
	s.remoteMu.Lock()
	path := s.remotePath
	s.remoteMu.Unlock()
	if path == "" {
		http.Error(w, "远程访问未装配", http.StatusNotImplemented)
		return
	}
	ra := config.LoadRemoteAccess(path)
	kickRemote := false
	if r.Method == http.MethodPost {
		var body struct {
			Enabled      *bool `json:"enabled"`
			Rotate       bool  `json:"rotate"`
			AllowControl *bool `json:"allow_control"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "请求体不是合法 JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		s.remoteMu.Lock()
		ra = config.LoadRemoteAccess(path)
		wasEnabled := ra.Enabled
		if body.Enabled != nil {
			ra.Enabled = *body.Enabled
		}
		if body.AllowControl != nil {
			ra.AllowControl = *body.AllowControl
		}
		if body.Rotate || (ra.Enabled && ra.Token == "") {
			token, err := config.GenerateRemoteToken()
			if err != nil {
				s.remoteMu.Unlock()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			ra.Token = token
		}
		if err := config.SaveRemoteAccess(path, ra); err != nil {
			s.remoteMu.Unlock()
			http.Error(w, "保存远程访问配置失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		kickRemote = (wasEnabled && !ra.Enabled) || body.Rotate
		s.remoteMu.Unlock()
	}
	if kickRemote {
		s.closeRemoteClients()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ra)
}
