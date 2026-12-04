package protocol

// ---- Git 管理页（git.overview / git.diff）----

// GitOverviewParams 是 git.overview 的参数。ProjectID 空 = 当前会话归属的项目
// （未分组会话报「当前会话没有归属项目」）。
type GitOverviewParams struct {
	ProjectID string `json:"project_id,omitempty"`
}

// GitChange 是主检出的一条未提交/未跟踪变更。
type GitChange struct {
	Path string `json:"path"`
	// Kind 是变更类别：modified | added | deleted | untracked。
	Kind   string `json:"kind"`
	Staged bool   `json:"staged,omitempty"`
}

// GitBranchInfo 是一条分支：主检出当前分支（Current=true）、其他本地分支或遗留会话分支。
// Ahead/Behind：当前分支相对上游 origin/<branch>；其余分支相对主检出当前分支。
type GitBranchInfo struct {
	Name        string `json:"name"`
	Current     bool   `json:"current"`
	Ahead       int    `json:"ahead"`
	Behind      int    `json:"behind"`
	LastMessage string `json:"last_message,omitempty"`
	LastWhen    string `json:"last_when,omitempty"`
	// 遗留会话分支才有下面这些字段（普通本地分支整键缺席）。
	SessionID    string `json:"session_id,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
	Archived     bool   `json:"archived,omitempty"` // 归档会话的分支同样列出，如实标注
	HasWorktree  bool   `json:"has_worktree,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	DirtyCount   int    `json:"dirty_count,omitempty"`
	Merged       bool   `json:"merged,omitempty"` // 分支已并入主检出当前分支
}

// GitCommitInfo 是主检出的一条提交（git log 条目）。
type GitCommitInfo struct {
	Hash    string `json:"hash"`
	Message string `json:"message"` // 标题行（首行）
	Author  string `json:"author"`
	When    string `json:"when"` // ISO 8601（RFC3339）；相对时间由前端折算
}

// GitOverviewResult 是 git.overview 的结果：项目主检出的只读快照。
type GitOverviewResult struct {
	Path       string          `json:"path"` // 主检出路径
	Branch     string          `json:"branch"`
	Dirty      []GitChange     `json:"dirty"`
	Branches   []GitBranchInfo `json:"branches"`
	Commits    []GitCommitInfo `json:"commits"` // 最近若干条
	HasMoreLog bool            `json:"has_more_log,omitempty"`
}

// GitDiffParams 是 git.diff 的参数：单文件差异。
// Commit 空 = 主检出工作区相对 HEAD（含已暂存改动）；Commit 非空 = 指定提交内该文件的差异。
type GitDiffParams struct {
	ProjectID string `json:"project_id,omitempty"`
	Path      string `json:"path"`
	Commit    string `json:"commit,omitempty"`
}

// GitDiffResult 是 git.diff 的结果。Diff 为空串 = 文件没有差异。
type GitDiffResult struct {
	Diff string `json:"diff"`
}

// GitCommitParams 是 git.commit 的参数：查询单条历史提交的完整详情与改动文件列表。
type GitCommitParams struct {
	ProjectID string `json:"project_id,omitempty"`
	Hash      string `json:"hash"`
}

// GitCommitFile 是单条提交中某个改动文件的摘要统计。
type GitCommitFile struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"` // modified | added | deleted | renamed
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
}

// GitCommitDetailResult 是 git.commit 的结果：完整元信息 + 改动文件清单。
type GitCommitDetailResult struct {
	Hash      string          `json:"hash"`
	Parents   []string        `json:"parents,omitempty"`
	Message   string          `json:"message"`
	Body      string          `json:"body,omitempty"`
	Author    string          `json:"author"`
	Email     string          `json:"email,omitempty"`
	When      string          `json:"when"`
	Additions int             `json:"additions"`
	Deletions int             `json:"deletions"`
	Files     []GitCommitFile `json:"files"`
}

// GitLogParams 是 git.log 的参数：分页与关键字检索提交历史。
type GitLogParams struct {
	ProjectID string `json:"project_id,omitempty"`
	Skip      int    `json:"skip,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Query     string `json:"query,omitempty"`
}

// GitLogResult 是 git.log 的结果。
type GitLogResult struct {
	Commits []GitCommitInfo `json:"commits"`
	HasMore bool            `json:"has_more"`
}
