// image_offload.go —— 历史图片卸载（对齐 DSH 0.2 compaction-image-offload）。
//
// 当对话积累大量历史图片逼近上下文或多模态预算上限时，优先把早期消息里的图片引用
// 替换为只读文件路径占位文本，保住全部文字历史而不盲目触发整段压缩。
package agent

import (
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/llm"
)

const imageOffloadKeepRecent = 2

// offloadHistoricalImages 把历史中较早的图片引用替换为路径占位文本，保留最近 keepRecent 张。
// 返回更新后的副本、被卸载图片数量以及对应的消息下标集合。
func offloadHistoricalImages(history []llm.Message, keepRecent int) ([]llm.Message, int, []int) {
	if keepRecent < 0 {
		keepRecent = 0
	}
	totalImgs := 0
	for _, m := range history {
		totalImgs += len(m.Images)
	}
	if totalImgs <= keepRecent {
		return history, 0, nil
	}
	toOffload := totalImgs - keepRecent
	out := make([]llm.Message, len(history))
	copy(out, history)

	offloaded := 0
	var touched []int
	for i := range out {
		if offloaded >= toOffload || len(out[i].Images) == 0 {
			continue
		}
		remain := toOffload - offloaded
		var drop []llm.ImageRef
		var keep []llm.ImageRef
		if len(out[i].Images) <= remain {
			drop = out[i].Images
		} else {
			drop = out[i].Images[:remain]
			keep = append([]llm.ImageRef(nil), out[i].Images[remain:]...)
		}
		var notes []string
		for _, img := range drop {
			label := img.Path
			if label == "" {
				label = img.Mime
			}
			if label == "" {
				label = "历史图片"
			}
			notes = append(notes, fmt.Sprintf("[已卸载历史图片: %s（需要再看时可重新读取）]", label))
		}
		msg := out[i]
		msg.Images = keep
		if msg.Content != "" {
			msg.Content = msg.Content + "\n" + strings.Join(notes, "\n")
		} else {
			msg.Content = strings.Join(notes, "\n")
		}
		out[i] = msg
		offloaded += len(drop)
		touched = append(touched, i)
	}
	return out, offloaded, touched
}
