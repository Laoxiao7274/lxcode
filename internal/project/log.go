// 提交历史与单文件差异的只读 git 封装：服务 Git 管理页（git.overview / git.diff）。
// 与 status.go 同一套纪律：全部带 ctx + 超时（statusTimeout），绝不碰工作区。
package project

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// diffLimit 是单文件 diff 的字节上限：diff 是给前端渲染的文本，几 MB 的
// 生成文件会把整个应答撑爆——截断并注明。
const diffLimit = 32 * 1024

// CommitInfo 是一条提交的展示字段（git log 条目；调用方负责 wire 映射）。
type CommitInfo struct {
	Hash    string
	Message string // 标题行（首行）
	Author  string
	When    string // ISO 8601（作者时间）
}

// CommitDetailInfo 是单条历史提交的完整详情（含正文与改动文件统计）。
type CommitDetailInfo struct {
	Hash      string
	Parents   []string
	Message   string
	Body      string
	Author    string
	Email     string
	When      string
	Additions int
	Deletions int
	Files     []CommitFileStat
}

// CommitFileStat 是提交中单个文件的变更统计。
type CommitFileStat struct {
	Path      string
	Kind      string // modified | added | deleted | renamed
	Additions int
	Deletions int
	Binary    bool
}

// LocalBranchInfo 是仓库的一个真实本地分支及其最新提交摘要。
type LocalBranchInfo struct {
	Name        string
	LastMessage string
	LastWhen    string
}

// validCommitHash 校验只读查询使用的提交哈希（4~64 位十六进制，防参数注入）。
func validCommitHash(hash string) bool {
	if len(hash) < 4 || len(hash) > 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func validateRelPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("缺少文件路径")
	}
	if path == ".." || strings.HasPrefix(path, "../") || strings.Contains(path, "/../") ||
		path == `..` || strings.HasPrefix(path, `..\`) || strings.Contains(path, `\..\`) {
		return "", fmt.Errorf("非法路径: %q", path)
	}
	return path, nil
}

// LogRecent 返回工作树 dir 当前 HEAD 最近 n 条提交（git log --pretty=format，
// \x1f 分隔解析；只读）。空仓库（还没有任何提交）返回空切片、不报错。
func LogRecent(ctx context.Context, dir string, n int) ([]CommitInfo, error) {
	commits, _, err := LogPage(ctx, dir, 0, n, "")
	return commits, err
}

// LogPage 分页与关键字查询提交历史（按 skip/limit 取 limit+1 条以精确判断 hasMore）。
// query 非空时同时支持按提交信息/作者匹配，以及短 hash 前缀精确查找。
func LogPage(ctx context.Context, dir string, skip, limit int, query string) ([]CommitInfo, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	if limit <= 0 {
		return nil, false, nil
	}
	if skip < 0 {
		skip = 0
	}
	if limit > 100 {
		limit = 100
	}
	query = strings.TrimSpace(query)
	args := []string{
		"log",
		"--pretty=format:%H%x1f%an%x1f%aI%x1f%s",
		"-n", fmt.Sprint(limit + 1),
	}
	if skip > 0 {
		args = append(args, "--skip", fmt.Sprint(skip))
	}
	if query != "" {
		// 支持短 hash 直接定位（当 query 看起来像合法 hash 前缀且本仓库存在该提交）
		if skip == 0 && validCommitHash(query) {
			if out, err := gitOutputCtx(ctx, dir, "show", "--no-patch", "--pretty=format:%H%x1f%an%x1f%aI%x1f%s", query); err == nil {
				if parsed, perr := parseCommitLines(out); perr == nil && len(parsed) > 0 {
					return parsed, false, nil
				}
			}
		}
		args = append(args, "--regexp-ignore-case", "--fixed-strings", "--grep", query)
	}
	out, err := gitOutputCtx(ctx, dir, args...)
	if err != nil {
		msg := out + " " + err.Error()
		if strings.Contains(msg, "does not have any commits yet") ||
			strings.Contains(msg, "ambiguous argument 'HEAD'") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("git log: %w", err)
	}
	commits, err := parseCommitLines(out)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	return commits, hasMore, nil
}

func parseCommitLines(out string) ([]CommitInfo, error) {
	var commits []CommitInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) != 4 {
			return nil, fmt.Errorf("git log 输出格式异常: %q", line)
		}
		commits = append(commits, CommitInfo{
			Hash:    parts[0],
			Author:  parts[1],
			When:    parts[2],
			Message: parts[3],
		})
	}
	return commits, nil
}

// LocalBranches 列出仓库全部真实本地分支（按最近提交时间倒序）。
func LocalBranches(ctx context.Context, dir string) ([]LocalBranchInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out, err := gitOutputCtx(ctx, dir,
		"for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname:short)\x1f%(subject)\x1f%(committerdate:iso-strict)",
		"refs/heads",
	)
	if err != nil {
		return nil, err
	}
	var branches []LocalBranchInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 3 {
			continue
		}
		branches = append(branches, LocalBranchInfo{
			Name:        parts[0],
			LastMessage: parts[1],
			LastWhen:    parts[2],
		})
	}
	return branches, nil
}

// CommitDetail 读取指定提交的完整元信息、正文说明以及改动文件清单与增删行统计。
func CommitDetail(ctx context.Context, dir, hash string) (CommitDetailInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	hash = strings.TrimSpace(hash)
	if !validCommitHash(hash) {
		return CommitDetailInfo{}, fmt.Errorf("无效的提交哈希: %q", hash)
	}
	metaOut, err := gitOutputCtx(ctx, dir,
		"show", "--no-patch",
		"--pretty=format:%H%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%s%x1f%b",
		hash,
	)
	if err != nil {
		return CommitDetailInfo{}, fmt.Errorf("读取提交信息失败: %w", err)
	}
	parts := strings.SplitN(strings.TrimRight(metaOut, "\r\n"), "\x1f", 7)
	if len(parts) < 6 {
		return CommitDetailInfo{}, fmt.Errorf("git show 元信息格式异常")
	}
	var parents []string
	if strings.TrimSpace(parts[1]) != "" {
		parents = strings.Fields(parts[1])
	}
	body := ""
	if len(parts) == 7 {
		body = strings.TrimSpace(parts[6])
	}
	detail := CommitDetailInfo{
		Hash:    parts[0],
		Parents: parents,
		Author:  parts[2],
		Email:   parts[3],
		When:    parts[4],
		Message: parts[5],
		Body:    body,
	}

	// 文件变更类别（name-status；-m --first-parent 兼容 merge 提交）
	kindByPath := map[string]string{}
	nsOut, err := gitOutputCtx(ctx, dir, "show", "-m", "--first-parent", "--name-status", "--format=", hash)
	if err == nil {
		for _, line := range strings.Split(nsOut, "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.TrimSpace(line) == "" {
				continue
			}
			cols := strings.Split(line, "\t")
			if len(cols) < 2 {
				continue
			}
			code := cols[0]
			p := cols[len(cols)-1]
			switch {
			case strings.HasPrefix(code, "A"):
				kindByPath[p] = "added"
			case strings.HasPrefix(code, "D"):
				kindByPath[p] = "deleted"
			case strings.HasPrefix(code, "R"), strings.HasPrefix(code, "C"):
				kindByPath[p] = "renamed"
			default:
				kindByPath[p] = "modified"
			}
		}
	}

	// 增删行数（numstat）
	numOut, err := gitOutputCtx(ctx, dir, "show", "-m", "--first-parent", "--numstat", "--format=", hash)
	if err != nil {
		return detail, nil
	}
	for _, line := range strings.Split(numOut, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 3 {
			continue
		}
		rawPath := cols[2]
		if len(cols) > 3 {
			rawPath = cols[len(cols)-1]
		}
		// 重命名路径 `a/{old => new}/b` 或 `old => new` 归一为新路径，便于传给 git.diff
		cleanPath := normalizeNumstatPath(rawPath)
		fs := CommitFileStat{
			Path: cleanPath,
			Kind: kindByPath[cleanPath],
		}
		if fs.Kind == "" {
			fs.Kind = "modified"
		}
		if cols[0] == "-" && cols[1] == "-" {
			fs.Binary = true
		} else {
			fs.Additions, _ = strconv.Atoi(cols[0])
			fs.Deletions, _ = strconv.Atoi(cols[1])
			detail.Additions += fs.Additions
			detail.Deletions += fs.Deletions
		}
		detail.Files = append(detail.Files, fs)
	}
	return detail, nil
}

func normalizeNumstatPath(p string) string {
	// 形如 "dir/{old.ts => new.ts}"
	if lb := strings.Index(p, "{"); lb >= 0 {
		if arrow := strings.Index(p[lb:], " => "); arrow >= 0 {
			if rb := strings.Index(p[lb+arrow:], "}"); rb >= 0 {
				prefix := p[:lb]
				newSeg := p[lb+arrow+4 : lb+arrow+rb]
				suffix := p[lb+arrow+rb+1:]
				return strings.ReplaceAll(prefix+newSeg+suffix, "//", "/")
			}
		}
	}
	if arrow := strings.Index(p, " => "); arrow >= 0 {
		return strings.TrimSpace(p[arrow+4:])
	}
	return p
}

// DiffCommitFile 返回指定历史提交里单个文件的差异（git show --format= <hash> -- <path>）。
func DiffCommitFile(ctx context.Context, dir, hash, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	hash = strings.TrimSpace(hash)
	if !validCommitHash(hash) {
		return "", fmt.Errorf("无效的提交哈希: %q", hash)
	}
	cleanPath, err := validateRelPath(path)
	if err != nil {
		return "", err
	}
	out, err := gitOutputCtx(ctx, dir, "show", "-m", "--first-parent", "--format=", hash, "--", cleanPath)
	if err != nil {
		return "", err
	}
	return truncateDiff(out), nil
}

// DiffFile 返回工作树 dir 里单个文件的未提交差异（对比 HEAD，含已暂存与未暂存改动；只读）。
//
// 未跟踪文件没有 diff 输出——按「整文件新增」给全量内容标记（每行 + 前缀），
// 让前端能看到文件内容而不是一片空白。两种路径都截到 diffLimit 字节。
// 路径必须是仓库内相对路径；包含 ".." 的输入直接拒绝（防越界）。
func DiffFile(ctx context.Context, dir, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	cleanPath, err := validateRelPath(path)
	if err != nil {
		return "", err
	}
	// 未跟踪判定：status --porcelain 对该文件给出 "??"。
	status, err := gitOutputCtx(ctx, dir, "status", "--porcelain", "--", cleanPath)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(strings.TrimSpace(status), "??") {
		return untrackedDiff(dir, cleanPath)
	}
	// 对比 HEAD 以覆盖已暂存（staged）与未暂存（unstaged）改动；空仓库无 HEAD 时退回 --cached / 工作区。
	out, err := gitOutputCtx(ctx, dir, "diff", "HEAD", "--", cleanPath)
	if err != nil {
		out, err = gitOutputCtx(ctx, dir, "diff", "--cached", "--", cleanPath)
		if err != nil || strings.TrimSpace(out) == "" {
			out, err = gitOutputCtx(ctx, dir, "diff", "--", cleanPath)
			if err != nil {
				return "", err
			}
		}
	}
	return truncateDiff(out), nil
}

// untrackedDiff 把未跟踪文件的内容格式成「整文件新增」的 diff 形态
//（+++/+++ 头 + 每行 + 前缀），与真实 diff 的渲染逻辑共用同一套展示。
func untrackedDiff(dir, path string) (string, error) {
	data, err := os.ReadFile(joinPath(dir, path))
	if err != nil {
		return "", fmt.Errorf("读取未跟踪文件失败: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "+++ b/%s（未跟踪文件，以下为全部内容）\n", path)
	content := string(data)
	truncated := false
	if len(content) > diffLimit {
		cut := content[:diffLimit]
		for len(cut) > 0 && !utf8.ValidString(cut) {
			cut = cut[:len(cut)-1]
		}
		content = cut
		truncated = true
	}
	for _, line := range strings.Split(strings.TrimRight(content, "\n"), "\n") {
		b.WriteString("+" + line + "\n")
	}
	if truncated {
		b.WriteString("…（内容超过 32KB，已截断）\n")
	}
	return b.String(), nil
}

// truncateDiff 把真实 diff 输出截到上限并注明（按字节，不撕 UTF-8 字符）。
func truncateDiff(out string) string {
	if len(out) <= diffLimit {
		return out
	}
	cut := out[:diffLimit]
	// 避免把多字节字符切半：回退到上一个合法 UTF-8 边界。
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "\n…（diff 超过 32KB，已截断）\n"
}

// joinPath 拼仓库内文件路径（仅限本文件内部使用；不引入 filepath 以保持
// 与 git 传入路径一致的正斜杠形态——Windows 上 filepath 会产出反斜杠）。
func joinPath(dir, path string) string {
	sep := "/"
	if strings.HasSuffix(dir, "/") || strings.HasSuffix(dir, "\\") {
		sep = ""
	}
	return dir + sep + path
}
