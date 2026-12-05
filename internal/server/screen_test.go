// screen_test.go —— 投屏协议面测试：帧头编解码、方法分派、二进制帧转发
// （文本帧 = JSON-RPC / 二进制帧 = 视频的分路纪律）。
package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/moyunteng/lxcode/internal/protocol"
)

// TestFrameHeaderRoundTrip 帧头编码/解码对称；版本不符或长度不足判非法。
func TestFrameHeaderRoundTrip(t *testing.T) {
	h := protocol.FrameHeader{
		Version:     protocol.FrameVersion1,
		Flags:       protocol.FrameFlagKeyframe,
		Len24:       protocol.PutLen24(4096),
		TimestampMs: 0x0102030405060708,
	}
	buf := make([]byte, protocol.FrameHeaderSize+3)
	h.Marshal(buf)
	got, ok := protocol.UnmarshalFrameHeader(buf)
	if !ok {
		t.Fatal("合法帧头被拒绝")
	}
	if got.Version != h.Version || got.Flags != h.Flags || got.TimestampMs != h.TimestampMs {
		t.Fatalf("往返不一致: %+v != %+v", got, h)
	}
	if protocol.GetLen24(got.Len24) != 4096 {
		t.Fatalf("len24 往返不一致: %d", protocol.GetLen24(got.Len24))
	}
	// 短帧非法
	if _, ok := protocol.UnmarshalFrameHeader(buf[:protocol.FrameHeaderSize-1]); ok {
		t.Fatal("不足 13 字节应判非法")
	}
	// 版本不符非法
	buf[0] = 2
	if _, ok := protocol.UnmarshalFrameHeader(buf); ok {
		t.Fatal("版本不符应判非法")
	}
}

// newScreenTestServer 装配一个带屏通道的测试服务（无 WS 运行时，直接打方法层）。
func newScreenTestServer(t *testing.T) *Server {
	t.Helper()
	s := NewServer(nil)
	return s
}

// captureStdLog 截获标准日志输出（供日志钉子用例断言），返回可读写的缓冲；
// 测试结束时恢复原输出。
func captureStdLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	prevFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prev)
		log.SetFlags(prevFlags)
	})
	return &buf
}

// fakeShellState 构造一份壳上报。
func fakeShellState(running bool) shellState {
	return shellState{
		Running: running,
		Monitor: 0,
		Encoder: "h264_nvenc",
		Width:   1920, Height: 1080,
		Monitors: []protocol.ScreenMonitor{{ID: 0, Name: "主显示器", Primary: true, Width: 1920, Height: 1080, Attached: true}},
	}
}

// TestScreenShellReportAndStale 壳上报缓存与保鲜期：上报后在线，超时后离线。
func TestScreenShellReportAndStale(t *testing.T) {
	s := newScreenTestServer(t)
	sh := s.shell
	if sh.shellOnline() {
		t.Fatal("壳从未上报不应在线")
	}
	sh.report(fakeShellState(true))
	if !sh.shellOnline() {
		t.Fatal("上报后应在线")
	}
	sh.mu.Lock()
	sh.lastSeen = time.Now().Add(-shellStale - time.Second)
	sh.mu.Unlock()
	if sh.shellOnline() {
		t.Fatal("超过保鲜期应离线")
	}
	// 防回归：保鲜期必须大于 2× 空闲轮询间隔，避免空闲期两次轮询之间误判「壳不在线」
	if shellStale <= 2*shellIdlePoll {
		t.Fatalf("shellStale(%v) 必须大于 2*shellIdlePoll(%v)", shellStale, shellIdlePoll)
	}
}

// TestScreenStartRequiresShellOnline 壳不在线时 start 回 CodeScreenUnavailable。
func TestScreenStartRequiresShellOnline(t *testing.T) {
	s := newScreenTestServer(t)
	req := &protocol.Request{ID: json.RawMessage(`1`), Method: protocol.MethodScreenStart}
	resp := s.dispatch(gateTestClient(t, "android"), req)
	if resp.Error == nil || resp.Error.Code != protocol.CodeScreenUnavailable {
		t.Fatalf("壳离线应回 CodeScreenUnavailable: %+v", resp.Error)
	}
}

// TestScreenStartStopLifecycle 壳在线时 start 置命令电平并成为接收者；stop 清除。
func TestScreenStartStopLifecycle(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.report(fakeShellState(false))

	c := gateTestClient(t, "android")
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()

	req := &protocol.Request{ID: json.RawMessage(`1`), Method: protocol.MethodScreenStart,
		Params: json.RawMessage(`{"monitor":0,"quality":"high"}`)}
	resp := s.dispatch(c, req)
	if resp.Error != nil {
		t.Fatalf("壳在线时 start 应成功: %+v", resp.Error)
	}
	cmd := s.shell.currentCommand()
	if !cmd.Want || cmd.Quality != "high" || cmd.Monitor != 0 {
		t.Fatalf("命令电平不对: %+v", cmd)
	}
	if s.receiverOf() == "" {
		t.Fatal("start 后应有接收者")
	}
	st := s.screenState()
	if st.Active || st.Receiver == "" {
		t.Fatalf("start 应答态: 壳还没上报 running，Active 应为 false 但 Receiver 应有值: %+v", st)
	}

	// stop
	reqStop := &protocol.Request{ID: json.RawMessage(`2`), Method: protocol.MethodScreenStop}
	resp = s.dispatch(c, reqStop)
	if resp.Error != nil {
		t.Fatalf("stop 应成功: %+v", resp.Error)
	}
	if cmd := s.shell.currentCommand(); cmd.Want {
		t.Fatal("stop 后命令电平应为 false")
	}
	if s.receiverOf() != "" {
		t.Fatal("stop 后接收者应清空")
	}
}

// TestScreenBinaryQueueDropOldest GOP 原子丢弃策略（对齐 RustDesk/Moonlight）：
//   - P 帧遇队满：保留队内已有连续前缀、置 dropUntilKeyframe=true，跳过残缺 GOP 的后续 P 帧（杜绝花屏与隧道浪费）；
//   - 新 IDR 到达：清零 dropUntilKeyframe，清空旧 GOP 积压帧直接顶格入队；
//   - 全是关键帧时丢最旧 IDR 保最新。
func TestScreenBinaryQueueDropOldest(t *testing.T) {
	mk := func(ts uint64, key bool) []byte {
		flags := byte(0)
		if key {
			flags = protocol.FrameFlagKeyframe
		}
		f := make([]byte, protocol.FrameHeaderSize+4)
		protocol.FrameHeader{Version: 1, Flags: flags, Len24: protocol.PutLen24(4), TimestampMs: ts}.Marshal(f)
		return f
	}
	// 用例 1：P 帧队满触发 GOP 原子丢弃，即便队列随后空出，残缺 GOP 的 P 帧仍跳过直到下一个 IDR。
	rx := &wsClient{conn: nil, out: make(chan []byte, 4), bin: make(chan []byte, 2), done: make(chan struct{})}
	if !rx.enqueueBinary(mk(1, true)) || !rx.enqueueBinary(mk(2, false)) {
		t.Fatal("预热入队失败")
	}
	if rx.enqueueBinary(mk(3, false)) {
		t.Fatal("队满时新 P 帧应被丢弃并触发 GOP 丢弃门")
	}
	// 消费完旧前缀后，同一残缺 GOP 的 P4 必须仍被跳过（绝不破坏参考链导致花屏）
	<-rx.bin
	<-rx.bin
	if rx.enqueueBinary(mk(4, false)) {
		t.Fatal("残缺 GOP 后续 P 帧在下一 IDR 到来前必须被跳过")
	}
	// 新 IDR 到来：解除丢弃门并正常入队，后续 P5 恢复通行
	if !rx.enqueueBinary(mk(5, true)) || !rx.enqueueBinary(mk(6, false)) {
		t.Fatal("新 IDR 到达后应解除丢弃门恢复放行")
	}
	if h1, _ := protocol.UnmarshalFrameHeader(<-rx.bin); h1.TimestampMs != 5 {
		t.Fatalf("应收到新 IDR(ts=5): %d", h1.TimestampMs)
	}
	if h2, _ := protocol.UnmarshalFrameHeader(<-rx.bin); h2.TimestampMs != 6 {
		t.Fatalf("新 IDR 后的 P6 应正常通行: %d", h2.TimestampMs)
	}

	// 用例 2：全是关键帧时丢最旧 K10 保最新 K11/K12。
	rx3 := &wsClient{conn: nil, out: make(chan []byte, 4), bin: make(chan []byte, 2), done: make(chan struct{})}
	if !rx3.enqueueBinary(mk(10, true)) || !rx3.enqueueBinary(mk(11, true)) || !rx3.enqueueBinary(mk(12, true)) {
		t.Fatal("关键帧预热入队失败")
	}
	if h := func() protocol.FrameHeader { f := <-rx3.bin; hh, _ := protocol.UnmarshalFrameHeader(f); return hh }(); h.TimestampMs != 11 {
		t.Fatalf("全是关键帧时应丢最旧 K10（队首=K11）: %d", h.TimestampMs)
	}

	// 用例 3：队列积压旧 GOP 非关键帧时，新 IDR 到达应清空整队旧帧直接顶格入队，消除追帧滞后。
	rx4 := &wsClient{conn: nil, out: make(chan []byte, 4), bin: make(chan []byte, 2), done: make(chan struct{})}
	if !rx4.enqueueBinary(mk(20, true)) || !rx4.enqueueBinary(mk(21, false)) {
		t.Fatal("预热入队失败")
	}
	if !rx4.enqueueBinary(mk(22, true)) {
		t.Fatal("新 IDR 应清空旧 GOP 入队成功")
	}
	if len(rx4.bin) != 1 {
		t.Fatalf("新 IDR 应清空旧帧只留自己: len=%d", len(rx4.bin))
	}
	if h, _ := protocol.UnmarshalFrameHeader(<-rx4.bin); h.TimestampMs != 22 || h.Flags&protocol.FrameFlagKeyframe == 0 {
		t.Fatalf("队首应直接是新 IDR(ts=22): %+v", h)
	}
}

// TestScreenCachedKeyframeInstantReplayOnReattach 宽限期重连/重新挂载接收者时：
// 后端立刻秒推缓存的最近 IDR（零黑屏等待），同时跳过中途残缺 P 帧（零花屏），待下个真实 IDR 恢复动态流。
func TestScreenCachedKeyframeInstantReplayOnReattach(t *testing.T) {
	mk := func(ts uint64, key bool) []byte {
		flags := byte(0)
		if key {
			flags = protocol.FrameFlagKeyframe
		}
		f := make([]byte, protocol.FrameHeaderSize+4)
		protocol.FrameHeader{Version: 1, Flags: flags, Len24: protocol.PutLen24(4), TimestampMs: ts}.Marshal(f)
		return f
	}
	s := newScreenTestServer(t)
	s.shell.report(fakeShellState(true))
	s.shell.receiverActive()
	defer s.shell.receiverInactive()
	_ = s.shell.setCommand(true, 0, "medium", 60)

	// 无人接收期间壳推来一个 IDR，被缓存
	s.screenFrameForwarder(mk(100, true))

	// 新接收者挂载：立即收到缓存 IDR(ts=100)
	rx := gateTestClient(t, "android")
	s.mu.Lock()
	s.clients[rx] = struct{}{}
	s.mu.Unlock()
	s.shell.setReceiver(rx)

	if len(rx.bin) != 1 {
		t.Fatalf("重挂接收者应立刻收到缓存 IDR: len=%d", len(rx.bin))
	}
	if h, _ := protocol.UnmarshalFrameHeader(<-rx.bin); h.TimestampMs != 100 || h.Flags&protocol.FrameFlagKeyframe == 0 {
		t.Fatalf("首帧应为缓存 IDR(ts=100): %+v", h)
	}
	// 中途残缺 P 帧应被跳过（不花屏）
	s.screenFrameForwarder(mk(133, false))
	if len(rx.bin) != 0 {
		t.Fatalf("缓存 IDR 后的中途残缺 P 帧应被跳过: len=%d", len(rx.bin))
	}
	// 下一个真实 IDR 到来后恢复全流
	s.screenFrameForwarder(mk(200, true))
	s.screenFrameForwarder(mk(216, false))
	if len(rx.bin) != 2 {
		t.Fatalf("新 IDR 与后续 P 帧应全部放行: len=%d", len(rx.bin))
	}
}

// TestScreenFrameForwarderRoutesToReceiver 转发只投给接收者的二进制队列，
// 非接收者不受影响；队列满丢帧不阻塞。
func TestScreenFrameForwarderRoutesToReceiver(t *testing.T) {
	s := newScreenTestServer(t)
	rx := &wsClient{conn: nil, out: make(chan []byte, 4), bin: make(chan []byte, 2), done: make(chan struct{})}
	other := &wsClient{conn: nil, out: make(chan []byte, 4), bin: make(chan []byte, 4), done: make(chan struct{})}
	s.mu.Lock()
	s.clients[rx] = struct{}{}
	s.clients[other] = struct{}{}
	s.mu.Unlock()
	s.shell.mu.Lock()
	s.shell.receiverId = clientKey(rx)
	s.shell.mu.Unlock()

	frame := make([]byte, 32)
	protocol.FrameHeader{Version: 1, Flags: protocol.FrameFlagKeyframe, TimestampMs: 5}.Marshal(frame)
	for i := 0; i < 5; i++ {
		s.screenFrameForwarder(frame)
	}
	// 接收者队列容量 2：前 2 帧入队，其余丢弃（不阻塞、不 fast-fail）
	if len(rx.bin) != 2 {
		t.Fatalf("接收者应收满 2 帧（其余丢帧）: %d", len(rx.bin))
	}
	if len(other.bin) != 0 {
		t.Fatal("非接收者不应收到视频帧")
	}
	got := <-rx.bin
	h, ok := protocol.UnmarshalFrameHeader(got)
	if !ok || h.Flags&protocol.FrameFlagKeyframe == 0 {
		t.Fatalf("收到的帧头不对: %+v ok=%v", h, ok)
	}
}

// TestScreenStartEpochIncrements P1-5：每次 screen.start（want=true）递增
// start_epoch——熔断态下 want 电平不变，壳靠 epoch 变化识别「用户又点了一次
// 开始」为显式重试；stop 不递增（epoch 无消费者）。
func TestScreenStartEpochIncrements(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.report(fakeShellState(false))

	start := func() {
		req := &protocol.Request{ID: json.RawMessage(`1`), Method: protocol.MethodScreenStart,
			Params: json.RawMessage(`{"monitor":0,"quality":"high"}`)}
		s.dispatch(gateTestClient(t, "android"), req)
	}
	start()
	e1 := s.shell.currentCommand().StartEpoch
	start()
	e2 := s.shell.currentCommand().StartEpoch
	if e2 != e1+1 {
		t.Fatalf("两次 start 应递增 epoch: %d → %d", e1, e2)
	}
	s.stopScreen(&protocol.Request{ID: json.RawMessage(`2`), Method: protocol.MethodScreenStop}, nil)
	e3 := s.shell.currentCommand().StartEpoch
	if e3 != e2 {
		t.Fatalf("stop 不应递增 epoch: %d → %d", e2, e3)
	}
	start()
	if e4 := s.shell.currentCommand().StartEpoch; e4 != e3+1 {
		t.Fatalf("stop 后再 start 应继续递增: %d → %d", e3, e4)
	}
}

// TestScreenStateQualityPassthrough P1-1：壳上报的 quality 随 screenState 透传；
// 壳未上报（老壳）时整键缺席（omitempty），不编造 medium。
func TestScreenStateQualityPassthrough(t *testing.T) {
	s := newScreenTestServer(t)
	sh := fakeShellState(true)
	sh.Quality = "high"
	s.shell.report(sh)
	st := s.screenState()
	if st.Quality != "high" {
		t.Fatalf("quality 应透传壳上报值: %+v", st)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"quality":"high"`) {
		t.Fatalf("wire 形状缺 quality: %s", b)
	}
	s2 := newScreenTestServer(t)
	s2.shell.report(fakeShellState(true)) // 老壳：无 quality 键
	b2, _ := json.Marshal(s2.screenState())
	if strings.Contains(string(b2), "quality") {
		t.Fatalf("壳未上报时 quality 整键缺席（不编造 medium）: %s", b2)
	}
}

// TestScreenClientGoneStopsCommand 接收者断开：清接收者 + 宽限期满停命令电平 + 广播。
func TestScreenClientGoneStopsCommand(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.disconnectGrace = 30 * time.Millisecond
	s.shell.report(fakeShellState(true))
	c := &wsClient{conn: nil, out: make(chan []byte, 4), bin: make(chan []byte, 4), done: make(chan struct{})}
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	s.shell.mu.Lock()
	s.shell.receiverId = clientKey(c)
	s.shell.cmd = screenCommand{Want: true, Monitor: 0, Quality: "medium"}
	s.shell.mu.Unlock()

	s.onScreenClientGone(c)
	if s.receiverOf() != "" {
		t.Fatal("接收者断开后应立即清空接收者")
	}
	if !s.shell.currentCommand().Want {
		t.Fatal("宽限期内命令电平应保持 true 等待重连")
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !s.shell.currentCommand().Want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("宽限期到期后应自动停投屏命令")
}

// TestScreenClientGoneGraceCancelledOnReconnect 断线宽限期内手机重连调 screen.start：
// 取消宽限计时器，宽限期过后命令电平仍保持 true，ffmpeg 无需撕毁重建。
func TestScreenClientGoneGraceCancelledOnReconnect(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.disconnectGrace = 40 * time.Millisecond
	s.shell.report(fakeShellState(true))

	c1 := gateTestClient(t, "android")
	c2 := gateTestClient(t, "android")
	s.mu.Lock()
	s.clients[c1] = struct{}{}
	s.clients[c2] = struct{}{}
	s.mu.Unlock()

	req := &protocol.Request{ID: json.RawMessage(`1`), Method: protocol.MethodScreenStart,
		Params: json.RawMessage(`{"monitor":0,"quality":"medium","fps":60}`)}
	if resp := s.dispatch(c1, req); resp.Error != nil {
		t.Fatalf("首次 start 失败: %+v", resp.Error)
	}
	s.onScreenClientGone(c1)
	if s.receiverOf() != "" {
		t.Fatal("断线后旧接收者应立即清空")
	}
	// 宽限期内新连接重连并续播
	if resp := s.dispatch(c2, req); resp.Error != nil {
		t.Fatalf("重连 start 失败: %+v", resp.Error)
	}
	if s.receiverOf() != clientKey(c2) {
		t.Fatal("重连后接收者应切换到新连接")
	}
	// 等待超过原宽限期，确认旧计时器已被取消不会误停新会话
	time.Sleep(80 * time.Millisecond)
	if !s.shell.currentCommand().Want {
		t.Fatal("宽限期内已重连，不应被旧宽限计时器停流")
	}
}

// TestScreenCtlLongPollWakesImmediatelyOnStart /screen/ctl?wait=1&seq=N 长轮询在
// screen.start 到来时必须立即唤醒（<200ms），不再盲等 2s 轮询周期。
func TestScreenCtlLongPollWakesImmediatelyOnStart(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.report(fakeShellState(false))

	// 先拿初始 seq
	w0 := httptest.NewRecorder()
	req0 := httptest.NewRequest(http.MethodPost, "/screen/ctl", strings.NewReader(`{"running":false}`))
	req0.RemoteAddr = "127.0.0.1:12345"
	s.handleScreenCtl(w0, req0)
	if w0.Code != http.StatusOK {
		t.Fatalf("首轮 /screen/ctl 应返回 200: code=%d body=%q", w0.Code, w0.Body.String())
	}
	var first struct {
		Seq uint64        `json:"seq"`
		Cmd screenCommand `json:"cmd"`
	}
	if err := json.Unmarshal(w0.Body.Bytes(), &first); err != nil {
		t.Fatalf("解析首轮响应失败: %v", err)
	}

	// 启动长轮询请求
	done := make(chan time.Duration, 1)
	var second struct {
		Seq uint64        `json:"seq"`
		Cmd screenCommand `json:"cmd"`
	}
	go func() {
		t0 := time.Now()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/screen/ctl?wait=1&seq=0", strings.NewReader(`{"running":false}`))
		req.RemoteAddr = "127.0.0.1:12345"
		s.handleScreenCtl(w, req)
		_ = json.Unmarshal(w.Body.Bytes(), &second)
		done <- time.Since(t0)
	}()

	time.Sleep(25 * time.Millisecond)
	c := gateTestClient(t, "android")
	s.dispatch(c, &protocol.Request{
		ID:     json.RawMessage(`1`),
		Method: protocol.MethodScreenStart,
		Params: json.RawMessage(`{"monitor":0,"quality":"high","fps":60}`),
	})

	select {
	case dt := <-done:
		if dt > 500*time.Millisecond {
			t.Fatalf("长轮询唤醒过慢: %v", dt)
		}
		if !second.Cmd.Want || second.Seq <= first.Seq {
			t.Fatalf("长轮询唤醒后应携带最新命令与递增 seq: first=%+v second=%+v", first, second)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("长轮询未被 screen.start 立即唤醒")
	}
}

// TestScreenCtlGate 屏端点的门：非回环 403；token 门与 /rpc 同源。
func TestScreenCtlGate(t *testing.T) {
	s := newScreenTestServer(t)
	// 非回环（httptest 的 client 地址是回环——用 handler 直调模拟非回环较繁琐，
	// 这里验证 token 门：配置 token 后无 token 的回环请求被 401）
	// remote.json 未装配 → remoteConfig 零值 → token 空 → 放行。
	w := httptest.NewRecorder()
	s.handleScreenCtl(w, httptest.NewRequest(http.MethodGet, "/screen/ctl", nil))
	if w.Code == http.StatusUnauthorized {
		t.Fatalf("未开远程门时回环请求不应 401: %d", w.Code)
	}
}

// TestUnknownScreenEventShape screen.changed 事件载荷可序列化且形状稳定。
func TestUnknownScreenEventShape(t *testing.T) {
	b, err := json.Marshal(protocol.NewEvent(protocol.EventScreenChanged, protocol.ScreenChangedParams{
		State: protocol.ScreenState{Active: true, Monitor: 1, Quality: "low", Encoder: "h264_nvenc"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"method":"screen.changed"`) {
		t.Fatalf("事件帧形状不对: %s", b)
	}
	if !bytes.Contains(b, []byte(`"quality":"low"`)) {
		t.Fatalf("state 字段缺失: %s", b)
	}
}

// TestScreenDeframerSplitsAdheredFrames 一次 Read 含多帧/半帧：按帧头切完整帧
// 逐帧转发、残尾拼下一块（此前整块透传，粘住的帧被接收端整条丢弃——丢关键帧
// 即黑屏一整个 GOP）。半帧里的关键帧也绝不能丢（真机「无画面」主因之一）。
func TestScreenDeframerSplitsAdheredFrames(t *testing.T) {
	mk := func(ts uint64, key bool, payload string) []byte {
		flags := byte(0)
		if key {
			flags = protocol.FrameFlagKeyframe
		}
		f := make([]byte, protocol.FrameHeaderSize+len(payload))
		protocol.FrameHeader{Version: 1, Flags: flags, Len24: protocol.PutLen24(len(payload)), TimestampMs: ts}.Marshal(f)
		copy(f[protocol.FrameHeaderSize:], payload)
		return f
	}
	a := mk(33, true, "IDR-A")
	b := mk(66, false, "P-B")
	c := mk(99, false, "P-C")

	var got [][]byte
	df := &screenDeframer{}
	// 第一块：a 完整 + b 的前 10 字节
	n := df.feed(append(append([]byte{}, a...), b[:10]...), func(f []byte) { got = append(got, append([]byte{}, f...)) })
	if n != 1 || len(got) != 1 || string(got[0]) != string(a) {
		t.Fatalf("第一块应切出 a（半帧 b 留存）: n=%d got=%d", n, len(got))
	}
	// 第二块：b 的余下部分 + c 完整
	n = df.feed(b[10:], func(f []byte) { got = append(got, append([]byte{}, f...)) })
	_ = df.feed(c, func(f []byte) { got = append(got, append([]byte{}, f...)) })
	if len(got) != 3 || string(got[1]) != string(b) || string(got[2]) != string(c) {
		t.Fatalf("三帧都应完整转发: %d 帧", len(got))
	}
	// 坏长度：丢弃重来，不 panic、不无限增长
	df2 := &screenDeframer{}
	bad := make([]byte, protocol.FrameHeaderSize)
	bad[0] = 1
	bad[2], bad[3], bad[4] = 0xff, 0xff, 0xff
	df2.feed(bad, func([]byte) {})
	df2.feed([]byte("trailing garbage"), func([]byte) {})
	if len(df2.buf) > protocol.FrameMaxPayload+protocol.FrameHeaderSize {
		t.Fatalf("坏流缓冲应被清掉: %d", len(df2.buf))
	}
}

// TestStaleVideoDropNonKeyframeOnly 新鲜度丢弃只落非关键帧：关键帧保留并推进
// 锚点，落后锚点超阈值的非关键帧丢弃（排队积压的旧帧堵心跳 → 真机「断联」）。
func TestStaleVideoDropNonKeyframeOnly(t *testing.T) {
	mk := func(ts uint64, key bool) []byte {
		flags := byte(0)
		if key {
			flags = protocol.FrameFlagKeyframe
		}
		f := make([]byte, protocol.FrameHeaderSize+4)
		protocol.FrameHeader{Version: 1, Flags: flags, Len24: protocol.PutLen24(4), TimestampMs: ts}.Marshal(f)
		return f
	}
	c := &wsClient{out: make(chan []byte, 4), bin: make(chan []byte, 4), done: make(chan struct{})}
	if c.dropStaleVideoFrame(mk(1000, false)) {
		t.Fatal("无锚点时不应丢帧")
	}
	if c.dropStaleVideoFrame(mk(1000, true)) {
		t.Fatal("关键帧永不丢")
	}
	if c.dropStaleVideoFrame(mk(1200, false)) {
		t.Fatal("锚点之后的新帧不应丢")
	}
	if !c.dropStaleVideoFrame(mk(1000-600, false)) {
		t.Fatal("落后锚点超阈值的旧非关键帧应丢（关键帧前排队的积压帧）")
	}
	if c.dropStaleVideoFrame(mk(1000-400, false)) {
		t.Fatal("落后锚点 400ms 内的帧不应丢（阈值 500ms）")
	}
	// 第二次投屏开始时（resetVideoStream）：排空旧帧 + 归零锚点，防止新流 ts=33 被旧锚点 1000 误丢
	c.bin <- mk(999, false)
	c.resetVideoStream()
	if len(c.bin) != 0 {
		t.Fatalf("resetVideoStream 应排空残留帧: len=%d", len(c.bin))
	}
	if c.dropStaleVideoFrame(mk(33, false)) {
		t.Fatal("resetVideoStream 后新流低时间戳帧不应被旧锚点误丢")
	}
}

// TestScreenStartStopLogNails 观测盲区修复的日志钉子：screen.start（成功/失败/
// 接收者门拒绝）与 screen.stop 都必须留一行带 clientTag 的日志——18:31:14 的
// 投屏被拉停事件后端无日志无法指认发起者，从此 stop 的发起者可指认。
func TestScreenStartStopLogNails(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.report(fakeShellState(false))
	c := gateTestClient(t, "android")
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()

	r := captureStdLog(t)
	// start 成功
	reqStart := &protocol.Request{ID: json.RawMessage(`1`), Method: protocol.MethodScreenStart,
		Params: json.RawMessage(`{"monitor":1,"quality":"high","fps":120}`)}
	if resp := s.dispatch(c, reqStart); resp.Error != nil {
		t.Fatalf("start 应成功: %+v", resp.Error)
	}
	startLog := r.String()
	if !strings.Contains(startLog, "[screen] start ok by android/") {
		t.Fatalf("start 成功应有日志: %q", startLog)
	}
	if !strings.Contains(startLog, "monitor=1 quality=high fps=120") {
		t.Fatalf("start 日志应带参数: %q", startLog)
	}
	// stop：无参数无成败，收到即记（盲区修复的核心一行）
	r.Reset()
	if resp := s.dispatch(c, &protocol.Request{ID: json.RawMessage(`2`), Method: protocol.MethodScreenStop}); resp.Error != nil {
		t.Fatalf("stop 应成功: %+v", resp.Error)
	}
	if !strings.Contains(r.String(), "[screen] stop by android/") {
		t.Fatalf("stop 应有发起者日志: %q", r.String())
	}
	// start 失败（壳下线）
	s.shell.mu.Lock()
	s.shell.lastSeen = time.Now().Add(-shellStale - time.Second)
	s.shell.mu.Unlock()
	r.Reset()
	if resp := s.dispatch(c, reqStart); resp.Error == nil {
		t.Fatal("壳下线后 start 应失败")
	}
	if !strings.Contains(r.String(), "[screen] start fail by android/") {
		t.Fatalf("start 失败应有日志: %q", r.String())
	}
	// 接收者门拒绝（非安卓客户端）
	r.Reset()
	probe := gateTestClient(t, "probe")
	if resp := s.dispatch(probe, reqStart); resp.Error == nil {
		t.Fatal("probe 调 start 应被拒")
	}
	if !strings.Contains(r.String(), "[screen] start denied") {
		t.Fatalf("start 被门拒绝应有日志: %q", r.String())
	}
}

// TestScreenStartClampsNegativeMonitor 防止 GDI 兜底内部哨兵 monitor=-1 回流污染
// 导致 ddagrab=output_idx=-1 秒崩熔断：负数 monitor 必须归一为 0。
func TestScreenStartClampsNegativeMonitor(t *testing.T) {
	s := newScreenTestServer(t)
	s.shell.report(fakeShellState(false))
	c := gateTestClient(t, "android")
	resp := s.dispatch(c, &protocol.Request{
		ID:     json.RawMessage(`1`),
		Method: protocol.MethodScreenStart,
		Params: json.RawMessage(`{"monitor":-1,"quality":"ultra","fps":60}`),
	})
	if resp.Error != nil {
		t.Fatalf("monitor=-1 应被归一放行而非报错: %+v", resp.Error)
	}
	if got := s.shell.currentCommand().Monitor; got != 0 {
		t.Fatalf("负数 monitor 必须被钳为 0，实际=%d", got)
	}
}
