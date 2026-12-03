// 会话统计：把**整段日志**折叠成一组不随历史改写而变的数字（DSH 的 sessionStats +
// tokenUsage 两个投影，见 sessiondata.SessionStats 的说明）。
//
// 为什么折叠在 store 而不是 agent：折叠的输入是**库里的全部消息行**（含被压缩检查点
// 影子掉的那些——压缩不该让「跑了多少步」变小），而 agent 的内存历史只有当前存活的那段。
// 撤回是唯一真的删行的操作，统计跟着变小才是对的。
//
// 为什么不做增量累加（把数字存进 sessions 行）：撤回会删行、压缩会影子行，累加器在
// 这两种改写之后就是错的，而要修正它得反推被删掉的那段——比每次重算一遍复杂得多，
// 也更容易漂移。折叠是纯函数，重算一次的成本是扫一遍这张会话的消息（本地 SQLite，
// 一条会话几千行的量级）。
package store

import (
	"container/list"
	"fmt"
	"sync"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// SessionStatsOf 折叠一条会话的整段日志统计。会话不存在时报错（与其他按 id 读的方法
// 同语义——调用方据此区分「空会话」与「打错了 id」）。
//
// 统计走**专用聚合查询**（性能审查 P2-1，2026-10）：口径在 SQL 里按 role 分桶
// 一次算完（单行结果），**不取 content/reasoning/tool_calls 等正文列**，也不把
// 每行拉进 Go 逐行 Scan——原来走 readRows（全列 + JSON 反序列化），实测 6MB 大
// 会话 24ms/轮、50MB ≈ 200ms，而这段代码在 TurnDone 的事件路径上每轮收尾都要
// 跑一遍；逐行 Scan 的固定开销（modernc 纯 Go 驱动 ~4.7µs/行）也一并省掉。
//
// **会话级缓存（2026-12 会话切换优化批 3）**：聚合输入是这张会话的 messages 行集，
// 它只在两个写点变化——AppendMsg 与 AppendCheckpoint（INSERT；SetLeaf/RewindTo
// 只移叶指针不动行，撤回删行的旧行为早已退役）。缓存在这两个写点失效：
// 读多写少的会话（切会话回放、轮末 done 各读一次）命中缓存 = 零 SQL；
// 写一次失效一次，失效后下一次读重算——写后读一致性由
// TestSessionStatsCacheInvalidatedOnAppend / OnCheckpoint 钉住。
// （会话不存在报错的语义不变：缓存只存成功折叠的结果。）
//
// **口径的参照物是 foldSessionStats**（本文件下方）：下面每个 CASE 的条件与它
// 逐条对应（含 legacyUsageRow 的老口径判定），两条路径的一致性由
// TestSessionStatsAggregationMatchesFullFold 钉住——改任何一边先跑那个测试。
// 折叠输入是**整段日志**（含被压缩影子掉的行）：WHERE 只按 session_id 过滤，
// 不做任何影子/存活过滤，与 foldSessionStats 喂 readRows 全量行同口径。
func (s *Store) SessionStatsOf(id string) (sessiondata.SessionStats, error) {
	if st, ok := s.statsCacheGet(id); ok {
		return st, nil
	}
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM sessions WHERE id = ?`, id).Scan(&exists); err != nil {
		return sessiondata.SessionStats{}, fmt.Errorf("会话 %s 不存在", id)
	}
	// legacy 行 = usage_split=0 AND usage_tokens>0（老二进制把 total_tokens 写进
	// usage_tokens）：单独记 LegacyTokens，不进四桶、不进 decode（fold 的 continue）。
	// decode 的条件（有首字 + 有输出 + 非 legacy + 未中断）与 fold 的同一批步——分子
	// 分母同源。
	// interrupted=1 的行**整行排除**（2026-12 口径修订）：半截轮（用户中断/流中断/
	// 生成失败）的耗时与不完整的用量会把模型时间/速度拉偏——对齐 DSH 的「取消的
	// step 不产出统计」。SQL 的 WHERE 排除 + fold 的 continue 双路同口径，
	// 一致性由 TestSessionStatsAggregationMatchesFullFold 钉住。
	const agg = `
		SELECT
		  COALESCE(SUM(CASE WHEN role='user' AND checkpoint=0 AND notice=0 AND segment_break=0 THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 THEN MAX(duration_ms, 0) ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='tool' THEN MAX(duration_ms, 0) ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND first_token_ms > 0 THEN first_token_ms ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND first_token_ms > 0 THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND usage_split = 0 AND usage_tokens > 0 THEN usage_tokens ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND NOT (usage_split = 0 AND usage_tokens > 0) THEN input_tokens ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND NOT (usage_split = 0 AND usage_tokens > 0) THEN cache_read_tokens ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND NOT (usage_split = 0 AND usage_tokens > 0) THEN cache_write_tokens ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND NOT (usage_split = 0 AND usage_tokens > 0) THEN usage_tokens ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND usage_split = 1 AND first_token_ms > 0 AND usage_tokens > 0 AND duration_ms > first_token_ms
		                    THEN duration_ms - first_token_ms ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN role='assistant' AND interrupted=0 AND usage_split = 1 AND first_token_ms > 0 AND usage_tokens > 0 AND duration_ms > first_token_ms
		                    THEN usage_tokens ELSE 0 END), 0)
		FROM messages WHERE session_id = ? AND interrupted = 0`
	var st sessiondata.SessionStats
	if err := s.db.QueryRow(agg, id).Scan(
		&st.Turns, &st.Steps, &st.LLMMs, &st.ToolMs, &st.TTFTMs, &st.TTFTSteps,
		&st.LegacyTokens, &st.InputTokens, &st.CacheReadTokens, &st.CacheWriteTokens,
		&st.OutputTokens, &st.DecodeMs, &st.DecodeTokens,
	); err != nil {
		return sessiondata.SessionStats{}, fmt.Errorf("折叠会话 %s 统计失败: %w", id, err)
	}
	s.statsCachePut(id, st)
	return st, nil
}

type statsCacheEntry struct {
	id string
	st sessiondata.SessionStats
}

// statsCache 是 SessionStatsOf 的 O(1) LRU 会话级缓存（线程安全，无自逐出或重复键问题）。
type statsCache struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	lru     *list.List // front = 最旧，back = 最新
}

func newStatsCache() *statsCache {
	return &statsCache{
		entries: map[string]*list.Element{},
		lru:     list.New(),
	}
}

const statsCacheMax = 256

func (s *Store) statsCacheGet(id string) (sessiondata.SessionStats, bool) {
	if s.stats == nil {
		return sessiondata.SessionStats{}, false
	}
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	if elem, ok := s.stats.entries[id]; ok {
		s.stats.lru.MoveToBack(elem)
		return elem.Value.(*statsCacheEntry).st, true
	}
	return sessiondata.SessionStats{}, false
}

func (s *Store) statsCachePut(id string, st sessiondata.SessionStats) {
	if s.stats == nil {
		return
	}
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	if elem, exists := s.stats.entries[id]; exists {
		elem.Value.(*statsCacheEntry).st = st
		s.stats.lru.MoveToBack(elem)
		return
	}
	for len(s.stats.entries) >= statsCacheMax && s.stats.lru.Len() > 0 {
		oldest := s.stats.lru.Front()
		ent := oldest.Value.(*statsCacheEntry)
		s.stats.lru.Remove(oldest)
		delete(s.stats.entries, ent.id)
	}
	elem := s.stats.lru.PushBack(&statsCacheEntry{id: id, st: st})
	s.stats.entries[id] = elem
}

func (s *Store) statsCacheInvalidate(id string) {
	if s.stats == nil {
		return
	}
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	if elem, exists := s.stats.entries[id]; exists {
		s.stats.lru.Remove(elem)
		delete(s.stats.entries, id)
	}
}

// foldSessionStats 是折叠本体（纯函数，单测直接喂行）。
//
// 逐条口径：
//   - turns：真实用户消息数。**提示条不算**（notice=1 的重复调用提醒/后台任务通告是
//     注入的，不是用户说的话），压缩检查点也不算（checkpoint=1 是摘要，不是用户消息）。
//     与右栏「轮次」面板同一口径（一条用户消息开一轮）——两处数不一样会让人以为
//     有一处在骗他。
//   - steps：assistant 消息数 = 模型调用次数（每个 assistant 消息就是一次调用）。
//     **interrupted=1 的行整行跳过**（2026-12 口径修订）：半截轮（用户中断/流中断/
//     生成失败）的耗时与不完整的用量会把模型时间/速度拉偏——对齐 DSH 的「取消的
//     step 不产出统计」。数字本身仍在库里（历史展示用），只是不进统计。
//   - llmMs：assistant 的 duration_ms 之和（请求发出 → 收尾）。
//   - toolMs：tool 消息的 duration_ms 之和（工具执行耗时）。被拒绝/取消而没执行的
//     调用没有这个值（0 = 未知），不计入——把"没跑"算成"0ms"会让均值失真。
//   - ttft/decode：只算**有首字**的步（工具轮与非流式回放没有"首字"这个时刻，
//     FirstTokenMs 缺席），且 decode 只算同时有输出 token 的步——速度的分母与分子必须
//     来自同一批步，否则"没报用量的步"会把它稀释成假速度。decode 还要求
//     duration > firstToken（首字没被总耗时罩住的步没有解码窗，分子分母都不进——
//     旧实现用 MAX(...,0) 把分子钳到 0 却照收 usage_tokens，会稀释速度）。
//   - 四桶：assistant 消息上 provider 回报的用量（未回报 = 0，不计）。
//   - 早期记录（本功能上线前落库的行）：那时的 `usage_tokens` 是 provider 的**总量**
//     （输入+输出），口径与今天的"输出"不同——混进来会把速度报得离谱（实测 687.8 tok/s）。
//     它们单独累加进 LegacyTokens，**不进**输出桶、也不进 decode（见 legacyUsageRow）。
func foldSessionStats(rows []rowData) sessiondata.SessionStats {
	var st sessiondata.SessionStats
	for _, r := range rows {
		switch r.msg.Role {
		case "user":
			if r.checkpoint || r.notice || r.segmentBreak {
				continue // 摘要、提示条与对话段分界线都不是用户说的话
			}
			st.Turns++
		case "assistant":
			if r.interrupted {
				continue // 半截轮不产出统计（数字留在库里供历史展示，见 Interrupted 注释）
			}
			st.Steps++
			st.LLMMs += maxInt64(0, r.msg.DurationMs)
			// 首字延迟与 token 口径无关（那时也是如实测的）——早期行照样计入
			if r.msg.FirstTokenMs > 0 {
				st.TTFTMs += r.msg.FirstTokenMs
				st.TTFTSteps++
			}
			if legacyUsageRow(r) {
				// 总量已知、拆分未知：单独记账，不混进四桶、不参与速度
				st.LegacyTokens += r.msg.UsageTokens
				continue
			}
			st.InputTokens += r.msg.InputTokens
			st.CacheReadTokens += r.msg.CacheReadTokens
			st.CacheWriteTokens += r.msg.CacheWriteTokens
			st.OutputTokens += r.msg.UsageTokens
			if r.msg.FirstTokenMs > 0 && r.msg.UsageTokens > 0 && r.msg.DurationMs > r.msg.FirstTokenMs {
				// 纯生成耗时 = 整轮耗时 − 首字延迟（口径与 agent.OutputTokensPerSec
				// 一致：首字延迟是 prefill/排队，算进分母会把"排队久"误报成"吐字慢"）。
				// 分子与分母必须来自**同一批步**（都有首字与输出 token 的步）——
				// 早期记录不进这里：它的 usage_tokens 是总量，算进来会把速度报高十倍。
				// duration > firstToken 是新加的门槛（2026-12）：首字没被总耗时罩住的
				// 步没有解码窗——旧实现的 MAX(...,0) 把分子钳到 0 却照收 usage_tokens，
				// 零窗步的 token 进了分子而窗没进分母，把速度稀释成假值。
				st.DecodeMs += r.msg.DurationMs - r.msg.FirstTokenMs
				st.DecodeTokens += r.msg.UsageTokens
			}
		case "tool":
			st.ToolMs += maxInt64(0, r.msg.DurationMs)
		}
	}
	return st
}

// legacyUsageRow 判断一条 assistant 消息是不是**老口径**落的（那时 usage_tokens 装的是
// provider 的 total_tokens = 输入+输出，而且当时没有输入侧那三列）。
//
// 判据是**写边界的一位标记**（`usage_split`，与 notice 位同一套做法）：旧二进制写的行
// 拿到列默认值 0，新代码写的行一律置 1。为什么不用"输入侧三列全 0"去猜：真有端点只报
// completion_tokens 不报 prompt_tokens 时，那种新行会被误判成老行（少显示，不编数，但没必要）。
//
// 首字/耗时与口径无关（那时也是如实测的），所以老行照样计入 llmMs 与 ttft——
// 只有 token 桶与速度把它们排除。
func legacyUsageRow(r rowData) bool {
	return !r.usageSplit && r.msg.UsageTokens > 0
}

// boolInt 把 bool 落成 SQLite 的 0/1（modernc 驱动不认 bool→INTEGER 的隐式转换）。
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
