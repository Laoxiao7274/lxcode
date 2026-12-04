// Git 管理页（前端 Git 工作台）的只读查询：git.overview / git.diff。
//
// 纪律（对齐 workspace.go 的三条）：**全部只读**——只走 project 包带 ctx+超时的
// 只读封装，绝不 commit / checkout / reset 主检出；页面上的提交由会话内检查点与
// workspace_sync 负责。原先唯一的写入口 session.worktree.release 已随直连模式
// 移除（2026-12 用户拍板）——本页现在是纯只读。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/project"
	"github.com/moyunteng/lxcode/internal/store"
)

// gitOverviewCommitLimit 是 git.overview 首页携带的提交条数；更多历史由 git.log 分页加载。
const gitOverviewCommitLimit = 30

func (s *Server) dispatchGit(c *wsClient, req *protocol.Request, params json.RawMessage) *protocol.Response {
	switch req.Method {
	case protocol.MethodGitOverview:
		var p protocol.GitOverviewParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		result, err := s.gitOverview(c.focus(), p.ProjectID)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		return protocol.NewResult(req.ID, result)

	case protocol.MethodGitDiff:
		var p protocol.GitDiffParams
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.Path) == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: 需要 path")
		}
		meta, err := s.resolveGitProject(c.focus(), p.ProjectID)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		var diff string
		if strings.TrimSpace(p.Commit) != "" {
			diff, err = project.DiffCommitFile(s.Ctx(), meta.Path, p.Commit, p.Path)
		} else {
			diff, err = project.DiffFile(s.Ctx(), meta.Path, p.Path)
		}
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, "读取文件差异失败: "+err.Error())
		}
		return protocol.NewResult(req.ID, protocol.GitDiffResult{Diff: diff})

	case protocol.MethodGitCommit:
		var p protocol.GitCommitParams
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.Hash) == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: 需要 hash")
		}
		meta, err := s.resolveGitProject(c.focus(), p.ProjectID)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		detail, err := project.CommitDetail(s.Ctx(), meta.Path, p.Hash)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, "读取提交详情失败: "+err.Error())
		}
		files := make([]protocol.GitCommitFile, len(detail.Files))
		for i, f := range detail.Files {
			files[i] = protocol.GitCommitFile{
				Path:      f.Path,
				Kind:      f.Kind,
				Additions: f.Additions,
				Deletions: f.Deletions,
				Binary:    f.Binary,
			}
		}
		return protocol.NewResult(req.ID, protocol.GitCommitDetailResult{
			Hash:      detail.Hash,
			Parents:   detail.Parents,
			Message:   detail.Message,
			Body:      detail.Body,
			Author:    detail.Author,
			Email:     detail.Email,
			When:      detail.When,
			Additions: detail.Additions,
			Deletions: detail.Deletions,
			Files:     files,
		})

	case protocol.MethodGitLog:
		var p protocol.GitLogParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		meta, err := s.resolveGitProject(c.focus(), p.ProjectID)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		limit := p.Limit
		if limit <= 0 {
			limit = gitOverviewCommitLimit
		}
		commits, hasMore, err := project.LogPage(s.Ctx(), meta.Path, p.Skip, limit, p.Query)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInternal, "读取提交历史失败: "+err.Error())
		}
		out := make([]protocol.GitCommitInfo, len(commits))
		for i, cm := range commits {
			out[i] = protocol.GitCommitInfo{Hash: cm.Hash, Message: cm.Message, Author: cm.Author, When: cm.When}
		}
		return protocol.NewResult(req.ID, protocol.GitLogResult{Commits: out, HasMore: hasMore})
	}
	return nil
}

// resolveGitProject 解析 Git 页查询的目标项目：projectID 非空 = 显式指定（项目
// 切换器），空 = 当前会话归属的项目。复用 workspace.go 的 resolveProject——
// 「当前会话没有归属项目」的报错文案两边同一条。
func (s *Server) resolveGitProject(sessionID, projectID string) (store.ProjectMeta, error) {
	return s.resolveProject(sessionID, projectID)
}

// gitOverview 汇总项目主检出的只读快照：状态 + 分支（含会话分支）+ 最近提交。
func (s *Server) gitOverview(sessionID, projectID string) (protocol.GitOverviewResult, error) {
	meta, err := s.resolveGitProject(sessionID, projectID)
	if err != nil {
		return protocol.GitOverviewResult{}, err
	}
	ctx := s.Ctx()
	main, err := project.ProjectStatus(ctx, meta.Path)
	if err != nil {
		return protocol.GitOverviewResult{}, fmt.Errorf("读取主检出状态失败: %w", err)
	}
	result := protocol.GitOverviewResult{
		Path:   meta.Path,
		Branch: main.Branch,
		Dirty:  mapDirty(main.Files),
	}

	// 全部真实本地分支（带最近提交摘要），当前分支始终排最前。
	localByName := map[string]project.LocalBranchInfo{}
	localBranches, _ := project.LocalBranches(ctx, meta.Path)
	for _, lb := range localBranches {
		localByName[lb.Name] = lb
	}
	current := protocol.GitBranchInfo{
		Name:        main.Branch,
		Current:     true,
		LastMessage: localByName[main.Branch].LastMessage,
		LastWhen:    localByName[main.Branch].LastWhen,
	}
	if ahead, behind, tracked, uerr := upstreamAheadBehind(ctx, meta.Path, main.Branch); uerr == nil && tracked {
		current.Ahead, current.Behind = ahead, behind
	}
	result.Branches = append(result.Branches, current)
	seenBranches := map[string]bool{main.Branch: true}

	// 遗留会话分支：该项目下全部**顶层**会话（含归档）里仍存在的 lxcode/session-* 分支。
	st, err := s.workspaceStore()
	if err != nil {
		return protocol.GitOverviewResult{}, err
	}
	sessions, err := st.List()
	if err != nil {
		return protocol.GitOverviewResult{}, fmt.Errorf("列出会话失败: %w", err)
	}
	for _, sess := range sessions {
		if sess.Workspace != meta.ID || sess.ParentID != "" {
			continue
		}
		branch := "lxcode/session-" + sess.ID
		exists, err := project.BranchExists(ctx, meta.Path, branch)
		if err != nil {
			return protocol.GitOverviewResult{}, fmt.Errorf("查询会话分支失败: %w", err)
		}
		if !exists {
			continue
		}
		seenBranches[branch] = true
		info := protocol.GitBranchInfo{
			Name:         branch,
			LastMessage:  localByName[branch].LastMessage,
			LastWhen:     localByName[branch].LastWhen,
			SessionID:    sess.ID,
			SessionTitle: sess.Title,
			Archived:     sess.Archived,
		}
		if ahead, err := project.CommitCountBetween(ctx, meta.Path, main.Branch, branch); err == nil {
			info.Ahead = ahead
		}
		if behind, err := project.CommitCountBetween(ctx, meta.Path, branch, main.Branch); err == nil {
			info.Behind = behind
		}
		if merged, err := project.IsAncestor(ctx, meta.Path, branch, main.Branch); err == nil {
			info.Merged = merged
		}
		wt, err := st.WorktreeOf(sess.ID)
		if err != nil {
			return protocol.GitOverviewResult{}, fmt.Errorf("读取会话工作树元数据失败: %w", err)
		}
		if wt.Path != "" {
			if _, statErr := os.Stat(wt.Path); statErr == nil {
				info.HasWorktree = true
				info.WorktreePath = wt.Path
				if dirty, err := project.StatusLines(ctx, wt.Path); err == nil {
					info.DirtyCount = len(dirty)
				}
			}
		}
		result.Branches = append(result.Branches, info)
	}

	// 仓库其余真实本地分支（feature/* / release/* 等）
	for _, lb := range localBranches {
		if seenBranches[lb.Name] {
			continue
		}
		info := protocol.GitBranchInfo{
			Name:        lb.Name,
			LastMessage: lb.LastMessage,
			LastWhen:    lb.LastWhen,
		}
		if ahead, err := project.CommitCountBetween(ctx, meta.Path, main.Branch, lb.Name); err == nil {
			info.Ahead = ahead
		}
		if behind, err := project.CommitCountBetween(ctx, meta.Path, lb.Name, main.Branch); err == nil {
			info.Behind = behind
		}
		if merged, err := project.IsAncestor(ctx, meta.Path, lb.Name, main.Branch); err == nil {
			info.Merged = merged
		}
		result.Branches = append(result.Branches, info)
	}

	commits, hasMore, err := project.LogPage(ctx, meta.Path, 0, gitOverviewCommitLimit, "")
	if err != nil {
		return protocol.GitOverviewResult{}, fmt.Errorf("读取提交历史失败: %w", err)
	}
	result.Commits = make([]protocol.GitCommitInfo, len(commits))
	for i, cm := range commits {
		result.Commits[i] = protocol.GitCommitInfo{Hash: cm.Hash, Message: cm.Message, Author: cm.Author, When: cm.When}
	}
	result.HasMoreLog = hasMore
	return result, nil
}

// mapDirty 把 status --porcelain 行映射成 GitChange（Kind 取两列状态里更"重"
// 的那档；重命名行取箭头后的新路径；Staged 标记暂存区是否已含该文件）。
func mapDirty(lines []string) []protocol.GitChange {
	changes := make([]protocol.GitChange, 0, len(lines))
	for _, line := range lines {
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		path := strings.TrimSpace(line[3:])
		if idx := strings.Index(path, " -> "); idx >= 0 {
			path = strings.TrimSpace(path[idx+4:])
		}
		if path == "" {
			continue
		}
		kind := "modified"
		switch {
		case x == '?' && y == '?':
			kind = "untracked"
		case x == 'A' || y == 'A':
			kind = "added"
		case x == 'D' || y == 'D':
			kind = "deleted"
		}
		staged := x != ' ' && x != '?'
		changes = append(changes, protocol.GitChange{Path: path, Kind: kind, Staged: staged})
	}
	return changes
}

// upstreamAheadBehind 返回本地分支相对其上游 origin/<branch> 的 ahead/behind；
// 上游引用不存在时 tracked=false（调用方按「无上游」处理，ahead/behind 记 0
// 但不展示箭头语义——前端对当前分支的 0/0 视为「未知」）。
func upstreamAheadBehind(ctx context.Context, repoDir, branch string) (ahead, behind int, tracked bool, err error) {
	upstream := "refs/remotes/origin/" + branch
	exists, err := project.RefExists(ctx, repoDir, upstream)
	if err != nil || !exists {
		return 0, 0, false, err
	}
	ahead, err = project.CommitCountBetween(ctx, repoDir, upstream, branch)
	if err != nil {
		return 0, 0, true, err
	}
	behind, err = project.CommitCountBetween(ctx, repoDir, branch, upstream)
	if err != nil {
		return 0, 0, true, err
	}
	return ahead, behind, true, nil
}
