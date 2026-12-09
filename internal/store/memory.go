package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

const memorySchemaSQL = `
CREATE TABLE IF NOT EXISTS project_memories (
	id             TEXT PRIMARY KEY,
	workspace      TEXT NOT NULL DEFAULT '',
	kind           TEXT NOT NULL DEFAULT 'semantic',
	title          TEXT NOT NULL,
	content        TEXT NOT NULL,
	tags           TEXT NOT NULL DEFAULT '[]',
	source_session TEXT NOT NULL DEFAULT '',
	hits           INTEGER NOT NULL DEFAULT 0,
	created_at     INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memories_ws_updated ON project_memories(workspace, updated_at DESC);
`

func newMemoryID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "mem_" + hex.EncodeToString(b[:])
}

// SaveMemory 写入或更新一条跨会话记忆（按 id 或同 workspace+title 幂等覆盖，防止重复堆砌）。
func (s *Store) SaveMemory(item sessiondata.MemoryItem) (sessiondata.MemoryItem, error) {
	title := strings.TrimSpace(item.Title)
	content := strings.TrimSpace(item.Content)
	if title == "" || content == "" {
		return sessiondata.MemoryItem{}, fmt.Errorf("title 与 content 不能为空")
	}
	kind := strings.TrimSpace(item.Kind)
	if kind == "" {
		kind = "semantic"
	}
	now := time.Now().UTC()
	nowUnix := now.Unix()

	id := strings.TrimSpace(item.ID)
	if id == "" {
		// 按 (workspace, title) 复用已有 id，避免模型重复写入同标题记忆
		var existing string
		if err := s.db.QueryRow(
			`SELECT id FROM project_memories WHERE workspace = ? AND lower(title) = lower(?) LIMIT 1`,
			item.Workspace, title,
		).Scan(&existing); err == nil && existing != "" {
			id = existing
		} else {
			id = newMemoryID()
		}
	}
	tagsJSON, _ := json.Marshal(item.Tags)
	if len(item.Tags) == 0 {
		tagsJSON = []byte("[]")
	}

	_, err := s.db.Exec(`
		INSERT INTO project_memories (id, workspace, kind, title, content, tags, source_session, hits, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			workspace = excluded.workspace,
			kind = excluded.kind,
			title = excluded.title,
			content = excluded.content,
			tags = excluded.tags,
			source_session = CASE WHEN excluded.source_session != '' THEN excluded.source_session ELSE project_memories.source_session END,
			updated_at = excluded.updated_at
	`, id, item.Workspace, kind, title, content, string(tagsJSON), item.SourceSession, nowUnix, nowUnix)
	if err != nil {
		return sessiondata.MemoryItem{}, fmt.Errorf("保存长期记忆失败: %w", err)
	}
	item.ID = id
	item.Kind = kind
	item.Title = title
	item.Content = content
	item.UpdatedAt = now
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	return item, nil
}

// ListMemories 列出指定项目（含全局 workspace=""）的跨会话记忆，项目记忆排在全局之前。
func (s *Store) ListMemories(workspace string, limit int) ([]sessiondata.MemoryItem, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var query string
	var args []any
	if workspace != "" {
		query = `SELECT id, workspace, kind, title, content, tags, source_session, hits, created_at, updated_at
			FROM project_memories
			WHERE workspace = ? OR workspace = ''
			ORDER BY CASE WHEN workspace = ? THEN 0 ELSE 1 END, updated_at DESC, id ASC
			LIMIT ?`
		args = []any{workspace, workspace, limit}
	} else {
		query = `SELECT id, workspace, kind, title, content, tags, source_session, hits, created_at, updated_at
			FROM project_memories
			WHERE workspace = ''
			ORDER BY updated_at DESC, id ASC
			LIMIT ?`
		args = []any{limit}
	}
	return s.scanMemories(query, args...)
}

// SearchMemories 按关键词多词匹配项目与全局记忆，并累加命中计数。
func (s *Store) SearchMemories(workspace, q string, limit int) ([]sessiondata.MemoryItem, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	all, err := s.ListMemories(workspace, 200)
	if err != nil {
		return nil, err
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(q)))
	if len(terms) == 0 {
		if len(all) > limit {
			all = all[:limit]
		}
		return all, nil
	}
	var matched []sessiondata.MemoryItem
	for _, it := range all {
		hay := strings.ToLower(it.Title + " " + it.Content + " " + strings.Join(it.Tags, " ") + " " + it.Kind)
		ok := true
		for _, term := range terms {
			if !strings.Contains(hay, term) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, it)
			if len(matched) >= limit {
				break
			}
		}
	}
	for _, it := range matched {
		_, _ = s.db.Exec(`UPDATE project_memories SET hits = hits + 1 WHERE id = ?`, it.ID)
	}
	return matched, nil
}

// DeleteMemory 删除指定 id 的记忆条目。
func (s *Store) DeleteMemory(id string) error {
	res, err := s.db.Exec(`DELETE FROM project_memories WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("未找到记忆条目 %q", id)
	}
	return nil
}

// FormatMemoriesForPrompt 为会话轮首生成稳定排序、限长（<=1500 runes）的长期记忆上下文段。
func (s *Store) FormatMemoriesForPrompt(workspace string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 1500
	}
	items, err := s.ListMemories(workspace, 20)
	if err != nil || len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("以下为跨会话持久化的项目/用户长期记忆（经先前会话验证，供直接参考；若与最新代码冲突以代码为准，可用 memory 工具更新或删除）：\n")
	for _, it := range items {
		scope := "全局"
		if it.Workspace != "" {
			scope = "项目"
		}
		line := fmt.Sprintf("- [%s/%s] %s：%s\n", scope, it.Kind, it.Title, it.Content)
		if len([]rune(b.String()))+len([]rune(line)) > maxRunes {
			break
		}
		b.WriteString(line)
	}
	return strings.TrimSpace(b.String())
}

func (s *Store) scanMemories(query string, args ...any) ([]sessiondata.MemoryItem, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sessiondata.MemoryItem
	for rows.Next() {
		var it sessiondata.MemoryItem
		var tagsRaw string
		var createdUnix, updatedUnix int64
		if err := rows.Scan(&it.ID, &it.Workspace, &it.Kind, &it.Title, &it.Content,
			&tagsRaw, &it.SourceSession, &it.Hits, &createdUnix, &updatedUnix); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsRaw), &it.Tags)
		it.CreatedAt = time.Unix(createdUnix, 0).UTC()
		it.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
		out = append(out, it)
	}
	return out, rows.Err()
}
