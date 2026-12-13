package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// 压缩（compaction）：把历史的一段替换成一份摘要检查点，让长会话能继续跑而不撞
// 模型窗口。设计对齐 DSH 的 compaction-basic：
//
//   - **触发**：轮与轮之间用上一次请求的真实 prompt_tokens 判压力（那时它就是
//     精确值，不用估算）；端点报超长时强制压一次再重试该轮；用户手动 /compact
//     不受阈值约束（空闲即可）；
//   - **选区间**：从尾部往前累加到"保留预算"，再回退到最近的**配对平衡**切点
//     （tool-pairing 不变量——切开 assistant 的 tool_calls 与它的 tool 结果就是
//     畸形历史，严格端点会 400）；区间起点通常是 0（主会话压缩前缀），子会话
//     保护头部的任务说明书时从 1 开始（见 Session.protectHead）；
//   - **fail-closed**：摘要失败、摘要没缩水、落库失败，都不改历史——半截压缩
//     比不压缩更糟（历史被截断却没有任何解释）；
//   - **落库**：检查点行记**影子区间**（`shadow_start_seq`/`shadow_end_seq` +
//     `shadowed_seqs`），被影子的原文行**不删**——翻旧账仍可查，只是历史回放时
//     跳过它们，并把检查点放回被影子段原本占据的位置。
const (
	// compactionThresholdRatio 压力阈值占窗口比例（0.8——对齐 DSH 默认）。
	compactionThresholdRatio = 0.8
	// compactionRetainRatio 保留尾部占窗口比例（0.16——对齐 DSH 默认）。
	compactionRetainRatio = 0.16
	// compactionMaxThreshold / compactionMaxRetain 为超大窗口模型（如 1M 上下文）设绝对软上限：
	// 若只按 80% 比例计算，1M 模型要膨胀到 800K 才压缩，prefill 延迟与注意力衰减都会严重恶化。
	compactionMaxThreshold = 180_000
	compactionMaxRetain    = 36_000
	// compactionMaxTokens 非思考模型摘要单次生成的输出上限（对齐 DSH 默认 8192）。
	compactionMaxTokens = 8192
	// compactionReasoningMaxTokens 思考模型摘要单次生成的输出上限：thinking 与正文共享配额，
	// 8192 在大会话中极易被思考打满导致正文截断；实测 32768 可留足余量。
	compactionReasoningMaxTokens = 32768
	// pruneKeepRecentToolResults 确定性裁剪保留的最近工具结果条数（对齐 DSH
	// dsh-compaction-tool-result-pruner 的"keep recent"策略）：更早的结果替换为
	// 占位——模型保留"做过什么"的线索，需要细节时重跑该工具。
	pruneKeepRecentToolResults = 8
	// prunePlaceholderMinBytes 参与裁剪的 tool 结果最小字节数：占位文本本身有
	// 几十字节，比它短的原文裁了没有收益（甚至更长）。
	prunePlaceholderMinBytes = 256
	// prunedContentMarker 标记已经过头尾裁剪的工具结果，防止二次重复裁剪抹掉头尾预览与 spill 原文路径。
	prunedContentMarker = "[工具结果已裁剪："
	// tier1PruneTargetRatio Tier-1 预裁剪必须把上下文压到阈值的 85% 以下才值得落盘，
	// 否则 1~2 次工具调用又会顶破阈值导致反复抖动并破坏 KV Cache。
	tier1PruneTargetRatio = 0.85
)

// compactTimeout 手动压缩（Session.Compact）的摘要调用超时：大会话的摘要
// prefill 是分钟级，正常路径不受影响；端点挂死时到期取消、走 runCompaction
// 的既有失败路径（fail-closed）——否则请求 goroutine 永挂、compacting 永不
// 复位，会话的压缩功能被一次挂死永久卡死（2026-12 正确性审查）。测试改小。
var compactTimeout = 5 * time.Minute

// ErrNothingToCompact 没有可压的收益（历史太短，或摘要并不比被压缩段更小）。
// 这是正常态不是错误——服务端据此回 compacted=false + reason，而不是报错码。
// 包装时用 %w（...）补一句人话原因（为什么没压），供 UI 直接显示。
var ErrNothingToCompact = errors.New("没有可压缩的历史")

// CompactResult 是一次压缩的结果（宿主广播 + 测试断言）。
type CompactResult struct {
	Before   int    // 压缩前该段历史的估算占用
	After    int    // 压缩后（估算）
	Shadowed int    // 被替换的历史条数（影子区间长度）
	Summary  string // 摘要正文
	// Saved 是本次压缩省下的空间估算（before − after，含裁剪收益）：>0 才算
	// 真的有收益——「压了没降下来」（a9db 案例）的归因就靠它。
	Saved int
	// Pruned 是确定性裁剪的行数（摘要路径与只裁剪路径都填）。0 = 本次没有裁剪。
	Pruned int
}

// compactionBudgets 按模型窗口换算两个预算（窗口未知返回 false）。
// 超大窗口模型受绝对软上限（compactionMaxThreshold / compactionMaxRetain）钳制，
// 避免长会话在 250K+ tokens 上持续拖慢 prefill。
func compactionBudgets(window int) (threshold, retain int, ok bool) {
	if window <= 0 {
		return 0, 0, false
	}
	threshold = int(float64(window) * compactionThresholdRatio)
	if threshold > compactionMaxThreshold {
		threshold = compactionMaxThreshold
	}
	retain = int(float64(window) * compactionRetainRatio)
	if retain > compactionMaxRetain {
		retain = compactionMaxRetain
	}
	if retain >= threshold {
		// 窗口小到两个预算撞在一起（配置异常）：不压（压了也留不住东西）
		return 0, 0, false
	}
	return threshold, retain, true
}

// selectCompactRange 选可压缩区间：从尾部往前累加到保留预算，再回退到最近的
// 配对安全切点。返回 [start, end] 闭区间下标与是否可选。
//
// protectHead 为真时区间起点从 1 开始——历史第 0 条是**子会话的任务说明书**
// （派发时那条 user 任务消息，子 Agent 的全部依据：它看不到主对话历史），压进摘要
// 就等于让子 Agent 在续跑/长任务里逐渐忘掉自己在干什么。主会话没有这条，所以
// 起点仍是 0（系统提示词每轮现组装、不在历史里，两种情形都不需要保护）。
//
// 「安全切点」的判定是 **tailValidAt**（保留侧 id 自洽），不是 AnalyzeToolPairing
// 的计数游标（2026-12 用户实测修订）：游标语义是**全历史顺序敏感**的——悬空调用
// 排在历史开头、自愈补的合成结果追加在末尾（append-only 存储插不进中间）时，
// 从调用处到末尾游标恒 >0，**每一个**切点都判不平衡，可压区间被回退吃光只剩 1 条，
// 压缩永远拒绝（真实会话 809 条活历史、占用 81% 仍报「历史还太短」）。但压缩只切
// **一刀**，被压段整体替换成一条检查点、不重放给模型（摘要失败就整段不动，
// fail-closed；llm 读侧 backfill 还会兜调用缺结果这一侧）——被压段**内部**配不配对
// 无关请求合法性；真正决定请求能不能发出去的只有**保留侧**（真发出去的部分）：
// 它的每个 tool 结果都要有前置调用（防孤儿结果 400）、每条 assistant 调用都要有
// 结果（防悬空调用 400，按 id 精确判——llm 读侧 backfill 只兜「调用后面紧跟结果
// 窗口」的形态，不兜顺序错乱的）。
func selectCompactRange(history []llm.Message, retainTokens int, protectHead bool) (start, end int, ok bool) {
	if len(history) == 0 {
		return 0, 0, false
	}
	firstIdx := 0
	if protectHead {
		firstIdx = 1
	}
	// retainTokens == 0（手动压缩）显式全压：保留侧为空。预算循环「至少累加最后
	// 一条」会隐式留一条——但保留侧只要有**任何一条**，就受保留侧配对自洽约束；
	// 用户实测会话的尾部是一条孤儿 tool 结果（它的调用被旧检查点影子掉了，任何
	// 切点都保不住它），隐式留一条 = 每个切点都非法 = 手动压缩永远拒绝。空保留侧
	// 没有消息要发出去，不存在配对约束——这正是手动压缩「能压多少压多少」的语义。
	if retainTokens <= 0 {
		if len(history)-firstIdx < 2 {
			return 0, 0, false // 全压区间不足 2 条（含 protectHead 吃掉任务消息的情形）
		}
		return firstIdx, len(history) - 1, true
	}
	accumulated := 0
	keepFrom := len(history)
	for i := len(history) - 1; i >= firstIdx; i-- {
		accumulated += estimateMessageTokens(history[i])
		keepFrom = i
		if accumulated >= retainTokens {
			break
		}
	}
	if keepFrom <= firstIdx {
		return 0, 0, false
	}
	tailValid := func(keepFrom int) bool {
		// 保留侧「声明了调用但还没见到结果」的 id 集合——随扫描逐条闭合：
		// tool 结果消费掉自己的调用 id，扫完必须没有残留（悬空调用）；
		// 结果的 id 不在集合里（没有前置调用）= 孤儿结果。集合**只从
		// assistant 的声明里长出来**，不收集 tool 自身的 id——否则孤儿
		// 结果会把自己的 id 塞进去自我证明（keep=尾条时假合法）。
		pending := make(map[string]bool, len(history)-keepFrom)
		for i := keepFrom; i < len(history); i++ {
			m := history[i]
			switch m.Role {
			case "tool":
				if m.ToolCallID == "" || !pending[m.ToolCallID] {
					return false
				}
				delete(pending, m.ToolCallID)
			case "assistant":
				for _, tc := range m.ToolCalls {
					if tc.ID == "" {
						return false
					}
					pending[tc.ID] = true
				}
			}
		}
		return len(pending) == 0
	}
	for keepFrom > firstIdx && !tailValid(keepFrom) {
		keepFrom--
	}
	if keepFrom <= firstIdx {
		return 0, 0, false
	}
	if keepFrom-firstIdx < 2 {
		// 下限保护（2026-12「每次只压 1 条」根因）：可压区间不足 2 条时按
		// ErrNothingToCompact 拒绝。单条压缩没有收益（检查点开销就能吃掉它），
		// 而且存量会话的悬空 tool_call 会把切点卡在只剩 1 条——压 1 条后历史
		// 里仍是悬空调用 + 检查点，下一次还是 1 条，自我延续。不足 2 条宁可不
		// 压：压缩入口的配对自愈（runCompaction → repairUnpairedAtCompaction）
		// 会先把悬空调用补齐，让区间重新变宽。
		return 0, 0, false
	}
	return firstIdx, keepFrom - 1, true
}

// toolNameOf 从配对 id 找工具名（占位文案要写清楚被裁的是哪个工具的结果）。
func toolNameOf(region []llm.Message, callID string) string {
	for _, m := range region {
		if m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID == callID && tc.Function.Name != "" {
				return tc.Function.Name
			}
		}
	}
	return ""
}

// pruneRegionCandidates 分析一段区间的 tool 结果，返回可裁剪（要替换成占位）的
// 下标集合：**保留最近 K 条**（按出现顺序），且原文必须够长（比占位短没有收益）。
// 区间末尾的「最近」按工具结果出现的先后数——同一次调用群（并行工具）的结果
// 相邻，数到最后 K 个即最近的 K 次。
func pruneRegionCandidates(region []llm.Message) (pruneIdx []int, origLen []int) {
	var toolIdx []int
	for i, m := range region {
		if m.Role == "tool" {
			toolIdx = append(toolIdx, i)
		}
	}
	if len(toolIdx) <= pruneKeepRecentToolResults {
		return nil, nil // 总数不到 K 条：不裁（保留侧本来就该看到全部）
	}
	keepFrom := len(toolIdx) - pruneKeepRecentToolResults
	for _, i := range toolIdx[:keepFrom] {
		m := region[i]
		if len(m.Content) < prunePlaceholderMinBytes {
			continue // 比占位还短的原文裁了没收益
		}
		if strings.Contains(m.Content, prunedContentMarker) {
			continue // 幂等：已裁剪过的消息绝不二次裁剪（防止抹掉头尾预览与 spill 路径、省 0.4k 空转刷屏）
		}
		pruneIdx = append(pruneIdx, i)
		origLen = append(origLen, len(m.Content))
	}
	return pruneIdx, origLen
}

// prunedRegion 返回裁剪后的区间副本与节省的 token 估算（保留头 300 字符 + 尾 150 字符裁中间，
// 原文同步落盘到 spill 目录确保零丢失）。
func prunedRegion(sessionID string, region []llm.Message, pruneIdx []int, names []string) (out []llm.Message, savedTokens int) {
	const (
		pruneHeadRunes = 300
		pruneTailRunes = 150
	)
	out = make([]llm.Message, len(region))
	copy(out, region)
	for k, i := range pruneIdx {
		m := region[i]
		r := []rune(m.Content)
		var nextContent string
		if len(r) > pruneHeadRunes+pruneTailRunes+128 {
			preview, omitted := headTailPreview(m.Content, pruneHeadRunes, pruneTailRunes)
			stem := fmt.Sprintf("pruned-%s-%d", names[k], m.Seq)
			if sessionID != "" {
				if saved, err := spillSaveText(sessionID, stem, m.Content); err == nil {
					nextContent = fmt.Sprintf("%s\n[工具结果已裁剪：原 %d 字节，%s，已保留头尾预览并省略中间 %d 字符，完整原文保存在 %s]",
						preview, len(m.Content), names[k], omitted, saved)
				}
			}
			if nextContent == "" {
				nextContent = fmt.Sprintf("%s\n[工具结果已裁剪：原 %d 字节，%s，已保留头尾预览并省略中间 %d 字符]",
					preview, len(m.Content), names[k], omitted)
			}
		} else {
			nextContent = fmt.Sprintf("[工具结果已裁剪：原 %d 字节，%s。需要细节时重新发起该工具调用。]",
				len(m.Content), names[k])
		}
		out[i] = llm.Message{Role: "tool", ToolCallID: m.ToolCallID, Content: nextContent,
			Seq: m.Seq, DurationMs: m.DurationMs}
		if diff := estimateMessageTokens(m) - estimateMessageTokens(out[i]); diff > 0 {
			savedTokens += diff
		}
	}
	return out, savedTokens
}

// compactionPromptAndTools 组装与真实主轮完全一致的系统提示词与工具白名单
// （含 memoryPrompt 与 deferredCatalog），确保辅助压缩请求前缀 1:1 命中 KV 缓存。
func (s *Session) compactionPromptAndTools(ac *sessiondata.AgentContext, workDir string) (string, []string) {
	allow := s.effectiveAgentTools(ac)
	wireAllow, deferredCatalog := s.filterDeferredAllow(allow)
	docs := s.projectDocsFor(workDir)
	wt, isChild := s.worktreeInfo()
	var prompt string
	if ac != nil {
		prompt = ComposeSystemPrompt(s.tools, workDir, ac, allow, wt, isChild, docs, s.projectPanoramaFor(ac), s.TodoPromptMode())
	} else {
		prompt = BuildSystemPrompt(s.tools, workDir, wt, isChild, docs, s.TodoPromptMode())
	}
	if memSection := s.memoryPromptFor(s.workspaceOf()); memSection != "" {
		prompt += "\n\n" + memSection
	}
	if deferredCatalog != "" {
		prompt += deferredCatalog
	}
	return prompt, wireAllow
}

// compactionSystemPrompt 兼容导出，返回对齐主轮前缀的摘要系统提示词。
func (s *Session) compactionSystemPrompt(ac *sessiondata.AgentContext, workDir string) string {
	prompt, _ := s.compactionPromptAndTools(ac, workDir)
	return prompt
}

// compactionMaxTokensFor 计算单次摘要生成的输出上限：推理模型思考与正文共享配额，
// 抬高至 32768（若用户显式设置了更小的 MaxOutputTokens 则尊重之，并按窗口 1/4 钳制）。
func compactionMaxTokensFor(m config.ModelConfig) int {
	target := compactionMaxTokens
	if m.Capabilities.Reasoning {
		target = compactionReasoningMaxTokens
	}
	if m.MaxOutputTokens > 0 && m.MaxOutputTokens < target {
		target = m.MaxOutputTokens
	}
	if m.ContextWindow > 0 {
		if capByWin := m.ContextWindow / 4; capByWin > 0 && target > capByWin {
			target = capByWin
		}
	}
	return target
}

// validateCompactionSummary fail-closed 拦截退化或思考过程泄露的残缺摘要，避免污染后续检查点链。
func validateCompactionSummary(out string) error {
	runes := len([]rune(out))
	if runes < 32 {
		return fmt.Errorf("摘要内容过短（仅 %d 字），已拒绝落库", runes)
	}
	if !strings.Contains(out, "## 主要请求与意图") {
		cotPrefixes := []string{"The user ", "Let me ", "I need to ", "Okay, let", "Okay, I ", "First, let me"}
		for _, p := range cotPrefixes {
			if strings.HasPrefix(out, p) {
				return errors.New("摘要输出为英文思考草稿而非结构化检查点，已拒绝落库")
			}
		}
	}
	if strings.Contains(out, "## 主要请求与意图") && strings.Count(out, "## ") < 2 && runes < 120 {
		return fmt.Errorf("摘要结构残缺（仅 1 个章节且 %d 字），已拒绝落库", runes)
	}
	return nil
}

// summarizeRange 让模型把一段历史压成检查点正文（不经过 streamRound：这次
// 辅助调用的增量不进主时间线，宿主只在收尾收到一条 CompactedEvent）。
// 当思考模型因截断/思考泄露等失败且已绑定 RoleFast 时，自动切换轻量模型兜底一次。
func (s *Session) summarizeRange(ctx context.Context, ac *sessiondata.AgentContext, workDir string, region []llm.Message) (string, error) {
	m, err := s.modelFor(ac)
	if err != nil {
		return "", err
	}
	prompt, wireAllow := s.compactionPromptAndTools(ac, workDir)
	out, err := s.summarizeRangeWithModel(ctx, m, prompt, wireAllow, region)
	if err == nil {
		return out, nil
	}
	if m.Capabilities.Reasoning && s.reg != nil && ctx.Err() == nil {
		if fast, ferr := s.reg.ModelForRole(config.RoleFast); ferr == nil && fast.Enabled && fast.Key() != m.Key() {
			log.Printf("会话 %s 思考模型(%s)摘要失败，改用轻量模型(%s)兜底: %v", s.id, m.Key(), fast.Key(), err)
			if fallbackOut, fallbackErr := s.summarizeRangeWithModel(ctx, fast, prompt, wireAllow, region); fallbackErr == nil {
				return fallbackOut, nil
			}
		}
	}
	return "", err
}

func (s *Session) summarizeRangeWithModel(ctx context.Context, m config.ModelConfig, prompt string, wireAllow []string, region []llm.Message) (string, error) {
	msgs := make([]llm.Message, 0, len(region)+2)
	msgs = append(msgs, llm.Message{Role: "system", Content: prompt})
	msgs = append(msgs, region...)
	msgs = append(msgs, llm.Message{Role: "user", Content: compactionInstruction})

	// 工具声明照发（对齐 DSH）：这次调用的前缀与上次真实请求一致，
	// provider 的 KV 缓存能复用——上下文越长这一步省得越多。
	opts := []llm.Option{llm.WithTools(llmToolsFiltered(s.tools, wireAllow, s.TodoPromptMode()))}
	maxOut := compactionMaxTokensFor(m)
	if maxOut > 0 {
		opts = append(opts, llm.WithMaxTokens(maxOut))
	}
	if m.Capabilities.Reasoning {
		opts = append(opts, llm.WithEffort("low"))
	}

	ch, err := s.stream(ctx, m, msgs, opts)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	var streamErr error
	var sawReasoning bool
	var finishReason string
	// 消费带 ctx 出口（2026-12 正确性审查 C）：ctx 超时（手动压缩的
	// compactTimeout）后停止消费——不退出的话挂死端点的流永不 close，
	// `for range ch` 仍会永挂（ctx 取消救不了 range）。
	consumeDone := make(chan struct{})
	go func() {
		defer close(consumeDone)
		for ev := range ch {
			switch ev.Type {
			case llm.EventText:
				text.WriteString(ev.TextDelta)
			case llm.EventReasoning:
				sawReasoning = true
			case llm.EventDone:
				if ev.Result != nil {
					finishReason = ev.Result.FinishReason
					// 有的端点只在最终结果里给正文（openai 带工具走非流式回放）：
					// 增量没攒到东西时用最终结果兜底；若出现过思考流或触发 length 截断则拒收。
					if text.Len() == 0 && !sawReasoning && finishReason != llm.FinishLength {
						text.WriteString(ev.Result.Message.Content)
					}
				}
			case llm.EventError:
				if ev.Err != nil {
					streamErr = ev.Err
				} else {
					streamErr = errors.New("摘要调用流式错误")
				}
			}
		}
	}()
	select {
	case <-consumeDone:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if streamErr != nil {
		return "", streamErr
	}
	if finishReason == llm.FinishLength {
		return "", fmt.Errorf("摘要生成触发 max_tokens(%d) 截断（finish_reason=length），已拒绝落库", maxOut)
	}
	out := strings.TrimSpace(text.String())
	if out == "" {
		// 模型可能无视"不要调用工具"去发工具调用（我们照发工具声明换缓存复用）：
		// 没有正文就是没有摘要——失败而不是拿半截内容当检查点
		return "", errors.New("摘要没有产出文本（模型可能改去调用工具了）")
	}
	if err := validateCompactionSummary(out); err != nil {
		return "", err
	}
	return out, nil
}

// runCompaction 执行一次压缩事务：选区间 → 摘要 → 缩水检查 → 提交（内存历史
// 替换 + 检查点落库，同一临界区）。任何一步失败都不改历史（fail-closed），
// 错误交回调用方决定是记日志还是回给人。
func (s *Session) runCompaction(ctx context.Context, ac *sessiondata.AgentContext, workDir string, retainTokens int) (CompactResult, error) {
	// chat.compacting 开始/结束信号（单一发出点，覆盖全部出口）：入口发 true，
	// defer 发 false——成功/失败/panic 都经过 defer，前端状态不会卡死。自动压缩
	// 发生在轮间（busy=true 中）天然被阻塞，但事件照发（多客户端一致性）；
	// runCompaction 是自动路径的唯一入口（maybeCompact / 超窗重试 / 降级序列
	// 都汇到这里），所以不会对同一会话重复发 true。
	s.emit(CompactingEvent{Compacting: true})
	defer s.emit(CompactingEvent{Compacting: false})
	s.repairUnpairedAtCompaction()

	s.mu.Lock()
	snapshot := append([]llm.Message(nil), s.history...)
	id := s.id
	protectHead := s.protectHead
	s.mu.Unlock()

	start, end, ok := selectCompactRange(snapshot, retainTokens, protectHead)
	if !ok {
		// 没有可压区间（历史还太短 / 配对回退把整段吃掉）——不是错误
		return CompactResult{}, fmt.Errorf("%w（历史还太短）", ErrNothingToCompact)
	}
	// 区间里有既有检查点时**放行**（旧检查点一起影子掉，摘要就地合并）。
	//
	// 2026-12 修订（「87% 却说历史太短」用户实测的另一半根因）：先前这里对含
	// 检查点的区间 fail-closed 拒绝，前提是"正常历史的区间不会包含检查点——它们
	// 在保留预算的尾部之外"。手动压缩 retain=0 时区间是**全前缀**（只留最后一条），
	// 多次压缩过的会话里旧检查点必然落在区间里——每次都被拒，拒绝文案又是
	// "历史还太短"，用户完全无法理解。而摘要指令本就有旧检查点的合并措辞
	// （compactionInstruction 规则第 5 条：保留仍然成立的事实、丢掉过期的、合并
	// 进同一份结构）；store 的 AppendCheckpoint 按位置记影子集合，不关心被影子行
	// 是不是检查点；surfaceRows 的锚点插入对「影子含多个检查点」同样成立（锚点 =
	// 影子集合最小 seq）。三处都支持，拒绝才是真正的 bug。
	region := snapshot[start : end+1]
	regionTokens := 0
	for _, m := range region {
		regionTokens += estimateMessageTokens(m)
	}
	// 被压段体积连检查点固定前言都装不下时，任何合法摘要都不可能缩水，直接无收益退出。
	minCheckpointTokens := blockOverhead + estimateText(checkpointPreamble)
	if regionTokens <= minCheckpointTokens {
		return CompactResult{}, fmt.Errorf(
			"%w（被压缩区间仅 %d tokens，不大于检查点前言 %d tokens）", ErrNothingToCompact, regionTokens, minCheckpointTokens)
	}
	// 压缩前的整段上下文（被压段 + 保留尾部）——这是宿主看到的"压缩前占用"
	beforeTotal := 0
	for _, m := range snapshot {
		beforeTotal += estimateMessageTokens(m)
	}
	// 对齐 DSH compaction-basic：直接重放未预先清空的原前缀给摘要模型——
	// 既完整复用 provider 的 KV Cache，也让摘要模型看见工具结果的全部细节。
	summary, err := s.summarizeRange(ctx, ac, workDir, repairRegionForSummary(region))
	if err != nil {
		return CompactResult{}, fmt.Errorf("摘要失败（历史未改动）: %w", err)
	}
	// 缩水检查：严格拿「被压段原始真实体积」与摘要体积比较（保留尾部两边抵消）。
	summaryTokens := blockOverhead + estimateText(checkpointPreamble) + estimateText(summary)
	if summaryTokens >= regionTokens {
		return CompactResult{}, fmt.Errorf(
			"%w（摘要 %d tokens 不小于被压缩的 %d tokens）", ErrNothingToCompact, summaryTokens, regionTokens)
	}

	checkpoint := llm.Message{Role: "user", Content: buildCheckpoint(summary)}
	shadowed := end - start + 1

	// 提交在同一临界区里做：替换内存历史 + 写检查点行，落库失败就把内存回滚
	// （fail-closed）——内存与库分叉会让下一次 Load 得到另一段历史。
	s.mu.Lock()
	prev := s.context // 压缩前的占用测量（锚定算术的基准）
	if len(s.history) != len(snapshot) {
		// 摘要期间会话被改动（手动压缩撞上并发的 Send）：放弃，两边都不动
		s.mu.Unlock()
		return CompactResult{}, errors.New("会话在压缩期间被改动，已放弃（历史未改动）")
	}
	// 检查点顶替被压段的位置：区间起点为 0 时它就是历史首条；保护头部（子会话
	// 的任务说明书）时落在任务消息之后——与 store 回放时的锚点插入同一套语义。
	replaced := make([]llm.Message, 0, len(s.history)-shadowed+1)
	replaced = append(replaced, s.history[:start]...)
	replaced = append(replaced, checkpoint)
	replaced = append(replaced, s.history[end+1:]...)
	s.history = replaced
	s.bumpHistoryLocked() // 历史被压缩改写：派生值缓存失效（history_cache.go）
	if s.st != nil && id != "" {
		seq, err := s.st.AppendCheckpoint(id, checkpoint, start, shadowed)
		if err != nil {
			s.history = snapshot  // 回滚：内存与库必须一致
			s.bumpHistoryLocked() // 回滚也是一次改写：缓存同样失效
			s.mu.Unlock()
			return CompactResult{}, fmt.Errorf("检查点落库失败（历史未改动）: %w", err)
		}
		// 检查点的序号也要进内存那一条（chat.history 直接回放内存历史）：
		// 不写的话"刷新后"与"不刷新"的同一条摘要有两个不同的号
		s.history[start].Seq = seq
		s.bumpHistoryLocked() // Seq 回填改了消息内容（快照里的副本要跟着换）
	}
	after := 0
	for _, m := range s.history {
		after += estimateMessageTokens(m)
	}
	// 占用测量按原始被压段扣减：差值 = regionTokens − summaryTokens。
	s.context = reanchoredUsage(prev, regionTokens-summaryTokens, s.history)
	updated, st := s.context, s.st
	s.mu.Unlock()
	// 压缩把早期文件内容移出了上下文：同步清空已读去重记录，避免模型重读被拦截。
	s.readState.Reset()
	s.resetFactsInjection()

	persistContextUsage(st, id, updated)

	saved := beforeTotal - after
	if saved < 0 {
		saved = 0
	}
	res := CompactResult{Before: beforeTotal, After: after, Shadowed: shadowed, Summary: summary, Saved: saved}
	return res, nil
}

// offloadImagesLocked 在高压时先把历史旧图片卸载为本地路径占位（对齐 DSH 0.2）。
func (s *Session) offloadImages() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, n, _ := offloadHistoricalImages(s.history, imageOffloadKeepRecent)
	if n == 0 {
		return 0
	}
	s.history = next
	s.bumpHistoryLocked()
	log.Printf("会话 %s 高压卸载 %d 张历史图片为路径占位", s.id, n)
	return n
}

func (s *Session) maybeCompact(ctx context.Context, ac *sessiondata.AgentContext, workDir string) {
	usage := s.ContextUsage()
	threshold, retain, ok := compactionBudgets(usage.Window)
	if !ok || usage.Used < threshold {
		return
	}
	// 高压阶段先卸载早期历史图片（零模型成本，不破坏平时前缀缓存）
	s.offloadImages()

	forced := usage.Window > 0 && usage.Used > usage.Window
	// 两级微压缩（Tier 1 → Tier 2）：
	// 先做 0ms 干跑预判——仅当确定性裁剪能省出可观空间（>= max(4000, threshold/10)）
	// 且把占用压到安全余量（<= 0.85 * threshold，避免 1~2 步后再次撞线抖动）时，才提交 Tier 1 裁剪；
	// 若 Tier 1 救不回安全线，绝不提前改写历史（保住完整前缀让 Tier 2 摘要直接命中 KV Cache，且不刷两条压缩条）。
	tier1Target := int(float64(threshold) * tier1PruneTargetRatio)
	tier1MinSaved := threshold / 10
	if tier1MinSaved < 4000 {
		tier1MinSaved = 4000
	}
	if pres, perr := s.runPruneOnlyGated(ctx, ac, workDir, retain, tier1Target, tier1MinSaved); perr == nil {
		s.logAndEmitCompaction(pres, fmt.Sprintf("自动压缩（裁剪 %d 条旧工具结果）", pres.Pruned))
		return
	}

	res, err := s.runCompaction(ctx, ac, workDir, retain)
	if err == nil {
		s.logAndEmitCompaction(res, "自动压缩（摘要）")
		return
	}
	if !errors.Is(err, ErrNothingToCompact) {
		if forced {
			log.Printf("会话 %s 上下文已超窗且自动压缩失败: %v", s.SessionID(), err)
			s.emit(TurnErrorEvent{Message: "上下文占用已超过模型窗口，且自动压缩失败（" + err.Error() + "）。建议手动 /compact 或开启新对话段。", Force: true})
		} else {
			log.Printf("会话 %s 自动压缩失败（历史未改动）: %v", s.SessionID(), err)
			s.emit(CompactedEvent{Failed: true, Reason: err.Error()})
		}
		return
	}
	// 兜底降级（a9db/fa6d 案例）：摘要无收益时无门控运行只裁剪，尽量降压。
	if pres, perr := s.runPruneOnly(ctx, ac, workDir, retain); perr == nil {
		s.logAndEmitCompaction(pres, fmt.Sprintf("自动压缩（裁剪 %d 条旧工具结果）", pres.Pruned))
		return
	}
	if !forced {
		log.Printf("会话 %s 自动压缩无收益（占用 %.0f%%）: %v",
			s.SessionID(), float64(usage.Used)/float64(usage.Window)*100, err)
		return
	}
	log.Printf("会话 %s 上下文已超窗且压缩/裁剪均无收益: %v", s.SessionID(), err)
	s.emit(TurnErrorEvent{Message: "上下文占用已超过模型窗口，且压缩未能降低占用（" + err.Error() + "）。建议手动 /compact 或开启新对话段。", Force: true})
}

// logAndEmitCompaction 统一「压缩成功」的收尾：INFO 日志（session id、before/after、
// 是否含裁剪）+ CompactedEvent 广播。原先成功只发事件不打日志——a9db 案例排查时
// 「压了没降下来」完全无法归因（失败有日志、成功反而没有）。
func (s *Session) logAndEmitCompaction(res CompactResult, via string) {
	log.Printf("会话 %s %s完成: %d → %d tokens（省 %d，裁剪 %d 条工具结果）",
		s.SessionID(), via, res.Before, res.After, res.Saved, res.Pruned)
	s.emit(CompactedEvent{Result: res, Reason: via})
}

// runPruneOnly 是「只裁剪不摘要」的降级路径（a9db 案例的解药）：确定性把更早的
// 工具结果替换成占位，不调用模型、不产生检查点。
//
// 落库形态（与影子机制的共存设计）：裁剪**不缩短历史**——行数、配对结构、检查点
// 位置全不变，影子机制的「区间替换成检查点」形态套不上它，硬造成本远大于收益。
// 所以独立落库：store.PruneToolResults 按 seq 原地 UPDATE 正文（占位是合法 tool
// 消息内容，配对不变量天然成立），内存同临界区替换 + bumpHistoryLocked；失败回滚
// 内存（fail-closed 与检查点路径同一条纪律）。原文行被 UPDATE 覆盖——比检查点的
// 影子行「原文永久保留」弱一档，这是有意的取舍：占位写明原字节数与工具名，Search
// 翻旧账仍有线索；换来的是不引入第二种历史形状。
//
// 裁剪后的占用走锚定算术（同 runCompaction）：被压段变小，真实锚点保留、差值折算。
func (s *Session) runPruneOnly(ctx context.Context, ac *sessiondata.AgentContext, workDir string, retainTokens int) (CompactResult, error) {
	return s.runPruneOnlyGated(ctx, ac, workDir, retainTokens, 0, 0)
}

// runPruneOnlyGated 在提交落库前可选校验收益与降压目标：
//   - minSaved > 0：本次裁剪估算省下的 token 必须 >= minSaved；
//   - maxAfterUsed > 0：裁剪后预估总占用必须 <= maxAfterUsed；
// 任一门控不满足则原样返回 ErrNothingToCompact，不改内存、不写库、不发事件、不破坏 KV Cache。
func (s *Session) runPruneOnlyGated(ctx context.Context, ac *sessiondata.AgentContext, workDir string, retainTokens, maxAfterUsed, minSaved int) (CompactResult, error) {
	_ = ctx     // 摘要降级路径不调用模型；ctx 保留在签名上与 runCompaction 同形
	_ = ac      // 同上
	_ = workDir // 同上
	// 先无副作用干跑预判（不发 CompactingEvent、不改库），门控不通过时零扰动返回。
	s.repairUnpairedAtCompaction()

	s.mu.Lock()
	snapshot := append([]llm.Message(nil), s.history...)
	id := s.id
	protectHead := s.protectHead
	st := s.st
	prev := s.context
	s.mu.Unlock()

	start, end, ok := selectCompactRange(snapshot, retainTokens, protectHead)
	if !ok {
		return CompactResult{}, fmt.Errorf("%w（历史还太短，裁剪无从下手）", ErrNothingToCompact)
	}
	region := snapshot[start : end+1]
	pruneIdx, _ := pruneRegionCandidates(region)
	if pruneIdx == nil {
		return CompactResult{}, fmt.Errorf(
			"%w（区间内没有可裁剪的工具结果：不足 %d 条或全部短于 %d 字节或已裁剪）",
			ErrNothingToCompact, pruneKeepRecentToolResults+1, prunePlaceholderMinBytes)
	}
	names := make([]string, len(pruneIdx))
	for k, i := range pruneIdx {
		names[k] = toolNameOf(region, region[i].ToolCallID)
	}
	// 门控检查先不落 spill 盘（传 "" 估算收益），确认要提交后再落盘保存完整原文。
	previewTrimmed, previewSaved := prunedRegion("", region, pruneIdx, names)
	if previewSaved <= 0 {
		return CompactResult{}, fmt.Errorf("%w（裁剪没有收益）", ErrNothingToCompact)
	}
	if minSaved > 0 && previewSaved < minSaved {
		return CompactResult{}, fmt.Errorf("%w（裁剪仅省 %d tokens，未达预裁剪门槛 %d）", ErrNothingToCompact, previewSaved, minSaved)
	}
	if maxAfterUsed > 0 {
		probeHist := append([]llm.Message(nil), snapshot...)
		copy(probeHist[start:end+1], previewTrimmed)
		if projected := reanchoredUsage(prev, previewSaved, probeHist).Used; projected > maxAfterUsed {
			return CompactResult{}, fmt.Errorf("%w（裁剪后仍占 %d tokens，高于安全余量 %d）", ErrNothingToCompact, projected, maxAfterUsed)
		}
	}

	s.emit(CompactingEvent{Compacting: true})
	defer s.emit(CompactingEvent{Compacting: false})

	trimmed, savedTokens := prunedRegion(id, region, pruneIdx, names)
	if savedTokens <= 0 {
		return CompactResult{}, fmt.Errorf("%w（裁剪没有收益）", ErrNothingToCompact)
	}

	beforeTotal := 0
	for _, m := range snapshot {
		beforeTotal += estimateMessageTokens(m)
	}
	seqs := make([]int64, 0, len(pruneIdx))
	contents := make([]string, 0, len(pruneIdx))
	for _, i := range pruneIdx {
		msg := region[i]
		if msg.Seq <= 0 {
			continue
		}
		seqs = append(seqs, msg.Seq)
		contents = append(contents, trimmed[i].Content)
	}
	// 先校验历史未被并发修改，在同一临界区内落库与更新内存，绝不出现库已改而内存放弃的分叉。
	s.mu.Lock()
	if len(s.history) != len(snapshot) {
		s.mu.Unlock()
		return CompactResult{}, errors.New("会话在裁剪期间被改动，已放弃（历史未改动）")
	}
	if st != nil && len(seqs) > 0 {
		if err := st.PruneToolResults(id, seqs, contents); err != nil {
			s.mu.Unlock()
			return CompactResult{}, fmt.Errorf("裁剪落库失败（历史未改动）: %w", err)
		}
	}
	copy(s.history[start:end+1], trimmed)
	s.bumpHistoryLocked()
	s.context = reanchoredUsage(prev, savedTokens, s.history)
	updated := s.context
	s.mu.Unlock()
	s.readState.Reset()
	s.resetFactsInjection()
	persistContextUsage(st, id, updated)

	return CompactResult{
		Before:   beforeTotal,
		After:    beforeTotal - savedTokens,
		Shadowed: 0, // 不替换行
		Saved:    savedTokens,
		Pruned:   len(pruneIdx),
	}, nil
}

// Compact 手动压缩（用户 /compact 或前端入口）：不受阈值约束，空闲才允许。
// 返回哨兵错误（ErrBusy）供服务端映射错误码。
//
// 压缩期间置 compacting 防并发重入（2026-12「压缩失败: 请求超时」的顺手加固）：
// runCompaction 的摘要阶段不持 busy，同一会话同时收到两个 chat.compact 会并行
// 跑两次全量 prefill（大历史双倍费用/时间），且第二个的提交撞上第一个的
// 「会话在压缩期间被改动」防线后两边都失败。摘要慢（分钟级）所以这个窗口不小。
func (s *Session) Compact(agentID string) (CompactResult, error) {
	ac, err := s.resolveAgent(agentID)
	if err != nil {
		return CompactResult{}, err
	}
	if _, err := s.modelFor(ac); err != nil {
		return CompactResult{}, err
	}
	// 窗口态补载（windowed.go）：压缩在全量历史上选区间。
	if err := s.ensureFullHistory(); err != nil {
		return CompactResult{}, err
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return CompactResult{}, fmt.Errorf("%w（先取消当前生成再压缩）", ErrBusy)
	}
	if s.compacting {
		s.mu.Unlock()
		return CompactResult{}, fmt.Errorf("%w（压缩已在进行中，请等它完成）", ErrBusy)
	}
	s.compacting = true
	workDir := s.workDir
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.compacting = false
		s.mu.Unlock()
	}()

	// 手动压缩也要带超时（2026-12 正确性审查）：context.Background() 让端点挂死
	// 时这次请求 goroutine 永挂、compacting 永不复位（此后所有 chat.compact 被
	// ErrBusy 拒绝——会话的压缩功能整个死掉）。分钟级档：正常大会话的摘要 prefill
	// 也就分钟级，不受影响；超时走 runCompaction 既有失败路径（fail-closed，
	// 历史不动）。取值思路同 autotitleTimeout（独立短档超时），但压缩允许更久。
	ctx, cancel := context.WithTimeout(context.Background(), compactTimeout)
	defer cancel()
	res, err := s.runCompaction(ctx, ac, workDir, 0)
	if err != nil {
		return CompactResult{}, err
	}
	s.emit(CompactedEvent{Result: res, Manual: true})
	return res, nil
}
