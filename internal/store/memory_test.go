package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

func TestStoreMemoriesCRUDAndPromptFormat(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	m1, err := st.SaveMemory(sessiondata.MemoryItem{
		Workspace: "proj-1",
		Kind:      "pitfall",
		Title:     "Windows SQLite 禁用 mmap_size",
		Content:   "modernc.org/sqlite 在 Windows 上启用 mmap_size 会导致 Close wal_checkpoint 死锁",
		Tags:      []string{"sqlite", "windows"},
	})
	if err != nil || m1.ID == "" {
		t.Fatalf("SaveMemory 失败: %+v %v", m1, err)
	}
	// 同标题覆盖应复用 id，不重复插入
	m1Upd, err := st.SaveMemory(sessiondata.MemoryItem{
		Workspace: "proj-1",
		Kind:      "pitfall",
		Title:     "Windows SQLite 禁用 mmap_size",
		Content:   "更新后的结论：只保留 cache_size(-8192)",
		Tags:      []string{"sqlite"},
	})
	if err != nil || m1Upd.ID != m1.ID {
		t.Fatalf("同标题记忆应幂等复用 id: first=%s second=%s err=%v", m1.ID, m1Upd.ID, err)
	}
	// 全局偏好记忆
	_, err = st.SaveMemory(sessiondata.MemoryItem{
		Workspace: "",
		Kind:      "preference",
		Title:     "回复语言",
		Content:   "始终使用简洁中文",
	})
	if err != nil {
		t.Fatal(err)
	}

	hits, err := st.SearchMemories("proj-1", "sqlite cache_size", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != m1.ID {
		t.Fatalf("SearchMemories 应命中更新后的记忆: %+v %v", hits, err)
	}

	prompt := st.FormatMemoriesForPrompt("proj-1", 1500)
	if !strings.Contains(prompt, "cache_size(-8192)") || !strings.Contains(prompt, "简洁中文") {
		t.Fatalf("FormatMemoriesForPrompt 应同时含项目记忆与全局记忆:\n%s", prompt)
	}

	if err := st.DeleteMemory(m1.ID); err != nil {
		t.Fatalf("DeleteMemory 失败: %v", err)
	}
}
