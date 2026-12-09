package tools

import (
	"io"
	"sync"
)

const syncBufferCap = 2 * 1024 * 1024 // 单次前台命令内存缓冲上限 2MB，防失控输出 OOM

// syncBuffer 是并发安全且有界的环形字节缓冲，Bytes 返回独立拷贝避免与残留子进程并发读写。
// 未满 syncBufferCap 前按需增长；满后原地覆写最旧字节（O(len(p))，彻底消除每块 2MB 重分配）。
type syncBuffer struct {
	mu      sync.Mutex
	buf     []byte
	head    int // 环形模式下最旧字节下标（full=true 时生效）
	full    bool
	dropped int
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.full {
		if len(b.buf)+len(p) <= syncBufferCap {
			b.buf = append(b.buf, p...)
			return len(p), nil
		}
		// 首次超过上限：分配固定 syncBufferCap 环形槽并拷贝最近 syncBufferCap 字节。
		ring := make([]byte, syncBufferCap)
		if len(p) >= syncBufferCap {
			b.dropped += len(b.buf) + len(p) - syncBufferCap
			copy(ring, p[len(p)-syncBufferCap:])
		} else {
			keepOld := syncBufferCap - len(p)
			dropOld := len(b.buf) - keepOld
			b.dropped += dropOld
			n := copy(ring, b.buf[dropOld:])
			copy(ring[n:], p)
		}
		b.buf = ring
		b.head = 0
		b.full = true
		return len(p), nil
	}
	// 已满环形模式：原地覆写最旧区间。
	b.dropped += len(p)
	if len(p) >= syncBufferCap {
		copy(b.buf, p[len(p)-syncBufferCap:])
		b.head = 0
		return len(p), nil
	}
	first := min(len(p), syncBufferCap-b.head)
	copy(b.buf[b.head:], p[:first])
	if first < len(p) {
		copy(b.buf[0:], p[first:])
	}
	b.head = (b.head + len(p)) % syncBufferCap
	return len(p), nil
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.full {
		out := make([]byte, len(b.buf))
		copy(out, b.buf)
		return out
	}
	out := make([]byte, syncBufferCap)
	n := copy(out, b.buf[b.head:])
	copy(out[n:], b.buf[:b.head])
	// 环形截断可能落在多字节 UTF-8 字符中间，跳过前导续字节保合法 UTF-8。
	skip := 0
	for skip < len(out) && (out[skip]&0xC0) == 0x80 {
		skip++
	}
	if skip > 0 {
		return out[skip:]
	}
	return out
}

// promotableWriter 用于前台同步命令平滑升级为后台任务：
// 升级前写入内存缓冲；一旦升级，原子地把已有输出刷入后台任务句柄并直通后续写入，零字节丢失。
type promotableWriter struct {
	mu     sync.Mutex
	buf    syncBuffer
	target io.Writer
}

func (w *promotableWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	t := w.target
	if t == nil {
		n, err := w.buf.Write(p)
		w.mu.Unlock()
		return n, err
	}
	w.mu.Unlock()
	return t.Write(p)
}

func (w *promotableWriter) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Bytes()
}

// Promote 把已缓冲的输出原子转交给后台目标，后续 Write 直接流向目标。
func (w *promotableWriter) Promote(target io.Writer) []byte {
	w.mu.Lock()
	snapshot := w.buf.Bytes()
	w.target = target
	w.mu.Unlock()
	if len(snapshot) > 0 && target != nil {
		_, _ = target.Write(snapshot)
	}
	return snapshot
}
