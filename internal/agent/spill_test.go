package agent

import (
	"os"
	"strings"
	"testing"
)

func TestBoundToolOutputSpillBudgets(t *testing.T) {
	sid := "spill-test-" + strings.ReplaceAll(t.TempDir(), `\`, "-")
	t.Cleanup(func() { _ = os.RemoveAll(spillDirOf(sid)) })

	t.Run("bash spills at 16K keeping 25/75 head-tail and footer", func(t *testing.T) {
		head := strings.Repeat("H", 6000)
		mid := strings.Repeat("M", 12000)
		tail := strings.Repeat("T", 14000)
		full := head + mid + tail
		footer := "\n[exit=0]"
		got := boundToolOutput(sid, "c1", "bash", full, footer)
		if !strings.HasSuffix(got, footer) {
			t.Fatalf("footer 必须保留在末尾")
		}
		if !strings.Contains(got, "完整输出已保存至:") {
			t.Fatalf("bash > 16K 应落盘并附文件路径: %q", got[len(got)-200:])
		}
		if strings.Contains(got, strings.Repeat("M", 1000)) {
			t.Fatalf("中间段应被省略")
		}
		if !strings.HasPrefix(got, strings.Repeat("H", 4096)) {
			t.Fatalf("bash 头部应按 25%%(4096) 保留")
		}
		saved, err := os.ReadFile(spillDirOf(sid) + "/bash-c1.txt")
		if err != nil || string(saved) != full {
			t.Fatalf("落盘文件内容应完整一致: err=%v len=%d", err, len(saved))
		}
	})

	t.Run("web_fetch and search spill at 16K", func(t *testing.T) {
		body := strings.Repeat("X", 20000)
		for _, tool := range []string{"web_fetch", "search", "ripgrep", "db_query"} {
			got := boundToolOutput(sid, "c-"+tool, tool, body, "")
			if !strings.Contains(got, "完整输出已保存至:") {
				t.Fatalf("%s > 16K 应触发落盘", tool)
			}
		}
	})

	t.Run("regular tools stay inline between 16K and 32K", func(t *testing.T) {
		body := strings.Repeat("R", 20000)
		got := boundToolOutput(sid, "c-reg", "session_search", body, "")
		if got != body {
			t.Fatalf("常规工具在 32K 内不应落盘截断")
		}
	})

	t.Run("read_file is exempt from spill", func(t *testing.T) {
		body := strings.Repeat("F", 40000)
		got := boundToolOutput(sid, "c-rf", "read_file", body, "")
		if got != body {
			t.Fatalf("read_file 豁免落盘，不应截断")
		}
	})
}
