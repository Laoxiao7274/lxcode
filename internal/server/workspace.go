// workspace_status / workspace_sync / workspace_rollback 三个 Agent 工具的
// server 侧实现：「用户无感」链路的最后一块。2026-10 架构修订：会话**直接工作在
// 主检出与用户当前分支**——sync 就是「提交主检出 +（可选）直接 push 当前分支」，
// rollback 作用于主检出当前分支；合并进程退役为遗留，本文件不再有合并语义。
//
// 三条纪律（对齐既有口径）：
//  1. status **只读**——全部走 project 包带 ctx+超时的只读封装，绝不动工作区；
//  2. sync 的 push 是显式的单一动作（RemoteExists 检查 + PushBranch），失败人话
//     报错，已完成的提交不受影响；
//  3. rollback **只作用于主检出当前分支**，绝不 push、绝不动远程；脏工作区一律
//     拒绝（绝不静默丢弃用户手工改动）；reset 目标已在远程历史中时一律拒绝
//     （只能 revert 不能 reset）。
package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/moyunteng/lxcode/internal/project"
	"github.com/moyunteng/lxcode/internal/store"
)

// statusFileLimit 是状态清单的展示上限（条）：清单是给模型看的汇报素材，
// 上百条未跟踪文件会把上下文灌满——截断并注明总数。
const statusFileLimit = 40

// syncCheckpointLimit 等文本清单的通用截断（回滚丢弃文件清单同款）。
const syncFileLimit = 40

// selfRepoPushBlocked 是本仓库（lxcode 本体）直推被闸门拦下时的完整文案。
// 三段必须都在：**为什么**被拦（本地 master 含逐轮检查点历史）、**没发生什么**
//（提交已完成、远端未动）、**该走哪条路**（push-release.mjs）。模型读到的是
// 工具结果，所以指引要能直接照抄执行。
const selfRepoPushBlocked = "推送被拒绝：本仓库是 lxcode 本体——本地 master 含历史逐轮检查点提交，" +
	"直接推送会把它们公开到远端。\n" +
	"本地提交已完成、远端未动。发版请用 `" + project.SelfRepoReleaseCommand + "`" +
	"（把上次发布以来的改动聚合成一条 `release: <version>` 提交推 origin/master）；" +
	"如需推送用户自己的项目，请在那个项目的会话里用 workspace_sync。"

// commitSummaryMax 是提交信息里摘要的字符上限（约 60 字符）。按 rune 计——
// 中文一个汉字算一个字符，按字节截会把中文砍成乱码。
const commitSummaryMax = 60

// commitSummary 取本轮用户消息的首行并截断到约 60 字符（提交信息要一眼看出是哪一轮）。
// 轮末自动检查点提交已移除后，它是 workspace_sync 默认提交信息的唯一来源。
func commitSummary(text string) string {
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > commitSummaryMax {
		text = strings.TrimSpace(string([]rune(text)[:commitSummaryMax])) + "…"
	}
	return text
}
func (s *Server) workspaceStore() (*store.Store, error) {
	if s.st == nil {
		return nil, fmt.Errorf("会话存储未启用，无法执行工作区操作")
	}
	return s.st, nil
}

// resolveProject 解析会话归属的项目（projectID 非空时优先用它，供跨会话查询）。
// 未分组会话返回自解释错误——三个工具共同的第一个门槛。
func (s *Server) resolveProject(sessionID, projectID string) (store.ProjectMeta, error) {
	st, err := s.workspaceStore()
	if err != nil {
		return store.ProjectMeta{}, err
	}
	ws := strings.TrimSpace(projectID)
	if ws == "" {
		ws, err = st.WorkspaceOf(sessionID)
		if err != nil {
			return store.ProjectMeta{}, err
		}
	}
	if ws == "" {
		return store.ProjectMeta{}, fmt.Errorf("当前会话没有归属项目（先把会话归入一个项目，工作区操作才有对象）")
	}
	meta, found, err := st.ProjectByID(ws)
	if err != nil {
		return store.ProjectMeta{}, err
	}
	if !found {
		return store.ProjectMeta{}, fmt.Errorf("项目 %s 不存在", ws)
	}
	return meta, nil
}

// clipLines 把清单截到 limit 条并注明总数（空清单返回空串）。
func clipLines(lines []string, limit int) string {
	if len(lines) == 0 {
		return ""
	}
	shown := lines
	note := ""
	if len(lines) > limit {
		shown = lines[:limit]
		note = fmt.Sprintf("\n…（共 %d 条，只列前 %d 条）", len(lines), limit)
	}
	return strings.Join(shown, "\n") + note
}

// workspaceStatus 汇报项目工作区状态：主检出（主体）+ 遗留会话分支 + 集成分支
// （全只读）。会话分支段枚举保留：存量 lxcode/session-* 分支仍是真实的改动备份，
// 新会话（直连模式）如实标注。
func (s *Server) workspaceStatus(sessionID, projectID string) (string, error) {
	meta, err := s.resolveProject(sessionID, projectID)
	if err != nil {
		return "", err
	}
	ctx := s.Ctx()
	main, err := project.ProjectStatus(ctx, meta.Path)
	if err != nil {
		return "", fmt.Errorf("读取主检出状态失败: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "项目 %s（%s）\n\n【主检出】\n- 路径：%s\n- 当前分支：%s\n", meta.Name, meta.ID, meta.Path, main.Branch)
	if len(main.Files) == 0 {
		b.WriteString("- 未提交改动：无（干净）\n")
	} else {
		fmt.Fprintf(&b, "- 未提交/未跟踪（%d 条）：\n%s\n", len(main.Files), clipLines(main.Files, statusFileLimit))
	}

	// 遗留会话分支：按项目过滤（含归档——归档的分支同样是备份，如实标注）。
	// 新架构下不再创建会话分支，这一段只会列出存量分支（用户可手工处理）。
	st, err := s.workspaceStore()
	if err != nil {
		return "", err
	}
	sessions, err := st.List()
	if err != nil {
		return "", fmt.Errorf("列出会话失败: %w", err)
	}
	b.WriteString("\n【遗留会话分支】\n")
	listed := false
	for _, sess := range sessions {
		if sess.Workspace != meta.ID {
			continue
		}
		wt, err := st.WorktreeOf(sess.ID)
		if err != nil {
			fmt.Fprintf(&b, "- %s（%s）：读取 worktree 元数据失败: %v\n", sess.Title, sess.ID, err)
			continue
		}
		if wt.Path == "" && wt.Branch == "" {
			// 直连模式的新会话：没有独立分支，如实标注、不计入清单主体。
			fmt.Fprintf(&b, "- %s（%s）：直连主检出模式（无独立分支）%s\n", sess.Title, sess.ID, archivedNote(sess.Archived))
			listed = true
			continue
		}
		listed = true
		if wt.Branch == "" {
			fmt.Fprintf(&b, "- %s（%s）：还没有会话分支（未发过消息）%s\n", sess.Title, sess.ID, archivedNote(sess.Archived))
			continue
		}
		// ahead：base 用会话自己的基线提交；拿不到就以主检出当前分支为参考点并注明。
		base, refNote := wt.BaseCommit, ""
		if base == "" {
			base, refNote = main.Branch, "（参考点为主检出当前分支）"
		}
		ahead, err := project.CommitCountBetween(ctx, meta.Path, base, wt.Branch)
		if err != nil {
			fmt.Fprintf(&b, "- %s（%s，分支 %s%s）：统计提交失败: %v\n", sess.Title, sess.ID, wt.Branch, archivedNote(sess.Archived), err)
			continue
		}
		line := fmt.Sprintf("- %s（%s，分支 %s%s）：领先参考点 %d 个提交", sess.Title, sess.ID, wt.Branch, archivedNote(sess.Archived), ahead)
		if refNote != "" {
			line += refNote
		}
		if wt.Path != "" {
			if _, statErr := os.Stat(wt.Path); statErr == nil {
				dirty, err := project.StatusLines(ctx, wt.Path)
				if err != nil {
					line += fmt.Sprintf("；有工作树（改动查询失败: %v）", err)
				} else if len(dirty) == 0 {
					line += "；有工作树（干净）"
				} else {
					line += fmt.Sprintf("；有工作树（%d 条未提交改动）", len(dirty))
				}
			} else {
				// 「分支存在但目录不在」是常态（释放只删目录、保留分支与元数据）
				line += "；无工作树（分支保留，可恢复）"
			}
		} else {
			line += "；无工作树（未创建或已释放）"
		}
		if merged, err := project.IsAncestor(ctx, meta.Path, wt.Branch, main.Branch); err != nil {
			line += fmt.Sprintf("；合并状态查询失败: %v", err)
		} else if merged {
			line += "；已并入主检出当前分支"
		}
		b.WriteString(line + "\n")
	}
	if !listed {
		b.WriteString("- （该项目下没有会话分支）\n")
	}

	// 集成分支（遗留，若存在）：ahead/behind 相对主检出当前分支。新架构不再
	// 合并到集成分支，存量分支如实展示供用户手工处理。
	const integration = "lxcode/integration"
	exists, err := project.BranchExists(ctx, meta.Path, integration)
	if err != nil {
		return "", fmt.Errorf("查询集成分支失败: %w", err)
	}
	b.WriteString("\n【集成分支（遗留）】\n")
	if !exists {
		b.WriteString("- lxcode/integration 不存在（合并流程已退役）\n")
	} else {
		ahead, err := project.CommitCountBetween(ctx, meta.Path, main.Branch, integration)
		if err != nil {
			return "", fmt.Errorf("统计集成分支提交失败: %w", err)
		}
		behind, err := project.CommitCountBetween(ctx, meta.Path, integration, main.Branch)
		if err != nil {
			return "", fmt.Errorf("统计主检出提交失败: %w", err)
		}
		fmt.Fprintf(&b, "- lxcode/integration：领先主检出 %d 个提交，落后 %d 个提交\n", ahead, behind)
	}
	return b.String(), nil
}

// archivedNote 归档标注（清单里如实区分，不隐藏）。
func archivedNote(archived bool) string {
	if archived {
		return "，已归档"
	}
	return ""
}

// workspaceSync 执行「提交主检出 →（可选）直接 push 当前分支」：
// 2026-10 架构修订——合并进程退役，push 不再是合并任务的收尾步骤，而是 sync 的
// 显式第二步（当前分支直接推 origin）。
//
// 2026-10 用户拍板：轮末自动检查点提交已移除，这里是**唯一**的提交入口（用户或
// 模型显式要求时才提交）。改动因此按「这一轮会话的改动」累计，提交信息的默认摘要
// 仍取最近一条用户消息。
//
// 仓库级闸门：本仓库（lxcode 本体，判据见 project.IsSelfRepo）的 push=true 被拒绝
// 并给出发版指引——本地 master 含历史逐轮检查点，直推即公开它们；push=false 的提交
// 完全不受影响（普通提交是正常流程）。
func (s *Server) workspaceSync(sessionID, message string, push bool) (string, error) {
	st, err := s.workspaceStore()
	if err != nil {
		return "", err
	}
	meta, err := s.resolveProject(sessionID, "")
	if err != nil {
		return "", err
	}
	dir := meta.Path // 主检出：提交与推送都发生在这里
	// 仓库级推送闸门（lxcode 本体）：本地 master 上全是历史逐轮检查点提交，直推会把
	// 它们公开——发版只能走 scripts/push-release.mjs 的聚合发布线。**提交照常**，
	// 只拦 push=true；普通项目（无指纹文件）不受影响。
	// 前置到任何写动作之前：拒绝时工作区一个字节都不动。
	selfRepo := push && project.IsSelfRepo(dir)
	ctx := s.Ctx()
	branch, err := project.CurrentBranch(ctx, dir)
	if err != nil {
		return "", fmt.Errorf("读取主检出当前分支失败: %w", err)
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		// 默认取最近一条用户消息的首行（自动提交移除后，摘要规则只剩这一处用）。
		if _, lastUser, err := st.LastUserTurn(sessionID); err == nil {
			msg = commitSummary(lastUser)
		}
		if msg == "" {
			msg = "工作区同步"
		}
	}
	// 第一步：提交主检出（干净则跳过，不报错）。
	committed, err := project.CommitAll(ctx, dir, msg)
	if err != nil {
		return "", fmt.Errorf("提交失败: %w", err)
	}
	var b strings.Builder
	if committed {
		// 提交序号 = 相对会话基线的提交数（基线未知时退回 HEAD^ 只数最近一个）。
		wt, werr := st.WorktreeOf(sessionID)
		n := 0
		base := ""
		if werr == nil {
			base = wt.BaseCommit
		}
		if base == "" {
			base = "HEAD^"
		}
		if cnt, cerr := project.CommitCountBetween(ctx, dir, base, "HEAD"); cerr == nil {
			n = cnt
		}
		fmt.Fprintf(&b, "已提交（本会话第 %d 个提交，%s）到分支 %s。", n, msg, branch)
	} else {
		b.WriteString("工作区没有未提交改动，跳过提交。")
	}
	if !push {
		b.WriteString("本次不推送。")
		return b.String(), nil
	}
	if selfRepo {
		// 闸门命中：提交已完成（上面那一步），推送被拒绝并给出唯一正确通道。
		b.WriteString(selfRepoPushBlocked)
		return b.String(), nil
	}
	// 第二步：直接推送当前分支到 origin（合并流程已退役）。
	if ok, rerr := project.RemoteExists(ctx, dir, "origin"); rerr != nil {
		return "", fmt.Errorf("检查远程 origin 失败: %w", rerr)
	} else if !ok {
		return "", fmt.Errorf("已提交到分支 %s，但该项目没有配置远程 origin，无法推送（先 git remote add origin <地址>）", branch)
	}
	if err := project.PushBranch(ctx, dir, branch); err != nil {
		return "", fmt.Errorf("已提交到分支 %s，但推送失败: %w", branch, err)
	}
	fmt.Fprintf(&b, "已把分支 %s 推送到远程 origin。", branch)
	return b.String(), nil
}

// rollbackPlan 是回滚的执行计划（确认门在计划上做，执行只照计划做）。
type rollbackPlan struct {
	repoDir string   // 主检出路径（回滚作用在主检出当前分支上）
	branch  string   // 主检出当前分支（确认文案展示用）
	oldHead string   // 回滚前的 HEAD
	newHead string   // 回滚到的提交
	files   []string // 将被丢弃的文件清单（git diff --name-status 新..旧）
	warns   []string // 警告（如「该提交已并进集成分支」）
	drops   int      // 将丢弃的提交数
}

// planRollback 生成回滚计划并做全部前置校验（只读，不动工作区）：
//   - 脏工作区拒绝（绝不静默丢弃用户手工改动）；
//   - target 是 hash 时校验它在当前分支历史上（是 HEAD 的祖先）；
//   - **reset 目标已在远程历史中时拒绝**（硬纪律：已推送的提交只能 revert 不能
//     reset——本地 reset 会与远程历史分叉）。
//
// **2026-10 用户拍板移除轮末自动检查点提交之后**：工具保留，但 `last-turn` 的
// 语义从「退到上一轮检查点」退化为「退到上一个提交」（HEAD~1）——中间没有自动
// 提交的轮次不再有回滚锚点，回滚只能到手工/显式提交（workspace_sync）为止。
// 这条退化在确认门文案与执行结果里如实告知（见 rollbackConfirmText / workspaceRollback）。
func (s *Server) planRollback(sessionID, target string) (*rollbackPlan, error) {
	st, err := s.workspaceStore()
	if err != nil {
		return nil, err
	}
	meta, err := s.resolveProject(sessionID, "")
	if err != nil {
		return nil, err
	}
	dir := meta.Path // 主检出
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("项目主检出目录不存在（%s），无法回滚", dir)
	}
	ctx := s.Ctx()
	branch, err := project.CurrentBranch(ctx, dir)
	if err != nil {
		return nil, err
	}
	// 会话基线：worktree_base 列的新语义 = 会话开始时的 HEAD（首次准备时记录）。
	// 老会话该列存的是旧 worktree 基线——语义同样是「这条会话开始时的 HEAD」，直接沿用。
	wt, err := st.WorktreeOf(sessionID)
	if err != nil {
		return nil, err
	}
	base := wt.BaseCommit
	oldHead, err := project.ResolveCommit(ctx, dir, "HEAD")
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(target) {
	case "", "last-turn":
		// HEAD 就是基线 = 还没有任何提交。
		if base != "" && oldHead == base {
			return nil, fmt.Errorf("还没有可回滚的提交（当前就在会话基线上）")
		}
		head, err := project.ResolveCommit(ctx, dir, "HEAD~1")
		if err != nil {
			return nil, fmt.Errorf("还没有可回滚的提交: %w", err)
		}
		return s.finishRollbackPlan(ctx, dir, branch, oldHead, head)
	case "session-start":
		if base == "" {
			// 基线元数据缺失：退回根提交（仓库最早的提交即会话可回的起点）。
			roots, err := project.RootCommits(ctx, dir)
			if err != nil || len(roots) == 0 {
				return nil, fmt.Errorf("会话基线未知且找不到根提交，无法回滚到会话起点")
			}
			base = roots[len(roots)-1]
		}
		return s.finishRollbackPlan(ctx, dir, branch, oldHead, base)
	default:
		// 原始 commit hash：必须在当前分支历史上（是 HEAD 的祖先）才允许。
		head, err := project.ResolveCommit(ctx, dir, strings.TrimSpace(target))
		if err != nil {
			return nil, err
		}
		ok, err := project.IsAncestor(ctx, dir, head, oldHead)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("提交 %s 不在当前分支历史上，拒绝回滚（只允许回滚当前分支自己的历史）", head)
		}
		return s.finishRollbackPlan(ctx, dir, branch, oldHead, head)
	}
}

// finishRollbackPlan 在目标提交定下来之后补齐计划的公共部分：
// 脏工作区拒绝、已推送拒绝、丢弃文件清单、丢弃提交数、集成分支警告。
func (s *Server) finishRollbackPlan(ctx context.Context, dir, branch, oldHead, newHead string) (*rollbackPlan, error) {
	// 硬纪律一：reset 前工作区必须干净——用户手工改动绝不被静默丢弃。
	dirty, err := project.StatusLines(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("检查工作区状态失败: %w", err)
	}
	if len(dirty) > 0 {
		return nil, fmt.Errorf("工作区有未提交改动，先提交或说明如何处理：\n%s", clipLines(dirty, 10))
	}
	// 硬纪律二：将被丢弃的提交区间（newHead..oldHead）中若有任意一条已在远程历史中 → 拒绝。
	// 已推送的提交只能 revert 不能 reset——本地 reset 会与远程历史分叉。
	if onRemote, err := project.RangeOnRemote(ctx, dir, newHead, oldHead); err != nil {
		return nil, err
	} else if onRemote {
		return nil, fmt.Errorf("目标 %s 之后存在已推送到远程的提交，只能 revert 不能 reset（回滚被拒绝）", short7(newHead))
	}
	plan := &rollbackPlan{repoDir: dir, branch: branch, oldHead: oldHead, newHead: newHead}
	// 丢弃的文件清单：方向是 新..旧——状态字母表示「回滚会丢掉什么」（A=将删除）。
	files, err := project.DiffNameStatus(ctx, dir, newHead, oldHead)
	if err != nil {
		return nil, fmt.Errorf("统计将被丢弃的文件失败: %w", err)
	}
	plan.files = files
	if drops, err := project.CommitCountBetween(ctx, dir, newHead, oldHead); err == nil {
		plan.drops = drops
	}
	// 集成分支警告（遗留）：目标提交已经并进集成分支的话，主检出的回滚不会撤销
	// 集成分支上的内容——必须如实警告，不能让用户以为撤销生效了。
	const integration = "lxcode/integration"
	if exists, err := project.BranchExists(ctx, dir, integration); err == nil && exists {
		if merged, err := project.IsAncestor(ctx, dir, newHead, integration); err == nil && merged {
			plan.warns = append(plan.warns,
				"该提交已合并进集成分支（遗留），主检出的回滚不会撤销集成分支上的内容；如需撤销请 revert。")
		}
	}
	return plan, nil
}

// rollbackNoCheckpointNote 是「自动检查点已移除」的如实说明：模型与用户都必须
// 知道 last-turn 现在指的是「上一个提交」，而不是「上一轮对话」。
const rollbackNoCheckpointNote = "注意：轮末自动检查点提交已移除（2026-10 用户拍板，回滚方案后期重新设计），" +
	"last-turn 现在指「上一个提交」——只有经 workspace_sync（或用户手工提交）落过的改动才有回滚锚点，" +
	"尚未提交的轮次改动不会被回滚。如需按轮回滚，请先让用户确认提交策略。"

// rollbackConfirmText 组确认门文案（「将丢弃多少个提交，涉及哪些文件」）。
// 计划生成失败时回一条通用文案——确认门照常生效，具体错误在执行时报给模型。
func (s *Server) rollbackConfirmText(sessionID, target string) string {
	label := strings.TrimSpace(target)
	if label == "" {
		label = "last-turn"
	}
	plan, err := s.planRollback(sessionID, target)
	if err != nil {
		return fmt.Sprintf("将把主检出当前分支回滚（目标：%s），丢弃其后的提交。该操作不可逆，确认执行？\n%s", label, rollbackNoCheckpointNote)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "将把主检出分支 %s 从 %s 回滚到 %s，丢弃其后的 %d 个提交（该操作不可逆）。",
		plan.branch, short7(plan.oldHead), short7(plan.newHead), plan.drops)
	if len(plan.files) > 0 {
		fmt.Fprintf(&b, "\n涉及的文件：\n%s", clipLines(plan.files, syncFileLimit))
	} else {
		b.WriteString("\n不涉及文件内容变化（只移动分支指针）。")
	}
	for _, w := range plan.warns {
		b.WriteString("\n警告：" + w)
	}
	b.WriteString("\n" + rollbackNoCheckpointNote)
	return b.String()
}

// syncConfirmText 组 sync 的确认门文案（说清将执行「提交 +（可选）直接推送」
// 哪些动作——用户必须知道自己确认的是什么）。
//
// 本仓库（lxcode 本体）的 push 会被闸门拦下：确认文案必须在**确认之前**就说清
// 「只提交、不推送」以及发版该走哪条路，不能让用户确认一个不会发生的推送。
func (s *Server) syncConfirmText(sessionID string, push bool) string {
	var b strings.Builder
	b.WriteString("将执行：\n1. 提交主检出的全部改动（git add -A + commit，提交到当前分支）")
	dir := ""
	if meta, err := s.resolveProject(sessionID, ""); err == nil {
		dir = meta.Path
		if branch, berr := project.CurrentBranch(s.Ctx(), meta.Path); berr == nil {
			fmt.Fprintf(&b, "（分支 %s）", branch)
		}
		if _, lastUser, uerr := s.st.LastUserTurn(sessionID); uerr == nil {
			if msg := commitSummary(lastUser); msg != "" {
				fmt.Fprintf(&b, "，提交信息：%s", msg)
			}
		}
	}
	if push {
		if dir != "" && project.IsSelfRepo(dir) {
			fmt.Fprintf(&b, "\n2. 推送会被拒绝：本仓库是 lxcode 本体（本地 master 含历史逐轮检查点，"+
				"直推会公开它们）——本次只提交，发版请用 `%s`。", project.SelfRepoReleaseCommand)
		} else {
			b.WriteString("\n2. 把当前分支直接推送到远程 origin")
		}
	}
	b.WriteString("\n确认执行？")
	return b.String()
}

// workspaceRollback 执行回滚（计划在前置校验阶段生成，这里照计划 reset）。
func (s *Server) workspaceRollback(sessionID, target string) (string, error) {
	plan, err := s.planRollback(sessionID, target)
	if err != nil {
		return "", err
	}
	if err := project.ResetHard(s.Ctx(), plan.repoDir, plan.newHead); err != nil {
		return "", fmt.Errorf("回滚失败: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "已把分支 %s 回滚到提交 %s（丢弃了其后的 %d 个提交）。",
		plan.branch, short7(plan.newHead), plan.drops)
	if len(plan.files) == 0 {
		b.WriteString("\n丢弃的文件：无（只移动了分支指针）。")
	} else {
		fmt.Fprintf(&b, "\n丢弃的文件：\n%s", clipLines(plan.files, syncFileLimit))
	}
	for _, w := range plan.warns {
		b.WriteString("\n警告：" + w)
	}
	b.WriteString("\n" + rollbackNoCheckpointNote)
	return b.String(), nil
}

// short7 取 hash 前 7 位（展示用；空串安全）。
func short7(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

// ---------- workspace_publish：产物发布到主检出 ----------

// publishSourceLimit 等文本清单的展示上限（发布覆盖清单与确认文案同款截断）。
const publishFileLimit = 40

// preparePublish 是 publish 确认与执行共用的前置校验（只读）：
// 解析会话归属项目（主检出 = meta.Path）与本会话工作树，净化 source/target
// 相对路径，校验源在工作树内真实存在。返回净化后的相对路径与两端根目录。
func (s *Server) preparePublish(sessionID, source, target string) (srcRoot, dstRoot, srcRel, dstRel string, err error) {
	st, err := s.workspaceStore()
	if err != nil {
		return "", "", "", "", err
	}
	ws, err := st.WorkspaceOf(sessionID)
	if err != nil {
		return "", "", "", "", err
	}
	if ws == "" {
		return "", "", "", "", fmt.Errorf("当前会话没有归属项目，无处可发布（先把会话归入一个项目）")
	}
	meta, found, err := st.ProjectByID(ws)
	if err != nil {
		return "", "", "", "", err
	}
	if !found {
		return "", "", "", "", fmt.Errorf("项目 %s 不存在", ws)
	}
	wt, err := st.WorktreeOf(sessionID)
	if err != nil {
		return "", "", "", "", err
	}
	if wt.Path == "" {
		// 直连模式（2026-10 架构修订）：会话直接工作在主检出——产物本来就在
		// 项目里，发布没有意义。
		return "", "", "", "", fmt.Errorf("本会话直接工作在项目主检出，产物已经在项目里，无需发布（workspace_publish 是旧工作树架构的遗留工具）")
	}
	if _, err := os.Stat(wt.Path); err != nil {
		return "", "", "", "", fmt.Errorf("本会话工作树目录不存在（可能已被释放），无法发布")
	}
	srcRel, err = project.CleanPublishRel(source)
	if err != nil {
		return "", "", "", "", err
	}
	// target 缺省 = 与 source 相同；同样必须是项目根内的相对路径（防穿越）。
	if strings.TrimSpace(target) == "" {
		dstRel = srcRel
	} else if dstRel, err = project.CleanPublishRel(target); err != nil {
		return "", "", "", "", fmt.Errorf("target 无效: %w", err)
	}
	// 源必须在工作树内真实存在（确认门之前就拒绝，不让用户确认一个落空的计划）。
	if _, err := os.Stat(filepath.Join(wt.Path, srcRel)); err != nil {
		return "", "", "", "", fmt.Errorf("会话工作树里不存在 %s（检查路径，或先在工作树里完成构建）", srcRel)
	}
	// 相对路径统一成 `/` 形态再返回：发布对象是相对路径语义，文案（确认门/
	// 执行结果）在 Windows 上不该出现 dist\app.exe 这种反斜杠形态。
	// filepath.Join/CleanPublishRel 对 `/` 形态照常处理，仅影响展示。
	return wt.Path, meta.Path, filepath.ToSlash(srcRel), filepath.ToSlash(dstRel), nil
}

// publishConfirmText 组 publish 的确认门文案：发布到哪、多少文件、
// **会不会覆盖主检出已有的文件**（会覆盖时列出文件清单——用户必须知道
// 自己确认的是什么）。计划生成失败时回一条通用文案，确认门照常生效，
// 具体错误在执行时报给模型。
func (s *Server) publishConfirmText(sessionID, source, target string, exclude []string) string {
	srcRoot, dstRoot, srcRel, dstRel, err := s.preparePublish(sessionID, source, target)
	if err != nil {
		return fmt.Sprintf("将把会话工作树的 %s 复制到项目主检出对应位置（同名文件将覆盖）。确认执行？",
			strings.TrimSpace(source))
	}
	plan, err := project.PlanPublish(s.Ctx(), srcRoot, dstRoot, srcRel, dstRel, exclude)
	if err != nil {
		return fmt.Sprintf("将把会话工作树的 %s 复制到主检出 %s（同名文件将覆盖）。确认执行？", srcRel, dstRel)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "将把会话工作树的 %s 发布到主检出 %s（共 %d 个文件，约 %s）。",
		srcRel, dstRel, len(plan.Files), humanBytes(plan.TotalBytes))
	if len(plan.Overwrites) > 0 {
		fmt.Fprintf(&b, "\n将覆盖主检出已有的 %s 下 %d 个文件：\n%s", dstRel, len(plan.Overwrites),
			clipLines(plan.Overwrites, publishFileLimit))
	} else {
		b.WriteString("\n不覆盖主检出已有文件（目标位置无同名文件）。")
	}
	b.WriteString("\n确认执行？")
	return b.String()
}

// workspacePublish 执行发布：源已在确认门前校验过存在，这里照计划复制。
func (s *Server) workspacePublish(sessionID, source, target string, exclude []string) (string, error) {
	srcRoot, dstRoot, srcRel, dstRel, err := s.preparePublish(sessionID, source, target)
	if err != nil {
		return "", err
	}
	published, skipped, err := project.PublishPathsTo(s.Ctx(), srcRoot, dstRoot, srcRel, dstRel, exclude)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "已发布 %d 个文件到主检出 %s。", published, dstRel)
	if skipped > 0 {
		fmt.Fprintf(&b, "（跳过 %d 个排除项）", skipped)
	}
	return b.String(), nil
}

// humanBytes 把字节数组成人话（确认文案用；不需要精确到字节）。
func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
