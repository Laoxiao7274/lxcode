package project

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/moyunteng/lxcode/internal/winutil"
)

// EphemeralWorktree 表示为并发写类子 Agent 按需创建的隔离临时 Git 工作树。
type EphemeralWorktree struct {
	RepoDir string // 主仓库根目录
	Path    string // 临时 worktree 目录（位于 .git/lxcode-worktrees/<id>）
	Branch  string // 临时分支名（lxcode-wt/<id>）
	BaseSHA string // 创建时的 HEAD 提交 SHA
}

// MergeBackReport 描述临时工作树收尾回并到主工作区的结果。
type MergeBackReport struct {
	NoChanges bool   // 子任务未改动任何文件
	Merged    bool   // 改动已无冲突合回主工作区并清理临时工作树
	Conflict  bool   // 与主工作区冲突：已提交保留在 Branch 分支，零丢稿
	Branch    string // 若 Conflict=true，保留改动快照的分支名
	Stat      string // git diff --stat 摘要
	Detail    string // 人类可读说明
}

// CreateEphemeralWorktree 在 repoDir 的 .git/lxcode-worktrees 下创建一个干净隔离的临时工作树。
func CreateEphemeralWorktree(ctx context.Context, repoDir, tag string) (*EphemeralWorktree, error) {
	wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	top, err := gitOutputCtx(wctx, repoDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("目录 %s 不是有效 Git 仓库，无法开启隔离工作树: %w", repoDir, err)
	}
	repoRoot := filepath.Clean(strings.TrimSpace(top))

	headSHA, err := gitOutputCtx(wctx, repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("仓库尚无提交记录（unborn HEAD），无法创建临时工作树: %w", err)
	}
	headSHA = strings.TrimSpace(headSHA)

	gitCommonDir, err := gitOutputCtx(wctx, repoRoot, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	commonDir := strings.TrimSpace(gitCommonDir)
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(repoRoot, commonDir)
	}
	wtParent := filepath.Join(filepath.Clean(commonDir), "lxcode-worktrees")
	if err := os.MkdirAll(wtParent, 0o755); err != nil {
		return nil, fmt.Errorf("创建临时工作树目录失败: %w", err)
	}

	safeTag := sanitizeWorktreeTag(tag)
	if safeTag == "" {
		safeTag = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	wtPath := filepath.Join(wtParent, safeTag)
	branch := "lxcode-wt/" + safeTag

	// 清理可能残留的同名目录或分支
	_ = os.RemoveAll(wtPath)
	_, _ = gitOutputCtx(wctx, repoRoot, "worktree", "prune")
	_, _ = gitOutputCtx(wctx, repoRoot, "branch", "-D", branch)

	if _, err := gitOutputCtx(wctx, repoRoot, "worktree", "add", "-b", branch, wtPath, headSHA); err != nil {
		return nil, fmt.Errorf("git worktree add 失败: %w", err)
	}
	return &EphemeralWorktree{
		RepoDir: repoRoot,
		Path:    wtPath,
		Branch:  branch,
		BaseSHA: headSHA,
	}, nil
}

// CollectAndMergeBack 汇总临时工作树中的全部改动（含新建/修改/删除文件），尝试干净回并主工作区。
// 成功则彻底删除临时工作树与临时分支；若存在冲突则提交快照保留在 w.Branch 分支并清理工作树目录，确保零丢稿。
func (w *EphemeralWorktree) CollectAndMergeBack(ctx context.Context) MergeBackReport {
	if w == nil {
		return MergeBackReport{NoChanges: true}
	}
	mctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// 把 worktree 中的修改与新建文件暂存，统一提取 binary-safe 补丁（不影响主工作区）
	_, _ = gitOutputCtx(mctx, w.Path, "add", "-A")
	statOut, _ := gitOutputCtx(mctx, w.Path, "diff", "--cached", "--stat")
	stat := strings.TrimSpace(statOut)

	patchBytes, err := gitRawOutputCtx(mctx, w.Path, "diff", "--cached", "--binary")
	if err != nil || len(bytes.TrimSpace(patchBytes)) == 0 {
		// 检查子会话是否在 worktree 里自己做了 git commit（HEAD 前进了）
		curHead, herr := gitOutputCtx(mctx, w.Path, "rev-parse", "HEAD")
		if herr == nil && strings.TrimSpace(curHead) != w.BaseSHA {
			statOut2, _ := gitOutputCtx(mctx, w.Path, "diff", "--stat", w.BaseSHA+"..HEAD")
			stat = strings.TrimSpace(statOut2)
			patchBytes, err = gitRawOutputCtx(mctx, w.Path, "diff", "--binary", w.BaseSHA+"..HEAD")
		}
	}

	if err != nil || len(bytes.TrimSpace(patchBytes)) == 0 {
		w.cleanup(mctx, true)
		return MergeBackReport{NoChanges: true, Detail: "隔离工作树无文件改动，已自动清理。"}
	}

	// 将补丁以 3-way 方式应用回主工作区（先 --check 验证是否干净，避免把冲突标记直接写脏主工作区）
	if applyErr := gitApplyPatch(mctx, w.RepoDir, patchBytes, true); applyErr == nil {
		if realErr := gitApplyPatch(mctx, w.RepoDir, patchBytes, false); realErr == nil {
			w.cleanup(mctx, true)
			return MergeBackReport{
				Merged: true,
				Stat:   stat,
				Detail: "隔离工作树改动已干净合回主工作区并清理临时工作树。",
			}
		}
	}

	// 存在冲突：在临时分支上做快照提交保留全部改动，再清理临时目录（分支留给主控/用户决策）
	_, _ = gitOutputCtx(mctx, w.Path, "-c", "user.name=lxcode", "-c", "user.email=lxcode@local",
		"commit", "--no-verify", "-m", "lxcode isolated worktree snapshot ("+w.Branch+")")
	w.cleanup(mctx, false)
	return MergeBackReport{
		Conflict: true,
		Branch:   w.Branch,
		Stat:     stat,
		Detail:   fmt.Sprintf("隔离工作树改动与当前主工作区存在冲突，未强行覆盖；全部改动已完整保留在 Git 分支 `%s`（可用 `git diff %s` 查看或手动合并）。", w.Branch, w.Branch),
	}
}

func (w *EphemeralWorktree) cleanup(ctx context.Context, deleteBranch bool) {
	_, _ = gitOutputCtx(ctx, w.RepoDir, "worktree", "remove", "--force", w.Path)
	_ = os.RemoveAll(w.Path)
	_, _ = gitOutputCtx(ctx, w.RepoDir, "worktree", "prune")
	if deleteBranch && w.Branch != "" {
		_, _ = gitOutputCtx(ctx, w.RepoDir, "branch", "-D", w.Branch)
	}
}

func gitRawOutputCtx(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if attr := winutil.NoWindowAttr(); attr != nil {
		cmd.SysProcAttr = attr
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func gitApplyPatch(ctx context.Context, repoDir string, patch []byte, checkOnly bool) error {
	args := []string{"apply", "--3way", "--whitespace=nowarn"}
	if checkOnly {
		args = []string{"apply", "--check", "--whitespace=nowarn"}
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repoDir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if attr := winutil.NoWindowAttr(); attr != nil {
		cmd.SysProcAttr = attr
	}
	cmd.Stdin = bytes.NewReader(patch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func sanitizeWorktreeTag(tag string) string {
	var b strings.Builder
	for _, r := range tag {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 28 {
			break
		}
	}
	return b.String()
}
