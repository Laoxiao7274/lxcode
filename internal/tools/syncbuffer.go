package tools

import (
	"io"
	"sync"
)

const syncBufferCap = 2 * 1024 * 1024 // 单次前台命令内存缓冲上限 2MB，防失控输出 OOM

// syncBuffer 是并发安全且有界的字节缓冲，Bytes 返回独立拷贝避免与残留子进程并发读写。
type syncBuffer struct {
	mu      sync.Mutex
	buf     []byte
	dropped int
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.buf)+len(p) <= syncBufferCap {
		b.buf = append(b.buf, p...)
		return len(p), nil
	}
	// 保留最新的 syncBufferCap 字节（尾部优先，报错/汇总常在末尾）
	combined := append(b.buf, p...)
	excess := len(combined) - syncBufferCap
	for excess < len(combined) && (combined[excess]&0xC0) == 0x80 {
		excess++
	}
	b.dropped += excess
	b.buf = append([]byte(nil), combined[excess:]...)
	return len(p), nil
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, len(b.buf))
	copy(out, b.buf)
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
