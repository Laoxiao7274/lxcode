// 会话内上下文段（/clear 分隔）：
//   - activeSegmentRows：切出最后一个 segment_break 之后的活跃段（Load / AppendCheckpoint / RewindTo 共用）；
//   - ListSegments：沿当前 leaf 路径扫描轻量列，返回各段摘要（历史段折叠、活跃段展开）；
//   - LoadSegment：按 [startSeq, endSeq] 懒加载单个历史段的 surface 消息。
package store

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// sliceAfterSegmentBreak 找到最后一个 segment_break 行并返回其后的行切片；
// hitBreak=true 表示路径中存在分界线。
func sliceAfterSegmentBreak(rows []rowData) (out []rowData, hitBreak bool) {
	lastBreak := -1
	for i, r := range rows {
		if r.segmentBreak {
			lastBreak = i
		}
	}
	if lastBreak < 0 {
		return rows, false
	}
	return rows[lastBreak+1:], true
}

// activeSegmentRows 返回最后一个 segment_break 之后的活跃段行集（无分界线时原样返回）。
func activeSegmentRows(rows []rowData) []rowData {
	out, _ := sliceAfterSegmentBreak(rows)
	return out
}

// ListSegments 沿当前 leaf 路径切分出全部上下文段摘要（按顺序从早到晚，最后一段 Active=true）。
// 单段且无消息时返回 nil；无 segment_break 的普通会话返回 1 段（Active=true）。
func (s *Store) ListSegments(id string) ([]sessiondata.SegmentInfo, error) {
	leaf, err := s.LeafSeq(id)
	if err != nil {
		return nil, err
	}
	if leaf <= 0 {
		return nil, nil
	}
	// O(1) 快路径：通过 idx_messages_segbreak 部分索引探测本会话是否曾有 /clear 分界线。
	// 99% 会话从未 /clear，走此快路径免去全会话递归 CTE 与逐行 substr(content,1,120) 回表扫描。
	var hasBreak int
	err = s.db.QueryRow(`SELECT 1 FROM messages WHERE session_id = ? AND segment_break = 1 LIMIT 1`, id).Scan(&hasBreak)
	if err == sql.ErrNoRows {
		var startSeq sql.NullInt64
		if err := s.db.QueryRow(`SELECT MIN(seq) FROM messages WHERE session_id = ?`, id).Scan(&startSeq); err != nil || !startSeq.Valid {
			return nil, err
		}
		var turns int
		_ = s.db.QueryRow(
			`SELECT COUNT(*) FROM messages WHERE session_id = ? AND interrupted = 0 AND role = 'user' AND checkpoint = 0 AND notice = 0 AND segment_break = 0`,
			id,
		).Scan(&turns)
		var firstSummary string
		_ = s.db.QueryRow(
			`SELECT substr(content, 1, 120) FROM messages WHERE session_id = ? AND role = 'user' AND checkpoint = 0 AND notice = 0 AND segment_break = 0 ORDER BY seq ASC LIMIT 1`,
			id,
		).Scan(&firstSummary)
		title := clipTitle(oneLine(firstSummary))
		if strings.TrimSpace(title) == "" {
			title = "对话段 1"
		}
		return []sessiondata.SegmentInfo{{
			Index:    1,
			StartSeq: startSeq.Int64,
			EndSeq:   leaf,
			Turns:    turns,
			Title:    title,
			Active:   true,
		}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("探测会话 %s 分段失败: %w", id, err)
	}
	rows, err := s.db.Query(`WITH RECURSIVE reach(seq, parent_seq) AS (
			SELECT seq, parent_seq FROM messages WHERE session_id = ? AND seq = ?
			UNION
			SELECT m.seq, m.parent_seq FROM messages m JOIN reach r ON m.seq = r.parent_seq
			 WHERE m.session_id = ?
		)
		SELECT seq, role, checkpoint, notice, segment_break, substr(content, 1, 120)
		  FROM messages
		 WHERE session_id = ? AND seq IN (SELECT seq FROM reach)
		 ORDER BY seq`, id, int(leaf), id, id)
	if err != nil {
		return nil, fmt.Errorf("查询会话 %s 的对话段失败: %w", id, err)
	}
	defer rows.Close()

	var segs []sessiondata.SegmentInfo
	cur := sessiondata.SegmentInfo{Index: 1}
	hasContent := false

	for rows.Next() {
		var seq int64
		var role, summary string
		var cp, notice, segBreak int
		if err := rows.Scan(&seq, &role, &cp, &notice, &segBreak, &summary); err != nil {
			return nil, fmt.Errorf("读对话段行失败: %w", err)
		}
		if segBreak == 1 {
			if hasContent || cur.BreakSeq > 0 {
				segs = append(segs, cur)
			}
			cur = sessiondata.SegmentInfo{
				Index:    len(segs) + 1,
				BreakSeq: seq,
				Handoff:  oneLine(summary),
			}
			hasContent = false
			continue
		}
		hasContent = true
		if cur.StartSeq == 0 {
			cur.StartSeq = seq
		}
		cur.EndSeq = seq
		if role == "user" && cp == 0 && notice == 0 {
			cur.Turns++
			if cur.Title == "" {
				cur.Title = clipTitle(oneLine(summary))
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if hasContent || cur.BreakSeq > 0 {
		segs = append(segs, cur)
	}
	if len(segs) == 0 {
		return nil, nil
	}
	for i := range segs {
		if strings.TrimSpace(segs[i].Title) == "" {
			if segs[i].Handoff != "" {
				segs[i].Title = clipTitle(segs[i].Handoff)
			} else {
				segs[i].Title = fmt.Sprintf("对话段 %d", segs[i].Index)
			}
		}
	}
	segs[len(segs)-1].Active = true
	return segs, nil
}

// LoadSegment 按 [startSeq, endSeq] 懒加载当前路径内某一段的 surface 消息（不含 segment_break 行）。
func (s *Store) LoadSegment(id string, startSeq, endSeq int64) ([]llm.Message, error) {
	if startSeq <= 0 || endSeq < startSeq {
		return []llm.Message{}, nil
	}
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM sessions WHERE id = ?`, id).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("会话 %s 不存在", id)
		}
		return nil, fmt.Errorf("查询会话 %s 失败: %w", id, err)
	}
	leaf, err := s.LeafSeq(id)
	if err != nil {
		return nil, err
	}
	if leaf <= 0 {
		return []llm.Message{}, nil
	}
	rows, err := s.db.Query(`WITH RECURSIVE reach(seq, parent_seq) AS (
			SELECT seq, parent_seq FROM messages WHERE session_id = ? AND seq = ?
			UNION
			SELECT m.seq, m.parent_seq FROM messages m JOIN reach r ON m.seq = r.parent_seq
			 WHERE m.session_id = ?
		)
		SELECT `+messageCols+` FROM messages
		 WHERE session_id = ? AND seq IN (SELECT seq FROM reach)
		   AND seq >= ? AND seq <= ? AND segment_break = 0
		 ORDER BY seq`, id, int(leaf), id, id, int(startSeq), int(endSeq))
	if err != nil {
		return nil, fmt.Errorf("查询会话 %s 的对话段消息失败: %w", id, err)
	}
	scanned, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	return messagesOf(surfaceRows(scanned)), nil
}
