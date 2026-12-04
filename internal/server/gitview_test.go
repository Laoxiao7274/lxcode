// Git 管理页只读查询（git.overview / git.diff）的验收用例：干净/脏主检出、
// 会话分支 ahead/merged/hasWorktree、log 条数、diff（修改/未跟踪/32KB 截断）、
// 无归属项目报错。git 全部用临时目录——不碰任何真实仓库。
package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/protocol"
)

// callGitOverview 调 git.overview 并解码结果（wantErr 非空 = 期望报错且文案含它）。
func callGitOverview(t *testing.T, client *wsTestClient, projectID string) protocol.GitOverviewResult {
	t.Helper()
	var params protocol.GitOverviewParams
	if projectID != "" {
		params.ProjectID = projectID
	}
	resp := client.call(protocol.MethodGitOverview, params)
	if resp == nil || resp.Error != nil {
		t.Fatalf("git.overview 失败: %+v", resp)
	}
	var result protocol.GitOverviewResult
	decodeServerResult(t, resp.Result, &result)
	return result
}

// TestGitOverviewDirtyAndSessionBranch（干净/脏主检出 + 遗留会话分支 ahead/hasWorktree）。
// 直连架构：会话的提交直接落在主检出当前分支（历史随之增长；轮末自动提交已移除，
// 这里的提交由测试自己造）；会话分支段落
// 只列存量 lxcode/session-* 分支（用老数据形态伪造）。
func TestGitOverviewDirtyAndSessionBranch(t *testing.T) {
	repo := initGitProject(t)
	srv, client, mgr := newJobTestServer(t, immediateStream)
	meta := addGitProject(t, client, repo)
	id := newProjectSessionWithCommits(t, srv, client, repo, 2)

	legacyID := createTestSession(t, client, meta.ID)
	wt := legacyWorktree(t, srv, meta.ID, legacyID)
	// 发一轮消息：会话清单（git.overview 的枚举源）只含存活会话（有历史的）。
	if resp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: legacyID, Text: "legacy"}); resp == nil || resp.Error != nil {
		t.Fatalf("legacy chat.send failed: %+v", resp)
	}
	waitSessionEvent(t, client, protocol.EventDone, legacyID)
	if err := os.WriteFile(filepath.Join(wt.Path, "legacy.txt"), []byte("legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitServerTest(t, wt.Path, "add", "-A")
	gitServerTest(t, wt.Path, "commit", "-m", "legacy change")

	// 主检出弄脏：改一个已跟踪文件 + 一个未跟踪文件。
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("brand new\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	overview := callGitOverview(t, client, "")
	if overview.Path != repo {
		t.Fatalf("Path = %q, want %q", overview.Path, repo)
	}
	if overview.Branch == "" {
		t.Fatal("Branch 不应为空")
	}

	// 脏清单：modified（base.txt）与 untracked（new.txt）都要在，类别正确。
	byPath := map[string]string{}
	for _, ch := range overview.Dirty {
		byPath[ch.Path] = ch.Kind
	}
	if byPath["base.txt"] != "modified" {
		t.Fatalf("base.txt 应为 modified: %v", byPath)
	}
	if byPath["new.txt"] != "untracked" {
		t.Fatalf("new.txt 应为 untracked: %v", byPath)
	}

	// 存量会话分支：伪造老 worktree（一次提交 + 干净工作树）。
	overview = callGitOverview(t, client, "")
	// 分支：第一条 = 主检出当前分支；遗留会话分支带元数据与工作树。
	if len(overview.Branches) < 2 {
		t.Fatalf("应有当前分支 + 遗留会话分支: %+v", overview.Branches)
	}
	current := overview.Branches[0]
	if !current.Current || current.Name != overview.Branch {
		t.Fatalf("第一条应是当前分支: %+v", current)
	}
	var sessionBranch *protocol.GitBranchInfo
	for i := range overview.Branches {
		if overview.Branches[i].SessionID == legacyID {
			sessionBranch = &overview.Branches[i]
		}
	}
	if sessionBranch == nil {
		t.Fatalf("应列出会话分支 lxcode/session-%s: %+v", legacyID, overview.Branches)
	}
	if sessionBranch.Name != "lxcode/session-"+legacyID {
		t.Fatalf("会话分支名不符: %+v", sessionBranch)
	}
	if sessionBranch.Ahead != 1 {
		t.Fatalf("会话分支应领先主检出 1 个提交: %+v", sessionBranch)
	}
	if !sessionBranch.HasWorktree || sessionBranch.WorktreePath == "" {
		t.Fatalf("会话分支应有工作树: %+v", sessionBranch)
	}
	if sessionBranch.DirtyCount != 0 {
		t.Fatalf("会话工作树刚提交完应干净: %+v", sessionBranch)
	}
	// 直连会话没有分支条目（分支不存在就不编一条）。
	for i := range overview.Branches {
		if overview.Branches[i].SessionID == id {
			t.Fatalf("直连会话不该有分支条目: %+v", overview.Branches[i])
		}
	}

	// 提交历史：主检出 = 基线 + 直连会话的 2 个提交。
	if len(overview.Commits) != 3 {
		t.Fatalf("主检出应有 3 条提交: %+v", overview.Commits)
	}
	if overview.Commits[0].Message != "第 2 轮：测试改动 2" || len(overview.Commits[0].Hash) != 40 {
		t.Fatalf("最新提交应是直连会话的提交: %+v", overview.Commits[0])
	}

	// 释放入口（session.worktree.release）已随直连模式移除（2026-12 用户拍板）：
	// 遗留工作树目录与分支一律保留，git.overview 照常如实展示。
	_ = mgr
}

// TestGitOverviewMergedBranch：遗留会话分支被并入主检出后 Merged=true。
func TestGitOverviewMergedBranch(t *testing.T) {
	repo := initGitProject(t)
	srv, client, _ := newJobTestServer(t, immediateStream)
	meta := addGitProject(t, client, repo)
	id := createTestSession(t, client, meta.ID)
	wt := legacyWorktree(t, srv, meta.ID, id)
	if resp := client.call(protocol.MethodChatSend, protocol.ChatSendParams{SessionID: id, Text: "你好"}); resp == nil || resp.Error != nil {
		t.Fatalf("chat.send failed: %+v", resp)
	}
	waitSessionEvent(t, client, protocol.EventDone, id)
	// 在遗留分支上提交一个改动（只新增文件，不碰主检出内容）。
	if err := os.WriteFile(filepath.Join(wt.Path, "legacy.txt"), []byte("legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitServerTest(t, wt.Path, "add", "-A")
	gitServerTest(t, wt.Path, "commit", "-m", "legacy change")

	// 把会话分支快进并进主检出。
	gitServerTest(t, repo, "merge", "--ff-only", "lxcode/session-"+id)

	overview := callGitOverview(t, client, "")
	var sessionBranch *protocol.GitBranchInfo
	for i := range overview.Branches {
		if overview.Branches[i].SessionID == id {
			sessionBranch = &overview.Branches[i]
		}
	}
	if sessionBranch == nil {
		t.Fatalf("应列出会话分支: %+v", overview.Branches)
	}
	if !sessionBranch.Merged {
		t.Fatalf("并入后 Merged 应为真: %+v", sessionBranch)
	}
	if sessionBranch.Ahead != 0 || sessionBranch.Behind != 0 {
		t.Fatalf("并入后 ahead/behind 都应为 0: %+v", sessionBranch)
	}
	// 主检出历史随之多了一条会话提交（base + legacy change）。
	if len(overview.Commits) != 2 {
		t.Fatalf("主检出应有 2 条提交: %+v", overview.Commits)
	}
}

// TestGitOverviewNoProject：未分组会话不带 project_id 查询 → 人话报错。
func TestGitOverviewNoProject(t *testing.T) {
	_, client, _ := newJobTestServer(t, immediateStream)
	id := createTestSession(t, client, "")
	client.call(protocol.MethodSessionResume, protocol.SessionResumeParams{ID: id})
	resp := client.call(protocol.MethodGitOverview, protocol.GitOverviewParams{})
	if resp == nil || resp.Error == nil {
		t.Fatalf("未分组会话应报错: %+v", resp)
	}
	if !strings.Contains(resp.Error.Message, "归属项目") {
		t.Fatalf("报错应说明没有归属项目: %q", resp.Error.Message)
	}
}

// TestGitDiffModifiedUntrackedAndTruncation：diff 三态 + 路径越界拒绝。
func TestGitDiffModifiedUntrackedAndTruncation(t *testing.T) {
	repo := initGitProject(t)
	_, client, _ := newJobTestServer(t, immediateStream)
	meta := addGitProject(t, client, repo)

	// ① 已跟踪文件的修改 diff。
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp := client.call(protocol.MethodGitDiff, protocol.GitDiffParams{ProjectID: meta.ID, Path: "base.txt"})
	if resp == nil || resp.Error != nil {
		t.Fatalf("git.diff 失败: %+v", resp)
	}
	var result protocol.GitDiffResult
	decodeServerResult(t, resp.Result, &result)
	if !strings.Contains(result.Diff, "-base") || !strings.Contains(result.Diff, "+changed") {
		t.Fatalf("修改文件应给出 -/+ 行: %q", result.Diff)
	}

	// ② 未跟踪文件：全量内容按新增标记。
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("brand new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = client.call(protocol.MethodGitDiff, protocol.GitDiffParams{ProjectID: meta.ID, Path: "new.txt"})
	if resp == nil || resp.Error != nil {
		t.Fatalf("git.diff(未跟踪) 失败: %+v", resp)
	}
	decodeServerResult(t, resp.Result, &result)
	if !strings.Contains(result.Diff, "brand new") || !strings.HasPrefix(result.Diff, "+++") {
		t.Fatalf("未跟踪文件应给全量内容标记: %q", result.Diff)
	}

	// ③ 超过 32KB 的未跟踪文件：截断并注明。
	big := strings.Repeat("x", 40*1024) + "\n"
	if err := os.WriteFile(filepath.Join(repo, "big.txt"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = client.call(protocol.MethodGitDiff, protocol.GitDiffParams{ProjectID: meta.ID, Path: "big.txt"})
	if resp == nil || resp.Error != nil {
		t.Fatalf("git.diff(大文件) 失败: %+v", resp)
	}
	decodeServerResult(t, resp.Result, &result)
	if len(result.Diff) > 42*1024 || !strings.Contains(result.Diff, "截断") {
		t.Fatalf("大文件 diff 应截断并注明: len=%d", len(result.Diff))
	}

	// ④ 路径越界直接拒绝。
	resp = client.call(protocol.MethodGitDiff, protocol.GitDiffParams{ProjectID: meta.ID, Path: "../outside.txt"})
	if resp == nil || resp.Error == nil {
		t.Fatalf("路径越界应报错: %+v", resp)
	}
}

// TestGitDiffParamsRequirePath：缺 path 报参数错误。
func TestGitDiffParamsRequirePath(t *testing.T) {
	repo := initGitProject(t)
	_, client, _ := newJobTestServer(t, immediateStream)
	meta := addGitProject(t, client, repo)
	resp := client.call(protocol.MethodGitDiff, protocol.GitDiffParams{ProjectID: meta.ID})
	if resp == nil || resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("缺 path 应报参数错误: %+v", resp)
	}
	// wire 形态抽查：GitBranchInfo 的会话字段是 omitempty（主检出分支不带会话键）。
	overview := callGitOverview(t, client, meta.ID)
	raw, err := json.Marshal(overview.Branches[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "session_id") {
		t.Fatalf("主检出分支不该带会话键: %s", raw)
	}
}

// TestGitCommitDetailLogAndStagedDiff：验证 git.commit、git.diff(commit + staged)、git.log 分页/搜索与本地分支列举。
func TestGitCommitDetailLogAndStagedDiff(t *testing.T) {
	repo := initGitProject(t)
	_, client, _ := newJobTestServer(t, immediateStream)
	meta := addGitProject(t, client, repo)

	// 造一条带 body 与多文件改动的历史提交
	if err := os.WriteFile(filepath.Join(repo, "alpha.txt"), []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("updated-base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitServerTest(t, repo, "add", "-A")
	gitServerTest(t, repo, "commit", "-m", "feat: add alpha", "-m", "详细提交说明第一行\n第二行")

	// 再建一个真实本地分支 feature/demo
	gitServerTest(t, repo, "branch", "feature/demo")

	// 制造一个已暂存（staged）改动，确认 git.diff 能看到它（不再空白）
	if err := os.WriteFile(filepath.Join(repo, "alpha.txt"), []byte("line1\nline2\nstaged-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitServerTest(t, repo, "add", "alpha.txt")

	overview := callGitOverview(t, client, meta.ID)
	foundFeature := false
	for _, b := range overview.Branches {
		if b.Name == "feature/demo" {
			foundFeature = true
		}
	}
	if !foundFeature {
		t.Fatalf("git.overview 应列出真实本地分支 feature/demo: %+v", overview.Branches)
	}
	var stagedFound bool
	for _, ch := range overview.Dirty {
		if ch.Path == "alpha.txt" && ch.Staged {
			stagedFound = true
		}
	}
	if !stagedFound {
		t.Fatalf("alpha.txt 应标记 Staged=true: %+v", overview.Dirty)
	}

	// 已暂存文件 diff 应包含 +staged-line
	dResp := client.call(protocol.MethodGitDiff, protocol.GitDiffParams{ProjectID: meta.ID, Path: "alpha.txt"})
	if dResp == nil || dResp.Error != nil {
		t.Fatalf("staged git.diff 失败: %+v", dResp)
	}
	var dRes protocol.GitDiffResult
	decodeServerResult(t, dResp.Result, &dRes)
	if !strings.Contains(dRes.Diff, "+staged-line") {
		t.Fatalf("已暂存文件 diff 不应为空: %q", dRes.Diff)
	}

	// git.commit 详情
	headHash := overview.Commits[0].Hash
	cResp := client.call(protocol.MethodGitCommit, protocol.GitCommitParams{ProjectID: meta.ID, Hash: headHash})
	if cResp == nil || cResp.Error != nil {
		t.Fatalf("git.commit 失败: %+v", cResp)
	}
	var detail protocol.GitCommitDetailResult
	decodeServerResult(t, cResp.Result, &detail)
	if detail.Message != "feat: add alpha" || !strings.Contains(detail.Body, "详细提交说明第一行") {
		t.Fatalf("提交标题/正文不符: %+v", detail)
	}
	if len(detail.Files) != 2 || detail.Additions < 3 {
		t.Fatalf("提交改动文件数或统计不符: %+v", detail)
	}

	// 历史提交单文件 diff
	cdResp := client.call(protocol.MethodGitDiff, protocol.GitDiffParams{
		ProjectID: meta.ID, Path: "alpha.txt", Commit: headHash,
	})
	if cdResp == nil || cdResp.Error != nil {
		t.Fatalf("commit git.diff 失败: %+v", cdResp)
	}
	decodeServerResult(t, cdResp.Result, &dRes)
	if !strings.Contains(dRes.Diff, "+line1") {
		t.Fatalf("历史提交文件 diff 应含 +line1: %q", dRes.Diff)
	}

	// 非法 hash 拒绝
	badHash := client.call(protocol.MethodGitCommit, protocol.GitCommitParams{ProjectID: meta.ID, Hash: "--exec=bad"})
	if badHash == nil || badHash.Error == nil {
		t.Fatalf("非法 hash 应报错: %+v", badHash)
	}

	// git.log 分页与搜索
	logResp := client.call(protocol.MethodGitLog, protocol.GitLogParams{ProjectID: meta.ID, Limit: 1})
	if logResp == nil || logResp.Error != nil {
		t.Fatalf("git.log 失败: %+v", logResp)
	}
	var logRes protocol.GitLogResult
	decodeServerResult(t, logResp.Result, &logRes)
	if len(logRes.Commits) != 1 || !logRes.HasMore {
		t.Fatalf("limit=1 应返回 1 条且 HasMore=true: %+v", logRes)
	}
	searchResp := client.call(protocol.MethodGitLog, protocol.GitLogParams{ProjectID: meta.ID, Query: "alpha"})
	if searchResp == nil || searchResp.Error != nil {
		t.Fatalf("git.log query 失败: %+v", searchResp)
	}
	decodeServerResult(t, searchResp.Result, &logRes)
	if len(logRes.Commits) != 1 || logRes.Commits[0].Hash != headHash {
		t.Fatalf("关键字搜索应命中 feat: add alpha: %+v", logRes)
	}
}
