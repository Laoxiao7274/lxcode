// 消息读写与压缩检查点：写入、回放（Load/Latest）、影子区间与检查点落库。
// 回放只认 shadowed_seqs（影子掉的 seq 集合）——检查点按「落在它影子段原本
// 占据的位置上」重建，见 AGENTS.md §2.2。

package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/moyunteng/lxcode/internal/llm"
)

// AppendMsg 把一条消息追加到会话（事务：INSERT 消息 + UPDATE 会话时间戳），
// 返回 store 分配的序号（messages.seq，从 1 起）。
//
// 为什么要把序号回给调用方：前端要拿它当撤回锚点（chat.rewind 的 seq），而会话历史
// 有两条给前端的路径（chat.history 回放 / chat.userMessage 实时）——序号必须由**同一个
// 持有者**（这里）写进消息，两边各算一遍必然漂移（AGENTS.md §2.2 的同类教训：
// 同一屏两个数字互相矛盾）。
func (s *Store) AppendMsg(id string, m llm.Message) (int64, error) {
	toolCalls, err := json.Marshal(m.ToolCalls)
	if err != nil {
		return 0, fmt.Errorf("序列化工具调用失败: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("开事务失败: %w", err)
	}
	defer tx.Rollback() // 已提交时是 no-op
	// seq = 当前会话最大 seq + 1（单会话写入串行，无竞态窗口）
	var seq int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) + 1 FROM messages WHERE session_id = ?`, id).Scan(&seq); err != nil {
		return 0, fmt.Errorf("取序号失败: %w", err)
	}
	// 会话树（docs/session-tree.md §A.4）：**追加 = 沿当前叶前进**。
	//   parent = leaf_seq（0 = 新 root：用户在第一条消息之前「回到这里」再发消息，
	//            就是开一条与旧历史并列的新根分支——旧历史仍在，切回去就回来）
	//   然后 leaf_seq = 新 seq、leaf_len + 1（同一事务内）。
	// 注意**不要**写成 COALESCE(leaf, MAX(seq))：那会把新消息接回旧链尾，等于撤回失效。
	var leaf int
	if err := tx.QueryRow(`SELECT leaf_seq FROM sessions WHERE id = ?`, id).Scan(&leaf); err != nil {
		return 0, fmt.Errorf("读叶指针失败: %w", err)
	}
	// 标题懒维护：首条真实 user 消息截断（写入时算好，List 零计算）
	if m.Role == "user" && !m.Notice && !m.SegmentBreak {
		var title string
		if err := tx.QueryRow(`SELECT title FROM sessions WHERE id = ?`, id).Scan(&title); err != nil {
			return 0, fmt.Errorf("读标题失败: %w", err)
		}
		if title == "" {
			if _, err := tx.Exec(`UPDATE sessions SET title = ? WHERE id = ?`, clipTitle(m.Content), id); err != nil {
				return 0, fmt.Errorf("写标题失败: %w", err)
			}
		}
	}
	// 每轮生成的簿记（计时/用量/模型）随消息一起落库：刷新后 chat.history 回放的
	// 必须是同一份数字（只放内存的话用户一刷新就没了，而 live 与 replay 分叉正是
	// 本仓库反复踩过的坑）。
	// images 是图片**文件引用**的 JSON（视觉请求）：恒存引用不存 base64（分层纪律
	// 见 llm/images.go）。空串 = 无图（绝大多数消息）。
	images := ""
	if len(m.Images) > 0 {
		b, err := json.Marshal(m.Images)
		if err != nil {
			return 0, fmt.Errorf("序列化图片引用失败: %w", err)
		}
		images = string(b)
	}
	// attachments 是附件**引用 + 展示元数据**的 JSON（前端渲染附件卡——实时与
	// 回放同一份）。恒存引用不存 base64（与 images 同一条分层纪律）。
	// 空串 = 无附件（绝大多数消息）。
	attachments := ""
	if len(m.Attachments) > 0 {
		b, err := json.Marshal(m.Attachments)
		if err != nil {
			return 0, fmt.Errorf("序列化附件引用失败: %w", err)
		}
		attachments = string(b)
	}
	// usage_split 一律写 1：写这一行的是**认识拆分口径**的二进制（usage_tokens 真的是
	// 输出、输入侧三桶另记）。旧二进制写的行走列默认值 0 = 老口径（那时 usage_tokens
	// 是 provider 的 total_tokens）——折叠统计按这一位把两种口径分开（见 store.go 的
	// ALTER 注释与 stats.go 的 legacyUsageRow）。
	// interrupted 同理是**写边界的一位标记**：agent 在轮的错误出口（中断/失败）给
	// 这条 assistant 消息盖章，统计折叠按它把整行排除（数字本身照常落库）。
	if _, err := tx.Exec(
		`INSERT INTO messages (session_id, seq, parent_seq, role, content, reasoning, reasoning_sig, tool_calls, tool_call_id,
		                       first_token_ms, duration_ms, model, effort, usage_tokens, images, attachments,
		                       input_tokens, cache_read_tokens, cache_write_tokens, notice, usage_split, interrupted, segment_break)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		id, seq, leaf, m.Role, m.Content, m.ReasoningContent, m.ReasoningSignature, string(toolCalls), m.ToolCallID,
		m.FirstTokenMs, m.DurationMs, m.Model, m.Effort, m.UsageTokens, images, attachments,
		m.InputTokens, m.CacheReadTokens, m.CacheWriteTokens, boolInt(m.Notice), boolInt(m.Interrupted), boolInt(m.SegmentBreak),
	); err != nil {
		return 0, fmt.Errorf("写消息失败: %w", err)
	}
	// 叶指针前进 + 路径长度 +1（与 INSERT 同一事务：不允许「消息进去了但叶没动」）。
	if _, err := tx.Exec(`UPDATE sessions SET leaf_seq = ?, leaf_len = leaf_len + 1, updated_at = ? WHERE id = ?`,
		seq, nowNano(), id); err != nil {
		return 0, fmt.Errorf("更新叶指针失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	// 写后失效统计缓存（见 stats.go SessionStatsOf 的缓存注释）：这条 INSERT
	// 改变了折叠的输入（轮数/步数/用量桶都可能变）。
	s.statsCacheInvalidate(id)
	return int64(seq), nil
}

// Load 读出会话的**当前历史**（leaf 路径，按 surface 顺序）。会话不存在时报错
// （调用方 SwitchTo 依赖此语义区分「空会话」与「不存在」）。
//
// 会话树（docs/session-tree.md §A.3）：回放 = 「从 leaf 回溯到 root 的可达行」再套
// 现有的 surfaceRows（影子集合跳过 + 检查点锚点插入，一字不改）。单链会话
// （leaf = 最后一条）的结果与迁移前**逐字节一致**。
//
// 取数口用 readPathRows（SQL 递归回溯，只读路径上的行）而不是「全表 + Go 侧筛」：
// 分支化之后路径长度与表行数会越差越多，而大会话的行正文是 KB 级的。判定仍然只有
// surfaceRows 一份——SQL 只回答「哪些行可达」。
func (s *Store) Load(id string) ([]llm.Message, error) {
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM sessions WHERE id = ?`, id).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("会话 %s 不存在", id)
		}
		return nil, fmt.Errorf("查询会话 %s 失败: %w", id, err)
	}
	if !s.treeMigrated {
		// 未迁移的库（只在 Open 失败前的一瞬间可能存在）：旧语义 = 全表 surface。
		rows, err := s.readRows(id)
		if err != nil {
			return nil, err
		}
		return messagesOf(surfaceRows(activeSegmentRows(rows))), nil
	}
	leaf, err := s.LeafSeq(id)
	if err != nil {
		return nil, err
	}
	if leaf <= 0 {
		// 空路径（用户回到了第一条消息之前 / 新会话还没发消息）。
		// **不是**「回落全表」——那样等于把刚离开路径的历史又装回来。
		return []llm.Message{}, nil
	}
	rows, err := s.readPathRows(id, int(leaf))
	if err != nil {
		return nil, err
	}
	return messagesOf(surfaceRows(activeSegmentRows(rows))), nil
}

// LoadTail 读当前历史的**尾部/分页窗口**（surface 顺序，agent.TailLoader 的实现；
// 会话切换优化批 4：切会话只装载尾部窗口，第一次真正需要全量历史时——发送/撤回/
// 压缩——由 agent 层补载全量）。
//
// 语义：
//   - before ≤ 0：从 leaf 起（含）取路径尾部 n 行；
//   - before > 0：取 seq=before **之前**的路径行（不含锚点——分页窗口与已装载段
//     不重叠），至多 n 行；
//   - atRoot = 窗口已覆盖到路径根（前面没有更多历史；分页的 has_more 判据）。
//
// 影子/检查点语义与全量 Load **同一份判定**（surfaceRows，一字不改）：窗口是
// seq 连续的一段路径行，影子掉窗口行的检查点行必然也在窗口里（检查点 seq 大于
// 它影子的行、小于其后追加的行——seq 连续窗口必含它），所以窗口内的影子判定
// 与全量一致。检查点锚点在窗口边界之外时，surfaceRows 把它排在子集首位（锚点
// 语义的退化形态），由 agent 层的配对回退决定它进不进最终窗口。
//
// 返回**至多 n 行 surface 后的消息**（n 是行数预算：surface 只会减行——影子；
// 或加行——检查点。检查点加行使 surface 数可能略超 n，配对回退由 agent 层做）。
func (s *Store) LoadTail(id string, before int64, n int) (msgs []llm.Message, atRoot bool, err error) {
	seed := int(before)
	if before <= 0 {
		leaf, e := s.LeafSeq(id)
		if e != nil {
			return nil, false, e
		}
		if leaf <= 0 {
			return []llm.Message{}, true, nil // 空路径
		}
		seed = int(leaf)
	} else {
		// 分页锚点必须存在（agent 层传来的都是客户端见过的 seq）：坏号如实报错
		//（错误的 anchor 会切出重复或空洞的窗口——与 HistoryBefore 同一条纪律）。
		var exists int
		if err := s.db.QueryRow(`SELECT 1 FROM messages WHERE session_id = ? AND seq = ?`, id, before).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				return nil, false, fmt.Errorf("分页锚点 %d 不在会话 %s 里（会话可能已被撤回）", before, id)
			}
			return nil, false, fmt.Errorf("查询会话 %s 的分页锚点失败: %w", id, err)
		}
	}
	rows, err := queryPathRowsTail(s.db, id, seed, before <= 0, n)
	if err != nil {
		return nil, false, err
	}
	// atRoot = 取到的行数 < n（深度上限没触到 = 已回溯到根；n 行恰好取满时前面
	// 可能还有）。注意行数是路径行数——比 surface 数稳定（surface 受影子影响）。
	atRoot = len(rows) < n
	if sliced, hitBreak := sliceAfterSegmentBreak(rows); hitBreak {
		rows = sliced
		atRoot = true // 到达当前对话段起点，不再向上翻越历史段
	}
	return messagesOf(surfaceRows(rows)), atRoot, nil
}

// messagesOf 把行集拷成消息切片（空行集也返回**非 nil** 的空切片：wire 上是 `[]`
// 而不是 `null`，与改动前的载荷形状一致）。
func messagesOf(rows []rowData) []llm.Message {
	msgs := make([]llm.Message, 0, len(rows))
	for _, r := range rows {
		msgs = append(msgs, r.msg)
	}
	return msgs
}

// rowData 是一行消息（含压缩检查点的影子信息与会话树的父指针）。
type rowData struct {
	seq        int
	parentSeq  int // 会话树：父消息的 seq（0 = root，见 tree.go）
	msg        llm.Message
	checkpoint bool
	shadowed   []int // 检查点影子掉的 seq 集合（权威；空 = 不是检查点）
	notice     bool  // 注入的提示条（不是用户说的话——会话统计的轮数按它排除）
	usageSplit bool  // 这行的用量是**拆分口径**（usage_tokens 是输出）——老行是 total_tokens
	// interrupted：这一步没有完整跑完（用户中断/流中断/生成失败）——数字照常落库
	//（历史展示用），统计折叠把整行排除（写边界标记，agent 的轮错误出口盖章）。
	interrupted  bool
	segmentBreak bool // /clear 对话段分界线（之前的历史不再进入活跃 LLM 上下文）
}

// messageCols 是 messages 行读出的**唯一**列清单（按此顺序 Scan）。
//
// 为什么抽成常量（2026-12 批次 1）：readRows 与 readRowsTx 原先各写一遍 SELECT，
// 而它们已经漂移过——readRowsTx 漏了 images / attachments 两列（注释却写着「必须
// 逐字一致」），只因当时的调用方只读 seq/checkpoint/shadowed_seqs 才没暴露。
// 一份清单 + 一个扫描函数，从结构上消灭这类漂移（「写进去的与读出来的对不上」
// 是本仓库反复踩的坑）。
const messageCols = `seq, parent_seq, role, content, reasoning, reasoning_sig, tool_calls, tool_call_id,
	checkpoint, shadowed_seqs, first_token_ms, duration_ms, model, effort, usage_tokens, images, attachments,
	input_tokens, cache_read_tokens, cache_write_tokens, notice, usage_split, interrupted, segment_break`

// querier 是 *sql.DB 与 *sql.Tx 的公共读接口（同一份查询在两条路径上跑）。
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// scanRows 把消息行扫成 rowData（唯一一份扫描逻辑，与 messageCols 严格对应）。
func scanRows(rows *sql.Rows) ([]rowData, error) {
	defer rows.Close()
	var out []rowData
	for rows.Next() {
		var r rowData
		var toolCalls, shadowedSeqs, images, attachments string
		var cp, notice, usageSplit, interrupted, segBreak int
		if err := rows.Scan(&r.seq, &r.parentSeq, &r.msg.Role, &r.msg.Content, &r.msg.ReasoningContent,
			&r.msg.ReasoningSignature, &toolCalls, &r.msg.ToolCallID, &cp, &shadowedSeqs,
			&r.msg.FirstTokenMs, &r.msg.DurationMs, &r.msg.Model, &r.msg.Effort, &r.msg.UsageTokens, &images, &attachments,
			&r.msg.InputTokens, &r.msg.CacheReadTokens, &r.msg.CacheWriteTokens, &notice,
			&usageSplit, &interrupted, &segBreak); err != nil {
			return nil, fmt.Errorf("读消息行失败: %w", err)
		}
		// 序号随消息一起回给上层：前端拿它当撤回锚点（chat.rewind 的 seq），
		// 而「刷新后的历史」与「内存里的历史」必须给出同一个号（否则撤回会打偏）
		r.msg.Seq = int64(r.seq)
		// 父指针同理（会话树的边）：chat.history 直接回放 llm.Message，
		// 不回填的话前端拿不到父指针（批次 2 的 chat.tree 与分支视图要用）。
		r.msg.ParentSeq = int64(r.parentSeq)
		if toolCalls != "" && toolCalls != "[]" {
			if err := json.Unmarshal([]byte(toolCalls), &r.msg.ToolCalls); err != nil {
				return nil, fmt.Errorf("解析工具调用失败: %w", err)
			}
		}
		// 图片引用读回（'' = 无图——老行/纯文本消息，零影响）
		if images != "" && images != "[]" {
			if err := json.Unmarshal([]byte(images), &r.msg.Images); err != nil {
				return nil, fmt.Errorf("解析图片引用失败: %w", err)
			}
		}
		// 附件引用读回（'' = 无附件——老行/纯文本消息，零影响）
		if attachments != "" && attachments != "[]" {
			if err := json.Unmarshal([]byte(attachments), &r.msg.Attachments); err != nil {
				return nil, fmt.Errorf("解析附件引用失败: %w", err)
			}
		}
		r.checkpoint = cp == 1
		r.notice = notice == 1
		r.usageSplit = usageSplit == 1
		r.interrupted = interrupted == 1
		r.segmentBreak = segBreak == 1
		// 簿记位要**写回消息**（不只是留在 rowData 上）：Load 出来的历史必须与
		// 写进去的那条逐字段一致——本仓库的老坑就是"写进去的与读出来的对不上"
		//（漏这一行的表现是"内存里的历史少了这个位"，而库里其实有）
		r.msg.Notice = r.notice
		// interrupted 同理写回：agent 在续跑读回历史时能认出半截轮（而 wire 上
		// json:"-" 不发——前端不需要它）
		r.msg.Interrupted = r.interrupted
		r.msg.SegmentBreak = r.segmentBreak
		if r.checkpoint && shadowedSeqs != "" && shadowedSeqs != "[]" {
			if err := json.Unmarshal([]byte(shadowedSeqs), &r.shadowed); err != nil {
				return nil, fmt.Errorf("解析影子区间失败: %w", err)
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// readRows 读会话**全部**消息行（按 seq 升序）——写路径（落库算存活集、撤回、
// 迁移、统计）要全表；回放走 readPathRows（只取 leaf 可达的行）。
func (s *Store) readRows(id string) ([]rowData, error) {
	return queryRows(s.db, id)
}

// queryRows 是全表读的实现（readRows / readRowsTx 共用）。
func queryRows(q querier, id string) ([]rowData, error) {
	rows, err := q.Query(`SELECT `+messageCols+` FROM messages WHERE session_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, fmt.Errorf("查询会话 %s 失败: %w", id, err)
	}
	return scanRows(rows)
}

// readPathRows 只读**当前 leaf 路径上**的消息行（从 leaf 沿 parent_seq 回溯到 root
// 的可达集合，按 seq 升序）——回放（Load/Latest）的取数口。
//
// 为什么在 SQL 里做回溯（而不是像 pathRows 那样把全表拉进 Go 再筛）：大会话
// 53k 行时全表读要扫 KB 级正文（与 stats.go 记录的覆盖索引优化同一个理由），
// 而分支化之后「路径长度」与「表行数」会越差越多。递归 CTE 只取路径上的行。
//
// 与 pathRows 的分工（**判定只有一份，别在这里加第二套**）：
//   - 这里只回答「哪些行可达」（parent 链的传递闭包），**不判影子、不排检查点**；
//   - 影子集合跳过与检查点锚点插入仍然只由 surfaceRows 做。
//
// 等价性由 TestSQLPathMatchesGoReach 钉住：对同一份库，
// readPathRows(leaf) 必须与 pathRows 眼里的可达集逐 seq 相同（含检查点、含影子行）。
//
// 防御与 pathRows 同一条纪律：环用 UNION（去重）自然终止，断链（父指针指向不存在
// 的行）就停在那里——畸形数据不炸加载路径。
func (s *Store) readPathRows(id string, leaf int) ([]rowData, error) {
	return queryPathRows(s.db, id, leaf)
}

func queryPathRows(q querier, id string, leaf int) ([]rowData, error) {
	if leaf <= 0 {
		return nil, nil // 空路径（见 leaf_seq 的注释：0 不是「未知」）
	}
	rows, err := q.Query(`WITH RECURSIVE reach(seq, parent_seq) AS (
			SELECT seq, parent_seq FROM messages WHERE session_id = ? AND seq = ?
			UNION
			SELECT m.seq, m.parent_seq FROM messages m JOIN reach r ON m.seq = r.parent_seq
			 WHERE m.session_id = ?
		)
		SELECT `+messageCols+` FROM messages
		 WHERE session_id = ? AND seq IN (SELECT seq FROM reach)
		 ORDER BY seq`, id, leaf, id, id)
	if err != nil {
		return nil, fmt.Errorf("查询会话 %s 的路径失败: %w", id, err)
	}
	return scanRows(rows)
}

// tailPairingMargin 是尾部窗口取行时的**配对回退余量**（LoadTail）：窗口起点要
// 回退到工具配对平衡切点（agent 层 AnalyzeToolPairing 的不变量——切在 assistant
// 的 tool_calls 与它的 tool 结果之间是畸形历史），余量保证回退有行可退。
// 一轮的工具调用常见 <30 条，40 覆盖绝大多数；agent 层取数边界仍不平衡时按倍数
// 重取（bounded retry），这里只是第一跳的余量。
const tailPairingMargin = 40

// readPathRowsTail 读**当前 leaf 路径**的尾部 n 行（按 seq 降序取，返回升序），
// LoadTail（会话切换优化批 4：切会话不全量装载）的取数口。
//
// 与 readPathRows 的分工：那个回答「整条路径上哪些行可达」（Load 全量回放），
// 这个回答「路径**最后** n 行是什么」。实现上用递归 CTE 的**深度上限**截断回溯
// （路径是 parent_seq < seq 的链——从叶往根走 seq 严格递减，取前 n 步就是尾部
// n 行），SQL 不再扫路径前缀的行正文（大会话 53k 行时全表读是秒级，尾部窗口
// 只读 ≤n 行的 KB 级正文——这正是本优化的收益）。深度谓词是 `r.depth < n-1`：
// 递归行在产生时刻检查的是**父行**的深度，`< n-1` 恰好让种子（depth 0）到
// depth n-1 共 n 行进入结果集（`< n` 会放进 n+1 行——多退一行）。
//
// seed/includeSeed：窗口锚点。includeSeed=true（尾部窗口）从 seed（= leaf）开始
// 包含它自己；includeSeed=false（before_seq 分页）从 seed 的**父**开始（不含锚点
// 自身——分页窗口与已装载段不重叠）。seed ≤ 0 返回空（调用方语义：空路径）。
//
// 剩余纪律与 readPathRows 一字不差：断链即停（CTE JOIN 断了自然终止）；影子集合
// 跳过与检查点锚点插入仍只由 surfaceRows 做（本函数不判影子——窗口内检查点影子
// 窗口外行的情形见 LoadTail 的注释）。
func queryPathRowsTail(q querier, id string, seed int, includeSeed bool, n int) ([]rowData, error) {
	if n <= 0 || seed <= 0 {
		return nil, nil
	}
	// includeSeed=false（分页）：窗口从锚点**之前**的路径行开始（锚点自身留在
	// 已装载段）——锚点的 parent 恰是那一行，以它为种子继续走（含种子）。
	if !includeSeed {
		var parent int
		if err := q.QueryRow(`SELECT parent_seq FROM messages WHERE session_id = ? AND seq = ?`, id, seed).Scan(&parent); err != nil {
			if err == sql.ErrNoRows {
				return nil, nil // 锚点行不存在（刚被撤回/压缩）：空窗口
			}
			return nil, fmt.Errorf("查询会话 %s 的分页锚点失败: %w", id, err)
		}
		if parent <= 0 {
			return nil, nil // 锚点是根：之前没有内容
		}
		seed, includeSeed = parent, true
	}
	rows, err := q.Query(`WITH RECURSIVE reach(seq, parent_seq, depth) AS (
			SELECT seq, parent_seq, 0 FROM messages WHERE session_id = ? AND seq = ?
			UNION ALL
			SELECT m.seq, m.parent_seq, r.depth + 1 FROM messages m JOIN reach r ON m.seq = r.parent_seq
			 WHERE m.session_id = ? AND r.depth < ?
		)
		SELECT `+messageCols+` FROM messages
		 WHERE session_id = ? AND seq IN (SELECT seq FROM reach)
		 ORDER BY seq DESC LIMIT ?`, id, seed, id, n-1, id, n)
	if err != nil {
		return nil, fmt.Errorf("查询会话 %s 的尾部窗口失败: %w", id, err)
	}
	rowsData, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	// 降序取 → 升序返回（回放语义：路径按 seq 升序）。
	slices.Reverse(rowsData)
	return rowsData, nil
}

// shadowSet 把所有检查点的影子区间取并集（权威判定：seq 在集合里 = 已被压缩掉）。
func shadowSet(rows []rowData) map[int]struct{} {
	set := make(map[int]struct{})
	for _, r := range rows {
		if !r.checkpoint {
			continue
		}
		for _, seq := range r.shadowed {
			set[seq] = struct{}{}
		}
	}
	return set
}

// surfaceRows 返回当前历史（存活行）**按历史顺序**：检查点落在它影子段原本占据
// 的位置上，其余按 seq 升序。
//
// 为什么检查点不是"一律排最前"：检查点行是**追加在末尾**的（seq 最大），但它顶替
// 的是被影子那一段在历史里的位置（DSH 的 surface position）。插入锚点 = 影子集合
// 里的最小 seq（被影子段的第一条）；无影子集合（count=0 的退化检查点）时回落自身
// seq，即落尾。压缩区间是 [skip, skip+count)——主会话恒为前缀（skip=0）所以锚点落
// 在库内最小 seq 上、检查点仍在第一位（与"一律排最前"的老行为逐字节一致）；子会话
// 保护了头部的任务说明书（skip=1）时，检查点就落在任务消息之后。
func surfaceRows(rows []rowData) []rowData {
	shadowed := shadowSet(rows)
	var checkpoints, others []rowData
	for _, r := range rows {
		if _, hit := shadowed[r.seq]; hit {
			continue
		}
		if r.checkpoint {
			checkpoints = append(checkpoints, r)
		} else {
			others = append(others, r)
		}
	}
	if len(checkpoints) == 0 {
		return others
	}
	bySeq := make(map[int]rowData, len(rows))
	for _, r := range rows {
		if r.checkpoint {
			bySeq[r.seq] = r
		}
	}
	// 按**锚点**排序（不是自身 seq）：检查点行总是追加在末尾，而它顶替的是被影子
	// 段的位置——两次压缩可以"后来的替换更靠前的一段"（先压中间、再回头压头部），
	// 那时按 seq 排会把两份摘要的先后搞反。同锚点（影子同一段起点的多次压缩）按
	// 自身 seq 升序，即更晚写的那份排后。
	slices.SortStableFunc(checkpoints, func(a, b rowData) int {
		if d := checkpointAnchor(a, bySeq) - checkpointAnchor(b, bySeq); d != 0 {
			return d
		}
		return a.seq - b.seq
	})
	out := make([]rowData, 0, len(checkpoints)+len(others))
	ci := 0
	for _, r := range others {
		for ci < len(checkpoints) && checkpointAnchor(checkpoints[ci], bySeq) < r.seq {
			out = append(out, checkpoints[ci])
			ci++
		}
		out = append(out, r)
	}
	return append(out, checkpoints[ci:]...)
}

// checkpointAnchor 是检查点在历史里的插入锚点：递归追溯它影子段里最早的原始消息 seq
//（含嵌套再压缩的旧检查点），避免二次压缩时因旧检查点 seq 较大而落位错乱。
func checkpointAnchor(r rowData, bySeq map[int]rowData) int {
	return checkpointAnchorDepth(r, bySeq, 0)
}

func checkpointAnchorDepth(r rowData, bySeq map[int]rowData, depth int) int {
	if len(r.shadowed) == 0 || depth > 32 {
		return r.seq
	}
	anchor := 0
	for _, seq := range r.shadowed {
		cand := seq
		if sub, ok := bySeq[seq]; ok && sub.checkpoint {
			cand = checkpointAnchorDepth(sub, bySeq, depth+1)
		}
		if anchor == 0 || cand < anchor {
			anchor = cand
		}
	}
	if anchor == 0 {
		return r.seq
	}
	return anchor
}

// AppendCheckpoint 追加一条压缩检查点：它替换（影子）当前历史里从第 skip 条起的
// count 条。区间越界时报错——那说明落盘落后于内存（某次写入失败过），此时写一个
// 错的影子区间会让回放丢掉不该丢的历史；压缩必须失败而不是写错数据。
//
// 为什么按"存活集里的位置"说话（而不是 seq 区间）：agent 层不见 seq，它只知道
// 自己的历史下标；skip/count 就是它选出的可压区间 [skip, skip+count)。主会话恒为
// skip=0（压缩区间是前缀，见 selectCompactRange）；子会话保护了头部的任务说明书，
// 于是 skip=1（那条任务消息留在历史里，摘要从它之后开始）。
// 与 AppendMsg 一样把 store 分配的序号回给调用方：检查点也要进内存历史
// （chat.history 直接回放内存），它在那份历史里的 seq 必须与库里一致——
// 否则同一条摘要「刷新后」与「不刷新」的序号不同，前端按序号做的任何定位都会错位。
func (s *Store) AppendCheckpoint(id string, m llm.Message, skip, count int) (int64, error) {
	toolCalls, err := json.Marshal(m.ToolCalls)
	if err != nil {
		return 0, fmt.Errorf("序列化工具调用失败: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("开事务失败: %w", err)
	}
	defer tx.Rollback() // 已提交时是 no-op

	rows, err := s.readRowsTx(tx, id)
	if err != nil {
		return 0, err
	}
	// 会话树（docs/session-tree.md §A.3 的三件事）：区间必须解析到**当前 leaf 路径**
	// 的 surface，而不是全表的 surface——否则「内存里的路径」与「库里 leaf 的路径」
	// 不一致时，会写出一个跨分支的无效影子集。
	leaf, err := leafOfTx(tx, id)
	if err != nil {
		return 0, err
	}
	surface := activeSegmentRows(pathRows(rows, leaf, s.treeMigrated))
	var shadowedSeqs []int
	var shadStart, shadEnd int
	if count > 0 {
		if skip < 0 || skip+count > len(surface) {
			return 0, fmt.Errorf("落盘落后于内存：当前历史只有 %d 条，需要影子 [%d, %d)（拒绝写错的影子区间）",
				len(surface), skip, skip+count)
		}
		shadowedSeqs = make([]int, 0, count)
		for _, r := range surface[skip : skip+count] {
			shadowedSeqs = append(shadowedSeqs, r.seq)
		}
		// 区间边界按"历史位置"记：起点 = 被替换段的第一条，终点 = 被替换段的最后一条
		shadStart, shadEnd = surface[skip].seq, surface[skip+count-1].seq
	}

	var seq int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) + 1 FROM messages WHERE session_id = ?`, id).Scan(&seq); err != nil {
		return 0, fmt.Errorf("取序号失败: %w", err)
	}
	// 检查点的父指针 = 被影子段**之前**的最后一条存活行（第 1 段首条的 parentSeq=0；
	// /clear 之后的新对话段首条的 parentSeq=breakSeq，保留跨段父链不断裂）。
	cpParent := 0
	switch {
	case count == 0:
		cpParent = leaf // 尾部追加：父 = 当前叶（leaf=0 时它就是新 root）
	case skip > 0:
		cpParent = surface[skip-1].seq
	case len(surface) > 0:
		cpParent = surface[0].parentSeq
	}
	seqJSON, err := json.Marshal(shadowedSeqs)
	if err != nil {
		return 0, fmt.Errorf("序列化影子区间失败: %w", err)
	}
	if _, err := tx.Exec(
		`INSERT INTO messages (session_id, seq, parent_seq, role, content, reasoning, reasoning_sig, tool_calls, tool_call_id,
		                       checkpoint, shadow_start_seq, shadow_end_seq, shadowed_seqs)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', 1, ?, ?, ?)`,
		id, seq, cpParent, m.Role, m.Content, m.ReasoningContent, m.ReasoningSignature, string(toolCalls),
		shadStart, shadEnd, string(seqJSON),
	); err != nil {
		return 0, fmt.Errorf("写检查点失败: %w", err)
	}
	// **重接父指针**：被影子段之后那条存活行（surface[skip+count]）改挂到检查点上。
	// 没有后继行（压缩发生在历史末尾）时不用改——检查点自己就是新的路径末尾。
	// count == 0 时**不重接**：退化检查点没有影子段，它只是尾部追加一行（见 cpParent
	// 的注释），把 surface[skip] 挂过去会把整条历史塞到摘要底下。
	if count > 0 && skip+count < len(surface) {
		if _, err := tx.Exec(
			`UPDATE messages SET parent_seq = ? WHERE session_id = ? AND seq = ?`,
			seq, id, surface[skip+count].seq); err != nil {
			return 0, fmt.Errorf("重接父指针失败: %w", err)
		}
	}
	// 叶指针：**只在它原本落在被影子段里时才改到检查点**。压缩区间在尾部保留段之前，
	// 所以 leaf 通常不受影响——无条件改成检查点会让模型看不到保留的尾部，而
	// chat.compact 返回的 after 占用仍按完整路径算（两个数字互相矛盾）。
	// count == 0（退化检查点）是唯一的例外：它追加在路径末尾、自己就是新叶（见上面
	// cpParent 的注释；旧语义里它也排在历史最后一条）。
	//
	// leaf_len **不能**用 len(surface)−count+1 硬算：那假设 leaf 在路径尾部。用户把叶
	// 切到中间节点后再压缩时，路径长度是「leaf 之前那段 + 检查点 + leaf 之后那段」，
	// 与整条 surface 的长度无关。所以统一改成**重算**（pathRows 走一遍，O(n) 可忽略）
	// ——三处维护点里只有这里是「形状变了且叶可能不在尾部」，硬算迟早漂移。
	newLeaf := leaf
	switch {
	case count == 0:
		newLeaf = seq // 退化检查点成为新叶（父 = 原 leaf）
	case leafInShadowed(leaf, shadowedSeqs):
		newLeaf = seq
	}
	// 重算 leaf_len 要用「压缩之后」的行集：把新检查点加进去，并且**同步父指针的
	// 两处改动**（检查点挂 cpParent、后继行改挂检查点）——否则算出来的还是旧树。
	afterRows := make([]rowData, 0, len(rows)+1)
	for _, r := range rows {
		if r.seq == seq {
			continue // 新检查点还没进 rows（下面单独追加）
		}
		if count > 0 && skip+count < len(surface) && r.seq == surface[skip+count].seq {
			r.parentSeq = seq // 后继行改挂检查点（与上面的 UPDATE 同步）
		}
		afterRows = append(afterRows, r)
	}
	afterRows = append(afterRows, rowData{
		seq: seq, parentSeq: cpParent, checkpoint: true, shadowed: shadowedSeqs, msg: m,
	})
	newLen := len(pathRows(afterRows, newLeaf, s.treeMigrated))
	if _, err := tx.Exec(`UPDATE sessions SET leaf_seq = ?, leaf_len = ?, updated_at = ? WHERE id = ?`,
		newLeaf, newLen, nowNano(), id); err != nil {
		return 0, fmt.Errorf("更新叶指针失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	// 写后失效统计缓存（AppendMsg 同一条理由——检查点行也是一次 INSERT）
	s.statsCacheInvalidate(id)
	return int64(seq), nil
}

// PruneToolResults 把一批存活 tool 结果行的正文**原地替换**为占位文本（确定性
// 工具结果裁剪的落库口，AGENTS.md §2.2 P3）。
//
// 为什么走「按 seq 原地 UPDATE」而不是影子区间：裁剪**不缩短历史**（行数、配对
// 结构、检查点位置全不变），影子机制的「区间替换成检查点」形态套不上它——硬造
// 一个「影子成自身」的检查点行只会让回放/统计的口径分叉。占位是合法 tool 消息
// 内容（id 与调用侧不动），配对不变量天然成立（toolpair 判定不读 content）。
// 原文不删（UPDATE 不带条件回写）——与检查点的影子行同一立场：翻旧账（Search
// 折叠的是被影子原文，本行仍是原文）优先，占位损失由调用方控制（只裁更早的、
// 保留最近 K 条）。
//
// 幂等性：同一批 seq 重复调用只是把占位再写一遍（调用方按内存历史算出要写的
// 内容，重复调用时内存已裁剪、占位相同）。session 不存在时返回错误——与
// AppendCheckpoint 的「拒绝写错的区间」同一立场，不静默成功。
//
// agent 层不见 seq，调用方用返回的 seq（历史下标在 agent 侧无用——内存裁剪
// 按下标做）。事务失败（如磁盘）回滚，历史不变。
func (s *Store) PruneToolResults(id string, seqs []int64, contents []string) error {
	if len(seqs) != len(contents) {
		return fmt.Errorf("PruneToolResults: seqs 与 contents 数量不一致: %d != %d", len(seqs), len(contents))
	}
	if len(seqs) == 0 {
		return nil
	}
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM sessions WHERE id = ?`, id).Scan(&exists); err != nil {
		return fmt.Errorf("查询会话 %s 失败: %w", id, err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开事务失败: %w", err)
	}
	defer tx.Rollback() // 已提交时是 no-op
	for i, seq := range seqs {
		res, err := tx.Exec(`UPDATE messages SET content = ? WHERE session_id = ? AND seq = ? AND role = 'tool'`,
			contents[i], id, int(seq))
		if err != nil {
			return fmt.Errorf("裁剪消息 %d 失败: %w", seq, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("读裁剪影响行数失败: %w", err)
		}
		if n != 1 {
			// 行不在了（撤回重载后内存落后于库）或不是 tool 行——拒绝而不是
			// 静默跳过：半裁半留的中间态比失败更难归因。
			return fmt.Errorf("裁剪目标 seq %d 不存在或不是 tool 行（拒绝半裁中间态）", seq)
		}
	}
	if _, err := tx.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, nowNano(), id); err != nil {
		return fmt.Errorf("更新会话时间戳失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 写后失效统计缓存（AppendMsg / AppendCheckpoint 同一条理由——内容变了的行
	// 折叠出的 token 数也会变）
	s.statsCacheInvalidate(id)
	return nil
}

// readRowsTx 是 readRows 的事务版（落库要在同一事务里读存活集）。
// 与 readRows **共用 messageCols + scanRows**（2026-12 批次 1 收敛）：原先两处各写
// 一遍 SELECT，而 readRowsTx 已经漏过 images / attachments 两列（注释却写着「必须
// 逐字一致」）。一份清单 + 一个扫描函数，从结构上消灭这类漂移。
func (s *Store) readRowsTx(tx *sql.Tx, id string) ([]rowData, error) {
	return queryRows(tx, id)
}
