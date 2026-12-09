// screen.go —— 投屏协议域（screen.* 方法 + 手机端二进制视频帧通道）。
//
// 职责：方法分派、接收者（手机 WS 客户端）注册、二进制帧从壳侧通道取出后
// 经 wsClient 的二进制路径发到手机。帧格式与角色划分见 internal/protocol/screen.go。
package server

import (
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"time"

	"github.com/moyunteng/lxcode/internal/protocol"
)

// dispatchScreen 投屏方法域（未命中回落 nil）。
//
// 平台门（2026-10 用户拍板）：macOS 暂不做投屏（捕获链 ddagrab/NVENC 是
// Windows 专属），darwin 上手机端请求一律回明确的 CodeScreenUnavailable，
// 不进入命令电平/接收者状态机——「按功能不存在处理」。Windows/Linux 不变。
func (s *Server) dispatchScreen(c *wsClient, req *protocol.Request, params json.RawMessage) *protocol.Response {
	switch req.Method {
	case protocol.MethodScreenStart, protocol.MethodScreenStop, protocol.MethodScreenState,
		protocol.MethodScreenMonitors, protocol.MethodScreenInput:
		if runtime.GOOS == "darwin" {
			return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, "投屏暂不支持此平台（macOS 版暂未包含投屏功能）")
		}
	default:
		return nil
	}
	switch req.Method {
	case protocol.MethodScreenStart:
		// 调用者门（2026-12）：只有观看端（安卓 App）能成为投屏接收者。
		// 此前任何连接（探活 probe 等）调 screen.start 都会抢占接收者位，它断开
		// 即停投屏——手机端收到 active=false 自动退回（真机「已连接就断开」根因）。
		if !screenReceiverAllowed(c) {
			log.Printf("[screen] start denied (非安卓观看端) by %s", clientTag(c))
			return protocol.NewError(req.ID, protocol.CodeScreenReceiverDenied,
				"此客户端类型不能开始投屏——投屏接收者须为安卓观看端")
		}
		resp := s.startScreen(req, params)
		if resp.Error == nil {
			// start 成功：本连接成为视频接收者（订阅在应答**之前**挂上，
			// 视频帧随应答之后立刻开始到达——不丢首帧）。
			s.shell.setReceiver(c)
		}
		log.Printf("[screen] start %s by %s%s",
			resultWord(resp.Error == nil), clientTag(c), screenStartDetail(params))

		return resp

	case protocol.MethodScreenStop:
		// 诊断钉子：stop 的发起者此前不可指认（2026-12 投屏被拉停观测盲区）。
		// stop 无参数、无成功/失败之分（壳不在线也回成功），收到即记。
		log.Printf("[screen] stop by %s", clientTag(c))
		resp := s.stopScreen(req, params)
		if resp.Error == nil {
			s.shell.clearReceiver(c)
		}
		return resp

	case protocol.MethodScreenState:
		return s.screenStateQuery(req, params)

	case protocol.MethodScreenMonitors:
		return s.screenMonitors(req, params)

	case protocol.MethodScreenInput:
		return s.screenInput(c, req, params)
	}
	return nil
}

// setReceiver / clearReceiver（receiverId 在 screen_shell.go 的锁内维护）。
// c 可为 nil（清接收者路径沿用同一函数——测试即如此调用）：nil 只跳过队列
// 加深，换人清队列（dropInputQueue）照常。
func (sh *screenShell) setReceiver(c *wsClient) {
	sh.mu.Lock()
	prev := sh.receiverId
	nextID := clientKey(c)
	sh.receiverId = nextID
	sh.receiverClient = c
	var cachedKey []byte
	if c != nil {
		sh.cancelGraceLocked()
		// 若当前推流仍存活且缓存的最近 IDR 新鲜（<5s），复制一份立刻推送给新接收者：
		// 手机端 <50ms 秒出清晰桌面画面（零黑屏），并开启 dropUntilKeyframe 跳过中途残缺 P 帧防花屏。
		if sh.streaming && sh.cmd.Want && len(sh.lastKeyframe) > 0 && time.Since(sh.lastKeyframeAt) < 5*time.Second {
			cachedKey = sh.lastKeyframe
		}
	}
	sh.mu.Unlock()
	// 每次 screen.start 均清空旧投屏残留帧并重置时间戳锚点，防止第二次投屏（auTs 归零）
	// 被第一次投屏遗留的高时间戳锚点全部误判为旧帧丢弃。
	if c != nil {
		c.resetVideoStream()
		if len(cachedKey) > 0 {
			c.enqueueBinary(cachedKey)
			c.mu.Lock()
			c.dropUntilKeyframe = true
			c.mu.Unlock()
		}
	}
	// 旧接收者退出订阅：订阅表以「channel」为单位，接收者切换由 sendBinary
	// 的目标判定兜底——Stage 1 单接收者，直接全量订阅新接收者即可。
	// 换接收者：旧接收者积压的控制事件清掉（事件是针对「看时的画面」发出的，
	// 投给新人 = 错投）。
	if prev != nextID {
		sh.dropInputQueue()
		log.Printf("投屏接收者切换（%s）", clientTag(c))
	}
}

func (sh *screenShell) clearReceiver(c *wsClient) {
	sh.mu.Lock()
	if sh.receiverId == clientKey(c) {
		sh.receiverId = ""
		sh.receiverClient = nil
		sh.mu.Unlock()
		sh.dropInputQueue()
		return
	}
	sh.mu.Unlock()
}

// clientKey 客户端标识：指针地址即身份（wsClient 生命周期内唯一；清理由
// Handler 的 defer 统一做，不存在复用）。连接远端地址在 NAT/代理下可能重复，
// 不用它做身份。
func clientKey(c *wsClient) string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf("%p", c)
}

func (c *wsClient) setClientID(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.clientID = id
	c.mu.Unlock()
}

func (c *wsClient) getClientID() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	id := c.clientID
	c.mu.Unlock()
	return id
}

// screenReceiverAllowed screen.start 调用者白名单（dispatchScreen 的接收者门）：
// 允许安卓观看端（android）与桌面/Web 远控观看端（lxcode-web）成为投屏接收者。
// 无 hello 的旧/异常连接与探活连接（probe/cli/desktop）一律拒绝（fail-closed）。
func screenReceiverAllowed(c *wsClient) bool {
	if c == nil {
		return false
	}
	id := c.getClientID()
	return id == "android" || id == "lxcode-web"
}

// clientTag 接收者日志定位用：client 标识 + 远端地址（指针 %p 无法对应到具体
// 客户端来源——真机排查需要知道是安卓还是探活连接断开）。
func clientTag(c *wsClient) string {
	if c == nil {
		return "unknown"
	}
	remote := "unknown"
	if c.conn != nil {
		if addr := c.conn.RemoteAddr(); addr != nil {
			remote = addr.String()
		}
	}
	tag := c.getClientID()
	if tag == "" {
		tag = "unidentified"
	}
	return tag + "/" + remote
}

// resultWord 日志用成功/失败词。
func resultWord(ok bool) string {
	if ok {
		return "ok"
	}
	return "fail"
}

// screenStartDetail start 日志的参数段（解析失败回空串——失败详情已由
// 应答错误码携带，日志只求指认发起者）。
func screenStartDetail(params json.RawMessage) string {
	var p protocol.ScreenStartParams
	if err := json.Unmarshal(params, &p); err != nil {
		return ""
	}
	return fmt.Sprintf(" (monitor=%d quality=%s fps=%d)",
		p.Monitor, normalizeQuality(p.Quality), normalizeFPS(p.Fps))
}

// screenInput 手机端注入一次输入事件（screen.input）。
//
// 安全门（三层，缺一不可——这是把手机变成键鼠的通道，错一层就是远程键注）：
//  1. 只有**当前投屏接收者**的会话可调（receiverId 单接收者不变量——没在看
//     就没有控制，投屏停止/断开即自动失权，无需单独撤销通道）；
//  2. 「允许控制」开关（remote.json 的 AllowControl，默认关）——用户未显式
//     授权前手机只能看；
//  3. 壳在线（离线时事件无去处，拒绝而不是入队积压）。
//
// 通过后事件入队列（按接收者会话），由壳的长轮询取走注入。darwin 回
// CodeScreenUnavailable（平台门在 dispatchScreen 入口已挡，这里不重复）。
func (s *Server) screenInput(c *wsClient, req *protocol.Request, params json.RawMessage) *protocol.Response {
	if s.shell == nil {
		return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, "投屏未装配")
	}
	var p protocol.ScreenInputParams
	if err := json.Unmarshal(params, &p); err != nil {
		return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
	}
	if msg := validateScreenInput(p); msg != "" {
		return protocol.NewError(req.ID, protocol.CodeInvalidParams, msg)
	}
	if !s.remoteConfig().AllowControl {
		return protocol.NewError(req.ID, protocol.CodeScreenControlDisabled, "控制未开启——请在电脑端 Lxcode 的远程访问设置里打开「允许控制」")
	}
	if !s.shell.shellOnline() {
		return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, errScreenShellOffline.Error())
	}
	if !s.shell.enqueueInput(clientKey(c), p) {
		return protocol.NewError(req.ID, protocol.CodeScreenUnavailable, "当前不是投屏接收者——请先开始投屏")
	}
	return protocol.NewResult(req.ID, map[string]bool{"queued": true})
}

// isScreenKeyName 键名白名单：命名键 + 单字符（壳侧 VK_MAP 与 Unicode 注入能
// 执行的名字，与 input.ts 的 VK_MAP 保持同一集合；F1-F24 由 fN 模式覆盖）。
func isScreenKeyName(k string) bool {
	switch k {
	case "backspace", "tab", "enter", "return", "esc", "escape", "space",
		"pgup", "pgdn", "end", "home", "left", "up", "right", "down",
		"insert", "delete", "win", "lwin", "rwin", "capslock",
		"ctrl", "control", "alt", "shift",
		"volumeup", "volumedown", "volumemute",
		"medianext", "mediaprev", "mediaplay":
		return true
	}
	if (k[0] == 'f' || k[0] == 'F') && len(k) >= 2 && len(k) <= 3 {
		n := 0
		for _, r := range k[1:] {
			if r < '0' || r > '9' {
				return false
			}
			n = n*10 + int(r-'0')
		}
		return n >= 1 && n <= 24
	}
	return len([]rune(k)) == 1
}

// validateScreenInput 参数域校验（安全门的一部分：畸形事件在入口拒掉，
// 不进队列——壳侧注入器收到的每条事件都必须是可直接执行的）。
func validateScreenInput(p protocol.ScreenInputParams) string {
	switch p.Type {
	case "move", "click", "dblclick":
		if p.X < 0 || p.X > 1 || p.Y < 0 || p.Y > 1 {
			return "x/y 必须在 0-1 范围内"
		}
		switch p.Button {
		case "", "left", "right", "middle":
		default:
			return "未知按键: " + p.Button
		}
	case "down", "up":
		// key 非空 = 键盘事件（修饰键锁定链路：安卓端点 CTRL 发 type=down/up +
		// key=ctrl，锁定语义 down=按下不抬 / up=抬起），校验 key/modifiers 而非
		// x/y；key 空 = 鼠标按下/抬起，仍按坐标域校验。
		if p.Key != "" {
			if !isScreenKeyName(p.Key) {
				return "未知键名: " + p.Key
			}
			// down/up 的 modifiers：只认修饰键（与 key 事件同一份白名单）——
			// 常规键名单字符等非修饰键无意义，拒绝畸形组合。
			for _, m := range p.Modifiers {
				switch m {
				case "ctrl", "alt", "shift", "win":
				default:
					return "未知修饰键: " + m
				}
			}
		} else {
			if p.X < 0 || p.X > 1 || p.Y < 0 || p.Y > 1 {
				return "x/y 必须在 0-1 范围内"
			}
			switch p.Button {
			case "", "left", "right", "middle":
			default:
				return "未知按键: " + p.Button
			}
		}
	case "scroll":
		if p.Dx == 0 && p.Dy == 0 {
			return "scroll 的 dx/dy 不能同时为 0"
		}
	case "key":
		if p.Key == "" {
			return "key 事件的 key 不能为空"
		}
		for _, m := range p.Modifiers {
			switch m {
			case "ctrl", "alt", "shift", "win":
			default:
				return "未知修饰键: " + m
			}
		}
	case "char":
		if p.Text == "" {
			return "char 事件的 text 不能为空"
		}
	default:
		return "未知事件类型: " + p.Type
	}
	return ""
}

// deliverBinary 把一帧视频（含 13 字节头）发给接收者客户端（二进制 WS 帧）。
// 由壳推流端点的转发 goroutine 调用——注意：wsClient 的单写者纪律是 writeLoop
// 拥有 conn 的写权，这里同样只能经队列入队（enqueueBinary），绝不直接写 conn。
func (s *Server) deliverBinary(target string, frame []byte) {
	s.mu.Lock()
	var targetClient *wsClient
	for c := range s.clients {
		if clientKey(c) == target {
			targetClient = c
			break
		}
	}
	s.mu.Unlock()
	if targetClient == nil {
		return
	}
	targetClient.enqueueBinary(frame)
}

// enqueueBinary 把一帧二进制视频排进客户端发送队列（与文本帧分队列、单 writeLoop 写出）。
// 采用 RustDesk / Moonlight 同款 **GOP 原子级丢弃策略**：
//   - 非关键帧（P 帧）：若本 GOP 此前已触发拥塞丢帧（dropUntilKeyframe=true），立刻跳过
//     避免把参考链已断的残缺 P 帧白白塞进 10Mbps 隧道造成花屏/拖影；若队列已满，同样
//     置 dropUntilKeyframe=true 并丢弃本帧（保留队列中已有连续前缀正常出队），等待下一个 IDR；
//   - 关键帧（IDR）或 STOP 帧：清零 dropUntilKeyframe；若队列已满则清空积压的旧 GOP 非关键帧
//     （全关键帧时丢最旧一帧），让新 IDR 顶格直出，立即重建参考链并消除追帧滞后。
func (c *wsClient) enqueueBinary(frame []byte) bool {
	isIncomingKey := len(frame) >= protocol.FrameHeaderSize &&
		(frame[1]&protocol.FrameFlagKeyframe != 0 || frame[1]&protocol.FrameFlagStop != 0)
	if !isIncomingKey {
		c.mu.Lock()
		dropping := c.dropUntilKeyframe
		c.mu.Unlock()
		if dropping {
			return false
		}
	} else {
		c.mu.Lock()
		c.dropUntilKeyframe = false
		c.mu.Unlock()
	}
	select {
	case c.bin <- frame:
		return true
	case <-c.done:
		return false
	default:
	}
	// 非关键帧遇队满：进入 GOP 原子丢弃态，不再抽丢旧 P 帧破坏参考链，等下一 IDR 干净恢复。
	if !isIncomingKey {
		c.mu.Lock()
		c.dropUntilKeyframe = true
		c.mu.Unlock()
		return false
	}
	// 关键帧遇队满：排干队列——若有非关键帧直接清空整队旧 GOP 让新 IDR 顶格直出；
	// 若全是关键帧则丢最旧的一帧关键帧。
	drained := make([][]byte, 0, cap(c.bin))
drain:
	for {
		select {
		case f := <-c.bin:
			drained = append(drained, f)
		default:
			break drain
		}
	}
	hasNonKey := false
	for _, f := range drained {
		if len(f) < protocol.FrameHeaderSize || f[1]&protocol.FrameFlagKeyframe == 0 {
			hasNonKey = true
			break
		}
	}
	if hasNonKey {
		drained = drained[:0]
	} else if len(drained) > 0 {
		drained = drained[1:]
	}
	for _, f := range drained {
		select {
		case c.bin <- f:
		case <-c.done:
			return false
		default:
		}
	}
	select {
	case c.bin <- frame:
		return true
	case <-c.done:
		return false
	default:
		return false
	}
}

// writeLoop 的二进制分支（改动点在 server.go 的 writeLoop——帧类型判定在这里
// 做不了（[]byte 无类型标记），所以文本/二进制区分放在队列元素上：见
// wsClient.enqueue 与 enqueueBinary 的注释；writeLoop 统一写 TextMessage。
// 本文件保留说明注释：若未来需要区分，再给 out 换成结构化元素。）

// screenFrameForwarder 把壳推流端点收到的原始字节流按帧边界切开后转发。
// 壳侧已按 AU 切帧（13 字节头 + 载荷逐帧 POST），这里只做透传到接收者。
// 由 handleScreenStream 的循环调用。
func (s *Server) screenFrameForwarder(frame []byte) {
	isKey := len(frame) >= protocol.FrameHeaderSize && frame[1]&protocol.FrameFlagKeyframe != 0
	s.shell.mu.Lock()
	target := s.shell.receiverClient
	targetID := s.shell.receiverId
	if isKey {
		s.shell.lastKeyframe = append([]byte(nil), frame...)
		s.shell.lastKeyframeAt = time.Now()
	}
	s.shell.mu.Unlock()
	if target != nil {
		target.enqueueBinary(frame)
		return
	}
	if targetID == "" {
		return // 无人接收：已缓存最新关键帧，待宽限期重连秒推
	}
	s.deliverBinary(targetID, frame)
}

// screenDeframer 把壳推流端点读到的原始字节块按帧边界切开（壳逐帧 POST，但
// Go 的 http 服务端 Read 不保证按写边界返回——一次 Read 可能含多帧或半帧）。
// 原先整块透传，接收端（安卓 parseFrame）按「一帧一消息」假设解析：
//   - 多帧粘连 → 除首帧外全部静默丢弃，丢的若是关键帧，解码器拿不到 csd
//     → 黑屏到下一个 GOP（2s 后）才恢复；
//   - 半帧（尾部不完整）→ 整条 WS 消息判非法丢弃，同样可能丢关键帧。
//
// 现在按帧头 len24 精确切分：完整帧逐帧转发，残尾留到下一块拼上。
// 返回本块发了几帧（诊断用）。防御：缓冲超过 FrameMaxPayload+头 = 坏流，
// 丢弃重来（正常单帧远小于这个上限）。
type screenDeframer struct {
	buf []byte
}

func (d *screenDeframer) feed(chunk []byte, deliver func(frame []byte)) int {
	d.buf = append(d.buf, chunk...)
	sent := 0
	for {
		if len(d.buf) < protocol.FrameHeaderSize {
			return sent
		}
		h, ok := protocol.UnmarshalFrameHeader(d.buf)
		if !ok {
			// 头非法（版本不符）：丢一个字节重新对齐（帧内数据出现头字节序列
			// 也只是多扫几步；正常流不会走到这里）
			d.buf = d.buf[1:]
			continue
		}
		n := protocol.FrameHeaderSize + protocol.GetLen24(h.Len24)
		if n > protocol.FrameMaxPayload+protocol.FrameHeaderSize {
			// 长度字段坏（> 理论上限）：坏流，整体丢弃重来
			d.buf = d.buf[:0]
			return sent
		}
		if len(d.buf) < n {
			return sent // 半帧：等下一块拼上
		}
		frame := append([]byte(nil), d.buf[:n]...)
		deliver(frame)
		sent++
		d.buf = d.buf[n:]
		if len(d.buf) == 0 {
			d.buf = nil // 释放底层数组，避免长期持有大缓冲
		}
	}
}

// receiverOf 当前接收者 id（测试用）。
func (s *Server) receiverOf() string {
	s.shell.mu.Lock()
	defer s.shell.mu.Unlock()
	return s.shell.receiverId
}

// 屏幕接收者断连：连接清理钩子（Handler 的 defer 清理里调用）。
// 立刻清空接收者（停止转发视频帧与输入权限），但对命令电平给予 disconnectGrace 宽限期：
// 手机端遇到网络瞬断/切网能在几秒内重连并无缝续播，避免桌面 ffmpeg 被反复撕毁重建；
// 宽限期满仍无接收者接管时自动停流并广播 screen.changed，守住隐私底线。
func (s *Server) onScreenClientGone(c *wsClient) {
	if s.shell == nil {
		return
	}
	s.shell.mu.Lock()
	wasReceiver := s.shell.receiverId == clientKey(c)
	if !wasReceiver {
		s.shell.mu.Unlock()
		return
	}
	s.shell.receiverId = ""
	s.shell.receiverClient = nil
	want := s.shell.cmd.Want
	grace := s.shell.disconnectGrace
	if !want {
		s.shell.cancelGraceLocked()
		s.shell.mu.Unlock()
		s.shell.dropInputQueue()
		return
	}
	if grace <= 0 {
		s.shell.cancelGraceLocked()
		s.shell.cmd.Want = false
		s.shell.cmdSeq++
		s.shell.cmdWakers.broadcast()
		s.shell.mu.Unlock()
		s.shell.dropInputQueue()
		log.Printf("投屏接收者断开（%s），已立即停止投屏命令", clientTag(c))
		s.broadcastScreenChanged()
		return
	}
	s.shell.cancelGraceLocked()
	gen := s.shell.graceGen
	tag := clientTag(c)
	s.shell.graceTimer = time.AfterFunc(grace, func() {
		s.shell.mu.Lock()
		if s.shell.graceGen != gen || s.shell.receiverId != "" || !s.shell.cmd.Want {
			s.shell.mu.Unlock()
			return
		}
		s.shell.graceTimer = nil
		s.shell.cmd.Want = false
		s.shell.cmdSeq++
		s.shell.cmdWakers.broadcast()
		s.shell.mu.Unlock()
		log.Printf("投屏接收者断开（%s）宽限期（%v）已到且未重连，已停止投屏命令", tag, grace)
		s.broadcastScreenChanged()
	})
	s.shell.mu.Unlock()
	s.shell.dropInputQueue()
	log.Printf("投屏接收者断开（%s），进入 %v 断线宽限期等待重连", tag, grace)
}
